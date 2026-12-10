# Decision log

One place to see what has been decided, what is only proposed, and what is still open. Each row points to the document that
holds the reasoning. The ADRs hold the options and trade-offs. This page is the index.

**Status words.** *Decided*: the project owner chose it. *Agreed in principle*: the direction is chosen, the details are
still to be reviewed. *Proposed*: written up, not yet chosen. *Open*: a question without an answer yet.

Owner: Alejandro Mercado Peña. Last updated: 2026-12-09. Dates are when the decision was made, in the conversation or the PR.

---

## Product and strategy

| ID | Decision | Status | Why, in one line | Where |
|---|---|---|---|---|
| P1 | Keep the repositories separate. titanops integrates. No new monorepo | Decided | Modules have their own lifecycles and owners | [multi-repo integration](multi-repo-integration.md) |
| P2 | Kubernetes only. Other runtimes are out of scope | Decided | A single support matrix and test matrix. The specialty | [ADR 0002](adr/0002-kubernetes-scope.md) |
| P3 | Dashboards run in the cluster first. The hosted app is a later fleet view | Decided | Data stays with the customer. The gateway already has auth and roles | [ADR 0001](adr/0001-vendor-neutral-integration.md) |
| P4 | Do not compete on AI root-cause analysis | Decided | Datadog, Dynatrace, Komodor, Metoro and open-source agents already do. The aim is not to win that market | [strategy](strategy-positioning.md) |
| P5 | Differentiate by the combination: high-precision signals (decoys, kernel, data changes), correlated, with human-approved response, open source (Apache-2.0), neutral | Agreed in principle | No single item is unique. The combination and its delivery might be | [strategy §9](strategy-positioning.md) |
| P6 | Position as the safe-action layer. Autonomy ladder L0 to L4 | Proposed | Investigation is crowded. Governing the action is less so (unverified for some open-source agents) | [strategy §4](strategy-positioning.md) |
| P7 | Pair A (safe hands for AI agents) as identity, pair B (decoys for the agent era) as the first demo, pair C (data changes) as a two-week exploration. Pair D later | Decided (2026-12-08) | Plays a small table well. Complements agent frameworks | [strategy §14](strategy-positioning.md) |
| P8 | One main wedge plus one time-boxed exploration. Main: deception and safe response (eBeeControl), which is pair B. Exploration: data changes (Lactifluus), which is pair C. Later: AI workloads | Decided (2026-12-08) | A small team cannot split evenly | [strategy §10](strategy-positioning.md) |
| P9 | eBeeControl builds on Koney and Tetragon and integrates with Koney only through its Kubernetes resources | Decided (2026-12-09) | Saves M2. AGPL rules out copying or importing. Pair B uses Koney, Tetragon and eBeeControl. `WEDGE-E2E.md` now has M2 as "apply a Koney DeceptionPolicy" (ebeecontrol PR #4) | [strategy §13](strategy-positioning.md) |

## Architecture

| ID | Decision | Status | Why, in one line | Where |
|---|---|---|---|---|
| A1 | Vendor-neutral integration: OTLP/HTTP and Prometheus for telemetry, CloudEvents for findings and actions, a signed webhook as the fallback. Sink, Source and Enricher interfaces | Decided | Works on any backend. Different jobs need different formats | [ADR 0001](adr/0001-vendor-neutral-integration.md) |
| A2 | Core topology: modular monolith core, node agents, actuators split by privilege. Built in stages. No separate correlation service, no NATS at first | Decided | Separates the privilege to observe from the privilege to act | [ADR 0004](adr/0004-core-topology.md) |
| A3 | Agent to core channel: gRPC streaming with mutual TLS | Decided | Authenticated, versioned, typed | [ADR 0004](adr/0004-core-topology.md) |
| A4 | Agent identity: cert-manager CA, SPIFFE-shaped identities (`spiffe://<trust-domain>/ns/<ns>/sa/<sa>`), one identity per module first, SPIRE later. Agent events are untrusted input. High-impact actions need a second independent signal | Decided | No new control plane. The format makes SPIRE a drop-in later | [ADR 0004](adr/0004-core-topology.md), [architecture §3](architecture.md) |
| A5 | The event contract comes before the wiring | Decided | Four event definitions diverge today | [plan F2](plan-security-wiring-apis.md) |
| A6 | Contract details: protobuf as the source with generated code, CloudEvents envelope, five severity levels, module validated against a registry, confidence 0 to 100, UUID v7 | Proposed. Built (🟡): schema, validation, v7 incident ids and confidence 0 to 100 on `events.Incident` (A18). Not yet the only schema in use, so H1 is not met | Details to review in the contract work | [plan F2](plan-security-wiring-apis.md) |
| A12 | Event contract v1 (F2.1): no free-form payload, only bounded evidence records. Event ids accept UUID v4 or v7 until emitters migrate (incident ids are v7 only, A18). `trust_level` records what the core knows about the sender, and content is always untrusted. Time window defaults: 5 min ahead, 1 h old (starting values, set properly in F3.8). Secret screening on keys and values is a safety net, not a guarantee | Proposed (built in PR for F2.1, 🟡) | A 64 KB byte payload cannot be screened or bounded. v7 for events needs converted emitters (F2.3). The generator exists (`NewUUIDv7`) | [f2-contract-plan](f2-contract-plan.md), `shared/titanops-events` |
| A13 | Event contract v1 follow-ups (2026-12-09). (1) Format characters (Unicode Cf) stay rejected in every text field and identifier, which also rejects ZWJ emoji sequences, ZWNJ in Persian and Indic text, and LRM and RLM. Allowing them only in `summary` and attribute values was considered and not chosen. (2) Ingest uses `ApplyIdentity` and then `CheckWire`. `CheckWire` rejects `trust_level` `internal`. `ApplyIdentity` replaces `source.module` and `source.instance` from the channel identity for authenticated senders. (3) The key screen accepts LLM usage counters (`prompt_tokens`, `total_tokens`, `tokens_used`, `token_budget`) and `token_id`, and rejects `creds`, `sshkey`, `jwt` and `secret_*` keys, but accepts `secretary` | Decided | (1) Safe by default: the screen cannot be bypassed by an invisible character, and the field is English diagnostic text. Operators who need non-Latin text in events get a clear `control_characters` error, and the rule can be relaxed later without a schema change. Relaxing it would have to be per field and never for identifiers, with bidi overrides and isolates still rejected. (2) A forged `internal` or another pod's name must not pass. (3) Ollinai will send token counts; a credential-looking key still fails closed | [shared/titanops-events README](../shared/titanops-events/README.md), [f2-contract-plan](f2-contract-plan.md) |
| A7 | Wire the platform and fix the APIs | Decided | The flow is not connected today | [plan F3](plan-security-wiring-apis.md), [review](architecture-review-2026-12.md) |
| A8 | API standard: `/v1`, `application/problem+json`, cursor pagination, `Idempotency-Key`, OpenAPI as the source | Agreed in principle | Details in the plan. Written out as a proposal in F2.4a (A14 to A16) | [plan F2](plan-security-wiring-apis.md), [api-standard](api-standard.md) |
| A14 | API error model: `application/problem+json` (RFC 9457) with a stable machine-readable `code`, a `request_id`, optional field `errors`, and no secrets or internals in any message | Proposed (provisional, owner accepted as provisional 2026-12-10) | Clients match on `code`. Implemented provisionally in F2.4b PR 4b-1 (🟡, not run on a cluster). Today the gateway returns plain text and one override error leaks an internal string | [api-standard §5](api-standard.md#5-error-model) |
| A15 | API pagination and shape: opaque signed cursor, `page_size` 1 to 200, collections as `{items, next_cursor}`, no total count, closed sort fields, unknown query parameters rejected | Proposed (provisional, owner accepted as provisional 2026-12-10) | Collections are append-heavy. The `{items}` envelope is built in 4b-1. Cursor pagination, `page_size`, `Idempotency-Key` and `If-Match` are built in 4b-2 (🟡, in memory, not run on a cluster; the cursor key is a Secret). A bare array cannot grow a field later | [api-standard §6](api-standard.md#6-pagination-filtering-sorting) |
| A16 | API authorization: per-route scopes named `resource:permission`, mapped from the two roles today. No scope executes an action. Propose and approve are separate scopes and one identity cannot hold both | Proposed (provisional, owner accepted as provisional 2026-12-10) | The owner wants granular control. Per-route scopes are enforced in 4b-1, mapped from the two roles ([gateway-auth](gateway-auth.md)). 4b-3 audits denied writes, checks at start that no role holds propose and approve (preventive only, tokens carry no scopes) and adds the `RateLimit-*` headers (🟡, not run on a cluster). The route table should not change when OIDC or finer roles arrive | [api-standard §9](api-standard.md#9-authorization-scopes) |
| A17 | Export pipeline and kernel bus move to `events.Event` (F2.2, 2026-12-09). `export.Event` stays only as a deprecated edge shape for the in-repo modules until F2.3, with `export.FromLegacy` and `export.ToLegacy` in `shared/titanops-export`. The conversion sets `trust_level` internal, validates with `events.Check`, and drops what fails. The CloudEvents `data` shape changes under the same `type` string and no old-shape format is kept. The old rule (a breaking change to `data` publishes `.v2`) is waived on purpose: the type was never consumed by a real receiver and F2.2 is pre-release, so a `.v2` type would only add a second name to maintain. After the first real receiver exists the rule applies again. `ValidModules` and `ValidSeverities` are removed: the registry is `events.DefaultModules` | Decided (built, 🟡) | One schema, one module registry. Wire input must never use the converter: it goes through `ApplyIdentity` and `CheckWire`. The CloudEvents format was never run against a real receiver, so a compatibility mode costs more than it protects | [export-sinks](export-sinks.md), [f2-2-event-inventory](f2-2-event-inventory.md) |
| A18 | Incidents and the gateway edge (F2.2, 2026-12-09). `events.Incident` is a Go domain type, not a proto message: it maps to an ordinary event of type `correlation.incident.detected` (module `correlation`, trust `internal`) with one `incident` evidence item and at most 15 `event_ref` links (an event holds 16 items). `events_total` keeps the true count when links are cut. Incident ids are UUID v7 from `events.NewUUIDv7` (stdlib only), replacing `inc-<UnixNano>`; v4 is rejected for incidents. Confidence is an integer 0 to 100. The legacy `Payload` becomes `legacy_payload` evidence (lossy, see A17). Wire input goes through `events.ApplyIdentity` then `events.CheckWire` (`correlation.IngestWire`, `IngestCloudEvent`); core input through `events.Check`. An incident whose group has fewer than 2 distinct modules with `channel_authenticated` or `internal` events is kept and scored but runs no automatic action. The score used for that decision is computed over the trusted events only, so an unauthenticated event cannot lift a group over the threshold. The gateway store keeps `events.Incident` and rejects one that fails `CheckIncident`; `gateway.FromIncident` builds the unchanged REST JSON. REST action and audit `confidence` stays a float 0 to 1 and incident `confidence` an integer 0 to 100: the mismatch is recorded, not fixed, because it would change the REST contract and the dashboard (F2.4b) | Decided (built, 🟡) | An anonymous claim of a module name must not be able to start an action. The REST contract changes only with the `/v1` work. H1 stays **not met** while `export.Event` is built by the in-repo modules, the REST action and audit shapes remain and the sibling repos are not converted | [f2-contract-plan](f2-contract-plan.md), [f2-2-event-inventory](f2-2-event-inventory.md), [threat-model](threat-model.md) |
| A19 | Sibling module emitters (F2.3). Each module repo converts its own output to `events.Event` with an opt-in emitter. Default mode is `disabled`. Environment names are the same in all four repos: `TITANOPS_EVENTS_MODE`, `TITANOPS_EVENTS_URL`, `TITANOPS_EVENTS_TOKEN_FILE`. `trust_level` is always `unauthenticated` and an emitter refuses `internal`. The event type prefix is the module name with hyphens replaced by underscores (`db_sensor_operator.alert.fired`), while `source.module` stays `db-sensor-operator` as in the registry. tlapix ports the validation to Rust instead of calling the Go module. Measurements stay strings with the unit in the key name (no typed field added to v1) | Decided (built, 🟡) | A module must not send anything until the operator opts in, and the receiver must not trust a sender that nothing authenticates yet (F3.8). Not pushed, not run end to end | [f2-contract-plan](f2-contract-plan.md) |
| A9 | Hexagonal architecture for the domain core only (correlation, guards, approval). A thin repository layer for CRUD | Proposed | Avoids over-engineering | [review §3](architecture-review-2026-12.md) |
| A10 | Persistence: PostgreSQL as the primary store, with a hash-chained audit log | Proposed | Runs in the customer's cluster too. Needed for durability | [ADR 0003](adr/0003-saas-on-aws-and-tech-alignment.md), [plan F3.6](plan-security-wiring-apis.md) |
| A11 | Action control: human approval (L3), expiry, undo and one shared guard implementation before any enforced production use | Decided | A false positive must not isolate a pod unseen | [plan F4](plan-security-wiring-apis.md), [strategy §12](strategy-positioning.md) |

## SaaS and platform stack

| ID | Decision | Status | Why, in one line | Where |
|---|---|---|---|---|
| S1 | The SaaS runs on AWS first. Azure and Google Cloud only when a customer asks | Decided | One cloud, one security story | [ADR 0003](adr/0003-saas-on-aws-and-tech-alignment.md) |
| S2 | Move off Vercel | Decided | Two clouds per request, long-lived keys, harder for AWS-centric customers | [ADR 0003](adr/0003-saas-on-aws-and-tech-alignment.md), [migration plan](saas-aws-migration-plan.md) |
| S3 | "Cloud API" is a concept, applied as three layers: OpenTofu modules with a fixed interface, ports for queue/storage/keys, and a Kubernetes control plane deferred | Decided | A later cloud move touches modules and a few adapters | [ADR 0003](adr/0003-saas-on-aws-and-tech-alignment.md) |
| S4 | Compute: standard EKS with Karpenter and Cilium. ECS Fargate if the team is small and new to Kubernetes | Proposed | Cilium is the chosen CNI, and EKS Auto Mode may not allow it (to verify) | [ADR 0003](adr/0003-saas-on-aws-and-tech-alignment.md) |
| S5 | Languages: Go for backend and agents, TypeScript and React for the UI, C for kernel eBPF, Python and Bash for scripts. Rust by documented exception | Decided | One policy instead of per-repo choices | [ADR 0003](adr/0003-saas-on-aws-and-tech-alignment.md) |
| S6 | Infrastructure as code: OpenTofu | Decided | HashiCorp Terraform is under the BSL. OpenTofu reads the same HCL | [ADR 0003](adr/0003-saas-on-aws-and-tech-alignment.md) |
| S7 | CI/CD: GitHub Actions, with push-based delivery first. A GitOps controller later if needed | Decided | Fewer components first | [ADR 0003](adr/0003-saas-on-aws-and-tech-alignment.md) |
| S8 | No long-lived cloud keys. OIDC from CI, IAM roles for workloads, KMS envelope encryption | Decided | Closes the Vercel and IAM-user exposure | [ADR 0003](adr/0003-saas-on-aws-and-tech-alignment.md) |
| S9 | OllinAI: disable `rules`, `bundles`, `predictions`, `residency`. Protect `gates/deploy` with session, tenant, schema and server-side scoring. After PR #7 | Decided | They return fixed data and skip tenant checks | [plan §4](plan-security-wiring-apis.md) |

## Licensing and third-party code

| ID | Decision | Status | Why, in one line | Where |
|---|---|---|---|---|
| L1 | License: Apache-2.0. Copyright holder: Alejandro Mercado Peña (for now) | Decided | Open source, permissive | LICENSE, NOTICE |
| L2 | Kernel-side eBPF keeps a GPL-compatible license (the kernel requires it). Userspace is Apache-2.0 | Decided | Same arrangement as Tetragon | [policy](third-party-code-policy.md) |
| L3 | Third-party code policy: no copying or importing AGPL or GPL-3.0 code. Talk to such programs as separate programs | Decided | Keeps our code Apache-2.0 | [policy](third-party-code-policy.md) |
| L4 | Quack is not relicensed for now. It keeps its MIT notice (team "patos") and its GPL-2.0 BPF scheduler. New code may be Apache-2.0 | Proposed | Provenance is not fully known | [strategy](strategy-positioning.md), quack `NOTICE` pending |
| L5 | ebeecontrol from MIT to Apache-2.0 | Open | The owner appears to be the sole author. Needs confirmation | |
| L6 | OllinAI: open source or part of the hosted product | Open | README says MIT with no LICENSE file | |

## Security

| ID | Decision | Status | Why, in one line | Where |
|---|---|---|---|---|
| X1 | Nothing is called production until the production gate (18 requirements) passes | Decided | "We cannot go to production without being covered" | [plan §1](plan-security-wiring-apis.md) |
| X2 | Chart RBAC is least privilege. No shared ClusterRole. A CI check enforces it | Decided and done | The earlier chart undid the standalone fixes | [chart RBAC](chart-rbac.md) |
| X3 | Fine-grained controls everywhere: authentication and least privilege for Earthworm, Quack and Tlapix | Decided. In progress: authentication merged in Earthworm (#7, #8), Quack (#3) and Tlapix (#3). Quack privileges, image digests and TLS are not done | Several endpoints accept unauthenticated writes | [plan F1.5 to F1.8](plan-security-wiring-apis.md) |
| X4 | Safe by default: observe or dry-run, enforce opt-in, "skipped" is never "success" | Decided | | [safety defaults](safety-defaults.md) |
| X5 | A threat model exists before any production claim | Decided. v0.1 written 2026-12-09, awaiting review | Six trust boundaries proposed in the document (the plan did not list them). Not independently reviewed | [threat model](threat-model.md), [plan F1.11](plan-security-wiring-apis.md) |
| X6 | Threat model boundaries B1 to B6 are accepted (2026-12-09). AI stays a cross-cutting section until the MCP action server or the first LLM-based classifier is merged. That PR promotes it to boundary B7 "AI agents and models" with a full STRIDE table | Decided | A full STRIDE table today would describe components that do not exist and look stronger than the system is | [threat model](threat-model.md) (Q1, sections 8 and 9) |

## Open questions

| Question | Blocks | Recommendation |
|---|---|---|
| Is Cilium allowed on EKS Auto Mode? | Cluster build | Check the AWS docs or a test cluster. Standard EKS if not |
| Who wrote Quack's scheduler and service code, and where did SCX_MUS come from? | Quack licensing | Answer from the owner and the "patos" team |
| Is OpenShift supported? arm64? | Support matrix | Decide with the first customer |
| ~~Does the Koney integration replace milestone M2 of the wedge plan?~~ | The wedge plan | **Answered (2026-12-09):** yes. `WEDGE-E2E.md` is edited (ebeecontrol PR #4) |
| Which authentication provider for the SaaS? | SSO work | Needs its own ADR |
| Team size and Kubernetes experience for operating the SaaS | EKS versus ECS Fargate | Owner input |
| What do the AI agents do, and what price model? | Positioning | Owner input |
| Which tool for license scanning and SBOM in CI? | F1.12 | go-licenses, cargo-deny, syft |
| Data privacy: what leaves the cluster and what is redacted | The SaaS design | Privacy review |
