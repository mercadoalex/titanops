# TitanOps technical architecture

The target architecture as decided in the [ADRs](adr/) and the [decision log](decisions.md). It is a **target**:
each element carries its status today. The code is behind this picture, and [STATUS](STATUS.md) and the
[plan](plan-security-wiring-apis.md) say by how much.

Last reviewed: 2026-12-08.

TitanOps is one modular product. The `titanops` repo is the integrator (module kernel, correlation engine, gateway, agent channel, dashboard, exports). The modules live in their own repositories and can run alone, and the value is in how they work together. Vocabulary: [How to talk about TitanOps](README.md#how-to-talk-about-titanops).

**Legend.** In the context, container and AWS diagrams, a solid box is an element **we build**. A box with a dashed border is **planned** (not built
yet). A grey box is **third-party software** we run next to ours and talk to, never copy or link. The same marks appear in the
inventory in section 7.

---

## 1. System context

Who and what TitanOps talks to.

```mermaid
flowchart LR
  OP["Platform and security engineers"]
  AG["AI agents<br/>HolmesGPT, kagent, others"]
  subgraph TO["TitanOps"]
    CORE["TitanOps system<br/>core, node agents, actuators"]
  end
  K8S["Kubernetes API"]
  TET["Tetragon<br/>eBPF runtime events"]
  KON["Koney<br/>deception policies"]
  DB[("Customer databases<br/>PostgreSQL")]
  OBS["Customer observability tools<br/>Datadog, Dynatrace, Splunk,<br/>Prometheus, any OTLP"]
  SAAS["TitanOps SaaS<br/>on AWS, fleet view"]
  CICD["CI/CD and deployments"]

  OP -->|"dashboard, approvals"| CORE
  AG -->|"propose actions, read evidence"| CORE
  CORE -->|"scoped writes, by actuators only"| K8S
  TET -->|"events"| CORE
  CORE -->|"DeceptionPolicy resources"| KON
  KON -.->|"plants decoys"| K8S
  DB -->|"changes via Debezium"| CORE
  CORE -->|"CloudEvents, OTLP, Prometheus"| OBS
  CORE -.->|"signed events the customer chooses to send"| SAAS
  CICD -->|"deployment events"| SAAS

  classDef third fill:#eee,stroke:#888,color:#333
  classDef planned stroke-dasharray: 5 4
  class TET,KON,K8S,DB,OBS,CICD third
  class SAAS,AG planned
```

Notes:

- TitanOps is **Kubernetes-only** ([ADR 0002](adr/0002-kubernetes-scope.md)). It works without any vendor attached.
- Data stays in the cluster by default. The SaaS receives only what the customer sends.
- Koney is AGPL-3.0 software. We create its Kubernetes resources and read its results. We do not copy or import its code
  ([third-party code policy](third-party-code-policy.md)).

---

## 2. Containers in the cluster (target)

The topology of [ADR 0004](adr/0004-core-topology.md): a modular-monolith **core**, **node agents**, and **actuators split
by privilege**.

```mermaid
flowchart TB
  subgraph NODE["Every node: privileged for the kernel, no Kubernetes write access"]
    direction LR
    TET["Tetragon"]
    AEW["Earthworm agent"]
    ATL["Tlapix agent"]
    AQK["Quack agent"]
  end

  subgraph CORE["titanops-core: one Deployment, no node privilege, no write access to workloads"]
    direction TB
    ING["Event ingest<br/>gRPC + mTLS"]
    COR["Correlation"]
    POL["Policy and guards<br/>one shared implementation"]
    APR["Approval queue<br/>L3, expiry, identity"]
    API["API /v1 and dashboard"]
    MCP["MCP action server<br/>agents propose, never execute"]
    EXP["Exporters<br/>CloudEvents, OTLP, Prometheus"]
    ING --> COR --> POL --> APR
    APR --> API
    MCP --> POL
    COR --> EXP
  end

  PG[("PostgreSQL<br/>incidents, approvals,<br/>hash-chained audit")]

  subgraph ACT["Actuators: one ServiceAccount per action class, namespaced Roles"]
    direction LR
    A1["isolate-pod<br/>NetworkPolicy in target namespaces"]
    A2["cordon<br/>patch nodes"]
    A3["renew-certificate"]
  end

  CM["cert-manager<br/>CA issuer"]
  KON["Koney operator"]
  LAC["Lactifluus + Debezium"]
  K8S["Kubernetes API"]

  TET -->|"events"| ING
  AEW -->|"events"| ING
  ATL -->|"events"| ING
  AQK -->|"events"| ING
  LAC -->|"change events"| ING
  CORE --> PG
  APR -->|"signed action request"| ACT
  ACT -->|"result, undo handle"| PG
  ACT -->|"scoped writes"| K8S
  CM -.->|"issues short-lived certificates"| NODE
  CM -.->|"issues short-lived certificates"| CORE
  CM -.->|"issues short-lived certificates"| ACT
  CORE -->|"DeceptionPolicy"| KON

  classDef planned stroke-dasharray: 5 4
  classDef third fill:#eee,stroke:#888,color:#333
  class ING,APR,MCP,PG,A1,A2,A3 planned
  class TET,CM,KON third
```

What exists today is in section 7. Short version: the correlation engine, the gateway, the exporters and the guards exist as
libraries or partial code. **The ingest channel, the approval queue, PostgreSQL, the MCP action server and every actuator do not
exist yet.** A read-only MCP server exists (`cmd/titanops-mcp`, 🟡 built, [mcp-server](mcp-server.md)): it reads the gateway `/v1` API with a viewer token and cannot act. The diagram box "MCP action server" stays planned, because it is the part that proposes actions (F4).

---

## 3. Trust boundaries and agent identity

Decided in [ADR 0004](adr/0004-core-topology.md): gRPC with mutual TLS, certificates from cert-manager, identities shaped like SPIFFE IDs. The ingest endpoint and a reference Go client are built (🟡, branch `feat/f3-8-agent-channel`, not merged, not run in a cluster, off by default). The sibling module clients are not built. Details, limits and what is not proven: [agent-channel](agent-channel.md).

```mermaid
flowchart LR
  subgraph Z1["Zone 1: node, kernel access"]
    AG["Agent<br/>client certificate"]
  end
  subgraph Z2["Zone 2: core, no node privilege"]
    GW["Ingest endpoint<br/>verifies certificate,<br/>sets the module from the identity"]
    PL["Policy, approval"]
  end
  subgraph Z3["Zone 3: actuators, narrow write access"]
    AC["Actuator<br/>own ServiceAccount"]
  end
  subgraph Z4["Zone 4: Kubernetes API"]
    API["API server<br/>RBAC"]
  end
  CA["cert-manager CA<br/>one per installation"]
  H["Human approver<br/>OIDC or gateway token"]

  CA -.->|"24 h certificates, auto-renewed"| AG
  CA -.-> GW
  CA -.-> AC
  AG -->|"mTLS: event = untrusted input"| GW
  GW --> PL
  H -->|"approve or reject"| PL
  PL -->|"signed request, mTLS"| AC
  AC -->|"scoped Role"| API
```

### Identity

| Item | Rule |
|---|---|
| Issuer | cert-manager with a CA we control, one per installation. Certificates live about 24 hours and renew automatically |
| Identity in the certificate | A URI SAN of the form `spiffe://<trust-domain>/ns/<namespace>/sa/<serviceaccount>`. One ServiceAccount per agent kind, for example `earthworm-agent` |
| Module name | The core maps `ServiceAccount → module` from its own configuration. The module name is **never read from the event body** |
| Granularity today | One identity per module, shared by all of that module's pods |
| Upgrade path | Replace cert-manager with SPIRE. The format above is SPIRE's default for Kubernetes, so the core needs no change. Per-pod identity comes with it |
| What we do not depend on | A service mesh. If the customer has one, it can run underneath |

### Why events are untrusted input

Because the identity is shared per module, a stolen agent certificate lets an attacker send events as that module until the
certificate expires. So an event is **never a command**. For a disruptive action all of these must hold:

1. The context is `present` (not stale, not missing).
2. The guard allows it (mode, protected namespaces, cooldown, rate limit).
3. A person approved it (L3), and the approval has not expired.
4. For high-impact actions, a **second independent signal** corroborates it.
5. The actuator checks the guard again before acting.

### Authorization on each hop

| Hop | Who may call | Enforced by |
|---|---|---|
| Agent to core | An identity in the core's allowlist of agent ServiceAccounts | Certificate URI SAN |
| Human to API | `viewer` or `operator` role | OIDC or gateway token (viewer reads, operator approves) |
| Agent (AI) to MCP server | A registered agent identity. It may **propose**, never execute | Token or certificate, scope `propose` |
| Core to actuator | Only the core's identity, with a signed request that names the action, target and expiry | mTLS plus request signature |
| Actuator to Kubernetes | Only the verbs and namespaces of its Role | Kubernetes RBAC |

---

## 4. From event to action

The end-to-end flow the first wedge must demonstrate (see ebeecontrol `docs/WEDGE-E2E.md`).

```mermaid
sequenceDiagram
  autonumber
  participant D as Decoy (Koney) and Tetragon
  participant A as Node agent
  participant C as Core
  participant H as Approver
  participant X as Actuator isolate-pod
  participant K as Kubernetes API
  participant O as Customer tools

  D->>A: access to a decoy file
  A->>C: event over gRPC with mTLS
  C->>C: set module from the identity, validate, correlate
  C->>C: enrich context, apply guards
  alt context missing or stale, or guard refuses
    C-->>H: proposal withheld, shown as "needs a person"
  else allowed
    C->>H: proposal with evidence and impact preview
    alt approved before expiry
      H->>C: approve (identity recorded)
      C->>X: signed action request
      X->>X: check the guard again
      X->>K: create NetworkPolicy, label the pod
      X->>C: result and undo handle
    else rejected or expired
      C->>C: record "not executed"
    end
  end
  C->>O: signed CloudEvent and audit entry
  Note over C,O: a skipped or refused action is recorded as skipped, never as success
```

### Action lifecycle

```mermaid
stateDiagram-v2
  [*] --> proposed
  proposed --> approved: person approves
  proposed --> rejected: person rejects
  proposed --> expired: no answer before expiry
  approved --> executing: actuator starts
  executing --> succeeded: change applied
  executing --> skipped: guard refuses or target is gone
  executing --> failed: error after retries
  succeeded --> reverted: undo
  rejected --> [*]
  expired --> [*]
  skipped --> [*]
  failed --> [*]
  reverted --> [*]
```

Every transition is audited with the identity that caused it. Transitions are validated (for example `proposed` to
`executing` is not allowed). Approval and undo are **planned** (plan frente F4).

---

## 5. The SaaS on AWS (target)

From [ADR 0003](adr/0003-saas-on-aws-and-tech-alignment.md). Only what the customer chooses to send reaches it.

```mermaid
flowchart TB
  CUST["Customer clusters<br/>signed CloudEvents"]
  subgraph EDGE["Edge"]
    R53["Route 53 + ACM"]
    CF["CloudFront + WAF"]
  end
  subgraph AWS["AWS account: production"]
    subgraph EKS["EKS: Karpenter nodes, Cilium CNI"]
      ING["Ingest API (Go)"]
      WK["Workers (Go)"]
      UI["Web UI (React)"]
      API2["API (Go)"]
    end
    Q["SQS + EventBridge<br/>behind a queue interface"]
    PG[("Aurora PostgreSQL<br/>row-level security")]
    S3[("S3<br/>behind a storage interface")]
    KMS["KMS + Secrets Manager<br/>behind a key interface"]
  end
  GH["GitHub Actions<br/>OIDC, no stored keys"]
  ECR["ECR<br/>signed images"]

  CUST --> R53 --> CF --> ING
  CF --> UI
  UI --> API2
  ING --> Q --> WK
  WK --> PG
  API2 --> PG
  WK --> S3
  EKS --> KMS
  GH -->|"build, scan, sign"| ECR
  GH -->|"OpenTofu, helm upgrade"| EKS
  ECR --> EKS

  classDef planned stroke-dasharray: 5 4
  class ING,WK,UI,API2,Q,PG,S3,KMS,ECR planned
```

The "Cloud API" model: OpenTofu modules with a fixed interface per concept (network, cluster, database, queue, bucket, key,
identity), one implementation per cloud. AWS is the first. Services talk to a thin interface for queue, storage and keys. A
Kubernetes-native control plane (Crossplane) is deferred.

The in-cluster product does not depend on AWS.

---

## 6. Stack

| Use | Choice | Status |
|---|---|---|
| Backend, controllers, gateway, CLIs | Go | Decided |
| Web UI | TypeScript and React | Decided |
| Kernel-side eBPF | C, GPL-compatible license | Decided |
| eBPF userspace agents | Go (cilium/ebpf, bpf2go). Rust by exception | Decided |
| Scripts | Python and Bash | Decided |
| Infrastructure as code | OpenTofu | Decided |
| CI/CD | GitHub Actions, push-based delivery first | Decided |
| Cluster networking | Cilium | Decided (on EKS, standard mode: to verify) |
| Primary store | PostgreSQL | Proposed |
| Agent identity | cert-manager, SPIFFE-shaped identities | Decided |
| Event format | CloudEvents on a protobuf schema | Decided |
| Telemetry format | OTLP/HTTP and Prometheus | Decided |
| License | Apache-2.0 (kernel-side eBPF under GPL-compatible licenses) | Decided |

---

## 7. Component inventory

| Component | Role | Language | Deployed as | Identity and privilege | Status |
|---|---|---|---|---|---|
| titanops-core | Ingest, correlation, policy, approval, API, dashboard | Go | 1 Deployment (`<release>-titanops-gateway`; probes `/livez` and `/readyz`, 🟡 F3.4) | No node privilege, no workload write | 🟡 libraries and partial wiring. Ingest, approval, storage ⚪ |
| Gateway and dashboard | API and UI | Go, TypeScript and React | Part of the core | Bearer tokens, viewer and operator | 🟡 auth merged. Data is not wired |
| Correlation engine | Groups events into incidents | Go | In-process in the core (no Deployment of its own, no gRPC service: ADR 0004) | | 🟡 fed by the kernel emitter (F3.1), read by the gateway (F3.2). No real module emits yet |
| Exporters | OTLP, Splunk, Dynatrace, Datadog, signed CloudEvents webhook | Go | Library | Network policy on destinations | 🟡 real HTTP. Not run against real vendors. The binary still wires stubs |
| Source and Enricher interfaces | Read signals and context | Go | Library | | 🟡 Prometheus source. OTLP receiver ⚪ |
| Earthworm agent | Node health, eBPF probes | Go and C | DaemonSet | Host PID, capabilities | 🟡 simulated data. Ingest auth ⚪ |
| Tlapix agent | Certificate discovery and renewal | Rust | DaemonSet, central Deployment | BPF capabilities | 🟡 analysis built. Web UI auth ⚪ |
| Quack agent | Scheduler priorities | Go and C | DaemonSets | `privileged`, host PID and network | 🟡 and 🟢 benchmark by the author. Hardening ⚪ |
| eBeeControl | Classification, planning, response | TypeScript, Go port | Deployment | Namespaced Roles | 🟡 dry-run by default. Approval and undo ⚪ |
| Lactifluus and Debezium | Database change events | Go | Operator | Operator RBAC | 🟡 PostgreSQL only. No neutral event yet |
| Actuators | Execute one class of action each | Go | One Deployment each | Own ServiceAccount, namespaced Role | ⚪ none exist |
| MCP action server | Agents propose, people approve | Go | Part of the core | Scope `propose` | ⚪ |
| PostgreSQL | State and audit | | StatefulSet or managed | | ⚪ today everything is in memory |
| cert-manager | Issues agent certificates | | Third-party | | Third-party |
| Tetragon, Koney | Runtime events, decoys | | Third-party | | Third-party |

---

## 8. Interfaces

| Interface | Protocol | Auth | Status |
|---|---|---|---|
| Agent to core | gRPC streaming, mTLS, CloudEvents-compatible event | Certificate URI SAN | ⚪ |
| Core API | HTTP/JSON `/v1`, OpenAPI, `application/problem+json` | OIDC or gateway bearer | 🟡 unversioned `/api` today |
| MCP action server | MCP over HTTP | Agent identity, scope `propose` | ⚪ |
| Core to actuator | gRPC, mTLS, signed request | Core identity | ⚪ |
| Exports | CloudEvents (signed webhook), OTLP/HTTP, Prometheus | Standard Webhooks signature, vendor tokens | 🟡 |
| Koney | Kubernetes resources (`DeceptionPolicy`) | Kubernetes RBAC | ⚪ |
| Tetragon | gRPC (unix socket or authenticated TCP) | Local socket | ⚪ real client |
| OllinAI | HTTPS, API key | | ⚠️ broken: the routes titanops calls do not exist |

---

## 9. Data

| Data | Where | Integrity | Retention |
|---|---|---|---|
| Incidents, actions, approvals | PostgreSQL | State machine validates transitions | To decide |
| Audit log | PostgreSQL, hash-chained | Chain of hashes, exportable, verifiable | To decide. Never edited |
| Events in flight | In memory, then the exporter buffer | Bounded buffer | Minutes |
| Event payloads | Redacted before leaving the cluster | | To decide (privacy review) |

Today all of this is in memory and lost on restart.

---

## 10. Security controls

| Threat | Control | Status |
|---|---|---|
| Stolen agent certificate sends fake events | Short lifetime, events are not commands, corroboration, rate limits | ⚪ |
| Compromised core | No node privilege, no workload write access. Actuators separate | 🟡 chart RBAC done. Actuators ⚪ |
| Excess permission in the chart | `scripts/check-chart-rbac.sh` fails CI | 🟢 |
| False positive isolates a pod | Dry-run default, approval, expiry, undo, one pod only | 🟡 dry-run and single pod. Approval and undo ⚪ |
| Forged outbound destination (SSRF) | Network policy: https only, no metadata or private addresses, no redirects | 🟡 |
| Tampered audit | Hash-chained, durable | ⚪ |
| Third-party code with the wrong license | Policy, CI license scan | 🟡 policy. Scan ⚪ |
| Supply chain | Pinned actions, SBOM, signed images, vulnerability scan | ⚪ mostly |

The production gate in the [plan](plan-security-wiring-apis.md#1-puerta-de-producción) lists the 18 requirements that must hold before
anything is called production.
