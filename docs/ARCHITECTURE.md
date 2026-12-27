# Architecture

This document describes the design of Break My Cluster. The project is in early development, so it describes the intended design, and names and values may change. For an introduction, see the [README](../README.md).

## Overview

```mermaid
flowchart LR
    Dev[Developer] -->|push| CI[GitHub Actions]
    CI -->|image| Reg[Container registry]
    CI -->|new image tag| Cfg[Config repository]

    subgraph Cluster[Kubernetes cluster]
        Argo[Argo CD]
        Game[Game server]
        Load[Load generator]
        Frag[Portal: fragile]
        Res[Portal: resilient]
        Prom[Prometheus and Grafana]
    end

    Argo -->|watches| Cfg
    Reg -->|image pull| Frag
    Reg -->|image pull| Res
    Argo -->|deploys| Frag
    Argo -->|deploys| Res
    Phones[Player phones] --> Game
    Game --> Board[Scoreboard]
    Game -->|attacks and probes| Frag
    Game -->|attacks and probes| Res
    Game -->|starts| Load
    Game -->|bad release commit| Cfg
    Load --> Frag
    Load --> Res
    Prom -->|collects metrics| Frag
    Prom -->|collects metrics| Res
```

| Component | Responsibility |
|---|---|
| **Result portal** | Looks up a result by symbol number. Exposes health and metrics endpoints. Data is generated and built into the image, so no database is needed. |
| **Game server** | Serves the phone page and scoreboard, enforces the rules, runs attacks, probes the portal and keeps score. |
| **Load generator** | Runs k6 inside the cluster, so the traffic does not depend on the players' network. |
| **Argo CD** | Keeps the cluster matching the config repository. |
| **Argo Rollouts** | Runs the canary release and decides whether to continue or roll back. |
| **Prometheus and Grafana** | Collect and display metrics. Prometheus also supplies the data for the canary decision. |

### Design decisions

- **Both portal versions run side by side** in separate namespaces. Switching rounds is instant and needs no redeployment.
- **The resilient version runs at least five copies.** Argo Rollouts can then send about 20% of traffic to a canary by replacing one of the five, without a service mesh.
- **A small amount of background traffic always runs.** Without it, the canary would have too few requests to judge.
- **The resilient manifest has no replica count.** Otherwise Argo CD and the autoscaler would keep overriding each other.
- **The load generator is stored in Git with zero replicas, and Argo CD ignores changes to that number.** Leaving the number out would not work, because Kubernetes would then start one copy by default.
- **The game server runs as one copy and keeps its state in memory.** This is simple and enough for one group of players. If it restarts, the current round is lost and the host starts it again.
- **Application code and deployment configuration use separate repositories.** The game server's Git token can then be limited to the config repository.

## Fragile and resilient configurations

| Setting | Fragile | Resilient |
|---|---|---|
| Namespace | `portal-fragile` | `portal-resilient` |
| Workload type | Deployment | Argo Rollouts `Rollout` |
| Pods | 1, fixed | 5 to 10, controlled by the HPA |
| Health probes | None | Readiness and liveness |
| Release strategy | Direct replacement | 20% canary, then 100% |
| Release check | None | Error rate and p95 response time |
| Image and per-pod CPU and memory limits | Same | Same |

## Result portal

| Port | Endpoint | Purpose |
|---|---|---|
| 8080 | `GET /` | Search page |
| 8080 | `GET /result?symbol=...` | Result page |
| 8080 | `GET /healthz` | Liveness probe |
| 8080 | `GET /readyz` | Readiness probe |
| 8080 | `GET /metrics` | Prometheus metrics |
| 9000 | `POST /fault/delay` | Adds a delay to this pod for a limited time. Only the game server can reach this port. |

- The delay must also apply to `/healthz` and `/readyz`. Otherwise the probes would pass and the slow pod would never be isolated.
- The faulty release is built from the same code with an error rate of about 50% switched on at build time. It affects only the result page, so the probes still pass.
- The main metrics are `http_requests_total` (with route and status code) and `http_request_duration_seconds`. Prometheus adds a label for the pod's version, so the canary can be judged separately.

## Game server

| Package | Responsibility |
|---|---|
| `web` | Pages, HTTP API and WebSocket |
| `game` | Rounds, players, cooldowns and global limits |
| `attack` | One implementation per attack behind a common interface |
| `probe` | Sends requests to the portal and calculates availability and recovery time |
| `score` | Player and cluster scores |

The `attack` package also has a **fake mode** that only pretends to attack. The phone page, scoreboard and rules can then be built and tested without a cluster.

| Endpoint | Used by | Purpose |
|---|---|---|
| `GET /` | Player | Phone page |
| `GET /board` | Scoreboard | Scoreboard |
| `POST /api/join` | Player | Sends a nickname, receives a random session token |
| `POST /api/attacks` | Player | Requests one attack by name |
| `POST /api/vote` | Player | Votes to ship the bad release |
| `GET /ws` | Player, scoreboard | Live state and attack events |
| `POST /api/host/round` | Host | Starts, pauses or ends a round |
| `POST /api/host/stop` | Host | Stops all attacks |
| `DELETE /api/host/players/{id}` | Host | Removes a player |

Host endpoints require a secret host token.

## How an attack runs

```mermaid
sequenceDiagram
    participant P as Phone
    participant G as Game server
    participant K as Kubernetes API
    participant R as Portal
    participant B as Scoreboard

    P->>G: Request "kill a pod"
    G->>G: Check round, cooldown and global limit
    alt Not allowed
        G-->>P: Rejected, with the reason
    else Allowed
        G->>K: Delete one portal pod
        G-->>P: Accepted
        G->>B: Attack event
    end
    loop Several times per second
        G->>R: Probe request
        G->>B: Availability and recovery time
    end
```

| Attack | How the game server runs it | How it ends |
|---|---|---|
| Kill a pod | Deletes a random ready portal pod with no grace period | Kubernetes creates a replacement |
| Traffic rush | Scales the k6 load generator for the current version from zero | Scales back to zero after a time limit |
| Slow pod | Calls the fault port of one pod | The delay expires, or the pod is restarted |
| Bad release | Commits the faulty image tag to the config repository | The canary is rolled back, then the commit is reverted |

When the game server starts, and when the host stops all attacks, it returns the load generator to zero and clears any delays.

## Round states

```mermaid
stateDiagram-v2
    [*] --> Lobby
    Lobby --> Running: host starts
    Running --> Paused: host pauses
    Paused --> Running: host resumes
    Running --> Finished: time ends or host ends
    Paused --> Finished: host ends
    Finished --> Lobby: next round
```

Attacks are accepted only in the Running state.

## Starting values

These are first guesses, to be tuned during load testing. They are the same in both rounds.

| Setting | Value |
|---|---|
| Round length | 5 minutes |
| Player cooldown | 5 seconds |
| Kill a pod | At most one every 3 seconds across all players |
| Traffic rush | 45 seconds long, one at a time |
| Slow pod | 3-second delay for 30 seconds, one pod at a time |
| Bad release | Once per round, when more than half of the players vote for it |
| Portal pod CPU limit | 0.1 CPU |
| Probe rate | 5 requests per second |

## Delivery and operations

### Continuous integration

Every push runs these steps, and any failure stops the pipeline:

1. Lint and unit tests
2. Secret scan with Gitleaks
3. Image build
4. Image scan with Trivy, failing on fixable high or critical vulnerabilities
5. On the main branch only: publish the image, tagged with its commit ID, and update the config repository

### Continuous delivery

Argo CD applies changes from the config repository. For the resilient version, Argo Rollouts then:

1. Moves about 20% of traffic to the new version.
2. Checks the canary's own error rate and response time in Prometheus.
3. Continues to 100% if the checks pass, or returns all traffic to the old version if they fail.

After a rollback, Git still contains the faulty version, so that commit must be reverted. The host does this manually for now. A bot that opens the revert pull request is planned.

### Monitoring

- **Portal:** request rate, error rate, response time and number of copies
- **Canary:** the same metrics, separated by version
- **Game:** attacks launched, availability and recovery time

### Security

- Phones never communicate with Kubernetes. They can only request attacks from a fixed list.
- The game server can list and delete pods only in the two portal namespaces, read the rollout status, and scale only the load generator.
- The slow-pod control uses a separate port that only the game server can reach.
- Containers run as a non-root user.
- Secrets are encrypted before being stored in Git.
- Players enter only a nickname. No personal data is collected.

## Measuring resilience

The game server sends regular requests to the portal, as a user would.

- **Availability:** successful requests divided by all requests. A request that takes longer than one second counts as failed.
- **Recovery time:** starts at the first failed request and ends at the start of the first 10-second period without a failure.

Attacks overlap during a live game, so benchmark figures should come from controlled runs: one attack at a time, repeated at least five times on each version.

| Test | Target for the resilient version |
|---|---|
| Kill a pod | At most 1% of requests fail |
| Traffic rush | Response time back to normal within 90 seconds |
| Slow pod | Removed from traffic within 15 seconds |
| Bad release | Rolled back within 2 minutes, reaching about 20% of traffic at most |
| Full game round | At least 95% availability |

The full-round target is below 100% because a canary exposes some users to a bad release before it is caught.

## Planned extension: power-aware nodes

A laptop's battery gives the cluster time to move work away after its charger is unplugged.

1. An agent on each node reads the charger status from Linux.
2. When the charger is unplugged for a few seconds, a controller stops new work from being scheduled on that node.
3. Its pods are moved to the other laptop in a controlled way, keeping enough copies online.
4. When power returns, the node accepts work again.

**Requirements:** two Linux laptops on the same network, with the Kubernetes control plane on the one that stays plugged in. k3d runs on a single machine, so this stage uses k3s installed directly on both laptops, set up with Ansible. The application manifests should need little or no change.
