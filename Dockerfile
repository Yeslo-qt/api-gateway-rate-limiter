# syntax=docker/dockerfile:1

FROM golang:1.23-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/gateway ./cmd/gateway \
    && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/upstream-mock ./cmd/upstream-mock

FROM alpine:3.20 AS runtime-base

RUN apk add --no-cache ca-certificates wget \
    && adduser -D -H -u 10001 appuser

COPY --from=builder /out/gateway /usr/local/bin/gateway
COPY --from=builder /out/upstream-mock /usr/local/bin/upstream-mock

USER appuser

FROM runtime-base AS upstream-mock

EXPOSE 8081
CMD ["/usr/local/bin/upstream-mock"]

FROM runtime-base AS gateway

EXPOSE 8080
CMD ["/usr/local/bin/gateway"]
