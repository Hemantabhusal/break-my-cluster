import http from "k6/http";
import { check } from "k6";

// Result-Day Rush load script. Runs inside a CPU-bounded k6 pod when scaled from 0 to 1.
const targetURL = __ENV.TARGET_URL || "http://portal.portal-fragile.svc.cluster.local";
const hostHeader = __ENV.TARGET_HOST || "";
const vus = Number(__ENV.VUS || 24);
const duration = __ENV.DURATION || "60s";

export const options = {
  vus,
  duration,
  noConnectionReuse: false,
};

export default function () {
  const symbol = 790001 + Math.floor(Math.random() * 1000);
  const params = {
    timeout: "2s",
    headers: hostHeader ? { Host: hostHeader } : {},
  };

  const res = http.get(`${targetURL}/result?symbol=${symbol}`, params);
  check(res, {
    "status is 200": (r) => r.status === 200,
  });
}
