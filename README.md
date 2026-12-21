# API Gateway + Distributed Rate Limiter

Высокопроизводительный HTTP API Gateway на Go со стандартным `net/http`, `httputil.ReverseProxy` и распределённым Token Bucket rate limiter на Redis + Lua.

## Возможности

- Обратный прокси на `httputil.ReverseProxy` без сторонних HTTP-фреймворков.
- Распределённый rate limiter: Token Bucket, атомарно выполняемый Lua-скриптом в Redis.
- Лимитирование по `X-API-Key` (приоритет) или по IP-адресу клиента.
- Заголовки `X-RateLimit-Limit`, `X-RateLimit-Remaining`, `Retry-After` (при 429).
- Ошибки в формате RFC 7807 (`application/problem+json`).
- Метрики Prometheus на `/metrics`, структурированные JSON-логи через `log/slog`.
- Graceful shutdown шлюза и тестового upstream.
- Docker Compose: `gateway`, `redis` с healthcheck, `upstream-mock`.
- Unit-тесты сервиса лимитера с моком репозитория и тесты HTTP-слоя.
- Нагрузочный сценарий k6 в `benchmarks/load_test.js`.

## Архитектура (Clean Architecture)

| Слой | Каталог | Назначение |
| --- | --- | --- |
| Точка входа / DI | `cmd/gateway`, `cmd/upstream-mock` | Загрузка конфигурации, сборка зависимостей, запуск и graceful shutdown |
| Конфигурация | `internal/config` | Чтение и валидация переменных окружения |
| Данные + доменная модель | `internal/limiter` (`types.go`, `repository.go`, `lua.go`) | `Repository`, Redis-реализация, атомарный Lua-скрипт Token Bucket |
| Бизнес-логика | `internal/limiter/service.go` | Валидация policy, ключ бакета, TTL, формирование `Decision` |
| DTO / схемы | `internal/proxy/problem.go` | RFC 7807 `Problem` и запись ответа |
| Транспорт | `internal/proxy` (`middleware.go`, `proxy.go`, `router.go`, `metrics.go`) | Rate limit middleware, логирование, метрики, reverse proxy, маршруты |
| Тестовый upstream | `internal/mocks` | Обработчики `/health` и `/api/v1/ping` |

Поток запроса к API:

```
client -> LoggingMiddleware -> Metrics -> RateLimitMiddleware -> ReverseProxy -> upstream
                                              |
                                              +-> limiter.Service -> RedisRepository -> Redis (Lua)
```

`/metrics` не проходит через rate limiter и не учитывается в метриках API-запросов. Ошибка Redis приводит к `503 Service Unavailable` в формате RFC 7807 (fail-closed), а не к пропуску запроса без лимита.

## Быстрый старт

Требуются Docker и Docker Compose.

```bash
docker compose up --build
```

Проверить состояние сервисов:

```bash
docker compose ps
```

`redis`, `upstream-mock` и `gateway` должны перейти в статус `healthy`.

### Проверка работы

Успешный запрос:

```bash
curl -i http://localhost:8080/api/v1/ping
```

Ожидается `200 OK`, JSON `{"message":"pong","service":"upstream-mock"}` и заголовки `X-RateLimit-Limit` / `X-RateLimit-Remaining`.

Проверка лимита (по умолчанию capacity = 10, refill rate = 1 токен/сек):

```bash
for i in $(seq 1 12); do
  curl -s -o /dev/null -D - http://localhost:8080/api/v1/ping | grep -iE 'HTTP/|X-RateLimit|Retry-After'
done
```

Первые 10 запросов (пока бакет не успел пополниться) вернут `200 OK`. Следующие — `429 Too Many Requests`, заголовок `Retry-After` и тело:

```json
{
  "type": "https://api-gateway.local/problems/rate-limit-exceeded",
  "title": "Too Many Requests",
  "status": 429,
  "detail": "The rate limit for this client has been exceeded. Retry after the interval specified in Retry-After.",
  "instance": "/api/v1/ping"
}
```

Метрики Prometheus:

```bash
curl -s http://localhost:8080/metrics
```

Чтобы получить отдельный бакет для клиента, передайте API-ключ:

```bash
curl -i -H "X-API-Key: client-42" http://localhost:8080/api/v1/ping
```

Остановить и удалить контейнеры:

```bash
docker compose down
```

## Конфигурация

Переменные окружения шлюза:

| Переменная | По умолчанию | Описание |
| --- | --- | --- |
| `PORT` | `8080` | Порт HTTP-сервера шлюза |
| `REDIS_ADDR` | `localhost:6379` | Адрес Redis (`host:port`) |
| `RATE_LIMIT_CAPACITY` | `10` | Максимальное число токенов в бакете (целое > 0) |
| `RATE_LIMIT_REFILL_RATE` | `1` | Пополнение токенов в секунду (число > 0) |
| `UPSTREAM_URL` | `http://localhost:8081` | Абсолютный URL upstream-сервиса |

Пример находится в `.env.example`. При запуске через Docker Compose адреса `REDIS_ADDR` и `UPSTREAM_URL` задаются внутри `docker-compose.yml`, а `RATE_LIMIT_CAPACITY` и `RATE_LIMIT_REFILL_RATE` можно переопределить через `.env`:

```bash
cp .env.example .env
# измените RATE_LIMIT_CAPACITY / RATE_LIMIT_REFILL_RATE при необходимости
docker compose up --build
```

`upstream-mock` читает `PORT` (по умолчанию `8081`).

## Локальный запуск без Docker

Нужны Go 1.23+ и запущенный Redis на `localhost:6379`.

```bash
# Терминал 1: тестовый upstream
PORT=8081 go run ./cmd/upstream-mock

# Терминал 2: шлюз
REDIS_ADDR=localhost:6379 UPSTREAM_URL=http://localhost:8081 go run ./cmd/gateway
```

В PowerShell переменные задаются, например, так: `$env:PORT="8081"; go run ./cmd/upstream-mock`.

## Rate limiter

Для каждого клиента в Redis хранится хэш с полями `tokens` и `last_refill`.

1. Ключ бакета: `ratelimit:v1:<sha256(identity)>`. Идентификатор клиента — `api-key:<ключ>` при наличии `X-API-Key`, иначе `ip:<адрес из RemoteAddr>`. `X-Forwarded-For` намеренно не используется.
2. Lua-скрипт за один вызов `EVAL`/`EVALSHA` читает состояние, пополняет токены пропорционально прошедшему времени, пытается списать один токен, сохраняет состояние и выставляет TTL.
3. Все операции атомарны на стороне Redis, поэтому конкурентные запросы не создают race condition и не превышают лимит.
4. Если токена нет, возвращается задержка до появления следующего токена; middleware переводит её в `Retry-After` (целые секунды, округление вверх).
5. TTL ключа равен времени полного заполнения бакета, но не меньше 1 минуты и не больше 30 дней.

Ответы:

- `200 OK` (или статус upstream): заголовки `X-RateLimit-Limit`, `X-RateLimit-Remaining`.
- `429 Too Many Requests`: `Retry-After`, `Content-Type: application/problem+json`, тело RFC 7807.
- `503 Service Unavailable`: Redis/лимитер недоступен, тело RFC 7807.
- `502 Bad Gateway`: upstream недоступен или вернул некорректный ответ, тело RFC 7807.

## Метрики

`GET /metrics` отдаёт метрики в формате Prometheus:

- `gateway_http_requests_total{method,status}` — общее число обработанных API-запросов.
- `gateway_http_request_duration_seconds{method,status}` — гистограмма latency.
- `gateway_rate_limit_decisions_total{decision}` — решения лимитера: `allowed`, `denied`, `error`.
- `gateway_upstream_errors_total` — ошибки обращения к upstream.

## Тесты и проверка качества

```bash
go test -race ./...
go vet ./...
```

Unit-тесты сервиса лимитера находятся в `internal/limiter/service_test.go` и используют мок `Repository` без реального Redis. Тесты `internal/proxy` проверяют middleware, RFC 7807, заголовки, проксирование, обработку 502 и метрики.

Нагрузочный тест k6 (требуется установленный `k6`):

```bash
docker compose up --build -d
k6 run -e RATE=300 -e DURATION=20s benchmarks/load_test.js
```

По умолчанию все виртуальные пользователи используют один `X-API-Key: k6-load-test` и общий бакет capacity = 10, поэтому большая часть запросов при высоком RPS ожидаемо получит `429`. Счётчик `rate_limited_responses` показывает их количество. Для проверки пропускной способности без лимита задайте уникальные ключи или увеличьте capacity/refill rate через переменные окружения.

## ⚡ Performance & Load Testing (k6)

Load testing was conducted using **Grafana k6** inside the Docker network (`50 VUs` sustained load over `20s`, `4,000` total requests) to verify distributed Token Bucket atomicity, latency overhead, and RFC 7807 error compliance under heavy concurrency.

### Benchmark Results

| Metric | Value | Notes |
| :--- | :--- | :--- |
| **Total Requests** | `4,000` (`200 req/s`) | 50 concurrent Virtual Users |
| **Functional Checks** | **`100.00%` passed** (`12,000 / 12,000`) | Status `200`/`429`, `X-RateLimit-*`, `Retry-After`, RFC 7807 JSON |
| **Average Latency** | **`1.00 ms`** | Median: `0.95 ms` |
| **p(90) Latency** | **`1.26 ms`** | Including Redis Lua script execution |
| **p(95) Latency** | **`1.39 ms`** | Target threshold: `< 200 ms` |
| **p(95) Proxied (`200 OK`)** | **`2.34 ms`** | Full round-trip: Gateway -> Redis -> Upstream -> Client |
| **Max Latency** | **`4.31 ms`** | Zero dropped connections |

> **Takeaway:** Atomic Redis Lua execution adds sub-millisecond overhead (`~0.95 ms` median), reliably protecting upstream services from traffic spikes without race conditions.

## Структура проекта

```
cmd/
  gateway/main.go          # composition root шлюза
  upstream-mock/main.go    # тестовый upstream
internal/
  config/                  # env-конфигурация и валидация
  limiter/                 # Token Bucket: модель, repository, Lua, service, тесты
  mocks/                   # HTTP-обработчики тестового upstream
  proxy/                   # middleware, RFC 7807, reverse proxy, метрики, router, тесты
benchmarks/load_test.js    # сценарий k6
Dockerfile                 # multi-stage: golang:1.23-alpine -> alpine
docker-compose.yml         # gateway + redis + upstream-mock
.env.example
```
