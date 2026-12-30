# Configuration of the core binary

The core (`cmd/titanops`) reads its settings from environment variables. The Helm chart sets them on the gateway Deployment. A test (`cmd/titanops/chart_env_test.go`, run by `scripts/check-chart-rbac.sh`) renders the chart and fails if the Deployment sets a `TITANOPS_*` name the code never reads. `cmd/titanops/chart_ingest_test.go` renders the chart with the agent channel on and checks its environment, Service and objects. Status: 🟡 built, not run in a cluster.

An empty value means "not set". A value that is set and invalid stops the process at start with an error that names the variable (never a silent default), including `TITANOPS_DEDUP_WINDOW`.

## Core settings

| Variable | Default | Chart value | Read by |
|---|---|---|---|
| `TITANOPS_CLUSTER_NAME` | `local-dev` | `global.clusterName` (through the ConfigMap) | `cmd/titanops` |
| `TITANOPS_CLUSTER_ID` | none | none | `cmd/titanops`, fallback when `TITANOPS_CLUSTER_NAME` is empty |
| `TITANOPS_HTTP_ADDR` | `:8080` | none | `cmd/titanops`. Wins over `TITANOPS_GATEWAY_PORT` |
| `TITANOPS_GATEWAY_PORT` | none | `gateway.port` | `cmd/titanops`. Becomes `:<port>`. Must be 1 to 65535 |
| `TITANOPS_MODEL_DIR` | `/opt/titanops/models` | `ai.local.modelPath` (through the ConfigMap) | `cmd/titanops` |
| `TITANOPS_OTLP_ENDPOINT` | none | `global.otlpEndpoint` (through the ConfigMap) | `cmd/titanops`. Accepted and logged. 🟡 No exporter uses it until F3.5 |
| `TITANOPS_CORRELATION_TIME_WINDOW` | `120s` | `correlation.timeWindow` | `cmd/titanops`, checked by `correlation.ValidateConfig`: 10s to 600s |
| `TITANOPS_CORRELATION_CONFIDENCE_THRESHOLD` | `80` | `correlation.confidenceThreshold` | same check: 1 to 100 |
| `TITANOPS_CORRELATION_INTERVAL` | `5s` | `correlation.interval` | `cmd/titanops`: 1s or more |
| `TITANOPS_DEDUP_WINDOW` | `5s` | none | `cmd/titanops` |
| `TITANOPS_MODE` | `live` | none | `shared/titanops-config` (`live`, `mock`, `dry-run`) |
| `TITANOPS_EARTHWORM_CONFIG`, `TITANOPS_EBEECONTROL_CONFIG` | none | none | `cmd/titanops`, JSON handed to the module |

The correlation engine runs inside this process (ADR 0004). The chart has no replicas, image or resources for it, and no event bus: `correlation.enabled`, `correlation.replicas`, `correlation.image`, `correlation.resources` and `eventBus.*` are gone from `values.yaml`.

## Gateway settings

These are read in `gateway/` and documented in [gateway-auth](gateway-auth.md): `TITANOPS_GATEWAY_TOKENS_FILE`, `TITANOPS_GATEWAY_TOKENS`, `TITANOPS_GATEWAY_AUTH`, `TITANOPS_GATEWAY_CURSOR_KEY`, `TITANOPS_GATEWAY_TLS_*`, `TITANOPS_GATEWAY_BEHIND_TLS_PROXY`, `TITANOPS_GATEWAY_RATE_*`, `TITANOPS_GATEWAY_TRUSTED_PROXIES`, `TITANOPS_GATEWAY_LEGACY_OVERRIDES`. The chart sets the first, the cursor key, TLS and rate limit ones from `gateway.*` values.

## Agent channel

Status: 🟡 built on branch `feat/f3-8-agent-channel`, not merged, not run in a cluster. The channel is **off by default**. When `TITANOPS_INGEST_GRPC_ENABLED` is not `true`, the other `TITANOPS_INGEST_GRPC_*` names are not read. When it is `true`, the five required values must be set and valid, or the process stops at start with an error that names the variable. There is no plain gRPC mode. See [agent-channel](agent-channel.md).

The chart sets all of these from `ingest.grpc.*` when `ingest.grpc.enabled` is true. All are read by `cmd/titanops/ingest_grpc.go`.

| Variable | Default | Chart value | Constraints |
|---|---|---|---|
| `TITANOPS_INGEST_GRPC_ENABLED` | `false` | `ingest.grpc.enabled` | `true` or `false` |
| `TITANOPS_INGEST_GRPC_ADDR` | `:9443` | `ingest.grpc.port` (as `:<port>`) | `host:port` or `:port` |
| `TITANOPS_INGEST_GRPC_CERT_FILE` | none, required | fixed path `/etc/titanops/ingest-tls/tls.crt` | The server certificate. Re-read every reload interval |
| `TITANOPS_INGEST_GRPC_KEY_FILE` | none, required | fixed path `/etc/titanops/ingest-tls/tls.key` | The server private key |
| `TITANOPS_INGEST_GRPC_CLIENT_CA_FILE` | none, required | fixed path `/etc/titanops/ingest-tls/ca.crt` | The CA bundle that signs client certificates |
| `TITANOPS_INGEST_GRPC_TRUST_DOMAIN` | none, required | `ingest.grpc.trustDomain` | A DNS-style name. Must match the client certificates |
| `TITANOPS_INGEST_GRPC_IDENTITIES` | none, required | `ingest.grpc.identities` | `namespace/serviceaccount=module`, comma separated. One identity per module. Module in the registry. `correlation` and `titanops` are refused |
| `TITANOPS_INGEST_GRPC_RELOAD_INTERVAL` | `1m` | `ingest.grpc.reloadInterval` | Positive duration |
| `TITANOPS_INGEST_GRPC_MAX_STREAMS_PER_IDENTITY` | `4` | `ingest.grpc.limits.maxStreamsPerIdentity` | Integer, 1 or more |
| `TITANOPS_INGEST_GRPC_IDENTITY_RATE` | `16` | `ingest.grpc.limits.identityRate` | Events per second, positive. The per-stream rate follows it. Rate times 3900 s must fit the replay memory below (the core warns at start when not) |
| `TITANOPS_INGEST_GRPC_IDENTITY_BURST` | `200` | `ingest.grpc.limits.identityBurst` | Positive. Also sets the per-stream burst |
| `TITANOPS_INGEST_GRPC_GLOBAL_RATE` | `64` | `ingest.grpc.limits.globalRate` | Events per second, positive. Rate times 3900 s must fit the replay memory |
| `TITANOPS_INGEST_GRPC_GLOBAL_BURST` | `1000` | `ingest.grpc.limits.globalBurst` | Positive |
| `TITANOPS_INGEST_GRPC_MAX_STREAM_LIFETIME` | `1h` | `ingest.grpc.limits.maxStreamLifetime` | Positive duration. A removed CA or identity takes effect on open streams within this time |
| `TITANOPS_INGEST_GRPC_IDLE_TIMEOUT` | `5m` | `ingest.grpc.limits.idleTimeout` | Positive duration. Also closes a connection with no open stream |
| `TITANOPS_INGEST_GRPC_QUEUE_SIZE` | `1024` | `ingest.grpc.limits.queueSize` | Integer, 1 or more. A full queue rejects with `OVERLOADED` |
| `TITANOPS_INGEST_GRPC_REPLAY_MAX_ENTRIES` | `262144` | `ingest.grpc.limits.replayMaxEntries` | Integer, 1 or more. Memory of the duplicate check, all modules. Needs at least global rate x 3900 |
| `TITANOPS_INGEST_GRPC_REPLAY_MAX_PER_IDENTITY` | `65536` | `ingest.grpc.limits.replayMaxPerIdentity` | Integer, 1 or more, not above the total. Needs at least identity rate x 3900 |

The chart also needs exactly one of `ingest.grpc.tls.existingSecret` and `ingest.grpc.certManager.enabled`, and `ingest.grpc.networkPolicy.from` when the policy is on. Without them the render fails. The Service `<fullname>-ingest` exposes port 9443 inside the cluster. The probes do not use that port. Other limits (message size, connections, total streams, handshake timeout, rejected-in-a-row, replay memory) have fixed defaults in `shared/titanops-agentchannel/limits.go` and no variable.

## Probes

`gateway.podSecurityContext` (default `{}`, nothing rendered) sets the pod `securityContext` of the gateway. The chart mounts the token and TLS Secrets with mode `0440` and the image runs as uid 65532, so a pod that mounts them needs `fsGroup: 65532` to read the files (`runAsNonRoot`, `runAsUser` and `runAsGroup` are usually set with it). The kind end-to-end values do this ([e2e-kind](e2e-kind.md)).

The gateway Deployment uses `GET /livez` for liveness and `GET /readyz` for readiness (`tcpSocket` for both when `gateway.tls.clientCAKey` is set, because the kubelet cannot present a client certificate). `/readyz` is `503` until the process finished starting and again once a shutdown begins. `/healthz` is a deprecated alias of `/livez`, kept for one release.

## OllinAI

When `ollinai.enabled` is true, `ollinai.natsUrl` is required: the chart deploys no NATS broker, so it must point at your own.
