# Live Demonstration Runbook

Step-by-step guide for running the 15-minute live classroom demonstration of **Break My Cluster**.

## Prerequisites & Pre-Demo Setup (10 minutes before class)

1. **Free RAM and verify disk space** (aim for at least 5 GiB free RAM and 15 GiB free disk):
   ```sh
   free -h && df -h /home
   ```
2. **Start the local cluster and install Argo CD + Argo Rollouts:**
   ```sh
   cd break-my-cluster
   k3d cluster create --config infra/k3d-config.yaml
   kubectl config current-context   # must be k3d-break-my-cluster
   cd infra/tofu
   tofu init
   tofu apply -var="install_root_app=true" -auto-approve
   ```
3. **Create the host & Git token Secret** (never commit plaintext tokens; use `kubeseal` for GitOps persistence):
   ```sh
   kubectl -n game create secret generic game-host-secret \
     --from-literal=host-token="<choose-session-host-token>" \
     --from-literal=git-token="<fine-grained-pat-for-deploy-repo>" \
     --dry-run=client -o yaml | kubectl apply -f -
   ```
4. **Set the classroom QR join URL** (replace `<laptop-lan-ip>` with your router/hotspot IP so phones scan directly):
   ```sh
   kubectl -n game set env deployment/game-server GAME_PUBLIC_URL="http://<laptop-lan-ip>:8080/"
   ```
5. **Confirm all applications are `Synced` and `Healthy`:**
   ```sh
   kubectl -n argocd get applications
   kubectl -n portal-fragile get pods
   kubectl -n portal-resilient get rollout,pods,hpa
   kubectl -n monitoring get pods
   kubectl -n game get pods
   ```
6. **Open projector browser tabs:**
   - Scoreboard: `http://game.localtest.me:8080/board`
   - Grafana RED dashboard: `http://grafana.localtest.me:8080`
   - Result Portal (Fragile / Resilient): `http://fragile.localtest.me:8080` and `http://resilient.localtest.me:8080`

## 15-Minute Live Flow

| Time | Step | Host Action |
|---|---|---|
| 0:00 | Introduce the Exam Result Portal and scoreboard | Open `/board` on projector |
| 1:00 | Audience joins | Players scan QR code on `/board` and pick nicknames |
| 2:00 | **Round 1 — Fragile** (`portal-fragile`, 1 pod, no probes, no HPA) | Host Controls → **Start Fragile** |
| 7:00 | Review Round 1 failure | Point out Availability %, MTTR, and Grafana RED charts; click **Revert Bad Release** if triggered |
| 8:00 | **Round 2 — Resilient** (`portal-resilient`, 5–10 pods, probes, Argo Rollouts) | Host Controls → **Start Resilient** |
| 13:00 | Side-by-side comparison & rollback proof | Show comparison table on `/board`, `kubectl -n portal-resilient get analysisrun`, and Grafana canary split |
| 14:00 | Cleanup & pipeline walkthrough | Click **Revert Bad Release** and **Stop All Attacks**; show CI & Argo CD GitOps flow |

## Classroom Fallback Plan

- **Wi-Fi blocks phone-to-laptop traffic:** Connect laptop and phones to a portable Wi-Fi router / phone hotspot, or expose port `8080` via a temporary tunnel.
- **No internet during Bad Release:** Pre-import `portal:<good-tag>` and `portal:<faulty-tag>` into `k3d` before class (`k3d image import ...`) and apply the faulty tag locally if GitHub is unreachable.
- **Emergency stop:** Click **Stop All Attacks** in Host Controls (immediately scales `loadgen-*` to `0` and clears all pod delays).

## After the Demo

Delete the local `k3d` cluster to reclaim RAM:
```sh
k3d cluster delete break-my-cluster
```
