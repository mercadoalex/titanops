# TitanOps Product Review: Architecture, UX, Security, Product Fit

> Formerly named `portfolio-review-2026-12.md`. The body keeps its original wording, where "portfolio" meant the set of modules of one product, TitanOps.

Date: 2026-12-08
Scope: `titanops`, `earthworm`, `tlapix`, `ebeecontrol`, `OllinAI-`, `quack` (read in full or in the paths that matter). Quack was added in a second pass once the repo became public. `db-sensor-operator` (Lactifluus) was added later as an umbrella candidate; see Appendix A.

## How to read this

- **Verified** means I read the code or ran it. `titanops` builds, and `go vet` and `go test` pass in all 11 Go modules.
- **Reported** means a code-reading pass found it and I spot-checked the highest-severity items. I did not run `tlapix`, `ebeecontrol`, `earthworm`, `quack` or `OllinAI-` tests or builds (`quack/go.mod` requires Go 1.26 and the sandbox has 1.25.1; Quack has no test files). I did not run `cargo audit`, because it isn't installed in the sandbox. `npm audit --offline` returned 0 findings, which is weak evidence.

---

## 1. Executive summary

1. **The architecture idea is sound.** One module contract, one event schema, shared AI and export libraries, and a correlation engine on top is the right shape. The problem is that the code does not do what the README and the comparison table say it does.
2. **The platform is a well-tested skeleton.** In `cmd/titanops/main.go` the correlation engine is created and then discarded (`_ = engine`). Nothing calls `engine.Ingest`. Every export backend (Prometheus, OTLP, Splunk, Dynatrace, webhooks) is a stub that returns nil. The production action executor is a no-op. The gateway's module health is a hard-coded list that always says "operational". The "correlation" paid tier has no working path today.
3. **"Local ONNX AI" is not present.** `shared/titanops-ai/local_provider.go` returns the mean of the input features as the anomaly score and `len/10` as confidence. In Tlapix the ONNX path is behind an off-by-default feature and `run_inference` is a `TODO`. In eBeeControl the classifier is an if-chain and the "trainer" returns `Math.random()*30+70` as accuracy. Earthworm's eBPF loader is `return nil`.
4. **Quack has a working core but an unwired AI loop.** The sched_ext BPF scheduler (`scheduler/bpf/main.bpf.c`) is real, and the README benchmark likely measures it. The AI-to-kernel link is not: `updater.doWrite` only logs, the cgroup validator always returns true, the scheduler-metrics reader returns empty data, and the cgroup IDs the AI uses are a hash of the pod UID, which cannot match what the kernel program looks up. Details in 4.6.
5. **Four of the five original modules are not what the portfolio table says.** eBeeControl and OllinAI are TypeScript, not Go. Tlapix is Rust with a daemon that logs and waits (nothing is wired). Earthworm's standalone repo is a simulator and visualizer. Its remediation code exists only in a separate re-implementation inside `titanops/modules/earthworm`.
6. **Security.** The system, as designed, gives autonomous agents write access to the cluster (cordon, delete pods, create NetworkPolicies, write Secrets). Today those agents have no authentication on their inputs, no guardrails on their actions, and in two cases cluster-wide Secret access. Two of the findings are critical on their own (OllinAI collector auth, eBeeControl isolation). Details in section 4.
7. **Product fit is not established.** Five modules serve at least four different buyers (SRE, security, platform/FinOps, engineering management). The README's comparison table also contains claims a prospect can disprove in a minute. Section 5 proposes a way to find the wedge.

**Recommendation in one paragraph:** stop adding surface area. Spend the next 6 to 8 weeks making one vertical slice real end to end (signal, decision, guarded action, audit, UI), fix the security items that block any real cluster install, make the README match the code, and use that slice to run customer discovery. Treat OllinAI as a separate product with an optional integration.

---

## 2. Architecture and integration feasibility

### 2.1 What is there

| Component | State | Evidence |
|---|---|---|
| Module/Kernel contract (`shared/titanops-platform`) | Real, tested, panic isolation, timeouts | `kernel.go` |
| Event schema (`proto/`) | Defined (buf), 64 KB payload cap, module enum | `proto/titanops/events/v1` |
| Correlation engine (`correlation/`) | Real library, tests incl. property tests | `engine.go` has `Ingest`/`Correlate`, never called by `main.go` |
| Gateway (`gateway/`) | Real REST handlers, in-memory stores, seeded health | `stores.go:NewHealthStore` hard-codes four modules |
| Export (`shared/titanops-export`) | Library real; `cmd/titanops/main.go` wires stubs instead | `main.go` backend types return nil |
| Helm umbrella + sub-charts | Present. `quack` and `tlapix` charts are 6-line `Chart.yaml` plus values | `helm/charts/*` |
| NATS event bus | Not present in code. The kernel dispatches to in-process subscribers | grep: no NATS client outside OllinAI config |
| Dashboard | 9 React components polling REST every 5 to 30 s | `dashboard/src` |

### 2.2 Why integration is harder than the README says

The README states "modules are Go packages, not dynamic plugins" and "Go everywhere except Rust where eBPF demands it". The portfolio contradicts that:

| Module | Real stack | Fits in-process `platform.Module`? |
|---|---|---|
| Earthworm | Go server + Go agent + C eBPF + React; remediation re-implemented in titanops | Partly. Two unrelated code bases share a name |
| Tlapix | Rust workspace (Aya) | No. Cannot link into a Go binary without cgo and loses crash isolation |
| eBeeControl | TypeScript (real K8s code) and a Go port (no-op isolation) | Go port only, and it is less functional |
| OllinAI | Next.js + Lambdas on Vercel/AWS, plus a Rust agent | No. It is a multi-tenant SaaS |
| Quack | Go service (Splunk-centric) + C sched_ext scheduler + Go CLI | Go service yes; the scheduler is a node-level privileged DaemonSet. Needs the same out-of-process treatment |

Also, privileged eBPF code must run as a node-level DaemonSet. The platform kernel, correlation, and gateway should not be privileged. An in-process module model puts both in the same trust domain.

### 2.3 Recommended architecture

**Two planes, one protocol.**

```
 NODE PLANE (privileged DaemonSets, any language)        CONTROL PLANE (unprivileged, Go)
 ┌──────────┐ ┌────────┐ ┌─────────────┐ ┌───────┐       ┌────────────────────────────────────┐
 │Earthworm │ │ Tlapix │ │ eBeeControl │ │ Quack │ ────► │ Event ingest (gRPC/mTLS, protobuf) │
 │ agent    │ │ agent  │ │ sensor      │ │ agent │       │   → Correlation engine             │
 └──────────┘ └────────┘ └─────────────┘ └───────┘       │   → Action Broker (policy+audit)   │
      ▲  proposals/approved actions (gRPC)  ▲            │   → Gateway (OIDC, RBAC) → UI      │
      └────────────────────────────────────────────────── │   → Exporters (Prom/OTLP/...)     │
                                                           └────────────────────────────────────┘
```

Concrete changes:

1. **Out-of-process module protocol.** Keep `platform.Module` for in-process control-plane pieces. Add a gRPC service (`ModuleService`: `Hello`, `StreamEvents`, `Health`, `ProposeAction`, `ExecuteAction`) generated from `proto/`. Ship thin SDKs for Go and Rust. This gives Tlapix (Rust), eBeeControl (TS or Go), and OllinAI a supported path with no rewrites, and it keeps privileged code out of the control plane. Tlapix needs `/healthz` and `/readyz` first.
2. **Action Broker as a first-class component.** Today each module owns its own remediation (Earthworm cordons and deletes, eBeeControl isolates). Move execution into one place that every module calls with a *proposal*. The broker enforces:
   - mode per module and per action type: `observe` → `recommend` → `approve` → `auto`
   - protected namespaces and node roles (kube-system, control-plane)
   - rate limits, cooldowns, and "max N% of nodes or pods per window"
   - use of the eviction API (respects PDBs) instead of pod delete
   - dry-run, TTL on reversible actions (auto-uncordon, auto-remove NetworkPolicy), and an immutable audit entry for every decision, including failures
   This is also where the "autonomous but safe" differentiator becomes real and demonstrable. It replaces `correlation.NoOpExecutor` and `gateway.OverrideStore`.
3. **One canonical code location per module.** Choose one:
   - *Monorepo:* move agents into `titanops/modules/<name>`. Simplest CI and versioning. Loses independent repos.
   - *Adapter model:* standalone repos stay canonical, `titanops` holds only protos, the broker, and thin adapters. This is what `docs/multi-repo-integration.md` already describes, and it fits the out-of-process protocol above.
   I recommend the adapter model, and removing the re-implemented `modules/earthworm` and `modules/ebeecontrol` once the standalone agents speak the protocol. Today `modules/earthworm` shares almost no code with the `earthworm` repo.
4. **Decide on the bus.** In-process dispatch is fine for one binary. Add NATS only when a second process needs events. gRPC streaming from agents to the ingest service covers the near term. Remove NATS from the README until it exists.
5. **Honest AI layer.** Rename the stub to `rules-baseline` and report `model: "baseline"` in every event. Only label something "ONNX" when a real model is loaded. Gate autonomous actions on a real model or on explicit rules, never on the mean-of-features score.
6. **Wire the pipeline in `main.go`.** Subscribe the engine to kernel events, feed `Ingest`, and make the gateway read from the engine and kernel, not from seeded stores. Call `kernel.SetK8sClient(...)`. Today the Earthworm module's `Start` fails with "Kubernetes client is required" because nothing sets it.
7. **Contract tests.** Add CI that starts each module against a fake kernel and checks the event schema with `buf breaking`. The OllinAI adapter is the cautionary example: `modules/ollinai/api_client.go` calls `/api/v1/deployments/risk` and `/api/v1/metrics/dora`, and neither route exists in `OllinAI-`. The real `/api/v1/*` uses session-cookie auth and an Enterprise tier gate, so the adapter's static bearer token cannot work.

### 2.4 Integration feasibility by module

| Module | Effort | Path | Blockers |
|---|---|---|---|
| Earthworm | Medium | Standalone agent streams heartbeats and kernel events to ingest; remediation moves to the broker | eBPF loader must actually load programs; define one heartbeat schema (today the module's `HeartbeatSignal` and the repo's `Heartbeat` are unrelated) |
| eBeeControl | Medium | Pick Go as canonical (platform language); port the real K8s deployer and isolation from the TS repo into `client-go`; wire Tetragon gRPC | Isolation selector bug (4.2 C2); Tetragon client is simulated; honeytokens are created as Secrets but never mounted |
| Tlapix | High | Rust agent as a DaemonSet, emits protobuf events over gRPC | Daemon is not wired (collector, analyzer, executor are log-and-wait); Helm passes an unsupported `--mode`; passive TLS capture cannot see TLS 1.3 certificates |
| OllinAI | Low for events, high for "module" | Keep separate SaaS. Integrate via one signed webhook or an API-key-authenticated read endpoint | Pull endpoints missing; auth model mismatch; no tenant concept in the Go adapter |
| Quack | High | Decouple from Splunk (a local scorer already exists); real BPF map writes via `cilium/ebpf`; emit protobuf events; remove the interactive CLI path | Actuation is a log stub; metrics reader is a stub; cgroup ID mismatch; sched_ext needs kernel 6.12+ (Quack's own docs say no managed Kubernetes offers it). Go module path is `github.com/patos-ufscar/ai-splunk-scheduler-priority` |

---

## 3. Unified UX

### 3.1 Current state

The dashboard (`dashboard/src`) has an actions feed, correlation timeline, module health, audit trail, explain view, override controls, and an OllinAI panel. It polls fixed intervals. Module health shows seeded data. Approve/reject/pause go to `/api/overrides` with `operator_id` taken from the request body, so any caller can claim any identity.

### 3.2 Recommendations

1. **Make the incident the unit, not the module.** The pitch is correlation, so the home screen should be a list of incidents ("Node X degraded, shadow cert appeared, honeytoken read in pod Y"), each with confidence, evidence from each module, recommended action, and an approve/reject control. Module pages become drill-downs.
2. **One Action Center.** Pending proposals, auto-executed actions with undo/TTL, and rejected actions in one queue with the same controls for every module. Show the guardrail that applied ("blocked: kube-system", "rate-limited: 2 of 2 this hour").
3. **Trust ladder in the UI.** Per module and per action type, show the current mode (observe, recommend, approve, auto) with a one-click promote or demote. Default every new install to *observe*. After 7 days, show a "what I would have done" report. That report doubles as the first sales artifact.
4. **Plain-language names next to the brand names.** Earthworm and Tlapix are memorable but say nothing to a first-time user. Use labels such as Node Health, Certificates, Deception, Scheduling, Change Risk in navigation and docs.
5. **One severity, status, and time vocabulary** across modules. The proto already defines a severity enum, and the Rust and TS modules each have their own.
6. **Do not rebuild Grafana.** Keep the "we are not a dashboard engine" principle. Ship the Grafana pack for metrics, and keep the TitanOps UI for incidents, actions, and approvals, which Grafana does not do well.
7. **Install experience.** `helm install titanops` with every module on by default and every action in observe-only mode. Status page shows which modules are really running. Today a failed module only logs a warning.
8. **Real-time.** Replace polling with SSE or WebSocket on the gateway, with authenticated sessions (see 4.1).

---

## 4. Security review

Severity scale: Critical (exploitable, high impact, or silent failure of the security function), High, Medium, Low.

### 4.1 Cross-cutting (platform design)

| # | Sev | Finding | Where | Fix |
|---|---|---|---|---|
| X1 | Critical | Gateway has no authentication or authorization, including mutating endpoints (`/api/overrides` approve/reject/pause). `operator_id` is read from the request body | `gateway/handler.go:74-120`, `gateway/gateway.go:36-44` | OIDC or token auth in front of the gateway; derive operator identity from the verified token; RBAC (viewer, operator, admin); NetworkPolicy |
| X2 | Critical | Autonomous action path has no guardrails (see Earthworm E1, eBeeControl B1). One bad or spoofed signal can drain a node or isolate a production pod | `modules/earthworm/agent.go:117-135,199-250`, `ebeecontrol/src/koney/response-planner.ts:82-93` | Action Broker (section 2.3) |
| X3 | High | No authentication between components. Agents POST events over plain HTTP with no identity; server endpoints accept anything | `earthworm/src/server/main.go:219-232`, Tlapix `main.rs`, eBeeControl | mTLS (cert-manager or SPIFFE), per-agent identity, reject unknown senders |
| X4 | High | Over-broad RBAC in every chart (details below). No chart ships a NetworkPolicy, and none sets Pod Security labels | `*/helm/**/clusterrole.yaml` | Least-privilege Roles per namespace; separate ServiceAccounts for privileged and unprivileged parts; `automountServiceAccountToken: false` where unused |
| X5 | High | Privileged DaemonSets (`hostPID`, `CAP_SYS_ADMIN`, `hostNetwork`, hostPath) with no `drop: [ALL]`, no seccomp, no read-only root FS. In Earthworm and Tlapix the privilege currently buys nothing because no eBPF program is loaded | Earthworm `agent-daemonset.yaml`, Tlapix `daemonset.yaml` | Use `CAP_BPF` + `CAP_PERFMON` (kernel 5.8+) and drop `SYS_ADMIN`; add `securityContext` hardening; do not ship privileged manifests for stubs |
| X6 | High | Fake or placeholder results are reported as success: Earthworm agent logs "BPF programs loaded successfully" without loading; eBeeControl Tetragon client reports `connected = true` in simulation; Go `IsolatePod` returns nil; eBeeControl logs "isolated" when the policy selects no pod | see sections 4.2 to 4.5 | Fail closed: return `ErrNotImplemented`, report `degraded`, never record a success that did not happen |
| X7 | Medium | Supply chain: unpinned base images and `:latest` tags, no image signing, no SBOM, no `govulncheck`, `cargo audit`, `cargo deny`, or `npm audit` gate in CI, GitHub Actions pinned by tag not SHA | all repos | Pin digests, add scanners to CI, sign with cosign, pin actions by SHA |
| X8 | Medium | Licensing is inconsistent: `titanops`, `earthworm` have no LICENSE; `tlapix` declares MIT in `Cargo.toml` with no file; `ebeecontrol` is MIT; `OllinAI-` agent says Proprietary; eBPF C sources are GPL or Dual BSD/GPL | repo roots | Decide the open-core boundary now (see 5.5) and add LICENSE files and a SECURITY.md |
| X9 | Medium | The eBPF collectors can capture sensitive data (file paths, DNS names, syscall data) and forward it unredacted over plain HTTP | Earthworm `vfs_probe.c`, `dns_probe.c` | Redaction rules, sampling, TLS, data-handling doc |

### 4.2 eBeeControl (deception engine)

| # | Sev | Finding | Where |
|---|---|---|---|
| B1 | Critical | **Isolation silently does nothing for most pods.** The NetworkPolicy selects `statefulset.kubernetes.io/pod-name: <podId>`, a label that only StatefulSet pods carry. The namespace is hard-coded to `default`. The code logs "isolated" and records success. Verified. | `ebeecontrol/src/koney/k8s-response.ts:30,48,59,74,92` |
| B2 | Critical | **No safeguards on isolation, and failures push toward isolation.** Missing Dynatrace context defaults to production, criticality 5, anomaly 1.0 (critical). An outage of the context service therefore makes every event critical. No allow-list, dry-run, rate limit, or human approval. Any process that touches a decoy path can trigger isolation of a critical pod | `src/agent/threat-classifier.ts:39-49,107-111`, `response-planner.ts:82-93`, `dynatrace/client.ts:160-182` |
| B3 | Critical | **ClusterRole grants Secret get/list/create/update/patch/delete in every namespace, plus full NetworkPolicy CRUD.** A compromise of this pod is a cluster-wide secret read and the ability to neutralize other policies. Verified. | `helm/ebeecontrol/templates/clusterrole.yaml:6-22` |
| B4 | Critical | Go port: `IsolatePod` and `BlockIP` return nil, so the module reports success without acting. Verified. | `titanops/modules/ebeecontrol/module.go` (the `IsolatePod`/`BlockIP` closures) |
| B5 | High | The response path is never wired. `createK8sResponseActions` is imported and never called. The Tetragon client is a simulation, so no events arrive. The Dynatrace token and config path are injected by Helm but no code reads them | `src/index.ts:27`, `tetragon-client.ts:116-169`, `config.ts:108` |
| B6 | High | Honeytokens are created as Secrets but never mounted at the monitored paths, so Tetragon would never fire. The decoy content contains literal `DECOY`, `DO-NOT-USE`, and a `_warning` field, so an attacker can recognize the trap. Verified. | `src/koney/k8s-deployer.ts:54-68` |
| B7 | High | Forensic reports are published as **public** GitHub Gists in the demo flow | `src/utils/gist-publisher.ts:31`, `scripts/demo-live.ts` |
| B8 | Medium | Pod-name truncation to 20 chars gives colliding policy names, so a second pod is reported "already isolated". Unescaped `podId`/`namespace` in a URL | `k8s-response.ts:254,284`, `client.ts:165-170` |
| B9 | Medium | CI/CD: `terraform apply -auto-approve` and `destroy -auto-approve` on push to `main`; `continue-on-error: true` on build and deploy; `deletion_protection = false`; committed `terraform/miplan` (binary plan, may hold variable values); `:latest` tags | `.github/workflows/deploy.yml`, `terraform/main.tf` |
| B10 | Low | Health probes are `process.exit(0)` and always pass; the Service exposes 8080 with no listener | `values.yaml`, `Dockerfile` |

Naming note: the `koney` directory suggests the design builds on the open-source Koney honeytoken project. If so, confirm license compatibility and attribution before commercial use.

### 4.3 Tlapix (certificate guardian)

| # | Sev | Finding | Where |
|---|---|---|---|
| T1 | Critical | **ClusterRole grants cluster-wide `get/list/watch` on all Secrets.** No code uses it yet (there is no kube client in the workspace), so the grant is pure risk. Tlapix needs `tls.crt` metadata only, not `tls.key`. Verified. | `helm/tlapix/templates/clusterrole.yaml:9-12` |
| T2 | Critical (availability) | The Helm DaemonSet passes `--mode`, but `parse_args` does not accept it and exits. Probes target `/healthz` and `/readyz`, which do not exist. The chart cannot run as written. `--mode` verified in the chart; the exit is reported. | `helm/tlapix/templates/daemonset.yaml:36`, `crates/tlapix-daemon/src/main.rs` |
| T3 | High | Privileged agent: `hostNetwork`, `BPF`, `NET_ADMIN`, `SYS_ADMIN`, `PERFMON`, read-write hostPath `/sys/fs/bpf`, tolerates all taints. No non-root, seccomp, or read-only FS | `daemonset.yaml:28-82` |
| T4 | High | ACME account key (private key JSON) is written with default permissions. Renewal generates a fresh private key and discards it, so a renewed certificate would be unusable. The ACME challenge is never solved | `crates/tlapix-executor/src/acme.rs` |
| T5 | High | No auth or TLS on `/metrics` or the Web UI, default bind `0.0.0.0`. Terraform defaults open SSH, 8080, 9090, and Pebble to `0.0.0.0/0`; the SSH private key lands in Terraform state | `config.rs`, `terraform/variables.tf`, `security.tf` |
| T6 | High | Tokens (inventory API, OTLP) are plain `String`s that derive `Debug` and `Serialize`, and the Helm chart puts the API token in a ConfigMap. Webhook URLs (which carry PagerDuty/Opsgenie keys) are logged. Webhooks have no signing | `config.rs`, `configmap.yaml`, `webhooks.rs` |
| T7 | Medium | `read_unaligned` cast of a kernel-supplied buffer to a struct; `#[panic_handler]` uses `unreachable_unchecked()` (UB if reached) | `ring_buffer.rs:238`, `tlapix-ebpf/src/main.rs:536` |
| T8 | Medium | Passive capture limit: the TC classifiers parse the TLS Certificate message. In TLS 1.3 that message is encrypted, so detection of modern traffic will miss it. IPv4 only. This undermines "shadow cert detection" as described | `crates/tlapix-ebpf/src/main.rs:155-246` |
| T9 | Medium | The daemon uses `Storage::open_in_memory()`, so audit and inventory data vanish on restart. The eBPF integrity check uses an empty manifest, so the SHA-256 validation claim passes trivially. `ort` uses `download-binaries` (build-time network fetch) | `main.rs`, `Cargo.toml` |
| T10 | Medium | No `cargo audit`, `cargo deny`, container scan, or signing in CI. The release workflow pushes images without provenance | `.github/workflows` |

### 4.4 Earthworm (heartbeat and remediation)

| # | Sev | Finding | Where |
|---|---|---|---|
| E1 | Critical | **Remediation has no guardrails.** `RestartPod` deletes the first pod on the node, in any namespace including kube-system, with no controller check. `workload_reschedule` cordons the node and deletes every pod on it (not the eviction API, so PDBs are bypassed). No dry-run, cooldown, rate limit, control-plane exclusion, max-percentage cap, or uncordon. `CordonNode` updates the whole Node object instead of patching. Verified for `agent.go` | `titanops/modules/earthworm/agent.go:199-250`, `shared/titanops-k8s/k8sclient.go:180-210` |
| E2 | Critical | **The action trigger is a fake score.** The "ONNX" provider returns the mean of the features. A node averaging 0.75 across CPU, memory, disk, network, and latency crosses the threshold and is actioned. Verified. | `shared/titanops-ai/local_provider.go` |
| E3 | Critical | Standalone server has no authentication on `/api/heartbeat`, `/api/ebpf/events`, `/ws/heartbeats`. Any pod can inject heartbeats or read topology. In titanops, `NodeID` is not validated against real nodes, so with E1 this is an arbitrary-cordon primitive. Verified in `main.go` route setup | `src/server/main.go:219-232`, `modules/earthworm/agent.go` |
| E4 | High | WebSocket `CheckOrigin` always returns true, and the code comment claims the upgrader checks origins. CORS default is `*` and only echoes the first configured origin. No TLS, no server timeouts, no body size limit | `src/server/ws.go:141`, `main.go:147-162,330` |
| E5 | High | Pod runs as the same ServiceAccount (cluster-wide read on nodes, pods, leases, namespaces) in server, UI, and agent. Agent has `hostPID` + `CAP_SYS_ADMIN` and loads no eBPF | `deploy/helm/earthworm/templates/` |
| E6 | High | A 7.3 MB macOS `agent` binary is committed at the repo root. Unreviewable, and `COPY . .` in the agent Dockerfile could include it | repo root |
| E7 | Medium | Single-event fallback in `ebpfEventsHandler` unmarshals `err.Error()` instead of the request body, so single-object POSTs always get 400. WebSocket hub deletes map entries under a read lock (data race) | `src/server/main.go:50-57`, `ws.go:92-159` |
| E8 | Medium | The module's `Stop` cancels nothing (`m.cancel` is never assigned), `Stop` and `HealthCheck` race on `m.agent`, `HealthCheck` returns healthy whenever the agent is non-nil, and a failed remediation emits no event while a no-op remediation does | `modules/earthworm/module.go`, `agent.go` |
| E9 | Low | 328 tracked JSON files are mock data. No secrets found. About 30 MB of PNGs bloat the repo. Dockerfiles use EOL `golang:1.21` and floating tags | repo |

### 4.5 OllinAI

| # | Sev | Finding | Where |
|---|---|---|---|
| O1 | Critical | **Collector agent authentication is not authentication.** The token is split on `.`, and the first segment is accepted as the tenant ID with no signature, secret, or lookup. The body's `tenant_id` only has to match the same attacker-chosen prefix. `/api/collector` is public in middleware. Anyone can inject telemetry and attestations into any tenant, which poisons the supply-chain evidence the product sells. Verified. | `src/lib/collector/auth.ts:7-35`, `api/collector/telemetry/route.ts`, `src/middleware.ts` |
| O2 | Critical | Webhook HMAC secrets are stored in plaintext. The field is named `secretKeyHash` but is assigned the raw key. Anyone with DynamoDB read, backup access, or a log leak can forge events for that tenant. Verified. | `api/integrations/route.ts:158`, `webhooks/deployments/route.ts:73-108` |
| O3 | High | Open self-registration accepts an optional `tenantId` and gives the new account `viewer` access to that tenant. Tenant IDs appear in the integration header and in a public health endpoint | `api/auth/register/route.ts:21`, `lib/auth/users.ts:144` |
| O4 | High | Several routes (`rules`, `rules/bundles`, `predictions`, `settings/residency`, `gates/deploy`) do not use tenant scoping or RBAC. `gates/deploy` decides from client-supplied scores, so it is not a gate | `src/app/api/*` |
| O5 | High | `/api/health/db` is public and returns tenant ID, AWS region, and the first 8 characters of the AWS access key ID | `api/health/db/route.ts` |
| O6 | High | Long-lived AWS access key for Vercel in Terraform state; IAM policy has no per-tenant isolation condition. Data-residency role uses one constant `ExternalId` for all tenants | `infra/terraform/vercel_iam.tf`, `iam.tf` |
| O7 | Medium | Rate limiting applies only to `/api/v1/*`, fails open, and falls back to a per-instance in-memory map on serverless. Not applied to login, register, reset, webhooks, or collector. `@vercel/kv` is not in `package.json` | `src/lib/middleware/rate-limit.ts` |
| O8 | Medium | No CSP or other security headers for pages. Password reset URL (with token) is logged. Webhooks have no replay protection and different 401 messages enable enumeration | `next.config.js`, `vercel.json`, `reset-password/route.ts:46` |
| O9 | Medium | CI never fails on lint or `npm audit` (`|| true`). The deploy-notification step posts to the live app on every push. No LICENSE | `package.json`, `.github/workflows/ci.yml` |
| O10 | Low | Several dashboard pages (`deployments`, `incidents`, `services`) render hard-coded mock data. Billing, SSO, and native PagerDuty/GitHub clients are not implemented | `src/app/dashboard/*/data.ts` |

### 4.6 Quack (sched_ext scheduling)

What is real: `scheduler/bpf/main.bpf.c` is a coherent sched_ext scheduler (global vruntime-ordered queue; tasks in cgroups listed in the pinned `high_prio_cgroups` map accumulate vruntime 4x slower). sched_ext falls back to the default scheduler if the BPF scheduler stalls or errors, so the "safe failure mode" claim in `docs/demo-script.md` is accurate. The decision engine (`engine/`), its safety controller (cooldown, 10 changes/hour, stale-data safe mode, confidence threshold) and the local weighted scorer are real and readable. `scheduler/main.go` (an interactive CLI that picks a container and writes its cgroup inode into the pinned map) is the part that actually pins a pod.

| # | Sev | Finding | Where |
|---|---|---|---|
| Q1 | Critical (claim integrity) | **The AI loop never changes the scheduler.** `doWrite` only logs ("For hackathon: log the write operation"), `ClearPriority` only logs, and the cgroup validator's `Exists` always returns true. The README flow "Acts: updates the eBPF scheduler's priority map in < 1 second" and the benchmark table are therefore not produced by the Go service. The benchmark most plausibly comes from pinning a container with `scheduler/main.go`, which shows sched_ext prioritization works, not that the AI picks well. Verified. | `updater/updater.go`, `updater/cgroup.go` |
| Q2 | High | **The AI would target the wrong cgroup even if writes worked.** The service derives `CgroupID` from a hash of the pod UID (`podUIDToCgroupID`, "placeholder"). The kernel program matches `bpf_get_current_cgroup_id()`, the inode of the task's own (container-level) cgroup, and `scheduler/main.go` correctly stats `/sys/fs/cgroup/...` for the inode. The two ID spaces do not overlap. Verified. | `collector/kubernetes.go:146-161`, `scheduler/bpf/main.bpf.c` (`mus_stopping`) |
| Q3 | High | **No real scheduler metrics.** `bpfSchedulerReader.Read` returns empty maps, so the 30%-weight "dispatch latency" signal is always 0 and the score is driven by CPU, network, and request latency. The roadmap lists this as open item 18. Verified. | `collector/scheduler.go` |
| Q4 | High | **The scoring logic rewards the noisy neighbor.** `cpuScore = CPU% / 100` is added positively (weight 0.25), so a CPU-hungry batch job scores higher on that term than a starved latency-sensitive service. That is the opposite of the README's Redis-versus-ML example. Confidence comes from signal agreement, not measured benefit, and nothing checks afterwards that latency improved or reverts if it did not. | `engine/scorer_local.go`, `engine/engine.go` (`computeConfidence`) |
| Q5 | High | **Privileged, host-networked DaemonSets with mutable images.** `privileged: true`, `hostPID`, `hostNetwork`, tolerate-everything in `scx-mus-daemonset.yaml`, `:latest` images with `imagePullPolicy: Always`. A compromised image tag means root on every node and control of the CPU scheduler. The service only needs `CAP_BPF` to write one map. | `k8s/scx-mus-daemonset.yaml`, `manifests/quack-service.yaml` |
| Q6 | High | **The API listens unauthenticated on the node network.** `/decisions` on `:8080` has no auth and the pod uses `hostNetwork`. The MCP server's auth is optional (`required=false` skips it) and, when on, accepts any valid Splunk session token with no authorization check. | `api/server.go`, `mcp/auth.go` |
| Q7 | Medium | **Liveness and readiness probes hit `/health` on port 8080, which the API server does not serve** (only `/decisions`), so the pods would restart repeatedly. Verified by grep. | `manifests/quack-service.yaml`, `api/server.go` |
| Q8 | Medium | **Splunk dependency contradicts "local-first".** HEC over `http://`, HEC token in an env var, an `ngrok` tunnel, "HEC SSL disabled" and "Splunk admin password exposed in chat" listed as open issues, and AITK mode needs Splunk reachable from the cluster. The local scorer works without it, but the README leads with Splunk. | `splunk/hec.go`, `docs/ROADMAP.md` |
| Q9 | Medium | **Stale priorities persist.** `ClearPriority` is a no-op and map entries are only ever added (by the CLI). The map holds 100 entries and the engine selects one pod per cycle, so a decision flip must delete the previous entry or two pods end up at 4x weight. | `updater/updater.go`, `bpf/main.bpf.c` |
| Q10 | Medium | **Kernel availability.** sched_ext needs Linux 6.12+. Quack's own guide says AL2023 EKS nodes ship 6.1 and no managed Kubernetes offered 6.12 as of May 2026; the Packer AMI build was still failing in the roadmap. That limits the market to self-managed nodes or custom images. Re-check before relying on it. | `docs/kernel-6.12-ami-guide.md`, `docs/ROADMAP.md` |
| Q11 | Low | **Account details committed:** AWS account ID `340341089363`, IAM role ARN, and ECR URL appear in `manifests/`, `infra/main.tf`, `scripts/teardown.sh`, and docs. `error.txt` is a pasted terminal session with an AWS CLI profile name. The roadmap also notes `benchmark_cidr` defaults to `0.0.0.0/0`. | repo |
| Q12 | Low | **Licensing and provenance.** `LICENSE` is MIT, "Copyright (c) 2025 patos"; the Go module is `github.com/patos-ufscar/ai-splunk-scheduler-priority`; the README says the scheduler is "from original project". Confirm authorship and that the license allows your commercial plans. The README says "Hackathon 2026" and `main.go` says 2025. | `LICENSE`, `go.mod`, `README.md` |
| Q13 | Low | **No tests, no CI.** 0 `_test.go` files (the safety controller and scorer are obvious targets), no GitHub Actions, `go.mod` requires Go 1.26. `RunCycle` errors are discarded (`_ = err`). 5.9 MB of PDFs and PNGs are committed. | repo |

Worth keeping: the safety controller (cooldown, rate limit, stale-data safe mode) is the right pattern and a good prototype for the platform-wide Action Broker, and the MCP "explain this decision" tools are a strong UX idea for the incident view.

### 4.7 Prioritized fix list

**Before anyone installs this on a real cluster (week 0 to 2):**

1. Gateway authentication and authorization; derive operator identity from the token (X1).
2. Disable autonomous actions by default; add a stopgap guard in `executeRemediation` and eBeeControl's executor: dry-run on, skip kube-system and control-plane nodes, per-node cooldown, max one action per window, require the node or pod to exist (E1, B2).
3. Replace the mean-of-features score as an action trigger; use explicit rules or mark every decision `baseline` and require approval (E2).
4. Remove cluster-wide Secret grants from the eBeeControl and Tlapix charts (B3, T1). Use namespace-scoped Roles.
5. Fix the isolation selector and namespace in eBeeControl, and make failed or no-op isolation return an error (B1, B4, X6).
6. OllinAI: real collector tokens (signed or looked-up, bound to a tenant), hash-store webhook secrets, remove the public health details, close the `tenantId` join (O1, O2, O3, O5).
7. Fix Tlapix `--mode` and probes so the chart can start (T2), and Quack's `/health` probe (Q7).
8. Drop `SYS_ADMIN` and harden security contexts on every DaemonSet; do not ship privileged manifests for components that load no eBPF (X5).
9. Remove the committed `agent` binary, `terraform/miplan` and Quack's `error.txt`; add `.dockerignore` and LICENSE files (E6, B9, X8, Q11).
10. Quack: say in the README that actuation is not wired (Q1) until it is; bind the API to localhost or add auth (Q6); pin images and drop `privileged` for the service (Q5).
11. Add CI scanners (`govulncheck`, `cargo audit`/`deny`, `npm audit`, `trivy`, `helm lint`, `gitleaks`) as blocking checks (X7).

**Next (weeks 2 to 6):** mTLS between components (X3), Action Broker (2.3), redaction and data-handling policy for eBPF data (X9), ACME key handling and a real renewal path (T4), tenant-scope middleware for every OllinAI route (O4), image pinning and signing.

---

## 5. Product fit and strategy

### 5.1 What the README claims versus what a prospect will find

- **The comparison table has claims that are easy to disprove.** It lists "eBPF kernel observation" as absent for Datadog and Grafana. Datadog ships eBPF-based network and runtime security products, and Grafana ships eBPF-based tooling (Beyla). It also leaves out Cilium Tetragon, Pixie, Parca, and Coroot, which are the products closest to your eBPF layer, and cert-manager, which owns Kubernetes certificate renewal. A technical buyer who finds one wrong cell will discount the rest. Rebuild the table from current vendor docs and cite them.
- **"AI" and "autonomous" are the headline, and they are the weakest part of the code today** (section 1, item 3). That is both an honesty issue and a sales risk, since a security-minded buyer will read the code or ask for the model card.
- **Phase 5 is "the paid differentiator", and it is the one piece with no wired path** (`_ = engine`).

### 5.2 Buyer map

| Module | Likely buyer | Existing alternatives buyers already use |
|---|---|---|
| Earthworm (node health) | SRE / platform | node-problem-detector, Karpenter node repair, cloud-provider auto-repair, Datadog/Dynatrace anomaly detection |
| Tlapix (certificates) | Platform / security | cert-manager, Venafi, Keyfactor, AWS ACM, Sectigo, scanners (Qualys, Tenable) |
| eBeeControl (deception) | Security | Thinkst Canary, Acalvio, open-source Koney, Falco/Tetragon rules, cloud-native detection (GuardDuty, Wiz, Sysdig) |
| Quack (CPU scheduling) | Platform / performance engineering | CPU requests/limits and QoS classes, VPA, Karpenter bin-packing, cgroup tuning, the open-source `scx` schedulers |
| OllinAI (change risk, DORA) | Engineering leadership | Sleuth, LinearB, Faros, Cortex, Jellyfish, DX, Datadog DORA |

Five modules, four buyers, three budgets (security, infrastructure, engineering productivity). A single sales motion will not work across all of them. "Correlation across domains" is only valuable if a single person owns the incident across those domains, and in most organizations nobody does.

### 5.3 Hypotheses for a wedge (to test, not conclusions)

| Wedge | Why it could work | Risks |
|---|---|---|
| A. **Kubernetes credential and identity security** (Tlapix + eBeeControl, with Earthworm as a context signal) | One buyer (security/platform); credential exposure and certificate outages are both well-understood pain; honeytokens give a fast, low-false-positive detection story; fits "eBPF + autonomy" | Crowded (cloud security platforms). Tlapix's passive capture misses TLS 1.3 certs, so the discovery method needs a rethink (SSL-library uprobes, endpoint probing, or Secret and Ingress inventory). eBeeControl may overlap an open-source project |
| B. **Guardrailed autonomous remediation framework** (the Action Broker as the product, modules as signal sources) | Real gap: teams want auto-remediation but fear it. A policy-driven broker with approval, blast-radius limits, and audit is a coherent, demonstrable product | Hard to sell horizontally; needs a flagship signal to be credible; trust takes time |
| C. **Node-level health and performance** (Earthworm + Quack) | One infra buyer; kernel-level data is a differentiator vs API-level monitoring; Quack's benchmark (Redis P99 5-10 ms to 0.67 ms under CPU contention) is a striking, demoable result if it reproduces and is attributable to the scheduler | Needs kernel 6.12+ nodes that managed Kubernetes does not offer (Q10); the AI step is not wired (Q1) and the score favors busy pods (Q4); cloud node repair and Karpenter cover much of the health side |
| D. **Change intelligence** (OllinAI standalone) | Larger, established category; SaaS motion; product is furthest along in UI, tiers, and pricing doc | Crowded; eBPF supply-chain agent is the differentiator but is a prototype; unrelated to the cluster-agent platform |

Quack's strongest asset is the sched_ext result, and it is the module with the most standalone, measurable value. A cheap test before investing: reproduce the benchmark three times with and without the scheduler, with a fixed pinned pod and no AI, and publish the method. If the effect holds, Quack becomes a credible performance wedge for teams running their own node images.

My read: A is the most coherent with the existing code and gives the clearest first customer story, B is the strongest long-term product thesis, and D should be separated from the platform. This is a hypothesis from reading code and public categories, not market evidence. It needs discovery.

### 5.4 Validation plan (4 to 6 weeks, in parallel with the engineering work)

1. **Write the claim you want to test**, one sentence per wedge: "Platform teams at [segment] lose [N hours / $] per quarter to [problem]; they would [pay / pilot] for [outcome]."
2. **15 to 20 interviews** with platform, SRE, and security leads at companies running 20+ clusters or 200+ nodes. Ask about the last incident, the current tooling, who owned it, and what they tried to automate and why they stopped. Do not demo first.
3. **Observe-only design partners (3 to 5).** Install in observe mode on a non-production cluster. Deliver the weekly "what we would have done" report. Measure: findings that were real, findings they acted on, false-positive rate, and time to value.
4. **Decision rule.** Continue a wedge only if at least 2 partners ask to move from observe to approve mode, or would give a written pilot commitment. Otherwise drop it and take the next hypothesis.
5. **Willingness to pay.** Ask for a price anchor in interviews. The current per-node Pro tier ("correlation engine, managed AI models") has no evidence behind it, and the OllinAI draft ($299/$799/$2,499 per month) is a separate model.

### 5.5 Business model and licensing

- **Open-core boundary needs a decision.** The README says all modules are free and the correlation engine is paid. Pick the boundary before accepting outside contributions: LICENSE files (MIT, Apache-2.0, or BSL), a CLA or DCO, and which components are in which license. eBPF C programs that use GPL-only helpers must be GPL-compatible, which affects the packaging story.
- **OllinAI's SaaS pricing** conflicts with a per-node infrastructure model. Keep two price books or two brands.
- **Data residency and tenancy** are SaaS concerns in OllinAI. They do not apply to an in-cluster product that is air-gap friendly, which is TitanOps's claim. Do not blur the two.

---

## 6. Plan and next steps

### Phase 0: Truth and safety (week 0 to 2)
- Make the README match the code: language per module, "baseline rules" instead of ONNX, current status per module, and a rebuilt comparison table with sources.
- Security items 1 to 10 from section 4.6.
- Correct Quack's README so it separates what the scheduler does (measured) from what the AI loop does (not yet wired).
- Add `SECURITY.md`, LICENSE files, CODEOWNERS, and blocking CI scanners.

### Phase 1: One real vertical slice (week 2 to 8)
Recommended slice: **eBeeControl honeytoken → Tetragon event → correlation → Action Broker → NetworkPolicy isolation (approval mode) → audit → dashboard**, with Earthworm's node context as a second signal. It exercises every platform layer with the smallest set of real components.
- Wire `main.go`: subscribe the engine to kernel events, call `Ingest`, expose results in the gateway, set the K8s client, replace stub exporters with the real library (Prometheus first).
- Implement the Action Broker with modes, protected namespaces, rate limits, eviction, TTL, and audit.
- Make eBeeControl real: Go canonical, `client-go` isolation with the correct selector and namespace, honeytokens mounted and format-valid, Tetragon gRPC connected.
- Gateway auth (OIDC), operator identity from the token, SSE.
- Observe-only default, and the "what I would have done" report.
- End-to-end test on `kind` in CI, with Tetragon installed. `integration/registry.yaml` and the manifest idea in `docs/multi-repo-integration.md` can stay, but a kind-based test is the evidence that matters.

### Phase 2: Second and third module on the protocol (week 8 to 14)
- Publish the gRPC module protocol and Go/Rust SDKs.
- Tlapix: wire the daemon, fix the chart, choose the discovery method that works with TLS 1.3, persist storage, real ACME with key handling, narrow RBAC.
- Earthworm: make the eBPF loader load real programs, converge on one heartbeat schema, move remediation to the broker, delete the re-implemented module.
- Decide the OllinAI relationship: either implement the missing authenticated read endpoint plus webhook, or remove `modules/ollinai` from the platform.

### Phase 3: Product and go-to-market (starting week 4, continuing)
- Customer discovery and design partners (section 5.4).
- Decide the wedge based on evidence, then reduce the portfolio message to it.
- Grafana pack, Artifact Hub listing, and a demo video, after the slice works.

### Success criteria for the end of Phase 1
- A fresh `kind` cluster, `helm install titanops`, plays a honeytoken read, and produces an incident, a pending approval, an approved isolation that actually isolates a Deployment pod, an audit entry, and a Grafana panel. CI runs this on every merge.
- No component reports success for an action that did not happen.
- No unauthenticated mutating endpoint. No cluster-wide Secret grant.
- README claims each link to a test or doc that proves them.

---

## 7. Open questions for you

1. **Quack provenance:** the module path and license name `patos` (UFSCar). Which parts did you write, and which come from the original project? This matters for licensing.
2. **Quack benchmark:** was the 91,708 ops/s result produced by pinning with `scheduler/main.go` or by the AI service? The code suggests the former.
3. **Canonical module code:** are you comfortable making Go canonical for eBeeControl and keeping the TypeScript repo as a legacy/demo, or does the TS version have users I should not break?
4. **Autonomy stance:** is "fully autonomous by default" a hard product requirement, or can the default be observe, then approve, then auto?
5. **Open-source intent:** which components do you want open, and under which license?
6. **Who are the first customers or design partners you already have access to?** This decides the wedge faster than any analysis.

## 8. Method notes and limits

- Reviewed: README and `docs/` in `titanops`; Quack's engine, updater, collector, scorer, safety controller, API/MCP auth, BPF scheduler, CLI, manifests, roadmap and kernel docs; `cmd/titanops/main.go`; `shared/titanops-platform`; `shared/titanops-ai`; gateway; correlation (structure); dashboard (structure and polling); Helm chart layout; module code in `modules/*`; module repos' server, agent, executor, Helm, Terraform, CI, and auth code at the paths cited.
- Not done: running modules in a cluster, fuzzing, dependency CVE scanning for Rust, load or performance testing, review of Terraform beyond the cited resources, review of every OllinAI route and Lambda, eBPF verifier testing (no real program is loaded in Earthworm or Tlapix).
- The findings above marked "reported" come from code reading by sub-agents with spot-checks of the highest-severity items by me. Line numbers marked approximate in the underlying notes may be off by a few lines.
- Competitor statements in 5.1 and 5.2 are from general knowledge of those products, not from fresh research. Re-verify them against current vendor documentation before you publish anything.


---

## Appendix A. db-sensor-operator ("Lactifluus"): umbrella candidate

Repo: `github.com/mercadoalex/db-sensor-operator` (Apache-2.0, 66 commits, last commit 2026-12-03, Go 1.26, kubebuilder operator, ~13k lines of Go). I built it with Go 1.26 and ran its tests. All packages passed except `internal/controller`, whose Ginkgo suite fails in `BeforeSuite` before any spec runs (0 of 39). I did not confirm the cause; it most likely needs envtest control-plane binaries, which the sandbox does not have. The rest of the findings come from reading code and docs.

### A.1 What it is

A `DatabaseSensor` custom resource. The operator deploys a Debezium Server through the official Debezium Operator, derives insert/update/delete rates and lag from the change stream, and fans alerts out to Prometheus, Datadog, and a webhook. The newer layer is an opt-in read-only inspector Job that checks a PostgreSQL database (`wal_level`, tables, replication slot, retention) and writes the result into `status`, plus three explicit, deterministic policies (start-up mode, per-table backfill plan, WAL retention). The roadmap's current direction is "Kubernetes reacts to the behavior of the data": CDC senses a change, a policy decides if it is allowed, Kubernetes acts. None of the reaction is built.

### A.2 Engineering quality: the best of the seven

This repo already does several things the rest of the portfolio is missing. Treat it as the internal template.

- **Claims match the code.** The README carries a warning that it is not production ready, and `docs/overview/stakeholder-brief.md` separates what was measured (start-up time to first live change: 57 s with `initial`, 6 s with `no_data`, on a 100,086-row table, one run each, one kind cluster), what is built but untested end to end, and what is a market hypothesis. The roadmap states plainly that nobody outside the project has asked for the reaction feature.
- **Decisions are recorded:** 8 ADRs in `docs/adr`, a design doc, a research folder, and a competitive-landscape note.
- **Safe-by-design inspector.** The Job sets `AutomountServiceAccountToken: false`, `RunAsNonRoot`, read-only root filesystem, and drops all capabilities (`internal/inspection/job.go:159-174`). It never calls the Kubernetes API: it returns its result in the pod termination message and the operator is the only writer of `status`, so a compromised inspector pod cannot touch the cluster. Passwords are redacted from driver errors (`internal/snapshot/inspector.go:344`).
- **"The schema does not run ahead of its producer."** No API fields exist for features that are not built.
- **Supply chain hygiene:** GitHub Actions pinned by commit SHA, `permissions: {}` at top level, `persist-credentials: false`, a metrics endpoint behind authn/authz (`cmd/main.go:180`), and an optional NetworkPolicy.
- **It already has the trust ladder** (report, then brake, then act) that I recommended for the platform, reached independently: "today it reports, it does not block... blocking automatically is riskier than reporting."

### A.3 Security and quality findings

| # | Sev | Finding | Where |
|---|---|---|---|
| L1 | High | **The `/cdc` ingestion endpoint has no authentication and no body limit.** It shares port `:8080` with `/metrics` and the dashboard. `io.ReadAll(r.Body)` has no `MaxBytesReader`, and I found no auth or sender check in the handler. Anyone who can reach the pod can inject fake change events, which feed the derived metrics and alerts, or exhaust memory. The only NetworkPolicy in the chart covers the metrics port, not `:8080`. | `internal/events/consumer.go:114`, `internal/dashboard/dashboard.go:112-124`, `charts/.../network-policy/` |
| L2 | Medium | **The dashboard "gate" is an on/off switch, not authentication.** When enabled, `/dashboard` and `/api/events` are open to anyone who reaches the port. | `internal/dashboard/dashboard.go:66-85,137-160` |
| L3 | Medium | **Webhook sink URL is not validated.** No scheme, host, or private-address check (I found none in `internal/sink/webhook.go`). In a multi-tenant cluster, anyone allowed to create a `DatabaseSensor` can make the operator POST alert payloads to any address it can reach, including cluster-internal services. Same class for the Datadog base URL. | `internal/sink/sink.go:167-169`, `webhook.go` |
| L4 | Medium | **The manager ClusterRole can `get` Secrets cluster-wide.** It is needed to read the database password and sink keys, but if the controller does not restrict the Secret namespace to the sensor's own namespace, a user who can create a `DatabaseSensor` can use the operator to read Secrets elsewhere (confused deputy). I did not trace the controller's namespace handling; verify it, and consider a per-namespace Role. | `charts/.../rbac/manager-role.yaml`, `databasesensor_controller.go:101` |
| L5 | Low | **Inspector password is delivered as an env var from a Secret** (`DATABASE_password`). Acceptable, but a mounted file avoids exposure through `/proc` and crash dumps. `INSPECT_SSLMODE` empty means `prefer`, so an unencrypted connection is possible silently. Consider requiring `verify-full` unless explicitly opted out. | `cmd/inspector/main.go` |
| L6 | Low | **Repo hygiene.** About 27 MB of experiment output (73 `.gz`, 45 `.err` files) is tracked in `bench/experiments`. CI runs only lint: no tests, `govulncheck`, image build, or Helm lint. No `SECURITY.md`. The Go 1.26 requirement blocks contributors on older toolchains. | repo, `.github/workflows` |
| L7 | Low | **The operator is "not production ready" by its own statement, and the one product gap its own experiments found is open:** a slow consumer makes the replication slot retain WAL while the operator still reports `SlotHealthy` (roadmap, Tier 1). That is a data-loss/disk-full risk on the customer's database, not just a metrics bug. | `ROADMAP.md` |

### A.4 Does it belong under TitanOps?

**Short answer: not as a module. Keep it a sibling project, connect it through events, and borrow its practices.**

Reasons it does not fit as a module:
- **Different signal layer.** TitanOps signals come from the kernel and the node (eBPF). Lactifluus's signals come from the database's change stream. The content and order of a row change is something eBPF on the node cannot see, which is exactly why it is interesting, but it also means different expertise, different failure modes, and a different buyer (data platform, DBA, data engineering).
- **Different deployment shape.** It is a control-plane operator driven by a CR, not a node DaemonSet. It depends on the Debezium Operator and a database. It cannot be "one install" with the rest.
- **A seventh buyer persona in a portfolio that already has four or five.** Section 5 argues the portfolio's main risk is breadth. Adding a project in a new domain makes that worse before you have found a wedge.
- **Its own roadmap says its positioning is unvalidated**, and it is mid-pivot ("Kubernetes reacts to data behavior"). Folding it in now ties two unvalidated theses together.

Reasons it helps TitanOps anyway:
1. **Process template.** Adopt its practices portfolio-wide: a verification legend in every README (measured, built, hypothesis), ADRs, "schema does not run ahead of its producer", the single-writer status pattern, SHA-pinned Actions, hardened Jobs. This directly addresses the claim-versus-code gap in sections 1 and 4.
2. **Design validation for the Action Broker.** Its "report, then brake, then act, with the reason written to status" ladder and its deterministic-policies-not-ML stance are the same design I recommend for TitanOps (section 2.3). The `status`-with-reason pattern is a good model for audit entries.
3. **A signal source for correlation.** A forbidden value transition or a skipped sequence number in a database table is the kind of event that is meaningful next to a honeytoken read (eBeeControl) or a node degradation (Earthworm). It already has a webhook sink, so the cheapest integration is a webhook that emits a TitanOps event (module `lactifluus`, event types such as `data.policy_violation`, `data.slot_retention_risk`) into the ingest endpoint once that exists. No code merge needed.
4. **Possible shared wedge, if discovery points that way:** "policy decides, Kubernetes acts" is the same product thesis as wedge B (guardrailed autonomy) applied to data changes. If customer interviews show that platform teams want a single policy-and-approval layer across node, security, and data signals, Lactifluus becomes the data-signal provider for it. Until then, that is speculation.

### A.5 Recommendation

1. **Do not add it to the umbrella README or the Helm chart now.** Describe it, if at all, as "related project" with a link.
2. **Define the integration seam rather than the merge.** Add `lactifluus` to the module enum in `proto/` as a reserved value, and write down the webhook-to-event mapping (an hour of design, no code) so the option stays open.
3. **Fix L1 to L4 first** (auth and body limit on `/cdc`, webhook URL validation, secret-namespace check, port-wide NetworkPolicy). They are small, and they are the only issues here that matter before anyone else installs it.
4. **Ask the same discovery questions of it** (section 5.4). If three design partners want "data-change policy" more than "node or certificate automation", that is a stronger wedge than the current portfolio, and the decision about the umbrella should be revisited then.
5. **Focus.** Seven repos, one maintainer. The most valuable use of the next two months is to take one thing to a real user, whichever it is. This project's honest docs and tests make it the most likely to get there fastest on the engineering side; the market question is open for all of them.
