# Break My Cluster

**A live chaos engineering game for Kubernetes.**

Players join from their phones and attack a website running in a Kubernetes cluster. A live scoreboard shows whether the cluster survives.

The same application is deployed twice: once with no protection, and once with autoscaling, health probes and canary releases. Playing against both shows what those practices really change.

> **Status:** core system complete and benchmarked on local `k3d`. See [docs/RESULTS.md](docs/RESULTS.md) for measured fragile vs. resilient results and [docs/DEMO.md](docs/DEMO.md) to run a live session.

## How it works

1. The host opens the scoreboard on a big screen and starts a round.
2. Players scan a QR code and pick a nickname.
3. Players launch attacks from their phones.
4. The scoreboard shows availability, recovery time and top attackers live.
5. After a round against each version, the scoreboard compares the two.

## Attacks

| Attack | What it does | How the resilient version responds |
|---|---|---|
| **Kill a pod** | Deletes a running pod | Other pods keep serving while Kubernetes replaces it |
| **Traffic rush** | Floods the site with requests | The Horizontal Pod Autoscaler adds pods |
| **Slow pod** | Adds a long delay to one pod | Health probes isolate the pod and restart it |
| **Bad release** | Ships a version that fails about half of its requests | The canary fails its metrics check and is rolled back |

## Tech stack

| Area | Tools |
|---|---|
| Backend | Go |
| Frontend | HTML, CSS, JavaScript, WebSocket |
| Platform | Docker, Kubernetes (k3d), Kustomize |
| Delivery | GitHub Actions, Argo CD, Argo Rollouts |
| Monitoring | Prometheus, Grafana |
| Infrastructure | OpenTofu |
| Load testing | k6 |
| Security | Trivy, Gitleaks, Sealed Secrets |

See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for the components, APIs and design decisions, [docs/DEMO.md](docs/DEMO.md) for setup and classroom demo instructions, and [docs/RESULTS.md](docs/RESULTS.md) for benchmark results.

## Planned project structure

```text
.
├── portal/                  target website
├── game/                    game server, phone page and scoreboard
├── loadtest/                k6 scripts
├── infra/                   k3d config and OpenTofu files
├── docs/                    architecture and design
└── .github/workflows/       CI pipeline
```

Kubernetes manifests will live in a separate config repository that Argo CD watches.

## Safety

Players can only choose from a fixed list of attacks, and the game server's permissions are limited to the target namespaces. Break My Cluster is designed to attack only the cluster it runs in. Do not deploy it in a cluster that runs anything important.
