#!/usr/bin/env bash
# Controlled benchmark suite for Break My Cluster (Proposal Section 6.2 / Architecture).
# Runs isolated attacks (default 5x each) and one full 5-minute round on both portal-fragile
# and portal-resilient, recording Availability, failure rate, p95 latency, MTTR and recovery times.
set -euo pipefail

RUNS="${RUNS:-5}"
HOST_TOKEN="${HOST_TOKEN:-bench-host-token}"
GAME_URL="${GAME_URL:-http://localhost:8080}"
GAME_HOST="${GAME_HOST:-game.localtest.me}"
GOOD_TAG="${GOOD_TAG:-bench-good}"
FAULTY_TAG="${FAULTY_TAG:-bench-faulty}"
DEPLOY_REPO="${DEPLOY_REPO:-$(cd "$(dirname "$0")/../../break-my-cluster-deploy" && pwd)}"
OUT_FILE="${OUT_FILE:-/tmp/bmc-benchmark-results.jsonl}"

CTX="$(kubectl config current-context)"
if [[ "$CTX" != "k3d-break-my-cluster" ]]; then
  echo "Refusing to run: current kubectl context is '$CTX', expected 'k3d-break-my-cluster'" >&2
  exit 1
fi

: > "$OUT_FILE"

api_game() {
  local method="$1" path="$2" extra_hdr="${3:-}" body="${4:-}"
  if [[ -n "$body" ]]; then
    if [[ -n "$extra_hdr" ]]; then
      curl -fsS -X "$method" -H "Host: ${GAME_HOST}" -H "Content-Type: application/json" -H "$extra_hdr" -d "$body" "${GAME_URL}${path}"
    else
      curl -fsS -X "$method" -H "Host: ${GAME_HOST}" -H "Content-Type: application/json" -d "$body" "${GAME_URL}${path}"
    fi
  else
    if [[ -n "$extra_hdr" ]]; then
      curl -fsS -X "$method" -H "Host: ${GAME_HOST}" -H "$extra_hdr" "${GAME_URL}${path}"
    else
      curl -fsS -X "$method" -H "Host: ${GAME_HOST}" "${GAME_URL}${path}"
    fi
  fi
}

echo "Joining benchmark player..."
PLAYER_TOKEN="$(api_game POST /api/join "" '{"nickname":"BenchRunner"}' | jq -r .token)"

host_round() {
  local action="$1" target="${2:-}"
  api_game POST /api/host/round "X-Host-Token: ${HOST_TOKEN}" "{\"action\":\"${action}\",\"target\":\"${target}\"}" >/dev/null
}

host_stop() {
  api_game POST /api/host/stop "X-Host-Token: ${HOST_TOKEN}" >/dev/null
}

attack_req() {
  local kind="$1"
  api_game POST /api/attacks "Authorization: Bearer ${PLAYER_TOKEN}" "{\"attack\":\"${kind}\"}"
}

get_state() {
  api_game GET /api/state
}

wait_steady() {
  local target="$1"
  host_stop
  if [[ "$target" == "fragile" ]]; then
    kubectl -n portal-fragile rollout status deployment/portal --timeout=90s >/dev/null
    for _ in $(seq 1 20); do
      local r
      r="$(kubectl -n portal-fragile get deployment portal -o jsonpath='{.status.readyReplicas}' 2>/dev/null || echo 0)"
      [[ "${r:-0}" -ge 1 ]] && break
      sleep 1
    done
  else
    for _ in $(seq 1 40); do
      local r ph
      r="$(kubectl -n portal-resilient get rollout portal -o jsonpath='{.status.readyReplicas}' 2>/dev/null || echo 0)"
      ph="$(kubectl -n portal-resilient get rollout portal -o jsonpath='{.status.phase}' 2>/dev/null || echo "")"
      if [[ "${r:-0}" -ge 5 && ( "$ph" == "Healthy" || "$ph" == "" ) ]]; then
        break
      fi
      sleep 2
    done
  fi
  sleep 2
}

apply_portal_tag() {
  local target="$1" tag="$2"
  kubectl kustomize "${DEPLOY_REPO}/portal/overlays/${target}" \
    | sed -E "s|(ghcr\.io/hemantabhusal/break-my-cluster/portal):[^\"[:space:]]+|\1:${tag}|g" \
    | kubectl apply -f - >/dev/null
}

record_json() {
  echo "$1" | tee -a "$OUT_FILE"
}

echo "=== 1. KILL A POD (${RUNS}x per version) ==="
for target in fragile resilient; do
  for run in $(seq 1 "$RUNS"); do
    wait_steady "$target"
    host_round start "$target"
    sleep 2
    attack_req kill_pod >/dev/null
    sleep 22
    st="$(get_state)"
    host_round end
    record_json "$(echo "$st" | jq -c --arg test "kill_pod" --arg target "$target" --argjson run "$run" '{
      test: $test, target: $target, run: $run,
      total: .stats.total_requests, failed: .stats.failed_requests,
      fail_pct: (if .stats.total_requests > 0 then (100 * .stats.failed_requests / .stats.total_requests) else 0 end),
      avail_pct: .stats.availability_pct, mttr_s: .stats.mttr_seconds,
      recoveries: .stats.recoveries, p95_ms: .stats.p95_latency_ms
    }')"
  done
done

echo "=== 2. SLOW POD (${RUNS}x per version) ==="
for target in fragile resilient; do
  for run in $(seq 1 "$RUNS"); do
    wait_steady "$target"
    host_round start "$target"
    sleep 2
    t0="$(date +%s)"
    attack_req slow_pod >/dev/null
    iso_s="-1"
    if [[ "$target" == "resilient" ]]; then
      for _ in $(seq 1 25); do
        unready="$(kubectl -n portal-resilient get pods -l app=portal -o jsonpath='{range .items[*]}{.status.conditions[?(@.type=="Ready")].status}{"\n"}{end}' | grep -c '^False$' || true)"
        if [[ "${unready:-0}" -ge 1 ]]; then
          iso_s="$(( $(date +%s) - t0 ))"
          break
        fi
        sleep 1
      done
    fi
    # Observe the 30s slow window + 12s recovery window.
    elapsed="$(( $(date +%s) - t0 ))"
    rem="$(( 42 - elapsed ))"
    if [[ "$rem" -gt 0 ]]; then sleep "$rem"; fi
    st="$(get_state)"
    host_stop
    host_round end
    record_json "$(echo "$st" | jq -c --arg test "slow_pod" --arg target "$target" --argjson run "$run" --argjson iso "$iso_s" '{
      test: $test, target: $target, run: $run,
      total: .stats.total_requests, failed: .stats.failed_requests,
      fail_pct: (if .stats.total_requests > 0 then (100 * .stats.failed_requests / .stats.total_requests) else 0 end),
      avail_pct: .stats.availability_pct, isolation_s: $iso,
      mttr_s: .stats.mttr_seconds, recoveries: .stats.recoveries, p95_ms: .stats.p95_latency_ms
    }')"
  done
done

echo "=== 3. RESULT-DAY RUSH (${RUNS}x per version) ==="
for target in fragile resilient; do
  for run in $(seq 1 "$RUNS"); do
    if [[ "$target" == "resilient" ]]; then
      # Reset resilient to baseline 5 pods so each run measures HPA scale-out cleanly.
      kubectl -n portal-resilient scale rollout portal --replicas=5 >/dev/null
      sleep 5
    fi
    wait_steady "$target"
    host_round start "$target"
    sleep 2
    t0="$(date +%s)"
    attack_req traffic_rush >/dev/null
    max_pods=1
    peak_p95=0
    recovered_s="-1"
    for _ in $(seq 1 18); do
      sleep 4
      st_now="$(get_state)"
      p="$(echo "$st_now" | jq -r '.ready_pods')"
      l="$(echo "$st_now" | jq -r '.stats.p95_latency_ms')"
      if [[ "${p:-0}" -gt "$max_pods" ]]; then max_pods="$p"; fi
      peak_p95="$(awk -v a="$peak_p95" -v b="$l" 'BEGIN { print (b > a ? b : a) }')"
      if [[ "$recovered_s" == "-1" ]]; then
        el="$(( $(date +%s) - t0 ))"
        if [[ "$el" -ge 45 ]] && awk -v v="$l" 'BEGIN { exit !(v < 200) }'; then
          recovered_s="$el"
        fi
      fi
    done
    st="$(get_state)"
    host_stop
    host_round end
    record_json "$(echo "$st" | jq -c --arg test "traffic_rush" --arg target "$target" --argjson run "$run" --argjson max_pods "$max_pods" --argjson peak_p95 "$peak_p95" --argjson rec_s "$recovered_s" '{
      test: $test, target: $target, run: $run,
      total: .stats.total_requests, failed: .stats.failed_requests,
      fail_pct: (if .stats.total_requests > 0 then (100 * .stats.failed_requests / .stats.total_requests) else 0 end),
      avail_pct: .stats.availability_pct, max_pods: $max_pods,
      peak_p95_ms: $peak_p95, final_p95_ms: .stats.p95_latency_ms, recovered_s: $rec_s,
      mttr_s: .stats.mttr_seconds, recoveries: .stats.recoveries
    }')"
  done
done

echo "=== 4. BAD RELEASE (${RUNS}x per version) ==="
for target in fragile resilient; do
  for run in $(seq 1 "$RUNS"); do
    apply_portal_tag "$target" "$GOOD_TAG"
    wait_steady "$target"
    host_round start "$target"
    sleep 2
    t0="$(date +%s)"
    apply_portal_tag "$target" "$FAULTY_TAG"
    rollback_s="-1"
    canary_sr="null"
    if [[ "$target" == "fragile" ]]; then
      sleep 45
    else
      for _ in $(seq 1 30); do
        ab="$(kubectl -n portal-resilient get rollout portal -o jsonpath='{.status.abort}' 2>/dev/null || true)"
        if [[ "$ab" == "true" ]]; then
          rollback_s="$(( $(date +%s) - t0 ))"
          break
        fi
        sleep 3
      done
      sleep 14
      ar_name="$(kubectl -n portal-resilient get analysisrun --sort-by=.metadata.creationTimestamp -o jsonpath='{.items[-1].metadata.name}' 2>/dev/null || true)"
      if [[ -n "$ar_name" ]]; then
        canary_sr="$(kubectl -n portal-resilient get analysisrun "$ar_name" -o json | jq -c '[.status.metricResults[] | select(.name=="success-rate") | .measurements[].value]')"
      fi
    fi
    st="$(get_state)"
    host_round end
    apply_portal_tag "$target" "$GOOD_TAG"
    wait_steady "$target"
    record_json "$(echo "$st" | jq -c --arg test "bad_release" --arg target "$target" --argjson run "$run" --argjson rb "$rollback_s" --argjson csr "$canary_sr" '{
      test: $test, target: $target, run: $run,
      total: .stats.total_requests, failed: .stats.failed_requests,
      fail_pct: (if .stats.total_requests > 0 then (100 * .stats.failed_requests / .stats.total_requests) else 0 end),
      avail_pct: .stats.availability_pct, rollback_s: $rb, canary_success_rates: $csr,
      mttr_s: .stats.mttr_seconds, recoveries: .stats.recoveries, p95_ms: .stats.p95_latency_ms
    }')"
  done
done

echo "=== 5. FULL 5-MINUTE GAME ROUND (1x fragile, 1x resilient, identical attack schedule) ==="
for target in fragile resilient; do
  apply_portal_tag "$target" "$GOOD_TAG"
  wait_steady "$target"
  host_round start "$target"
  sleep 15
  attack_req kill_pod >/dev/null || true
  sleep 30
  attack_req slow_pod >/dev/null || true
  sleep 55
  attack_req traffic_rush >/dev/null || true
  sleep 70
  apply_portal_tag "$target" "$FAULTY_TAG"
  sleep 60
  attack_req kill_pod >/dev/null || true
  sleep 30
  attack_req kill_pod >/dev/null || true
  # Wait for the 5-minute round timer to finish cleanly.
  for _ in $(seq 1 30); do
    st="$(get_state)"
    if [[ "$(echo "$st" | jq -r .state)" == "finished" ]]; then break; fi
    sleep 2
  done
  st="$(get_state)"
  host_stop
  apply_portal_tag "$target" "$GOOD_TAG"
  wait_steady "$target"
  record_json "$(echo "$st" | jq -c --arg test "full_round" --arg target "$target" --argjson run 1 '{
    test: $test, target: $target, run: $run,
    total: .stats.total_requests, failed: .stats.failed_requests,
    fail_pct: (if .stats.total_requests > 0 then (100 * .stats.failed_requests / .stats.total_requests) else 0 end),
    avail_pct: .stats.availability_pct, mttr_s: .stats.mttr_seconds,
    recoveries: .stats.recoveries, p95_ms: .stats.p95_latency_ms,
    total_attacks: .total_attacks
  }')"
done

echo "Benchmark complete! Raw results saved to ${OUT_FILE}"
