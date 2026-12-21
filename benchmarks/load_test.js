import http from 'k6/http';
import { check } from 'k6';
import { Counter } from 'k6/metrics';

const BASE_URL = __ENV.BASE_URL || 'http://localhost:8080';
const TARGET_PATH = __ENV.TARGET || '/api/v1/ping';
const API_KEY = __ENV.API_KEY || 'k6-load-test';

const rateLimitedResponses = new Counter('rate_limited_responses');

export const options = {
  scenarios: {
    constant_load: {
      executor: 'constant-arrival-rate',
      rate: Number(__ENV.RATE || 200),
      timeUnit: '1s',
      duration: __ENV.DURATION || '20s',
      preAllocatedVUs: Number(__ENV.PRE_ALLOCATED_VUS || 50),
      maxVUs: Number(__ENV.MAX_VUS || 300),
    },
  },
  thresholds: {
    checks: ['rate>0.99'],
    http_req_duration: ['p(95)<200'],
  },
};

function getHeader(response, name) {
  const wanted = name.toLowerCase();
  for (const key of Object.keys(response.headers)) {
    if (key.toLowerCase() === wanted) {
      return response.headers[key];
    }
  }
  return undefined;
}

export default function () {
  const response = http.get(`${BASE_URL}${TARGET_PATH}`, {
    headers: { 'X-API-Key': API_KEY },
    tags: { name: 'ping' },
  });

  const isAllowed = response.status === 200;
  const isLimited = response.status === 429;

  check(response, {
    'status is 200 or 429': () => isAllowed || isLimited,
    'rate limit headers are present': () =>
      getHeader(response, 'X-RateLimit-Limit') !== undefined &&
      getHeader(response, 'X-RateLimit-Remaining') !== undefined,
    '429 includes Retry-After and RFC 7807 body': () => {
      if (!isLimited) {
        return true;
      }
      const contentType = getHeader(response, 'Content-Type') || '';
      return (
        getHeader(response, 'Retry-After') !== undefined &&
        contentType.includes('application/problem+json')
      );
    },
  });

  if (isLimited) {
    rateLimitedResponses.add(1);
  }
}
