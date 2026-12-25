# Configuration of the core binary

The core (`cmd/titanops`) reads its settings from environment variables. The Helm chart sets them on the gateway Deployment. A test (`cmd/titanops/chart_env_test.go`, run by `scripts/check-chart-rbac.sh`) renders the chart and fails if the Deployment sets a `TITANOPS_*` name the code never reads. Status: 🟡 built, not run in a cluster.

An empty value means "not set". A value that is set and invalid stops the process at start with an error that names the variable (never a silent default), except `TITANOPS_DEDUP_WINDOW`, which still logs a warning and uses its default.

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

## Probes

The gateway Deployment uses `GET /livez` for liveness and `GET /readyz` for readiness (`tcpSocket` for both when `gateway.tls.clientCAKey` is set, because the kubelet cannot present a client certificate). `/readyz` is `503` until the process finished starting and again once a shutdown begins. `/healthz` is a deprecated alias of `/livez`, kept for one release.

## OllinAI

When `ollinai.enabled` is true, `ollinai.natsUrl` is required: the chart deploys no NATS broker, so it must point at your own.
