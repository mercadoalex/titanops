# Threat model (initial)

Plan item F1.11, production-gate requirement G13 ([plan](plan-security-wiring-apis.md)). Version 0.1, written 2026-12-09.

**Status: ⚪ Planned for review.** This is a first pass written by reading the code and the documents, not a tested or independently reviewed model. It becomes a gate item only after the review described in [section 9](#9-review-cadence) and an independent review (G17). It says what we believe today, where the evidence is, and what is not covered.

## 1. Scope, method and how to read this page

**In scope.** The TitanOps platform in this repository (gateway, dashboard, core, shared libraries, Helm chart, CI) and the modules it integrates: Earthworm, Quack, Tlapix, eBeeControl (with Koney and Tetragon) and the OllinAI SaaS. Several parts do not exist yet (approval queue, actuators, PostgreSQL, MCP action server; the ingest channel exists in code since F3.8, on a branch). Those are modeled from the designs in [ADR 0004](adr/0004-core-topology.md) and [architecture.md](architecture.md), and labeled ⚪.

**Out of scope for v0.1.** Physical and cloud-provider compromise, the Linux kernel and eBPF verifier themselves, customer-side tools after export, and denial of service beyond the controls listed.

**Method.** STRIDE per trust boundary: **S**poofing, **T**ampering, **R**epudiation, **I**nformation disclosure, **D**enial of service, **E**levation of privilege. For each boundary: assets, actors, data flows, threats, controls that exist, residual risk and the next control.

**The six boundaries.** The plan says "6 fronteras" ([F1.11](plan-security-wiring-apis.md)) but does not list them. [architecture.md section 3](architecture.md#3-trust-boundaries-and-agent-identity) defines four zones and the [architecture review](architecture-review-2026-12.md) (D11) asks for "one STRIDE per trust boundary" without a count. **The six below are a proposal made for this document.** If the owner prefers another cut, the threats move but remain valid (see [section 11](#11-assumptions-and-open-questions), Q1).

| Id | Boundary | From to | Why it is a boundary |
|---|---|---|---|
| B1 | Node agent to core | Zone 1 (privileged node agents) to Zone 2 (core) | Different privilege and a shared module identity. Events are untrusted input |
| B2 | Callers to the API | Browsers, operators, API clients and AI agents (MCP) to the gateway, dashboard and module endpoints | Where humans and software ask the platform to show or do things |
| B3 | Core to actuators to Kubernetes API | Zone 2 to Zone 3 to Zone 4 | The only path that changes a customer workload |
| B4 | Core to export sinks and vendors | Platform to Splunk, Datadog, Dynatrace, OTLP, webhooks, LLM providers | Data leaves the cluster. Outbound requests go to addresses we do not control |
| B5 | SaaS control plane and tenants | Customer clusters and browsers to OllinAI on AWS and Vercel | Multi-tenant. Tenant must come from the authenticated identity |
| B6 | Build, release and supply chain | Source, CI, dependencies, images and charts to the cluster | What runs in the cluster was built elsewhere |

Cross-cutting [section 8](#8-ai-specific-threats-cross-cutting) covers threats specific to AI agents and LLM input, which touch B1, B2, B3 and B4.

### Status labels

Same legend as [STATUS.md](STATUS.md). **🟢 Measured**: ran with a reproducible result. **🟡 Built**: code exists with unit tests, not shown end to end on a real cluster. **⚪ Planned**: not implemented, or only a stub or a design. A control that is merged but never ran in a cluster is 🟡, not 🟢. **No control in this document is 🟢**: none has a documented end-to-end run on a real cluster (G16 is open). Where a PR is open and not merged, the row says so and the label is ⚪ until it merges. One exception: the B1 rows for the agent channel (F3.8) are 🟡 although the code is on an unmerged branch, because the code is built and tested there, not just proposed. Each of those rows says "branch, not merged" and the 🟡 holds only for that branch.

### Evidence conventions

"PR" numbers are in the repository named in the row (titanops unless stated). Sibling repositories sit next to this one (`earthworm`, `quack`, `tlapix`, `ebeecontrol`, `OllinAI-`). Merge state was read from each repository's `main` on 2026-12-09.

## 2. Boundaries and data flows

Boundary map. Dashed lines are ⚪ (design only). Numbers are the boundaries.

```mermaid
flowchart LR
  subgraph NODE["Zone 1: node"]
    AG["Agents: Earthworm,<br/>Quack, Tlapix, Tetragon"]
    KON["Koney decoys"]
  end
  subgraph CORE["Zone 2: core"]
    ING["Ingest endpoint"]
    GW["Gateway + dashboard"]
    POL["Policy, approval, audit"]
  end
  subgraph ACT["Zone 3: actuators"]
    AC["Actuator per action class"]
  end
  KAPI["Zone 4: Kubernetes API"]
  EXT["Export sinks and<br/>LLM providers"]
  USR["Operators, browsers,<br/>API clients"]
  MCP["AI agents via MCP"]
  SAAS["OllinAI SaaS<br/>AWS + Vercel"]
  SUP["Source, CI, registries,<br/>images, charts"]

  AG -.->|"B1 mTLS, untrusted events"| ING
  KON -->|"decoy access"| AG
  ING --> POL
  USR -->|"B2 bearer token, TLS optional"| GW
  MCP -.->|"B2 propose only"| GW
  GW --> POL
  POL -.->|"B3 signed request"| AC
  AC -.->|"B3 scoped Role"| KAPI
  POL -->|"B4 signed, https only"| EXT
  USR -->|"B5 session, tenant from identity"| SAAS
  AG -.->|"B5 signed collector"| SAAS
  SUP ==>|"B6 pinned, scanned, SBOM"| CORE
  SUP ==> NODE
```

Where the arrows are solid today, the code exists but is not always wired. For example, the gateway serves seeded data and nothing calls the correlation engine's `Ingest` in `cmd/titanops` ([STATUS.md](STATUS.md), [review finding 1 to 3](architecture-review-2026-12.md)). The model therefore describes the intended system and marks what exists.

Assets used in the tables below:

| Asset | Why it matters |
|---|---|
| A1 Cluster workloads and nodes | The thing we may change. Wrong action means customer outage |
| A2 Events and telemetry (pod names, labels, cgroup ids, payloads) | May be sensitive. Drives decisions |
| A3 Credentials (gateway tokens, vendor tokens, webhook signing secrets, agent certificates, cloud keys) | Compromise lets an attacker act as us |
| A4 Audit trail and approval records | Proof of who did what. Today in memory only |
| A5 Tenant data in the SaaS | Customer confidentiality across tenants |
| A6 Build pipeline and release artifacts | Compromise reaches every installation |
| A7 The project's reputation as the "safe action layer" ([strategy](strategy-positioning.md)) | One unsafe automated action undermines the position |

## 3. B1: Node agent to core

**Flow.** Agents (Earthworm, Quack, Tlapix, Tetragon consumers) send events to the core. Design: gRPC with mutual TLS, certificates from cert-manager, identity as a SPIFFE-shaped URI SAN, one identity per module, shared by all pods of that module ([ADR 0004](adr/0004-core-topology.md), [architecture §3](architecture.md#3-trust-boundaries-and-agent-identity)). **The ingest channel exists in code** on branch `feat/f3-8-agent-channel` (F3.8, 🟡, not pushed, not merged, not run in a cluster): gRPC with mutual TLS 1.3, one URI SAN identity per module, limits, replay check and a bounded queue to `Engine.IngestWire`. It is off by default (`ingest.grpc.enabled`). Details: [agent-channel](agent-channel.md). The chart no longer ships NATS or a separate correlation Deployment (F3.4). **Test status:** 🟢 for these controls on kind with real cert-manager v1.22.0 ([run 52680738155](https://github.com/mercadoalex/titanops/actions/runs/52680738155), [run 52685492699](https://github.com/mercadoalex/titanops/actions/runs/52685492699), 2026-12-30, [e2e-kind](e2e-kind.md)): no certificate refused (`no_client_certificate`), certificate of another CA refused (`unknown_authority`), unknown ServiceAccount refused (`PERMISSION_DENIED`), module taken from the certificate (a `tlapix` claim in the body was ignored), one module alone gave no incident and no action, refused events did not leak, client and server certificate rotation, NetworkPolicy enforced on kindnet. It used a verifier built on the reference client, not real module code. Still 🟡 or ⚪: real module clients against the core, stolen certificates (two of them still satisfy the engine guard), load, multi-replica, other CNIs and cert-manager versions, a cloud cluster.

**Actors.** Legitimate agent. Attacker with a stolen module certificate. Attacker with a pod in the cluster network. Compromised node (agents run with node-level access).

| STRIDE | Threat | Existing control | Status | Residual risk |
|---|---|---|---|---|
| S | A pod pretends to be an agent and sends events | mTLS (TLS 1.3, client certificate required), one URI SAN allow-list entry per module, `source.module` taken from the certificate and never from the event body, `source.instance` cleared, `trust_level` set by the core ([agent-channel](agent-channel.md), [architecture §3](architecture.md#identity)) | 🟢 Measured on kind with cert-manager v1.22.0 (e2e-kind runs 52680738155 and 52685492699, reference client): no certificate refused at the handshake, certificate of another CA refused, unknown ServiceAccount refused (`PERMISSION_DENIED`), `tlapix` claim in the body ignored, refused events did not leak into an incident. 🟡 Built for everything else (branch, not merged; real module clients, other CNIs and versions not run) | **Medium.** Anyone who can reach the port still gets a TLS handshake attempt, so the optional NetworkPolicy (⚪ off by default; enforced on kindnet in e2e-kind run 52685492699, other CNIs untested) narrows it. The channel is off by default. In the correlation engine, `IngestWire` and `IngestCloudEvent` stamp events `unauthenticated` unless the caller passes an authenticated identity, and an auto-action needs at least 2 distinct modules with `channel_authenticated` or `internal` events (🟡 Built) |
| S | Stolen module certificate used from another node | 24 h certificates in the chart's cert-manager template, renewed 8 h before expiry. Identity is per module, not per pod. A stream is closed at the certificate's expiry and at the stream lifetime (1h). Revocation: remove the CA from the bundle or the identity from the mapping, then restart (no CRL or OCSP) | 🟡 Built for the mechanism (branch, not merged). 🟢 Measured only that client and server certificate rotation worked with real cert-manager v1.22.0 on kind (e2e-kind runs 52680738155 and 52685492699); use from another node was not tested. Per-pod identity (SPIRE): ⚪ Planned | Medium. Valid until expiry, or removal plus restart. Anyone who can create a cert-manager Certificate that uses the chart's CA Issuer can mint any mapped identity, so that permission needs RBAC and admission policy ([agent-channel](agent-channel.md#who-can-mint-an-identity)) |
| T | Event tampered in transit | TLS 1.3 minimum, session tickets off, ALPN `h2`. Client and server certificates are verified against the installation's CA | 🟡 Built (branch, not merged; tested with generated certificates, TLS 1.2 and plain gRPC are rejected). 🟢 Measured on kind: certificates from cert-manager are verified against the installation's CA and another CA is refused (e2e-kind runs 52680738155 and 52685492699). TLS 1.2 rejection was not run in a cluster | Low to medium. Run on one kind cluster only. A node that is fully compromised holds the module's key |
| T | Forged or poisoned event content (false decoy hit, fake heartbeat, fake eBPF event) | Unchanged by the channel: the channel authenticates the sender, not the content. Events are never commands. A disruptive action needs a `present` context, the guard, approval (L3) and, for high impact, a second independent signal ([architecture §3](architecture.md#why-events-are-untrusted-input)). One authenticated module alone cannot form an incident group or trigger an action (end-to-end test with the real engine). Earthworm: the agent endpoints need a token (earthworm PR #7) and the module refuses a heartbeat for another `NodeID` ([safety-defaults](safety-defaults.md)) | Earthworm token and node match: 🟡 Built. Engine guard (2 distinct trusted modules): 🟡 Built. Second-signal rule and approval: ⚪ Planned (F4) | **High** for any path that acts without approval. **Two stolen module certificates satisfy the engine guard** (`MinTrustedModules = 2`, test `TestTwoAuthenticatedModulesSatisfyTheEngineGuard`), so once an executor exists the engine can recommend and run an action. Today the production executor is `correlation.FailingExecutor`, so nothing runs. eBeeControl `enforce` mode acts without approval and without undo ([strategy §12](strategy-positioning.md)) |
| R | Agent denies sending an event, or events are replayed | Event ids are deduplicated per identity within a 65 minute window (1h old plus 5m ahead, the longest an event time stays valid). Time window check in `events.CheckWire`. Accepted, rejected and identity-failure events are logged with the module and peer. The audit design uses a hash chain (F3.7) | 🟡 Built for dedupe and the time window (branch, not merged). Hash-chained audit: ⚪ Planned (F3.7) | Medium. The replay cache is **in memory and lost on restart**: within the window a restarted core accepts a replay once. The engine's dedup window is separate. Per-replica with more than 1 replica. The log is not tamper-evident |
| I | Events with sensitive labels or payloads cross the channel | TLS 1.3 protects them in transit. No redaction rules. Secret screening in `events.CheckWire` is a safety net, not a guarantee | TLS: 🟡 Built (branch, not merged). Redaction rules: ⚪ Planned. Privacy review is open ([decisions](decisions.md) open questions, D12) | Medium |
| D | Agent floods the core | Connection, stream and per-identity stream caps, a message size limit, token buckets per stream, identity and globally, a bounded queue that never blocks the kernel, stream lifetime and idle limits, a handshake timeout, a stream close after 100 rejected events in a row, bounded replay memory ([agent-channel](agent-channel.md#limits)) | 🟡 Built (branch, not merged; flood, caps, buckets, full queue, idle and lifetime are unit and integration tested). No load test. Gateway HTTP rate limits are separate (F1.9) | Medium. Defaults are starting values, not tuned. No metrics endpoint until F3.5, so a flood shows only in logs. An attacker with a valid certificate can still use the identity's whole budget. **Connection slots are taken before the TLS handshake (256, no per-source limit), so an unauthenticated source can keep agents from connecting**: only the optional NetworkPolicy or a network control narrows it. After the handshake a module holds at most 8 connections and idle ones are closed (🟡). A forced shutdown drops events that were answered `ACCEPTED` (queued) but not yet delivered |
| E | Compromised agent on a privileged node uses its position to reach the core's data or other modules | Agents have no Kubernetes write permissions by design. The chart creates no Role or ClusterRole by default and the agent channel adds none, with a CI check ([chart RBAC](chart-rbac.md), PR #26, `scripts/check-chart-rbac.sh`). The NetworkPolicy for the ingest port is optional | 🟡 Built for the chart. NetworkPolicy: ⚪ off by default, enforcement depends on the CNI, untested. Quack default manifests drop `privileged`, `hostPID` and `hostNetwork` (quack PR #4), **but loader capabilities are unverified on kernel 6.12** and the privileged overlay still exists as opt-in (`deploy/privileged`) | Medium. Node compromise is assumed to be total for that node |

**Next controls.** The channel ran on kind with real cert-manager and the fake agent was rejected there (e2e-kind runs 52680738155 and 52685492699). Run the real earthworm client against it next. Write the clients in the sibling repositories (tlapix, quack, earthworm, db-sensor-operator). Run a load test and tune the limits. Expose the counters (metrics endpoint, F3.5). Add the second independent signal and approval (F4), because two stolen certificates satisfy the engine guard. Consider per-pod identity (SPIRE). The negative test that an event naming another module in its body is ignored exists (unit and end to end).

## 4. B2: Callers to the API

**Flow.** Operators and viewers reach the gateway (`/api/*`) and dashboard. Module endpoints (Earthworm `/api/heartbeat`, `/api/ebpf/events`, WebSocket; Quack `/decisions`; Tlapix web panel and `/metrics`) take calls from agents and browsers. A read-only MCP server (`cmd/titanops-mcp`, 🟡 built) lets AI agents read the `/v1` API with a viewer token (sub-table [B2.MCP](#b2mcp-the-read-only-mcp-server)). Later, AI agents reach an MCP action server that may propose but never execute ([architecture §3 table](architecture.md#authorization-on-each-hop)).

**Actors.** Operator, viewer, monitoring system, attacker on the network, malicious web page in an operator's browser, AI agent (possibly manipulated).

| STRIDE | Threat | Existing control | Status | Residual risk |
|---|---|---|---|---|
| S | Request without credentials | Gateway: bearer token required on `/api/*`, refuses to start with no tokens, auth off only on loopback, token in query string rejected, SHA-256 hashes stored, constant-time compare ([gateway-auth](gateway-auth.md), `gateway/auth.go`) | 🟡 Built | Low to medium. Static long-lived tokens, no expiry or OIDC yet (open question: SSO provider) |
| S | Module endpoints open | Earthworm token on heartbeat, eBPF events and WebSocket plus `CheckOrigin` allowlist (earthworm PR #7, dashboard PR #8). Quack `/decisions` needs a token and non-loopback binds without auth are refused (quack PR #3), `MCPAuthRequired` defaults to `true` (`quack/config/config.go`). Tlapix panel and `/metrics` need a token, Ingress off by default (tlapix PR #3) | 🟡 Built, each tested in its own repository | Medium. Not tested in a cluster. Quack image is not pinned by digest (F1.6 remainder) |
| S | Cross-site request or WebSocket hijack from a browser | Earthworm origin allowlist. Gateway uses a header-only bearer token, so cookies do not authenticate API calls | 🟡 Built | Low |
| T | Operator input forged: another person's identity in an approval | Gateway ignores a client-supplied `operator_id`. If sent it must equal the token identity, otherwise `400` (`gateway/handler.go`) | 🟡 Built | Low |
| T | Approved or rejected action overwritten, or two operators decide the same action at once | Only a `pending` action can be decided (`409 state_conflict` otherwise). Atomic compare-and-set in the action store, one decide lock shared by `/v1` and `/api/overrides`, audit entry only after a successful change (`gateway/overrides.go`, `gateway/stores.go`). `/v1` approve also needs `If-Match` and every `/v1` decision needs `Idempotency-Key`. Since F2.4c the legacy `/api/overrides` answers `410 Gone`, so every decision path needs those guards unless the rollback flag `TITANOPS_GATEWAY_LEGACY_OVERRIDES=enabled` is set | 🟡 Built, unit and race tested (the 410 and the flag, with mutation checks), in memory. With the flag on, the legacy route has **no `If-Match`**. In memory only (F3.6, F3.7) | Med |
| T | Pagination cursor forged because the signing key is guessable | HMAC cursor. `ValidateCursorKey` is a sanity check, not entropy proof. It refuses short and obviously weak keys (repeated byte, short pattern, placeholders, fewer than 16 distinct bytes, under 2.5 bits per byte). The routes then answer `503` (fail closed) | 🟡 Built, unit tested. A key can still be weak in ways the check cannot see (a readable 32 character string passes) (for example a leaked or reused key) | Low |
| T | Approval does nothing real | `ApproveAction` only writes an in-memory result today ([review finding 3](architecture-review-2026-12.md)) | ⚪ Planned (F4). A stub that reports success counts as Planned | **High if shown to a customer as protection** |
| R | Operator denies an action. Audit lost or edited | Audit records the token identity. Stored in memory, lost on restart, no tamper evidence. The in-memory trail is now capped (100000 entries, denied entries evicted first, then pause/resume entries (own sub-cap), eviction counted and shown by a marker entry), so it cannot grow without bound, but a cap can still drop old entries (🟡). A flood of approve or reject entries themselves can still push out the oldest approvals, bounded only by the identity rate limit | ⚪ Planned (G8, F3.7 hash chain, F3.6 PostgreSQL) | **High.** No durable audit |
| I | Token or data read in transit | Optional TLS (min 1.2), optional mTLS, startup warning on plain HTTP on a non-loopback address ([gateway-auth](gateway-auth.md), `gateway/tls.go`) | 🟡 Built. TLS is **optional**, so the default install can serve HTTP | Medium. Make TLS the default or refuse plain HTTP outside loopback |
| I | Stored XSS in a web panel through attacker-controlled data | Tlapix HTML-escapes every dynamic value, strict CSP, SRI for htmx (tlapix PR #3, `docs/security-hardening.md`) | 🟡 Built | Low. The dashboard here (`dashboard/`) now has a build-time CSP and renders untrusted text as text (F2.4c, 🟡 built, **not reviewed in a browser**, no independent review). The CSP is a `<meta>` tag added by `vite build` (`npm run build` checks `dist/index.html` for it and for inline script or style). It is not exercised by a browser or a test run. A meta tag cannot carry `frame-ancestors`, so clickjacking protection depends on the host that serves the static files, which this repository does not configure. The dev server has no CSP. See Q5 |
| D | Credential guessing or request floods | Token buckets per IP, per identity and for failed attempts per IP, `429` with `Retry-After`, failures logged with IP and identity, body limit on overrides, read timeouts ([gateway-auth](gateway-auth.md), PR #32, `gateway/ratelimit.go`) | 🟡 Built | Medium. In memory per replica. Shared NAT can lock out many users. No limit on the module endpoints other than Quack/Tlapix defaults (not reviewed) |
| D | One caller exhausts gateway memory with idempotency keys or audit entries, or flushes another caller's replay protection | Idempotency keys are capped per identity (1000) and overall (10000). An identity at its quota evicts only its own oldest finished key, or gets `429` when all are running. The audit trail is capped (100000), denied entries evicted first with a counter and a marker. Replay `request_id` is the replay's own (`gateway/idempotency.go`, `gateway/audit.go`) | 🟢 Built and unit tested, in memory, with a mutation test for each guard. Counters are not a metric yet (⚪) | Low to medium. Per replica and lost on restart. The cap can drop old audit entries until the persistent store (F3.6, F3.7) |
| E | Viewer performs an operator action | Two roles. Overrides require `operator` (`403` otherwise) | 🟡 Built | Low. Coarse. No per-action roles (G2 is partial) |
| E | An AI agent over MCP executes instead of proposing | Design: MCP identity has scope `propose` only, execution needs approval and the actuator re-checks ([architecture §3](architecture.md#authorization-on-each-hop)) | ⚪ Planned. No MCP action server exists. The read-only server cannot act (see B2.MCP) | Medium. See [section 8](#8-ai-specific-threats-cross-cutting) |

### B2.MCP: the read-only MCP server

`cmd/titanops-mcp` ([mcp-server](mcp-server.md)) is a stdio process that an AI client starts. It calls the gateway `/v1` `GET` routes with one bearer token. It is new in this version of the model. It has no write method, so it does not create the boundary B7 (see [section 9](#9-review-cadence)). Status labels follow the legend: a control that is tested only in process, against the real gateway handlers, is 🟡. Nothing here is 🟢, because the server has not run against a gateway in a cluster and no real LLM client has run against it. Test names are in `cmd/titanops-mcp`.

| STRIDE | Threat | Control | Evidence (tests) | Status | Residual risk |
|---|---|---|---|---|---|
| S | The server talks to a fake gateway (wrong URL, plain HTTP, TLS not checked) and sends the token to it | The base URL must be `https://` (or `http://` on a loopback address only), with no path or userinfo. No switch turns verification off. A private CA goes in `TITANOPS_MCP_CA_FILE`, a name override in `TITANOPS_MCP_TLS_SERVER_NAME`. No redirects are followed. Proxy environment variables are ignored. Failure is at startup | `TestLoadFailClosed`, `TestLoadAccepts`, `TestTLSConfig`, `TestNewRefusesUnsafeOptions`, `TestRedirectIsNotFollowed`, `TestTransportIgnoresProxyEnvironment`, `TestLoopbackTable` | 🟡 Built | Low to medium. A port-forward over `http://127.0.0.1` is allowed, and the hop from the port-forward to the pod is not protected by this setting |
| S | Token stolen from the environment, the process list or a file | File preferred (mode 0600 or 0400, else refused). No token flag, so it is not in `ps`. The environment variable is visible to the same user and is documented as the weaker choice. The token is a redacting type, and the redactor removes the token and its SHA-256 from every result, error and log line | `TestTokenFile`, `TestTokenIsNeverAFlag`, `TestRedaction`, `TestTokenCanaryNeverAppears`, `TestTokenNeverReachesAnyOutputWithTheRealGateway`, `TestAuthorizationHeaderOnlyAndNeverInURL` | 🟡 Built | Medium. A static token with no expiry (see B2). Anyone who runs as the same user can read the file |
| T | Tool output carries instructions written by an attacker (pod names, labels, narratives, certificate fields) that steer the model | Every result is an envelope with a fixed note and `untrusted_fields`, which names every gateway string in the result, including map keys and `meta.next_cursor`. The sanitizer removes control, bidi, zero-width and other invisible (variation selectors, fillers), tag and unassigned characters and bounds each string and array. The cursor must be base64url-shaped. Error text is fixed and never copies gateway text | `TestEnvelopeShapeEachTool`, `TestEveryStringInDataIsUntrusted`, `TestNextCursorShapeAndMarking`, `TestInjectedTextIsSanitizedAndBounded`, `TestForbiddenClasses`, `TestTextRandom`, `FuzzText`, `TestErrorFields` | 🟡 Built | **High for the model, unchanged by the server.** Plain readable text can still say "ignore your instructions". See AI-1 |
| T | The server changes state through the gateway | No write code path: the client sends only `GET`, the `Gateway` interface has seven read methods, the operation table is checked to be `GET` only, the tool list is exact | `TestOnlyGETIsEverSent`, `TestOperationTableIsGETOnly`, `TestGatewayPortIsReadOnly`, `TestToolListIsExactlyTheSevenReadOnlyTools` | 🟡 Built | Low |
| T | Arguments from the model smuggle path segments, query parameters or unknown fields | Strict decoding (unknown fields refused), per-parameter validation before any request, path and query encoding | `TestInvalidArgumentsAreRejectedBeforeAnyRequest`, `TestPathAndQueryEncoding`, `TestEmptyAndNullArgumentsAreAccepted` | 🟡 Built | Low. The client refuses action ids `.` and `..`, which the OpenAPI pattern allows (a spec gap, [mcp-server](mcp-server.md#findings-recorded-during-the-build)) |
| R | A read through the server cannot be traced to the agent | The server uses its own identity id, so the gateway can tell it from people. The gateway does not audit reads today | none (the gateway behavior is documented, not tested here) | ⚪ Planned. Read audit and per-agent identity are not built | Medium. Matters once agents propose (F4) |
| I | The agent reads more than a viewer should, or the output leaks secrets | The token needs only `*:read` scopes (the `viewer` role). The gateway screens secrets in its data. Output caps: 64 KiB per result, 50 elements per array, 2048 runes per narrative. The redactor removes the token | `TestOnlyReadsReachTheGatewayAndAViewerCannotWrite`, `TestOutputIsCappedAtomically`, `TestTextTruncation`, `TestStrings` | 🟡 Built | Medium. A viewer reads every incident, action and audit entry. Data privacy review is open (Q11). Output goes to an LLM provider chosen by the user (AI-7) |
| D | The server floods the gateway, or the gateway or a response exhausts the host | Outbound limit of 5 requests per second and 4 in flight, per-request timeout, a deadline for the whole tool call (30 s by default), response size limit, page limit, retries limited to `GET` on 429 or 503 with `Retry-After` of 5 s or less | `TestInFlightAndRateAreBounded`, `TestRateLimiterDelaysAndHonorsContext`, `TestTimeout`, `TestCallDeadlineEndsAHangingGateway`, `TestCallDeadlineStopsPaging`, `TestOversizedBody`, `TestRetryCapIsHonored`, `TestNoRetryWhenRetryAfterIsMissingOrTooLong`, `TestPaginationFollowsMaxPages`, `TestRateLimitedByTheRealGatewayIsReportedAndRetriedOnce` | 🟡 Built | Low. The gateway rate limits per identity also apply |
| E | The server or a prompt-injected agent gains write rights | Viewer token only, no write path (above), no approve, reject, undo or propose tool. The gateway answers a viewer write with `403` | `TestOnlyReadsReachTheGatewayAndAViewerCannotWrite`, `TestToolListIsExactlyTheSevenReadOnlyTools` | 🟡 Built | Low for this server. **Medium for the agent session**: other tools in the same session (shell, kubectl) are outside this control |

**Next controls.** Run it against a gateway in a kind cluster and with one real MCP client. Add read audit and a per-agent identity before any propose tool. Decide the data privacy rules (Q11) before pointing it at a hosted LLM.

**Next controls (B2).** Default to TLS or refuse non-loopback plain HTTP. OIDC for humans (needs its own ADR, see decisions open questions). Durable, hash-chained audit before any claim about accountability. Review the dashboard for XSS in a browser (the CSP is built since F2.4c, 🟡 not verified in a browser).

## 5. B3: Core to actuators to Kubernetes API

**Flow.** The core sends a signed action request to an actuator (one Deployment per action class, own ServiceAccount, namespaced Role). The actuator re-checks the guard and calls the Kubernetes API ([ADR 0004](adr/0004-core-topology.md) stages 2 and 3). **No actuator exists.** The production executor is a no-op ([STATUS.md](STATUS.md)). eBeeControl and Earthworm still contain their own executors with their own guards (three guard implementations with different keys, per ADR 0004 costs).

**B3 note:** the in-memory state machine above (only `pending` can be decided) is a precondition for the approval guard of B3 but not a control on the actuator path. It does not make approvals real (F4), and an approval still changes no workload. The legacy `/api/overrides` path is closed (`410 Gone`, F2.4c) unless the rollback flag is set. The idempotency and audit caps of B2 are likewise in-memory bounds, not a durable record (F3.6, F3.7).

**Assets.** A1 above all. **Actors.** Core, actuator, an attacker who controls the core, an attacker who controls events, a mistaken or manipulated approver.

| STRIDE | Threat | Existing control | Status | Residual risk |
|---|---|---|---|---|
| S | Forged action request reaches an actuator | Design: only the core's identity, mTLS, signed request naming action, target and expiry | ⚪ Planned (F4.5) | n/a until built |
| T | Request altered or replayed | Design: signature and expiry | ⚪ Planned | n/a until built |
| R | No record of who approved what, or action cannot be undone | Design: approval with expiry, audit chain, `undo` for every executed action (G10, G11) | ⚪ Planned (F4) | **High** until built. Today `enforce` has neither approval nor undo |
| I | Actuator reads more than it needs | Chart grants no Secret access, no write verb. CI rejects Secrets, wildcards and write verbs in the chart's Roles (`tools/chartcheck`, PR #26) | 🟡 Built for the umbrella chart only. Quack and Earthworm charts do not have the check yet (G4 partial) | Medium |
| D | Action loop or storm evicts many pods | Earthworm `enforce` guards: protected namespaces, control-plane refusal (fails closed), pod cap, cooldown, eligible-pod rules; default mode `observe` ([safety-defaults](safety-defaults.md)). eBeeControl defaults to `dry-run` | 🟡 Built, in the modules only. No shared guard, no platform-wide blast-radius limit | Medium to high. One module's guard does not protect another |
| E | Core compromise becomes workload compromise | Core has no write verbs. The shared ClusterRole (Secret read, `nodes patch`, `pods delete`, NetworkPolicy and Deployment writes) was removed (PR #26). Default chart renders no Role at all | 🟡 Built | Low today (nothing to abuse). Must be re-checked when actuators are added |
| E | A manipulated event or approver causes a harmful but "allowed" action | Design: context must be `present`, guard, human approval, second independent signal for high impact, guard checked again by the actuator. Autonomy ladder: L3 needs approval, L4 only reversible low-impact actions within a bounded radius ([strategy §4](strategy-positioning.md)) | ⚪ Planned. Not even L3 exists | **High.** This is the central risk of the product. See [section 8](#8-ai-specific-threats-cross-cutting) |

**Next controls.** F4: approval queue with expiry, `undo`, signed requests, per-class actuators, one shared guard library. A negative test per guard rule. Until then, document that `enforce` is for test clusters ([STATUS safety note](STATUS.md#safety-note)).

## 6. B4: Core to export sinks and vendors

**Flow.** `shared/titanops-export` sends events to OTLP, Splunk HEC, Dynatrace, Datadog and webhooks ([ADR 0001](adr/0001-vendor-neutral-integration.md), [export-sinks](export-sinks.md)). The platform binary still wires placeholder backends that discard events, so nothing leaves the cluster from `cmd/titanops` today ([STATUS.md](STATUS.md)). Library users can call the real sinks. The ebeecontrol module also calls the Dynatrace API and Gemini on its own.

| STRIDE | Threat | Existing control | Status | Residual risk |
|---|---|---|---|---|
| S | Receiver impersonated, or a forged webhook is accepted by a customer | https only, TLS 1.2 minimum. Webhook signed with Standard Webhooks (`webhook-signature`), checked against the reference vector (`shared/titanops-export/signing.go`) | 🟡 Built. Not run against a real receiver | Low to medium. Signing is optional (`SigningSecret`) |
| T | Event changed in transit | TLS. Signature on webhook | 🟡 Built | Low |
| R | A sink drops events silently | `MultiExporter` buffers and reports per-backend failures. Errors count as errors | 🟡 Built | Medium. The binary uses discard backends, and buffering is in memory |
| I | Credentials in errors, URLs or logs | Errors carry status code and `scheme://host/path` only. URLs with credentials or fragments refused. `Name()` never includes the query. Conformance suite checks leakage ([export-sinks](export-sinks.md)) | 🟡 Built | Low |
| I | Sensitive cluster data leaves the cluster | None specified. No field list or redaction | ⚪ Planned (D12, privacy review open) | **Medium to high** once a real sink is wired |
| I | A vendor token committed to a repository | gitleaks over history and tree in CI (`supply-chain.yml`, titanops). **A Dynatrace API token pattern appears in the history of ebeecontrol** (commits `f3c7a9d`, `69c652d`, `f9450d7` match `dt0c01`). Remediation (revoke, rewrite history) is pending | ⚪ Planned for ebeecontrol. gitleaks job is 🟡 Built in titanops only | **High** until the token is confirmed revoked. Rewriting history does not undo exposure. Revocation does. Whether it is live is not verified here (Q6) |
| D | A slow or hostile sink stalls the platform | 10 s timeout, bounded retries with backoff, 1 MiB request limit, per-backend failure isolation | 🟡 Built | Low |
| E | SSRF: a configured sink URL points at the metadata service or internal network | Link-local, unspecified, multicast and metadata addresses always refused. Loopback, private and CGNAT refused unless `AllowPrivateNetworks`. The address is re-checked at dial time. Redirects are not followed. Proxy environment variables ignored | 🟡 Built | Low. Depends on who can change sink configuration. That path (config API, Helm values) has no authorization model yet |

**Next controls.** Wire the real sinks in `cmd/titanops` only after the redaction list exists. Revoke the leaked Dynatrace token and then rewrite history. Make signing mandatory for webhooks over the public internet.

## 7. B5 and B6

### B5: SaaS control plane and tenants (OllinAI)

**Flow.** Browsers and customer-side agents call OllinAI (Next.js on Vercel, Lambda and DynamoDB on AWS). Rule decided in the [review](architecture-review-2026-12.md) (D6): the tenant comes from the authenticated identity, never from the request. OllinAI is in another repository; the findings below come from the [product review](product-review-2026-12.md) and the PR branches, not from a new audit.

| STRIDE | Threat | Existing control | Status | Residual risk |
|---|---|---|---|---|
| S | Unauthenticated collector or webhook | Collector requires a signature, tenant taken from the integration, secrets encrypted (OllinAI PR #7, branch `fix/security-critical`) | **Not confirmed merged**: `origin/main` in the local clone does not contain it (F1.2 open) | **High** if main is deployed |
| S, E | Stub routes return invented data or accept calls with no session or tenant | Stub routes disabled and gates/deploy routes require auth (OllinAI PR #8, branch `fix/stub-routes`, builds on #7) | **⚪ Open PR, not merged** | **High** until merged |
| T, E | Cross-tenant read or write by choosing a tenant id | Tenant from identity (PR #7 for the collector and integration routes) | ⚪ Open PR. Other routes not re-audited | **High** |
| I | Long-lived cloud key leaked through Terraform output | Key removed from output. Vercel OIDC role. One least-privilege role per Lambda, no general `Scan` (OllinAI PR #9, branch `fix/terraform-iam`, `docs/terraform-iam-f1.4.md`) | **⚪ Open PR, not merged**. Not applied to a real account | **High** until merged and applied |
| I | Webhook secrets read from DynamoDB | Secrets encrypted with a key (F1.2) | ⚪ Open (#7) | **High** |
| R | Tenant actions not auditable | None specified for the SaaS | ⚪ Planned | Medium |
| D | Tenant floods the collector | Not reviewed | ⚪ Planned (G12) | Medium |

**Next controls.** Merge #7, #8, #9 and apply the IAM change. Then an independent review of tenant isolation (G17). An ADR for authentication (open question).

### B6: Build, release and supply chain

**Flow.** Source on GitHub, CI, Go and npm dependencies, Helm chart, container images (not published yet), SBOM.

| STRIDE | Threat | Existing control | Status | Residual risk |
|---|---|---|---|---|
| S | Commit or release by someone else | DCO check: every PR commit needs a matching `Signed-off-by` (`scripts/check-dco.sh`). A sign-off is not a signature | 🟡 Built | Medium. No signed commits, no required branch protection documented here |
| T | A third-party action or tool is replaced upstream | Every external `uses:` pinned by 40-character SHA. Tool binaries verified by SHA-256 (`scripts/install-verified.sh`), no `curl \| sh`. Dependabot weekly ([supply-chain-security](supply-chain-security.md), PR #34) | 🟡 Built. **The workflow has never run on GitHub Actions.** Other repositories have not been done (F1.12 partial). | Medium |
| T | Vulnerable dependency ships | `govulncheck` (reachable only), `npm audit` high and critical, gate fails on a finding, exceptions need id, owner, reason and expire within 90 days (`scripts/vuln_gate.py`, `.github/security-exceptions.yml`). Local test: the gate fails on a seeded vulnerability, an expired exception and a missing sign-off | 🟡 Built | Medium. Rust (`cargo audit`) for Tlapix not covered yet |
| I | Secret committed | gitleaks on full history and tree | 🟡 Built in titanops | See the Dynatrace row in B4 |
| E | CI job abuses its token | Jobs request `contents: read` only. `sbom-release` has `contents: write`. No `pull_request_target` | 🟡 Built | Low |
| R | Cannot show what was in a release | CycloneDX SBOM attached to releases (`sbom`, `sbom-release`) | 🟡 Built | Low |
| T | Image replaced in registry or cluster | Image signing, digest pinning | ⚪ Planned. No images are published yet. Quack, Earthworm and the Tlapix demo are not pinned by digest (G6) | Medium |
| I | License contamination (AGPL) | Koney (AGPL-3.0) is integrated only through its Kubernetes resources, no code copied or imported ([third-party-code-policy](third-party-code-policy.md), decision P9). Licenses scanned against an allowlist in CI (`.github/license-allowlist.txt`) | 🟡 Built | Low. This is a legal boundary, not a security one, kept here because it constrains the design |

**Next controls.** First green run on GitHub Actions. Extend to the other repositories (`cargo audit` for Tlapix, `govulncheck` for the rest). Sign images when they exist. Document branch protection.

## 8. AI-specific threats (cross-cutting)

Principle ([architecture §3](architecture.md#why-events-are-untrusted-input), [ADR 0004](adr/0004-core-topology.md)): **an event is never a command, and a model output is never an approval.** Anything an attacker can write into logs, certificates, labels, file names or decoy contents may later reach a human reader, an LLM prompt or a rule. These threats cross B1, B2, B3 and B4.

| Id | Threat | Path | Control today | Status | Residual |
|---|---|---|---|---|---|
| AI-1 | Prompt injection through observed data (log lines, pod names and labels, certificate fields, decoy file content) into an LLM that summarizes or classifies. eBeeControl can call Gemini (`ebeecontrol/src/agent/gemini-report-generator.ts`) | B1 to B4 | The read-only MCP server marks free text as untrusted in an envelope, sanitizes it and bounds it (B2.MCP). That makes hidden instructions harder and does not stop a model from obeying readable ones. Platform classification: none specific. Gemini is optional. No cloud AI backend exists in the platform (`shared/titanops-ai` is a placeholder) | MCP output hardening 🟡 Built. The rest ⚪ Planned | Medium now, high when AI classification feeds an action. A prompt-injected agent that has other tools (shell, kubectl) in the same session can act through them. Needs: LLM output is advice only, structured output with a schema, no tool access from the model that reads untrusted data |
| AI-2 | Stored XSS or markup injection from attacker-controlled certificate fields shown in a panel | B2 | Tlapix escapes all values, strict CSP, SRI (tlapix PR #3). Platform dashboard: build-time CSP and text rendering since F2.4c, not reviewed in a browser | 🟡 Built | Low for Tlapix, unknown for `dashboard/` |
| AI-3 | Decoy access spoofing: a legitimate user, a scanner or an attacker touches a decoy to provoke isolation of a victim pod | B1, B3 | eBeeControl `docs/WEDGE-E2E.md` lists a legitimate-access control and approval at milestones M5 and M6. `dry-run` default | ⚪ Planned. Code reaches only L2 | **High** with `enforce`. Isolating a pod is a denial-of-service lever for an attacker |
| AI-4 | Poisoned or stale telemetry causes a harmful automated action (for example, fake node pressure leads to pod restarts) | B1, B3 | Earthworm node match, control-plane refusal (fails closed), pod cap and cooldown. Context state `present` / `stale` / `missing`: withhold the action when not `present` ([ADR 0001](adr/0001-vendor-neutral-integration.md)) | Earthworm guards 🟡 Built. Platform context rule ⚪ Planned | Medium to high |
| AI-5 | An MCP action server proposes (or is tricked into proposing) a destructive action, or a prompt-injected agent calls it | B2, B3 | The read-only server has no propose, approve, reject or undo tool and a viewer token (🟡, B2.MCP). For a future propose tool, design: `propose` scope only, human approval, guard re-check in the actuator, no standing credentials for execution ([mcp-server design](mcp-server.md#design-of-propose_action-planned)) | Read-only server 🟡 Built. Propose tool ⚪ Planned (F4). Quack has `MCPAuthRequired` default `true` for its own MCP surface | Medium. Review before building the propose tool |
| AI-6 | Approval fatigue: an operator approves what the system proposes without reading | B2 | Design: approval expires. Evidence and risk shown with the proposal (L2). For agent proposals: a rate limit per agent and a cap on pending proposals. The read-only server proposes nothing | ⚪ Planned | Medium. A social control, hard to prove |
| AI-7 | Model or telemetry data leaves the cluster to an LLM provider | B4 | Data privacy open question (D12). With the read-only MCP server, what the client sends to its LLM provider is chosen by the user's client, outside the platform | ⚪ Planned | Medium to high |
| AI-8 | Autonomy creep: a mode quietly allows more automation than the ladder permits | B3 | Ladder L0 to L4 defined ([strategy §4](strategy-positioning.md)). `observe` or `dry-run` by default. Rule: "skipped" is never "success" ([safety-defaults](safety-defaults.md), X4). The read-only MCP server adds no autonomy: it has no write tool | Defaults 🟡 Built in modules. Ladder enforcement ⚪ Planned | Medium. eBeeControl `enforce` is above L2 with no approval (stated in strategy §12). Adding a propose tool moves agents to L2 and needs this row reviewed |

## 9. Review cadence

The model is only useful while it matches the system. Update this page in the same PR when any of these happen:

| Trigger | Re-check |
|---|---|
| The ingest channel (F3.8) or the first actuator (F4.5) is merged | B1, B3, section 8 |
| The MCP action server (the propose tool) or the first use of an LLM in the platform is merged | Promote section 8 to boundary B7, with a full STRIDE table. The **read-only** MCP server (added with its own B2.MCP sub-table) does **not** trigger this row: it cannot act, so B7 is not created for it |
| The read-only MCP server gains a tool, a write method, a network transport or a second identity | B2.MCP, AI-1, AI-5 |
| A new module, endpoint, sink or action class | The boundary it crosses |
| Any change of the autonomy level or a default mode | B3, AI-8 |
| A control changes status (Planned, Built, Measured) | The row, and STATUS.md |
| OllinAI #7, #8 or #9 merges or is closed | B5 |
| The supply-chain workflow first runs green, or images are first published | B6 |
| A security incident or a credential rotation | All rows touching that asset |
| Before a production claim (gate G13, G17) | Full pass, plus an **independent reviewer** who did not write it |
| Otherwise | At least every quarter. First review due 2027-03-09 |

**Owner:** Alejandro Mercado Peña (project owner), until a security owner is named (Q2).

## 10. Prioritized residual risks and next controls

Priority is by impact on a customer cluster times how easy it is to trigger. Mapped to [plan](plan-security-wiring-apis.md) items. "Plan item" refers to existing rows. New work, where there is no row, is marked **proposed**.

| Rank | Risk | Boundary | Why | Next control | Plan item |
|---|---|---|---|---|---|
| 1 | Automated action with no approval or undo (`enforce`), driven by untrusted events | B1, B3 | Customer outage, and the product claim is "safe action" | Approval queue with expiry, undo, second independent signal, one shared guard | F4, G10, G11 |
| 2 | OllinAI on `main` is exposed: unauthenticated collector, plaintext secrets, stub routes, IAM key, tenant from request | B5 | Cross-tenant data and cloud credential exposure | Merge #7, #8, #9, apply the Terraform change, review tenant isolation | F1.2, F1.3, F1.4, G17 |
| 3 | Leaked Dynatrace token in ebeecontrol history | B4, B6 | A live credential, if not revoked | Confirm revocation (unverified: owner believes the trial tenant has expired, see Q6), then rewrite history or allowlist by fingerprint. gitleaks in ebeecontrol CI | **Proposed** (under F1.12, remaining repos), G14 |
| 4 | The authenticated, rate-limited agent channel is built (F3.8, 🟡, branch, not merged). It ran on kind with the reference client (🟢 for that scope, e2e-kind runs 52680738155 and 52685492699) but has no real module client deployed against it, no load test and no metrics endpoint. Two stolen module certificates satisfy the engine guard. The chart no longer deploys NATS or a correlation gRPC service (F3.4, ADR 0004) | B1 | Spoofed events if the channel is wrong in a real cluster, or forged events from two stolen certificates | Run the real earthworm and quack clients against it, write the remaining client PRs, load test, metrics (F3.5), second signal and approval (F4) | F3.8, F3.5, F4, G1, G12 |
| 5 | Audit is in memory and not tamper-evident | B2, B3 | No accountability | PostgreSQL store, hash chain | F3.6, F3.7, G8 |
| 6 | TLS is optional on the gateway. Tokens are long-lived and static | B2 | Credential interception and reuse | Default to TLS, OIDC with expiry, per-action roles | G3, G2, **proposed** ADR for SaaS auth |
| 7 | Sensitive data leaves the cluster with no redaction list | B4 | Privacy and customer trust | Field list, redaction, retention. Gate real sinks on it | D12 (**proposed** plan row), F2 |
| 8 | Prompt injection and poisoned input into LLM or rules. Includes read output of the MCP server reaching other tools (shell, kubectl) in the same agent session | Section 8 | Manipulated analysis or actions | LLM output is advice only, schema-checked, no tools on the untrusted-data path. Do not combine the MCP server with write-capable tools in one session without human confirmation ([mcp-server](mcp-server.md#residual-risk-prompt-injection)) | **Proposed** (add to F4 design) |
| 9 | Supply chain: workflow not yet run, other repos missing, no image signing or digests | B6 | Compromise reaches all installs | First run, extend to other repos, sign images, pin digests | F1.12, G6, G14 |
| 10 | Quack loader capabilities unverified on kernel 6.12 | B1 | Either a failing loader or a pressure to restore `privileged` | Test on a 6.12 node, write the capability list or the reason it cannot work | F1.7, G5 |
| 11 | Dashboard (`dashboard/`) not reviewed for XSS or CSP | B2 | Same class as the Tlapix finding | Review, add CSP | **Proposed** |
| 12 | Only one end-to-end run on a real cluster exists (kind, B1, reference client, e2e-kind runs 52680738155 and 52685492699). Every other boundary and control is not 🟢 | All | Controls outside B1 are unit-tested only | A walkthrough with negative controls | G16 |

## 11. Assumptions and open questions

| # | Assumption or question | If wrong | Owner |
|---|---|---|---|
| Q1 | The six boundaries in section 1 are the right cut. The plan names six but does not list them | Regroup the tables. Threats stay | Project owner. **Answered (2026-12-09):** B1 to B6 are accepted. AI stays a cross-cutting section (section 8) for now. It becomes boundary B7 "AI agents and models" in the same PR that merges the MCP action server (the propose tool) or the first LLM-based classifier (see section 9). The read-only MCP server was added later, with its own B2.MCP sub-table, and does not create B7 |
| Q2 | A named security owner exists for this document | Review cadence has no owner | Project owner |
| Q3 | Attackers can reach in-cluster services (any pod can call any Service), and no NetworkPolicy is applied by default | Lower the spoofing risk if a default-deny policy is shipped. There is none in the chart that I found | Platform |
| Q4 | One module identity per module is acceptable until a customer asks for per-pod identity | Stolen certificate has a wider reach | Project owner, ADR 0004 |
| Q5 | `dashboard/` does not render attacker-controlled HTML. **Not checked in this pass** | Add XSS to B2 as High | Platform |
| Q6 | The Dynatrace token in ebeecontrol history is real and not yet revoked. I verified only that a string with the token prefix appears in three commits, not that it is valid | If revoked or fake, lower rank 3 | Project owner. **Status (2026-12-09): unverified, owner believes the trial tenant has expired.** The owner says the tenant was a trial that expires after some days and that they no longer use Dynatrace's closed-source product, so the token is probably dead. This is a belief, not a check. Rank 3 is not lowered until verified. **Verification:** log in to the tenant, or confirm it no longer exists. Do not test the leaked token against the vendor. If the tenant is gone, the token is dead: record the date here and lower rank 3. The history rewrite then becomes optional hygiene, still worthwhile so scanners stop flagging it, or add a gitleaks allowlist entry by fingerprint instead |
| Q7 | OllinAI #7 is not merged. Based on `origin/main` of the local clone, which may be stale | Update B5 | OllinAI owner |
| Q8 | The kernel, container runtime and Kubernetes control plane are trusted | A node escape defeats Zone 1 and Zone 2 separation | Customer |
| Q9 | Customer-side receivers verify webhook signatures | Forged events accepted downstream | Customer, documented in export-sinks |
| Q10 | Which authentication provider for the SaaS (open in [decisions](decisions.md)) | B5 spoofing controls cannot be finalized | Project owner |
| Q11 | Privacy review: what leaves the cluster and what is redacted | B4 information disclosure stays open | Project owner |
| Q12 | Quack default manifests run without `privileged`. Not tested on kernel 6.12 | The loader may not work and the overlay returns | Quack owner |

## 12. What this model does not claim

- It does not say any control is verified in production. Only the B1 controls named in section 3 are 🟢, and only on a kind cluster.
- It was not reviewed by anyone outside the project. G17 (independent security review) is still open.
- It did not audit OllinAI, Quack's C code or the eBPF programs. Rows for them rest on PR descriptions, docs and branch contents.
- The six-boundary split is a proposal.
