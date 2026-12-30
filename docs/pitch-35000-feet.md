# TitanOps at 35,000 Feet

This document aligns strategy and prepares the investor pitch. It is the English version of
[pitch-35000-pies.md](pitch-35000-pies.md) (Spanish). Keep the two in sync.

Status labels follow [STATUS.md](STATUS.md): 🟢 Measured · 🟡 Built · ⚪ Planned.
Anything about the market or the business is marked **Hypothesis**. None of it has been validated yet.

Last reviewed: 2026-12-08.

---

## 1. The idea in one sentence

> Observability platforms tell you **what** happened, and with AI sometimes **why**, using the telemetry they already collected.
> TitanOps sees the causes that telemetry does not see (kernel, certificates, scheduler, access to decoys, deployment changes) and **acts with safeguards and auditable evidence**, on top of any observability backend.

TitanOps is **one modular product**, not a catalogue of projects. The `titanops` repo is the integrator and does real work (module kernel, correlation engine, gateway `/v1` with authentication, mTLS agent channel, dashboard, exports). The modules (Tlapix, Quack, Earthworm, eBeeControl, OllinAI, db-sensor-operator) are developed in their own repositories and can run alone, but they complement each other: the added value is in the combination. Today most of that combined value is ⚪ Planned or 🟡 Built and not yet measured.

Three pillars:

| Pillar | What it means | Status today |
|---|---|---|
| **1. Signals nobody else sees** | eBPF and change data give causes with evidence, not only statistical correlation | 🟡 Most sensors exist as code. 🟢 Only Quack's scheduler has a measurement (reported by its author) |
| **2. Safe action** | Observe by default, approve before acting, audit everything, "skipped" is never reported as success | 🟡 Guardrails and observe/enforce modes are built in titanops and eBeeControl. The real autonomous executor is still ⚪ |
| **3. Neutral and local** | Works on top of Dynatrace, Datadog, Splunk, Prometheus or others. Data stays in the cluster | 🟡 Interfaces and exporters are built. ⚪ None has been tested against a real vendor |

### Scope: Kubernetes

TitanOps is **Kubernetes-only**. It is built, tested and supported for Kubernetes clusters, and that is
the specialty. Other runtimes (plain VMs, ECS, Nomad, serverless) are out of scope. The details, the
support matrix and the open decisions are in [ADR 0002](adr/0002-kubernetes-scope.md) (Proposed).

---

## 2. The view from 35,000 feet

```mermaid
flowchart LR
  subgraph IN["INPUTS"]
    direction TB
    K8S["Kubernetes API<br/>nodes, pods, leases, events"]
    KRN["Kernel (eBPF)<br/>heartbeats, TLS, scheduler"]
    TET["Tetragon<br/>file and process access"]
    CICD["CI/CD and deployments<br/>change webhooks, incidents"]
    DB["Databases<br/>CDC changes (Lactifluus)"]
    VEN["Existing telemetry<br/>Prometheus, Dynatrace, Datadog, Splunk"]
  end

  subgraph MOD["MODULES (each in its own repo)"]
    direction TB
    EW["🪱 Earthworm<br/>cluster health"]
    TL["🦡 Tlapix<br/>certificate lifecycle"]
    EB["🐝 eBeeControl<br/>deception and threat detection"]
    QK["🦆 Quack<br/>CPU scheduling"]
    OL["🔮 OllinAI<br/>change intelligence"]
  end

  subgraph PLAT["PLATFORM (titanops)"]
    direction TB
    BUS["Neutral events<br/>CloudEvents / protobuf"]
    COR["Correlation<br/>groups signals into incidents"]
    ENR["Enrichment<br/>criticality, owner, data quality"]
    DEC["Decision<br/>rules today, local models later"]
    GRD["Guardrails and approval<br/>observe, enforce, audit"]
    GW["Gateway + Dashboard<br/>in the cluster, authenticated"]
  end

  subgraph OUT["OUTPUTS"]
    direction TB
    ACT["Actions in the cluster<br/>isolate pod, cordon, renew cert, prioritize CPU"]
    EXP["Export<br/>OTLP, Prometheus, signed webhook,<br/>Datadog, Splunk, Dynatrace"]
    HUM["People<br/>approvals, forensic reports,<br/>multi-cluster view (OllinAI, later)"]
  end

  K8S --> EW
  KRN --> EW
  KRN --> TL
  KRN --> QK
  TET --> EB
  CICD --> OL
  DB -.->|"event integration"| BUS
  VEN -->|"Source"| ENR

  EW --> BUS
  TL --> BUS
  EB --> BUS
  QK --> BUS
  OL --> BUS

  BUS --> COR --> DEC --> GRD
  ENR --> DEC
  COR --> GW
  GRD --> GW

  GRD -->|"only if allowed"| ACT
  GRD --> EXP
  GW --> HUM
  COR --> EXP
```

How to read it:

- **Left:** the inputs. Some already belong to the customer (telemetry), others are ours (eBPF, Tetragon, changes).
- **Center:** each module is independent and publishes events with a common schema. The platform correlates them, enriches them, decides, and passes everything through the guardrails.
- **Right:** an action never leaves the model directly. It passes through the guardrails (observe by default, approval, limits, audit). The exporters carry the same data to the tools the customer already uses.

---

## 3. What each piece does

| Piece | Function | Inputs | Outputs | Status today |
|---|---|---|---|---|
| 🪱 **Earthworm** (health) | Detects sick nodes or components before they fail and proposes remediation | K8s leases and heartbeats, eBPF probes | Anomalies, cordon or restart proposals | 🟡 Runs on simulated data. The eBPF probes (C) exist but are not loaded. Remediation is built with guardrails (observe by default) but does not work inside the platform binary |
| 🦡 **Tlapix** (certificates) | Discovers certificates, including "shadow" ones nobody manages, predicts expiry and renews | TLS handshakes (eBPF), K8s inventory | Expiry alerts, ACME renewal | 🟡 Rules and rule-based prediction with tests. ⚪ Full ACME renewal, a wired daemon, inventory. Cannot see TLS 1.3 certificates (they are encrypted) |
| 🐝 **eBeeControl** (threats) | Plants decoys (honeytokens) and reacts when someone touches them | Tetragon events, pod context | Classification, response plan, forensic report | 🟡 Classifier and planner with tests. It isolates the correct pod and does not act by default. ⚪ Live Tetragon stream (simulated today), mounting decoys where Tetragon watches |
| 🦆 **Quack** (performance) | Shares CPU between containers with an in-kernel scheduler (sched_ext) by priority | Contention metrics, priorities | Per-cgroup priorities | 🟢 Priority improvement under contention, reported by the author on EKS with a custom kernel (Linux 6.12+). ⚪ The AI decision does not reach the scheduler yet |
| 🔮 **OllinAI** (changes) | Scores the risk of each deployment, measures DORA, correlates changes with incidents | CI/CD and incident webhooks | Risk per change, metrics, team view | 🟡 Ingestion and scoring built (web app on AWS). Under review: HMAC authentication of the collector and secret encryption (PR #7). ⚪ Platform adapter, native PagerDuty/GitHub, SSO |
| 🗄️ **Lactifluus** (databases) | Observes database changes (CDC) and alerts on anomalies | Debezium events | Metrics, alerts, dashboard | 🟡 Sibling project, not part of the platform. Its endpoints now require authentication (PR #34) |
| ⚙️ **Platform** | Module contract, correlation, enrichment, guardrails, gateway, export | Module events and external sources | Incidents, allowed actions, exported data | 🟡 Contract, correlation (⚪ not fed yet), authenticated gateway, exporters with real HTTP, signatures, Source/Enricher interfaces. ⚪ Action executor, NATS bus, ONNX models |

---

## 4. An end-to-end case

The case that best shows the differentiator: an access to a decoy becomes an incident with context, a proposed action and a human approval.

```mermaid
sequenceDiagram
  autonumber
  participant Atk as Process in a pod
  participant Tet as Tetragon (eBPF)
  participant EB as eBeeControl
  participant ENR as Enrichment
  participant OL as OllinAI
  participant G as Guardrails and approval
  participant P as Person (dashboard)
  participant K as Cluster
  participant X as Customer tools

  Atk->>Tet: reads the decoy secret
  Tet->>EB: decoy access event
  EB->>ENR: which pod is it, how critical?
  ENR-->>EB: context (present, stale or missing)
  EB->>OL: was there a recent deployment of that service?
  OL-->>EB: change and associated risk
  EB->>G: proposes isolating the pod (with evidence)
  alt context missing or stale
    G-->>P: action withheld, a person decides
  else context present and enforce mode
    G->>P: asks for approval
    P->>G: approves
    G->>K: applies a NetworkPolicy to the correct pod
  end
  G->>X: signed event (CloudEvents) + audit record
  Note over G,X: if the action is skipped, the record says "skipped", never "success"
```

What makes it different from "yet another detector with AI":

- An access to a decoy is a **high-precision** signal: no legitimate user should touch it. It is not a statistical anomaly that has to be tuned to cut noise.
- The proposal carries **evidence** (what was touched, by whom, what changed before), not only a score.
- The action goes through **guardrails**. If context is missing, nothing is done.
- The output reaches the customer's tools in a standard, signed format.

---

## 5. Strategy: where to compete and where not

### The market is saturated here

- Observability suites with AI for root cause on the telemetry they already collect.
- Incident assistants and "AI SRE" tools that read logs and metrics.
- Open-source Kubernetes remediation and runbook tools.

**We should not compete there with "one more AI RCA".** Every large vendor has more data, more distribution and more budget.

### Where there is room (Hypothesis)

| Space | Why it is defensible | What must be proven |
|---|---|---|
| **Causes telemetry does not see** (kernel, TLS, scheduler, changes, decoys) | Vendors feed on metrics, logs and traces. eBPF and change data are a different source | That customers suffer incidents whose cause was in these sources, and that we detect them earlier |
| **Trust in action** (guardrails, approval, audit, evidence) | What slows adoption of AI remediation is fear that it will break something. Safety becomes the product | That platform and security teams pay to be able to turn on automatic action with control |
| **Neutrality and local data** | Customers with several tools, or with data restrictions, do not want another silo | That integrating with their stack is easier than replacing it |

### Where to start (the wedge): my recommendation

A pitch with five modules sounds scattered. Investors will ask for **one wedge**: a product with a clear buyer, value in days and a measurable proof.

| Option | Buyer | In favor | Against |
|---|---|---|---|
| **A. Deception + safe isolation** (eBeeControl) | Security and platform | Signal with almost no false positives, does not depend on third-party telemetry, clear differentiator | The real Tetragon stream, decoy mounting and a proof on a real cluster are missing. It must avoid competing with runtime security already installed |
| **B. Shadow certificates** (Tlapix) | Platform and infrastructure | Measurable pain: expiries cause outages. Inventory of certificates nobody manages is a differentiator | Full ACME and a wired daemon are missing. It cannot see TLS 1.3. Well-known certificate management tools exist |
| **C. Change → cause → action** (OllinAI + one sensor) | Engineering and SRE | Fits the root-cause story: most incidents start with a change | The most crowded space (DORA metrics, deployment risk) |

**Recommendation:** present the platform as the vision and lead with **A** as the wedge, with **B** as the second product. Reason: A is where the difference from the market is easiest to demonstrate and measure (zero noise, safe action). C is used as context that enriches A, not as the headline.

This is a recommendation to decide together, not a validated conclusion. It must be checked against customer interviews before committing. **Decision (2026-12-08): the project owner chose A.** The plan is in the eBeeControl repository (`docs/WEDGE-E2E.md`).

---

## 6. Proposed positioning

```mermaid
quadrantChart
  title Proposed positioning (illustrative, not measured)
  x-axis "Observes only" --> "Acts with control"
  y-axis "Tied to one vendor" --> "Neutral and local"
  quadrant-1 "Where we want to be"
  quadrant-2 "Neutral but passive"
  quadrant-3 "Observe-only silo"
  quadrant-4 "Acts, but tied"
  "Observability suites with AI": [0.25, 0.2]
  "AI incident assistants": [0.35, 0.3]
  "Open-source K8s remediation": [0.7, 0.6]
  "Runtime security": [0.45, 0.55]
  "TitanOps (target)": [0.85, 0.85]
```

TitanOps' position is the **target**, not the current state: today the autonomous executor is ⚪ and the exporters have not been tested against real vendors.

---

## 7. Business model (Hypothesis)

| Layer | What it includes | Buyer |
|---|---|---|
| Open core | Modules and the event schema. Drives adoption and trust | Engineers |
| Paid platform | Approvals, exportable audit, advanced guardrails, multi-cluster interface | Platform, security |
| Enterprise | SSO, fine-grained RBAC, compliance, support | Regulated companies |

- Price per cluster or per node. Not validated yet.
- **Pending decision:** licenses are inconsistent today (the README says MIT, the titanops repository has no LICENSE, and Quack carries a non-standard license text). This must be resolved before talking to investors.

---

## 8. What an investor will ask

| Question | Honest answer today |
|---|---|
| Does it work on a real cluster? | Almost nothing has been tested end to end. Quack has a measurement reported by its author. The rest is built with unit tests |
| What is the wedge? | Proposed and chosen: deception and safe isolation; shadow certificates next. It still has to be validated with customers |
| Why doesn't Datadog or Dynatrace do it? | They work on the telemetry they collect and are tied to their platform. Our bet is a different source of signals and neutrality. It is a hypothesis and must be demonstrated |
| How safe is it to let it act? | It is the central point: observe by default, approval, limits and audit, with mutation tests on the guardrails. The real executor and a test on a cluster are missing |
| What is the moat? | Our own kernel and change data, the trust layer for acting, and neutrality. None is proven as a moat |
| Team and focus? | Five modules and a sibling project with a small team is a risk of scatter. The wedge mitigates it |
| Success metrics? | Time to first finding (install and see value), false-positive rate, share of approved actions, MTTR reduction in pilots |

---

## 9. Suggested deck structure (12 slides)

1. **Problem:** more telemetry, same incidents. The causes live outside what is measured.
2. **Why now:** eBPF maturing, sched_ext in the kernel, AI that proposes but is not trusted to act.
3. **Solution:** see what telemetry does not see, act with control.
4. **The 35,000-foot diagram** (section 2).
5. **Demo:** the case in section 4.
6. **Differentiator:** the three pillars.
7. **Market and competition:** where we do not compete and where we do.
8. **Wedge and first product.**
9. **Business model.**
10. **Honest status and evidence:** the 🟢🟡⚪ table.
11. **90-day plan:** one end-to-end proof on a real cluster, 10 to 15 interviews, one pilot.
12. **The ask.**

---

## 10. 90-day plan (proposal)

| Weeks | Goal | What can be shown |
|---|---|---|
| 1 to 4 | The wedge end to end on a test cluster: decoy → incident → approval → NetworkPolicy → signed event | A video and a reproducible document. Moves eBeeControl from 🟡 to 🟢 for that segment |
| 1 to 6 | 10 to 15 interviews with platform and security teams | What pain they pay for, who they buy from, what holds them back |
| 4 to 8 | Close the pending security gaps (OllinAI PR #7, rotate the exposed token, licenses) | Signed-off checklist |
| 6 to 12 | One pilot with a customer or partner | First metrics: time to first finding, false positives |

---

## Sources in this repository

[STATUS.md](STATUS.md) · [product-review-2026-12.md](product-review-2026-12.md) · [safety-defaults.md](safety-defaults.md) · [gateway-auth.md](gateway-auth.md) · [adr/0001-vendor-neutral-integration.md](adr/0001-vendor-neutral-integration.md) · [adr/0002-kubernetes-scope.md](adr/0002-kubernetes-scope.md) · [export-sinks.md](export-sinks.md) · [sources-and-enrichers.md](sources-and-enrichers.md)
