# Benchmark Results

Controlled comparison of the **fragile** (`portal-fragile`) and **resilient** (`portal-resilient`) portal deployments, measured on a local `k3d` cluster using [loadtest/benchmark.sh](../loadtest/benchmark.sh).

## Test Method

- **Workload parity:** Both deployments ran the exact same container image and the exact same per-pod resource limits (`requests: 50m CPU / 32Mi RAM`, `limits: 100m CPU / 64Mi RAM`).
- **Measurement:** The game server's synthetic prober sent `5 req/s` (`DisableKeepAlives: true`) to `/result?symbol=790001`. Any non-200 response or response slower than `1,000 ms` counted as failed. Recovery time (MTTR) started at the first failed request and ended at the start of the first continuous 10-second period without a failure.
- **Repetitions:** Each isolated attack was repeated **5 times** on each version after verifying steady state, followed by one identical 5-minute full game round on each version.

## Summary Comparison

| Test | Resilient Target | Fragile (5× avg) | Resilient (5× avg) | Target Status |
|---|---|---|---|---|
| **Kill a pod** | At most 1% failed | 7.51% failed (92.49% avail, MTTR 2.84 s) | **0.00% failed** (100.00% avail, MTTR 0.00 s) | Met |
| **Result-day rush** | Latency normal within 90 s | 1 pod; peak p95 228.1 ms (100% avail) | HPA **5 → 10 pods**; peak p95 **40.4 ms**, normal in 46.8 s | Met |
| **Slow pod** | Isolated within 15 s | Never isolated; 29.48% failed (70.52% avail, MTTR 30.03 s, p95 1001.4 ms) | Isolated in **6.0 s** (4–8 s); 1.86% failed (98.14% avail, MTTR 5.04 s, p95 6.06 ms) | Met |
| **Bad release** | Rolled back within 2 min, ~20% exposed | Never rolled back; 48.11% failed (51.89% avail, 100% exposed) | Rolled back in **35.6 s** (34–38 s); 6.32% failed (93.68% avail, 1/5 pod canary) | Met |
| **Full 5-min round** | At least 95% availability | 73.07% availability (363 / 1,348 failed, MTTR 17.32 s) | **99.06% availability** (14 / 1,492 failed, MTTR 14.10 s, p95 6.00 ms) | Met |

## Observations

- **Kill a pod:** Deleting the single fragile pod with `GracePeriodSeconds=0` caused 6–10 failed probes per run (`5.1%–8.9%` failure) until Kubernetes started a replacement (~2.0–3.6 s). On resilient, the remaining four pods absorbed every request with **0 failed probes across all 5 runs (`0 / 610`)**.
- **Result-day rush:** The bounded 24-VU k6 load generator (`400m` CPU cap) saturated the fragile pod's `100m` CPU limit enough to push p95 latency from `~6 ms` to `199–254 ms` (~38× higher), though Go's in-memory handler remained fast enough to stay under the `1,000 ms` probe timeout (`100%` availability on both versions). On resilient, the HPA scaled from `5` to `10` pods in all 5 runs, keeping peak p95 latency 5.6× lower (`40.4 ms` avg; `7.6–82.8 ms`).
- **Slow pod:** With no probes, fragile served the 3-second delay for the entire 30-second window (`30` consecutive probe timeouts per run, `70.5%` availability, `30.03 s` MTTR). On resilient, the readiness probe (`timeoutSeconds: 1`, `periodSeconds: 3`, `failureThreshold: 2`) removed the slowed pod in `4–8 s` (`6.0 s` avg), limiting failures to `3–5` requests (`98.14%` availability, `5.04 s` MTTR).
- **Bad release:** The faulty image passed `/healthz` and `/readyz` while failing ~50% of `/result` requests. Fragile replaced its only pod and served `45.1%–52.6%` errors (`51.89%` availability) with no recovery. Resilient exposed 1 of 5 pods (20%), Prometheus measured `32.6%–66.7%` canary success rate (`< 95%` threshold), and Argo Rollouts aborted and rolled back automatically in `34–38 s` (`35.6 s` avg), limiting total failed probes during the window to `4.4%–7.8%` (`93.68%` availability).
- **Full 5-minute round:** Under an identical 5-minute sequence combining `kill_pod` (3×), `slow_pod` (1×), `traffic_rush` (1×), and `bad_release` (1×), fragile achieved **73.07%** availability (`363 / 1,348` failed) while resilient achieved **99.06%** availability (`14 / 1,492` failed).

## Raw Per-Run Measurements

### Kill a Pod (5×)

| Target | Run | Requests | Failed | Failure % | Availability % | MTTR (s) | p95 (ms) |
|---|---:|---:|---:|---:|---:|---:|---:|
| fragile | 1 | 113 | 10 | 8.85 | 91.15 | 3.60 | 6.46 |
| fragile | 2 | 116 | 9 | 7.76 | 92.24 | 2.60 | 6.05 |
| fragile | 3 | 117 | 6 | 5.13 | 94.87 | 2.00 | 6.24 |
| fragile | 4 | 112 | 10 | 8.93 | 91.07 | 3.60 | 6.42 |
| fragile | 5 | 116 | 8 | 6.90 | 93.10 | 2.40 | 6.33 |
| resilient | 1 | 125 | 0 | 0.00 | 100.00 | 0.00 | 6.31 |
| resilient | 2 | 122 | 0 | 0.00 | 100.00 | 0.00 | 6.08 |
| resilient | 3 | 121 | 0 | 0.00 | 100.00 | 0.00 | 6.20 |
| resilient | 4 | 121 | 0 | 0.00 | 100.00 | 0.00 | 6.13 |
| resilient | 5 | 121 | 0 | 0.00 | 100.00 | 0.00 | 6.29 |

### Slow Pod (5×)

| Target | Run | Requests | Failed | Failure % | Availability % | Isolated (s) | MTTR (s) | p95 (ms) |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| fragile | 1 | 101 | 30 | 29.70 | 70.30 | — | 30.03 | 1001.34 |
| fragile | 2 | 101 | 30 | 29.70 | 70.30 | — | 30.04 | 1001.45 |
| fragile | 3 | 103 | 30 | 29.13 | 70.87 | — | 30.03 | 1001.21 |
| fragile | 4 | 100 | 30 | 30.00 | 70.00 | — | 30.04 | 1001.42 |
| fragile | 5 | 104 | 30 | 28.85 | 71.15 | — | 30.03 | 1001.38 |
| resilient | 1 | 211 | 3 | 1.42 | 98.58 | 5 | 4.20 | 6.06 |
| resilient | 2 | 196 | 5 | 2.55 | 97.45 | 8 | 7.40 | 6.09 |
| resilient | 3 | 208 | 3 | 1.44 | 98.56 | 6 | 4.20 | 6.09 |
| resilient | 4 | 207 | 4 | 1.93 | 98.07 | 4 | 4.40 | 6.05 |
| resilient | 5 | 203 | 4 | 1.97 | 98.03 | 7 | 5.00 | 6.02 |

### Result-Day Rush (5×)

| Target | Run | Requests | Failed | Availability % | Max Pods | Peak p95 (ms) | Final p95 (ms) |
|---|---:|---:|---:|---:|---:|---:|---:|
| fragile | 1 | 375 | 0 | 100.00 | 1 | 254.42 | 6.05 |
| fragile | 2 | 375 | 0 | 100.00 | 1 | 243.20 | 5.98 |
| fragile | 3 | 374 | 0 | 100.00 | 1 | 199.34 | 6.71 |
| fragile | 4 | 373 | 0 | 100.00 | 1 | 199.76 | 5.85 |
| fragile | 5 | 376 | 0 | 100.00 | 1 | 243.65 | 6.36 |
| resilient | 1 | 378 | 0 | 100.00 | 10 | 50.07 | 6.20 |
| resilient | 2 | 378 | 0 | 100.00 | 10 | 12.68 | 6.39 |
| resilient | 3 | 375 | 0 | 100.00 | 10 | 48.88 | 6.00 |
| resilient | 4 | 378 | 0 | 100.00 | 10 | 82.81 | 6.34 |
| resilient | 5 | 375 | 0 | 100.00 | 10 | 7.57 | 6.08 |

### Bad Release (5×)

| Target | Run | Requests | Failed | Failure % | Availability % | Rollback (s) | Canary Success Rate (PromQL) | MTTR (s) |
|---|---:|---:|---:|---:|---:|---:|---|---:|
| fragile | 1 | 233 | 107 | 45.92 | 54.08 | — | — | — |
| fragile | 2 | 233 | 105 | 45.06 | 54.94 | — | — | — |
| fragile | 3 | 233 | 105 | 45.06 | 54.94 | — | — | — |
| fragile | 4 | 232 | 122 | 52.59 | 47.41 | — | — | — |
| fragile | 5 | 233 | 121 | 51.93 | 48.07 | — | — | — |
| resilient | 1 | 250 | 17 | 6.80 | 93.20 | 34 | 66.7%, 63.0% | 31.80 |
| resilient | 2 | 270 | 21 | 7.78 | 92.22 | 37 | 32.6%, 35.7% | 25.40 |
| resilient | 3 | 254 | 12 | 4.72 | 95.28 | 34 | 42.3%, 40.8% | 19.00 |
| resilient | 4 | 255 | 20 | 7.84 | 92.16 | 35 | 64.7%, 55.7% | 26.00 |
| resilient | 5 | 270 | 12 | 4.44 | 95.56 | 38 | 52.3%, 51.3% | 27.00 |

### Full 5-Minute Game Round (1× each, identical schedule)

| Target | Requests | Failed | Failure % | Availability % | MTTR (s) | Recoveries | p95 (ms) |
|---|---:|---:|---:|---:|---:|---:|---:|
| fragile | 1,348 | 363 | 26.93 | 73.07 | 17.32 | 2 | 6.13 |
| resilient | 1,492 | 14 | 0.94 | **99.06** | 14.10 | 2 | 6.00 |
