# TitanOps Feature Status

Last reviewed: 2026-12-08, by reading the code of each repository (see [portfolio-review-2026-12.md](portfolio-review-2026-12.md)).

This page says what each part of the portfolio does **today**. The vision in the README stays. This page keeps the vision and the current state apart so nobody installs an unfinished feature and trusts it.

## Legend

| Label | Meaning | Evidence required |
|---|---|---|
| 🟢 **Measured** | It ran, and there is a result you can reproduce | A documented method and numbers |
| 🟡 **Built** | The code exists and has unit tests, but it has not been shown to work end to end on a real cluster | Source in the repo |
| ⚪ **Planned** | On the roadmap, not implemented (or a stub) | A roadmap entry or issue |

Rules for keeping this page honest:

1. A feature moves from Planned to Built when working code is merged, and from Built to Measured when a reproducible end-to-end run is documented.
2. A stub that reports success counts as Planned, not Built.
3. Update this page in the same pull request that changes the status.

## Safety note

Several modules can change a cluster (cordon nodes, delete pods, create NetworkPolicies, write Secrets). Until the guardrails below are Built, run them against test clusters only, and prefer observe-only or dry-run settings where they exist:

- action guardrails (protected namespaces, rate limits, cooldowns, eviction API, approval mode)
- authentication on the gateway and on module ingestion endpoints
- least-privilege RBAC

Update 2026-12-09: Earthworm, Quack and Tlapix now authenticate their endpoints (Earthworm #7 and #8, Quack #3, Tlapix #3, in their own repositories). Quack still runs privileged, images are not pinned by digest, and there is no TLS yet. The module rows below are not re-reviewed.

## Platform (this repository)

| Capability | Status | Notes |
|---|---|---|
| Module/Kernel contract, lifecycle, panic isolation | 🟡 Built | `shared/titanops-platform`, unit and property tests pass |
| Event schema (protobuf) and `titanops-events` module | 🟡 Built | `proto/` and `shared/titanops-events`: schema, generated Go, validation with size limits and secret screening, protobuf codec, CloudEvents mapping, golden and property tests. CI checks the generated code and breaking schema changes: against `main` on PRs and against the previous commit on pushes to `main` (job `events-codegen`). **The four sibling repos now have an emitter, off by default** (F2.3 row below), but nothing receives it yet (since F3.8, not merged, the core has an authenticated receiver, see the agent channel row), and a second event shape is still in use, see the F2.2 row ([f2-contract-plan](f2-contract-plan.md)) |
| Event types migrated in the core (F2.2) | 🟡 Built | Export pipeline, kernel bus, `correlation` and the gateway incident store use `events.Event` and `events.Incident` (confidence 0 to 100, UUID v7 id). Ingest in `correlation` runs `ApplyIdentity` and `CheckWire` (wire) or `Check` (core). The REST JSON of `GET /api/correlations` is unchanged (golden test). `go vet` and `go test -race -count=1` pass per module. **Not run end to end and not on GitHub Actions.** **Still a second schema in use, so gate H1 is not met:** `export.Event` is still built by the in-repo modules (earthworm, ebeecontrol, ollinai), `eval/runner` and `testutil`, and converted at `kernel.Emit`; the REST `AutonomousAction`, `AuditEntry` and `CorrelatedIncident` shapes stay (action confidence is 0 to 1, incident confidence 0 to 100); the NATS body of `titanops.ollinai.events` is the legacy JSON; the four sibling module repos are F2.3. The kernel now feeds the correlation engine (F3.1 row below); the gateway reads the engine since F3.2 (row below). See [f2-2-event-inventory](f2-2-event-inventory.md) |
| Sibling modules emit the neutral event (F2.3) | 🟡 Built | One branch per repo, **not pushed, not merged, not run end to end**. All four use `titanops-events` v0.2.0 (tag `shared/titanops-events/v0.2.0`, resolved from the Go proxy, no `replace`; tlapix ports the rules to Rust). Emitter mode `disabled` is the default; `dryrun`/`log` and `http` are opt-in through `TITANOPS_EVENTS_MODE`, `TITANOPS_EVENTS_URL` and `TITANOPS_EVENTS_TOKEN_FILE`. Every event is `trust_level: unauthenticated`. quack (`f0c74bf`): `quack.priority.decided`, `quack.safe_mode.entered`, `quack.metrics.query_failed`. earthworm (`f0ed568`): `earthworm.heartbeat.gap`; causal chains not mapped. db-sensor-operator (`5d6388c`): `db_sensor_operator.alert.fired`; phase change event not done; the controller envtest suite could not run here (no etcd), so the wiring is compile-checked only. tlapix (`1d7e69c`): certificate and renewal events; only action events are wired, near-expiry and shadow-risk mappers exist but no analyzer calls them. **Nothing consumes these events:** the gateway has no ingest endpoint (F3) and senders are not authenticated (F3.8). Details: [f2-contract-plan](f2-contract-plan.md) |
| Correlation engine library | 🟡 Built | Fed by the kernel emitter in `cmd/titanops` (next row). `Correlate` reports each group once until it has a new event; incidents (default 10000) and window events (default 50000) are bounded, with eviction counters. ⚪ Known behavior: a group that keeps receiving events yields a new incident on a later pass that lists the earlier events again (overlapping incidents for one ongoing situation). Kept on purpose until F3.6 defines incident identity and merge; not deduplicated by incident |
| Correlation running in the platform binary (F3.1) | 🟡 Built | Branch `feat/f3-1-kernel-to-engine`, not pushed, not run in a cluster. Events that modules emit through the kernel reach `engine.Ingest` as trust internal, then the exporter (best-effort); `Correlate` runs every `TITANOPS_CORRELATION_INTERVAL` (default 5s, minimum 1s) and stops with the process. 🟢 unit and integration tested with two fake modules under `-race`, including negative tests (an unauthenticated event is refused by `Ingest`, a wire event with an empty identity is never stored as internal). ⚪ **No real module emits yet**, so no real incident exists. An incident needs events from 2 or more distinct modules with the same node, pod and namespace by design. There is no network ingest endpoint on `main`. Since F3.8 (branch `feat/f3-8-agent-channel`, not merged) there is an authenticated one, off by default (see the agent channel row). The action executor is unchanged (no-op, dry-run or failing). The gateway reads them since F3.2 (row below) |
| Agent channel to the core (F3.8) | 🟡 Built | Branch `feat/f3-8-agent-channel`, based on `main` `53d7e33`, not pushed, not merged, **not run in a cluster**. gRPC `AgentChannelService.Ingest` (new module `shared/titanops-agentchannel`, schema `proto/titanops/agent/v1/agent.proto`) with mutual TLS 1.3, one URI SAN identity per module (`spiffe://<trust-domain>/ns/<namespace>/sa/<serviceaccount>`), `source.module` set from the certificate, replay check, rate, stream and size limits, and a bounded queue into `Engine.IngestWire`. **Off by default** (`TITANOPS_INGEST_GRPC_ENABLED`, chart `ingest.grpc.enabled`); when on it fails closed. Chart: Service on 9443, optional cert-manager objects (rendered, not applied) and an optional NetworkPolicy, no Role added. 🟡 Unit and integration tested under `-race`, including a fake agent without a certificate rejected at the TLS handshake, identity and limit cases, TLS reload, and an end-to-end path into the real correlation engine; fuzz test of the SAN parser; 59 guard mutants, 56 killed and 3 documented equivalents survive. **Not proven:** no cluster run, no real cert-manager (YAML not validated against the CRDs), no real sibling client, no load test, NetworkPolicy enforcement untested, no metrics endpoint (counters in memory only, F3.5). **Residual risk:** two distinct stolen module certificates satisfy the engine guard (`MinTrustedModules = 2`); nothing acts today because the production executor fails every action, and the second signal and approval are F4 (⚪). **Remaining:** clients in tlapix, quack, earthworm and db-sensor-operator, a cluster run with real cert-manager, load test, metrics (F3.5), second signal (F4). [agent-channel](agent-channel.md) |
| Gateway reads incidents from the engine (F3.2) | 🟡 Built | Branch `feat/f3-2-gateway-reads-engine`, not pushed, not run in a cluster. `GET /v1/incidents` and `GET /api/correlations` read through the gateway-owned `IncidentStore` port (`gateway/ports.go`). In the binary the port is backed by the correlation engine (`cmd/titanops/incident_store.go`), so memory is bounded by the engine's `MaxIncidents` (10000). 🟢 The in-memory store and the engine adapter pass one contract suite (`gateway/storetest`), the REST goldens and OpenAPI conformance are unchanged, and an integration test goes kernel emit, `Correlate`, `GET /v1/incidents` with a real authenticator (401 without a token). A store failure answers 503 `problem+json` without internals. An incident that fails validation is skipped and counted. ⚪ Still no real module emits, so a real deployment shows no incidents. Module health is read from the kernel since F3.3 (next row). ⚪ Cursor paging still runs in the gateway over the bounded list, not by seeking in the store, and each request converts and validates every held incident (up to 10000); `IncidentQuery.Position` push-down or a conversion cache is deferred to F3.6 (PostgreSQL store). No role lacks `incidents:read`, so a 403 on this route cannot happen today |
| Gateway approval guard hardening (review follow-up of F2.4b) | 🟡 Built | Branch `fix/gateway-v1-review-followups`, not pushed, not run on a cluster. 🟢 unit tested, in memory: only a `pending` action can be approved or rejected (`409 state_conflict` otherwise, also for a reject without `If-Match`), atomic compare-and-set, one decide lock shared by `/v1` and the legacy `/api/overrides` (when the rollback flag is on), audit written only on success, race tests under `-race`, weak cursor keys refused (the paginated routes stay `503`). 🟡 The legacy route had no `If-Match`. Since F2.4c it answers `410 Gone` (next rows); with the rollback flag on it still has no `If-Match` and its audit entries are marked legacy. ⚪ The state is lost on restart: persistent hash-chained store is F3.6 and F3.7. 🟢 Resource bounds, unit tested and in memory: idempotency keys are capped per identity (1000) and overall (10000), an identity evicts only its own old keys and gets `429` when all of its keys are running; the audit trail is capped at 100000 entries with denied-first eviction, then pause/resume (own sub-cap, so a pause/resume flood cannot evict approvals), a monotonic sequence id that keeps pagination stable across eviction, a counter (`X-Audit-Evicted-Total`) and a marker entry; a replayed problem body carries the replay's own `request_id` and `X-Original-Request-Id` has the original. 🟡 The counters are not a Prometheus metric yet. 🟡 `pending` is now a documented outcome, but no code in this repository produces it: approve and reject answer 409 on real actions until F4 (or the dashboard backend) emits it. ⚪ The audit trail is still not persistent: hash-chained store F3.6 and F3.7. Real approvals are F4 |
| API standard and OpenAPI for `/v1` (F2.4a) | 🟡 Built (document), provisional | [api-standard](api-standard.md) and `api/openapi/titanops-v1.yaml`. The owner accepted the proposals as **provisional** on 2026-12-10. Decisions A14 to A16 stay "Proposed (provisional)", not Decided. The OpenAPI file is linted by hand with `scripts/check-openapi.sh`, not in CI |
| `/livez`, `/readyz`, chart and binary environment (F3.4) | 🟡 Built | Branch `feat/f3-4-readyz-chart`, not pushed, not run in a cluster. `GET /livez` (200, fixed body) and `GET /readyz` (200 only after config, authenticator, engine, kernel start, incident store, module health and correlation loop are in place and the server is serving; `503 not_ready` before that and again when shutdown begins) are public and built, no longer `501`. `/healthz` stays as a deprecated alias of `/livez`. The binary reads the names the chart sets: `TITANOPS_CLUSTER_NAME` (falls back to `TITANOPS_CLUSTER_ID`), `TITANOPS_GATEWAY_PORT` (`TITANOPS_HTTP_ADDR` wins), `TITANOPS_MODEL_DIR`, `TITANOPS_CORRELATION_TIME_WINDOW`, `_CONFIDENCE_THRESHOLD`, `_INTERVAL`, and `TITANOPS_OTLP_ENDPOINT` (accepted, no exporter uses it until F3.5). An invalid correlation setting stops the process at start. The separate correlation and event bus Deployments and Services are deleted from the chart, so is the unused `metrics` port. Probes use `/livez` and `/readyz`. 🟢 `helm lint`, `helm template`, and a Go test that renders the chart and starts the binary logic with the rendered env (503 before ready, 200 after, 503 again when shutdown begins), plus a test that fails if the chart sets a name the code never reads. See [configuration](configuration.md). ⚪ Not run on a cluster: the kubelet probes, the Secret mounts and a real image are untested. With `gateway.tls.clientCAKey` (mTLS) the probes stay `tcpSocket`, so readiness is only a port check there |
| Module health from the kernel (F3.3) | 🟡 Built | Branch `feat/f3-3-module-health`, not pushed, not run in a cluster. The seeded `HealthStore` (four invented modules, all `operational`) is gone. The gateway defines the `ModuleHealthSource` port (`gateway/ports.go`, `SetModuleHealthSource`) and holds no health data. In the binary `cmd/titanops/health_source.go` adapts `RuntimeKernel.ModuleStatuses`: one item per registered module, read on every call. A running module reports its own `HealthCheck` (5 s timeout, panic recovery). A module that is registered but not started, stopped or failed is `unhealthy` with `module state: <state>` in `message`, and its `HealthCheck` is not called. No new enum value: the `/v1` words stay `healthy`, `degraded`, `unhealthy`. `/v1/modules/health`, `/api/health` (words `operational`, `degraded`, `unavailable`) and `/api/modules/health` (object keyed by module id) read the same source, so there is one health path. Without a source, or when the source fails, `/v1` answers 503 `not_ready` and `/api/health` answers 503, with no internals. The kernel also records the last event time per registered module (bounded to registered ids), not exposed in the API yet. 🟢 Kernel tests (stopped, failed, panic in `HealthCheck`, last event time, race), gateway tests with a fake source, and an integration test (real authenticator, kernel, `StopAll`: `/v1/modules/health` goes from healthy and degraded to unhealthy). A mutation test (adapter always healthy) fails that integration test. ⚪ The health of a module is only as good as its own `HealthCheck`; the in-repo modules run on simulated data. ⚪ `/livez` and `/readyz` were `501` in this row's branch and are built in F3.4 (next row) |
| Gateway `/v1` routes (F2.4b PR 4b-1) | 🟡 Built | Branch `feat/f2-4b-1-gateway-v1`, not pushed, not merged, not run on a cluster. Every `built-legacy` operation is served under `/v1` with `problem+json` errors, per-route scopes mapped from viewer and operator, the `{items}` envelope, size and media type limits, security headers and no CORS. The legacy `/api/*` routes still work and carry `Deprecation`, `Sunset` (2027-06-30) and `Link` headers. Planned routes answer `501`. An OpenAPI conformance test runs in CI with `go test`. **Not built in 4b-1 (4b-2 built them, next row):** pagination cursors, `Idempotency-Key`, `ETag`, `If-Match`; `/v1/info` answered `503` until `cmd/titanops` supplied the data (done in 4b-3); `/v1/modules/health` served a **seeded** health store (replaced by the kernel source in F3.3); approve and reject still change in-memory state only. Not done in F2.4: the OllinAI contract repair (F2.5), real approvals (F4), event ingest and the event store (F3) |
| Gateway pagination, idempotency and ETags (F2.4b PR 4b-2) | 🟡 Built | Branch `feat/f2-4b-2-pagination-idempotency`, based on `feat/f2-4b-1-gateway-v1`, not pushed, not merged, not run on a cluster. Cursor pagination (`page_size` 1 to 200, default 50, HMAC-signed filter-bound cursor, 24 hours) on incidents, actions and audit entries; `503 pagination_unavailable` without `TITANOPS_GATEWAY_CURSOR_KEY` (the chart takes it from a Secret via `gateway.cursorKey.existingSecret`). `Idempotency-Key` required on approve, reject, pause and resume, kept **in memory** (lost on restart, per replica, at most 10000 keys). `ETag` on the explanation route and on approve and reject responses, `If-Match` required on approve (`428`, `412`). Provisional per A14 to A16. **Not built:** durable idempotency store (F3.6), `GET /v1/actions/{id}`, real approvals (F4). The `RateLimit-*` headers came in 4b-3 |
| Gateway authorization scopes, denied-write audit and `RateLimit-*` headers (F2.4b PR 4b-3) | 🟡 Built | Branch `feat/f2-4b-3-authz-scopes`, based on `feat/f2-4b-2-pagination-idempotency`, not pushed, not merged, not run on a cluster. A write denied with `403 insufficient_scope` by an authenticated caller adds an audit entry (`outcome: denied`, token id, request id, missing scope in the reasoning, never the token). `RateLimit-Limit`, `RateLimit-Remaining` and `RateLimit-Reset` (older draft names, from the per-identity bucket) on authenticated `/v1` responses. `NewAuthenticator` refuses a role table where one role holds both `actions:propose` and `actions:approve` (future-proofing: tokens carry a role, not scopes). A per-route scope matrix test over the spec's `x-required-scopes`, with mutation tests. `cmd/titanops` now calls `SetInfoProvider`, so `/v1/info` serves data. Provisional per A14 to A16 (not Decided). **Not built:** audit entries for writes that fail after authorization or for `401`, hash-chained durable audit (F3.6, F3.7), `RateLimit-Policy`, scopes per token and OIDC, `/livez` and `/readyz` (`501`), `GET /v1/actions/{id}` and `GET /v1/incidents/{id}`, the OllinAI contract repair (F2.5), real approvals (F4), event ingest (F3). The full CI runs only for a PR whose base is `main` |
| REST gateway | 🟡 Built | In-memory stores; module health is read from the kernel through a port (F3.3). Bearer-token authentication with viewer and operator roles, optional TLS, failed-login log and rate limits ([gateway-auth](gateway-auth.md)) |
| Generated TypeScript client and `/v1` dashboard (F2.4c) | 🟡 Built | Branch `feat/f2-4c-dashboard-client`, not pushed, not run in a browser or against a cluster. `tools/openapits` generates `dashboard/src/api/generated/titanops-v1.ts` from the OpenAPI file (`scripts/gen-dashboard-client.sh --check` in CI); a v1 wrapper sends `Idempotency-Key` and `If-Match` on decisions; the hand-written REST types are gone. 🟢 unit tested (node:test, jsdom) |
| Legacy `/api/overrides` removed (410 Gone, F2.4c) | 🟡 Built | Branch `feat/f2-4c-2-legacy-overrides-gone`, stacked on the row above, not pushed, not run on a cluster. 🟢 unit tested, in memory: every method answers `410` `problem+json` (code `gone`) after authentication, reads no body, changes no action and adds no audit entry; `TITANOPS_GATEWAY_LEGACY_OVERRIDES=enabled` restores the old handler (rollback only), any other value keeps `410`; mutation checks of the default and of the no-store-call guard. The read-only legacy `GET` aliases stay until 2027-06-30 (nightly CI and Helm NOTES use them) |
| Dashboard | 🟡 Built | Polls the gateway through the generated `/v1` client (F2.4c; no `/api/*` call left); shows kernel health through `/v1/modules/health` (F3.3). Build-time meta CSP (no `frame-ancestors`; `npm run build` checks the built `index.html`, no browser enforcement test). The OllinAI deployment panel in the action explanation was dropped on purpose: `/v1` `ActionExplanation` carries no deployment metadata (deployments are listed by the OllinAI panel). A 429 starts a client-side cooldown, a 503 does not. Unit and jsdom tested, not run in a browser or against a cluster |
| Export library (OTLP, Splunk HEC, Dynatrace, Datadog, signed CloudEvents webhook) | 🟡 Built | Real HTTP transport with network rules and a conformance suite ([export-sinks](export-sinks.md)). Not run against a real vendor. Prometheus still only formats text |
| Export in the platform binary | ⚪ Planned | `cmd/titanops` wires placeholder backends |
| Source and Enricher interfaces, Prometheus source | 🟡 Built | `shared/titanops-context` ([sources-and-enrichers](sources-and-enrichers.md)). Nothing in the platform calls them yet. OTLP receiver is ⚪ Planned |
| Autonomous action executor | ⚪ Planned | Production executor is a no-op; dry-run executor logs only |
| Local ONNX inference | ⚪ Planned | `shared/titanops-ai` returns the mean of the input features (a placeholder), not a model score |
| Cloud AI backends (Gemini, Bedrock, Vertex) | ⚪ Planned | |
| NATS event bus | ⚪ Planned | Events are dispatched in-process. Since F3.4 the Helm chart no longer deploys NATS or a separate correlation service. `ollinai.natsUrl` must point at your own broker when OllinAI is enabled |
| Umbrella Helm chart | 🟡 Built | Images referenced by the chart are not published yet |
| Grafana dashboards | ⚪ Planned | |
| Supply-chain CI (F1.12): SHA-pinned actions, blocking `govulncheck` and `npm audit`, gitleaks, license scan, DCO check, CycloneDX SBOM | 🟡 Built | `.github/workflows/supply-chain.yml`. Every tool ran locally and the gate scripts have tests, but the workflow has not run on GitHub Actions yet. See [supply-chain-security](supply-chain-security.md) |
| Image signing and SBOM attestation (G14) | ⚪ Planned | No images are published yet, so there is nothing to sign |
| Threat model (F1.11, G13) | ⚪ Planned | [threat-model](threat-model.md) v0.1 is written but not independently reviewed, and no control in it has been measured on a cluster. It becomes a gate item after review |

## Modules

### Earthworm 🪱 (Health)

| Capability | Status | Notes |
|---|---|---|
| Heartbeat/lease monitoring server, anomaly thresholds, visualizer | 🟡 Built | Standalone repo; runs on simulated data |
| eBPF probes (C sources) | 🟡 Built | Sources exist; the loader does not load them yet |
| Loading and reading eBPF programs | ⚪ Planned | `BPFLoader.Load()` validates the kernel and returns |
| Remediation (cordon, pod restart) | 🟡 Built | Lives in `modules/earthworm` here, not in the standalone repo. No guardrails yet. Not functional inside `cmd/titanops` because the Kubernetes client is not set |
| ONNX anomaly model | ⚪ Planned | |

### Tlapix 🦡 (Certificates)

| Capability | Status | Notes |
|---|---|---|
| Analyzer rules, shadow-certificate logic, expiry prediction (rule-based) | 🟡 Built | Library crates with tests; not run by the daemon |
| eBPF TLS certificate classifiers | 🟡 Built | Cannot see TLS 1.3 certificates (encrypted); IPv4 only; not loaded by userspace yet |
| Daemon wiring (collector, analyzer, executor) | ⚪ Planned | Services log and wait |
| ACME renewal | ⚪ Planned | Challenge is not solved and the new key is not kept |
| Persistent storage and audit trail | ⚪ Planned | The daemon uses in-memory storage |
| Kubernetes inventory | ⚪ Planned | |
| ONNX model | ⚪ Planned | Optional feature flag; inference is a TODO |

### eBeeControl 🐝 (Threat detection)

| Capability | Status | Notes |
|---|---|---|
| Rule-based threat classifier, response planner | 🟡 Built | TypeScript repo and Go port in `modules/ebeecontrol` |
| Honeytoken Secret deployment | 🟡 Built | Secrets are created; they are not mounted where Tetragon watches |
| Pod isolation (NetworkPolicy) | ⚪ Planned | The TypeScript code selects only StatefulSet pods in `default`; the Go port is a no-op |
| Live Tetragon event stream | ⚪ Planned | The client is simulated |
| Automatic response path wired into the running agent | ⚪ Planned | |
| ML classifier and training | ⚪ Planned | The "trainer" produces simulated accuracy |

### Quack 🦆 (Scheduling)

| Capability | Status | Notes |
|---|---|---|
| sched_ext scheduler with cgroup priority map | 🟡 Built | Requires Linux 6.12+ |
| Priority improvement under CPU contention | 🟢 Measured (author's run) | Reported on EKS with a custom kernel; the method (manual pinning versus the AI service) is being confirmed |
| Decision engine and safety controller (cooldown, rate limit, stale-data safe mode) | 🟡 Built | |
| AI decision applied to the scheduler | ⚪ Planned | The updater logs the write; cgroup IDs do not yet match the kernel's |
| Scheduler metrics from BPF maps | ⚪ Planned | Reader returns empty data |
| ONNX scoring | ⚪ Planned | Current scorer is a weighted rule set; Splunk AITK mode is optional |

### OllinAI 🔮 (Change intelligence)

| Capability | Status | Notes |
|---|---|---|
| Deployment and incident webhook ingestion, risk scoring, DORA metrics | 🟡 Built | Separate repo; Next.js and AWS Lambda, not Go |
| Dashboard pages | 🟡 Built | Some pages use sample data |
| CI/CD supply-chain agent (eBPF) | 🟡 Built | Prototype |
| Platform adapter (`modules/ollinai`) | ⚪ Planned | Calls two API routes that the OllinAI service does not expose yet |
| Native PagerDuty/GitHub integrations, billing, SSO | ⚪ Planned | |

## Related project

[Lactifluus / db-sensor-operator](https://github.com/mercadoalex/db-sensor-operator) is a separate operator for database change-stream observability. It is not part of the platform; an event integration is under consideration.

## Known gaps outside feature status

- Supply-chain scanning is 🟡 Built in this repository only (the other repositories get it in their own pull requests). Five Go advisories on `golang.org/x/net` v0.17.0 and one npm advisory on `vite` 5 are recorded as expiring exceptions (2027-01-31) in `.github/security-exceptions.yml`, because the fixes need a Go 1.26 workspace bump and a Vite major upgrade. They are real findings, not resolved.
- `cargo audit` is not part of this repository's CI because it has no Rust code. The Rust repositories add it through the same gate script.
