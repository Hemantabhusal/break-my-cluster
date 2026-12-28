import http from "k6/http";
import { check, sleep } from "k6";

// Steady low-rate traffic used for monitoring checks and canary analysis.
const targetURL = __ENV.TARGET_URL || "http://localhost:8080";
const hostHeader = __ENV.TARGET_HOST || "";
const duration = __ENV.DURATION || "30s";
const vus = Number(__ENV.VUS || 2);

export const options = {
  vus,
  duration,
  noConnectionReuse: true,
  thresholds: {
    http_req_failed: ["rate<0.05"],
    http_req_duration: ["p(95)<1000"],
  },
};

export default function () {
  const symbol = 790001 + Math.floor(Math.random() * 1000);
  const params = hostHeader ? { headers: { Host: hostHeader } } : {};

  const res = http.get(`${targetURL}/result?symbol=${symbol}`, params);
  check(res, {
    "status is 200": (r) => r.status === 200,
  });
  sleep(0.25);
}
