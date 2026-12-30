# Platform Integration Plan: TitanOps

## Vision

We don't compete with observability platforms. We add autonomous capabilities that plug into whatever stack people already use. The more integrations, the better.

**Name:** TitanOps - Autonomous AiOps modules for Kubernetes

**Position:** "Your observability stack tells you what's wrong. TitanOps fixes it."

---

## The Modules

TitanOps is one modular product. The modules below are developed in their own repositories, can run alone, and complement each other; the core in the `titanops` repo integrates them.

| Module | Domain | What It Does | Tech |
|--------|--------|-------------|------|
| **Earthworm** | Health | K8s cluster heartbeat monitoring via eBPF | Go · cilium/ebpf · ONNX |
| **Tlapix** | Security/Compliance | Autonomous TLS certificate lifecycle guardian | Rust · Aya · ONNX Runtime |
| **eBeeControl** | Threat Detection | Autonomous deception engine (honeytokens) | Go · Tetragon · titanops-ai |
| **Quack** | Performance | AI-powered container CPU scheduling | Go · sched_ext · ONNX |
| **OllinAI** | Change Intelligence | Deployment risk scoring, DORA metrics, verification | Go (planned) |

All four share the same architecture pattern:

```
eBPF (kernel observation) → AI (analysis/decision) → Autonomous Action
```

---

## Integration Strategy

We are NOT building:
- A metrics database (use VictoriaMetrics/Prometheus)
- A log aggregator (use Loki/Elastic)
- A tracing backend (use Tempo/Jaeger)
- A dashboard engine (use Grafana)
- An alerting system (use Alertmanager/PagerDuty)

We ARE building:
- Autonomous eBPF-powered capabilities that generate insights
- AI that makes decisions without humans
- Actions that execute at kernel speed
- A correlation layer that connects signals from several domains

---

## Target Integrations

| Backend | How We Integrate | Status |
|---------|-----------------|--------|
| Prometheus / VictoriaMetrics | `/metrics` endpoint (Prometheus exposition format) | Tlapix ✅, Earthworm ✅, eBeeControl ❌, Quack ❌ |
| Grafana | Pre-built dashboard JSON + optional plugin | Planned |
| Grafana Cloud | Remote write | Planned |
| Datadog | OTLP export | Tlapix ✅ |
| Splunk | HEC export | Quack ✅ |
| Dynatrace | API push | eBeeControl ✅ |
| PagerDuty / OpsGenie | Webhook alerts | Tlapix ✅ |
| Slack / Teams | Webhook alerts | Tlapix ✅ |
| Elastic / OpenSearch | OTLP or Filebeat | Planned |
| OpenTelemetry Collector | OTLP native | Tlapix ✅ |

---

## Phase 1: Make Each Module Independently Installable (2-3 weeks)

**Goal:** Anyone can `helm install` one module and get value in 5 minutes.

| Task | What | Why |
|------|------|-----|
| 1.1 | Each project has a working Helm chart | One command install |
| 1.2 | Each project exports Prometheus metrics at `/metrics` | Works with any stack |
| 1.3 | Each project ships a Grafana dashboard JSON | Instant visibility |
| 1.4 | Each project has a 3-minute demo video | People don't read, they watch |
| 1.5 | Each project has a `values.yaml` that works with zero config | Reduce friction to zero |

### Current Status

| Module | Helm Chart | Prometheus | Grafana Dashboard | Demo Video |
|--------|-----------|-----------|-------------------|-----------|
| Tlapix | ✅ | ✅ | ❌ | ❌ |
| Earthworm | ✅ (deploy/helm) | ✅ | ❌ | ❌ |
| eBeeControl | ✅ | ❌ (Dynatrace only) | ❌ | ❌ |
| Quack | ❌ (K8s manifests) | ❌ (Splunk HEC only) | ❌ | ❌ |

### Priority Fixes

1. **eBeeControl**: Add Prometheus metrics exporter alongside Dynatrace
2. **Quack**: Add Prometheus metrics exporter alongside Splunk HEC
3. **Quack**: Create proper Helm chart (currently raw manifests)
4. **All**: Create Grafana dashboard JSON files

---

## Phase 2: Unified Helm Chart + Shared Identity (1-2 weeks)

**Goal:** One chart installs all four modules (each toggleable).

```bash
helm install titanops titanops/titanops \
  --set tlapix.enabled=true \
  --set earthworm.enabled=true \
  --set ebeecontrol.enabled=false \
  --set quack.enabled=false
```

| Task | What |
|------|------|
| 2.1 | Create umbrella Helm chart that depends on the four sub-charts |
| 2.2 | Shared ServiceAccount + RBAC (one ClusterRole for all modules) |
| 2.3 | Shared ConfigMap for common settings (cluster name, OTLP endpoint) |
| 2.4 | One DaemonSet that loads all eBPF programs (instead of four) |
| 2.5 | Landing page / documentation site |

### Umbrella Chart Structure

```
helm/titanops/
├── Chart.yaml                    # Umbrella chart
├── values.yaml                   # Global + per-module config
├── charts/
│   ├── tlapix/                   # Sub-chart (from tlapix repo)
│   ├── earthworm/                # Sub-chart (from earthworm repo)
│   ├── ebeecontrol/              # Sub-chart (from ebeecontrol repo)
│   └── quack/                    # Sub-chart (from quack repo)
└── templates/
    ├── shared-rbac.yaml          # Unified RBAC
    ├── shared-configmap.yaml     # Common config
    └── correlation-service.yaml  # Phase 5 component
```

---

## Phase 3: Grafana Dashboard Pack (1 week)

**Goal:** Import or install dashboards that show all modules.

| Dashboard | Key Panels |
|-----------|-----------|
| **Overview** | Module health, events/sec, active alerts, AI decisions |
| **Certificates (Tlapix)** | Cert inventory, expiry timeline, shadow certs, anomalies |
| **Heartbeat (Earthworm)** | Node cardiogram, anomaly heatmap, prediction timeline |
| **Deception (eBeeControl)** | Honeytoken map, access events, threat classification |
| **Scheduling (Quack)** | Priority decisions, latency impact, model confidence |
| **Correlation** | Cross-module events on shared timeline |

### Distribution Options

1. Grafana dashboard JSON files in each repo's `grafana/` directory
2. Grafana plugin (more polished, discoverable in marketplace)
3. Published to Grafana.com dashboard library (free, searchable)

---

## Phase 4: Integration Adapters (2-3 weeks)

**Goal:** Work with whatever backend the customer already has.

Each module gets a unified export configuration:

```yaml
# In Helm values.yaml
export:
  prometheus:
    enabled: true
    port: 9090
  otlp:
    enabled: false
    endpoint: ""
  splunk:
    enabled: false
    hecUrl: ""
    hecToken: ""
  dynatrace:
    enabled: false
    apiUrl: ""
    apiToken: ""
  webhooks:
    - endpoint: "https://hooks.slack.com/..."
      events: ["critical", "high"]
```

The key: every module supports every backend. Customer picks what they have.

---

## Phase 5: Correlation Engine (3-4 weeks)

**Goal:** Connect signals across modules automatically. This is the paid differentiator.

### How It Works

```
Earthworm: "Node X heartbeat degraded"         (t=0)
Tlapix:    "Shadow cert appeared on Node X"     (t=+30s)
eBeeControl: "Honeytoken accessed from pod Y"   (t=+45s)
Quack:     "Pod Y consuming 95% CPU"            (t=+60s)

Correlation Engine:
  → Match by node_name="X" within 2-minute window
  → Generate: "Possible crypto-miner on Node X (confidence: 92%)"
  → Auto-action: Isolate pod Y, alert operator, forensic report
```

### Components

| Component | What |
|-----------|------|
| Shared event schema | All modules emit events with `node`, `pod`, `namespace`, `timestamp`, `severity`, `module` |
| Event bus | NATS deployed in-cluster via Helm (lightweight, no external dependency) |
| Correlation rules | "If A + B + C within N minutes → correlated incident" |
| AI layer | Model trained on correlated incidents to predict attack chains |
| Output | Correlated alerts with full narrative, sent to configured backends |

### Event Bus Decision: NATS (In-Cluster via Helm)

**Choice:** NATS deployed as a pod inside the EKS cluster, managed by the umbrella Helm chart.

**Why NATS:**
- Single binary, ~15MB RAM footprint - minimal resource overhead
- Pub/sub model fits the pattern: modules publish, correlation engine subscribes
- No external dependencies (no Zookeeper, no disk for basic mode)
- Built-in clustering for HA
- JetStream available if we need persistence/replay later
- No Terraform needed - it's a Kubernetes workload, not AWS infrastructure

**Why NOT a managed service (MSK, SQS, etc.):**
- The correlation engine processes events in real-time within a 2-minute window
- No long-term durability needed - missed events mean a missed correlation, not data loss
- Keeps the platform self-contained (works in air-gapped environments)
- Zero AWS cost for the event bus layer
- Simpler operations (no cross-service IAM, no VPC endpoints)

**Migration path:** If scale or compliance demands it later, swap NATS for Amazon MSK (Kafka) - the event schema (protobuf) and publish/subscribe pattern remain the same. Only the transport layer changes.

**Deployment (superseded):** this plan described `templates/event-bus-deployment.yaml` toggled by `eventBus.enabled`. Both are gone: the correlation engine runs inside the platform process and the chart ships no event bus (ADR 0004). Kept as a historical plan.

### Why This Is the Moat

Each capability has open-source or commercial alternatives (see the README comparison, with sources). The bet is the combination: correlated high-precision signals, a human-approved response, Apache-2.0 licensing and vendor neutrality. That is a design goal, not a shipped result (see [STATUS](STATUS.md)).

---

## Phase 6: Go-to-Market

| Channel | Action | Timeline |
|---------|--------|----------|
| GitHub | All repos public, good READMEs, stars campaign | Now |
| Artifact Hub | Publish Helm charts (K8s community discovers them) | Phase 2 |
| Grafana Marketplace | Publish dashboard pack | Phase 3 |
| Blog posts | One per module + one platform overview | Phase 3-4 |
| Conference CFPs | KubeCon, eBPF Summit, GrafanaCon, Splunk .conf | Phase 4 |
| YouTube | 3-min demo per module + 10-min platform overview | Phase 3 |
| Hacker News | 47-day certificate mandate angle (Tlapix) | Phase 1 |
| CNCF Landscape | Apply for listing under Observability → AIOps | Phase 4 |
| Product Hunt | Launch the unified platform | Phase 5 |

---

## Business Model

| Tier | What | Price |
|------|------|-------|
| **Open Source** | All four modules, Helm charts, Grafana dashboards | Free |
| **Pro** | Correlation engine, managed AI models, priority support | $X/node/month |
| **Enterprise** | Custom integrations, SLA, dedicated support, training | Contact |

The open source modules drive adoption. The correlation engine drives revenue.

---

## Timeline Summary

| Phase | Duration | Outcome |
|-------|----------|---------|
| 1. Individual modules ready | 2-3 weeks | Each module installable and demo-able |
| 2. Unified chart | 1-2 weeks | One `helm install` for everything |
| 3. Grafana dashboards | 1 week | Visual proof of value |
| 4. Integration adapters | 2-3 weeks | Works with any backend |
| 5. Correlation engine | 3-4 weeks | The paid differentiator |
| 6. Go-to-market | Ongoing | Visibility and adoption |

**Total to MVP platform: ~10 weeks.**

---

## Architecture Decision: Monorepo with Module/Kernel Contract

All backend modules now live in the `titanops/` monorepo under `modules/`. Each module implements the `platform.Module` interface and is managed by the `RuntimeKernel`. External repos (tlapix, quack) may still exist independently but the canonical platform implementation lives here.

### What Lives Where

| Location | What | Why |
|----------|------|-----|
| `modules/earthworm/` | Heartbeat monitoring | Platform module, uses shared libs |
| `modules/ebeecontrol/` | Deception engine | Platform module, uses shared libs |
| `modules/ollinai/` | Deployment verification | Platform module, uses shared libs |
| `shared/titanops-platform/` | Module/Kernel contract | Defines how modules integrate |
| `shared/titanops-ai/` | AI inference | Shared by all modules |
| `shared/titanops-k8s/` | K8s client | Shared by all modules |
| `shared/titanops-export/` | Multi-backend export | Shared by all modules |
| `shared/titanops-config/` | Config loading | Shared by all modules |
| `cmd/titanops/` | Entry point | Creates kernel, registers modules, starts platform |
| External: `tlapix/` | Rust eBPF probes | Different language, integrated via Helm + export |

### Key Rules

1. **Shared libraries NEVER import modules** - dependency flows one way only
2. **Every module implements `platform.Module`** - unified lifecycle management
3. **Modules communicate only via the event bus** - never import each other
4. **One `go build ./...` compiles everything** - verified in CI
5. **go.work ties all modules together** - workspace-level build coherence

---

## Key Principle

> "We don't replace your observability stack. We add a safe-action layer next to it."

The customer keeps Grafana, keeps Prometheus, keeps their alerts. They add our modules and their cluster gains, as the modules mature, autonomous certificate management, deception-based threat detection, AI scheduling, and heartbeat monitoring - all feeding into the tools they already trust.

---

## AI/ML Strategy: Local-First, Cloud-Optional

### The Problem Today

Each module uses a different AI approach, creating vendor lock-in and inconsistency:

| Module | Current AI/ML | Dependency |
|--------|--------------|-----------|
| Tlapix | ONNX Runtime (local) | None (correct approach) |
| eBeeControl | titanops-ai (local ONNX + optional cloud) | None (rewritten in Go) |
| Quack | Splunk AITK | Requires Splunk |
| Earthworm | ONNX via titanops-ai | None |

Four modules, three different AI strategies, two vendor lock-ins. That's not a platform.

### The Unified Architecture

TitanOps needs a single AI layer with a pluggable backend:

```
┌─────────────────────────────────────────────────────────────┐
│                    TitanOps AI Layer                          │
│                                                              │
│  ┌─────────────────────────────────────────────────────┐    │
│  │              AI Provider Interface                    │    │
│  │                                                      │    │
│  │  train(data) → model                                 │    │
│  │  predict(features) → score                           │    │
│  │  explain(decision) → reasoning                       │    │
│  └──────────┬──────────┬──────────┬──────────┬─────────┘    │
│             │          │          │          │               │
│        ┌────┴───┐ ┌────┴───┐ ┌────┴───┐ ┌───┴────┐         │
│        │ Local  │ │ Gemini │ │Bedrock │ │ Splunk │         │
│        │ (ONNX) │ │(Google)│ │ (AWS)  │ │ (AITK) │         │
│        └────────┘ └────────┘ └────────┘ └────────┘         │
│                                                              │
│  Default: Local ONNX (free, private, no dependency)          │
│  Optional: Cloud providers for enhanced capabilities         │
└─────────────────────────────────────────────────────────────┘
```

### The Three Tiers

| Tier | What | Cost | When to Use |
|------|------|------|-------------|
| **Tier 1: Local ONNX** | Isolation Forest, XGBoost, simple models | $0 | Default. Always works. No internet needed. |
| **Tier 2: Cloud ML** | Vertex AI, Bedrock, SageMaker | $$$ | When customer wants better models, has budget |
| **Tier 3: LLM** | Gemini, Claude, GPT | $$$$ | Explanation generation, incident reports, natural language queries |

### What Runs Where

| Function | Where It Runs | Why |
|----------|--------------|-----|
| Inference (scoring, prediction) | Always local | Latency-sensitive, must work offline |
| Decision making | Always local | Can't depend on cloud availability for actions |
| Action execution | Always local (BPF maps) | Kernel-speed, no network round-trip |
| Model training | Cloud (optional) | Offline, not in hot path, benefits from scale |
| Explanation generation | Cloud (optional) | Nice-to-have, not critical path |
| Complex reasoning/correlation | Local default, cloud optional | Latency matters for correlation |

### Module Migration Plan

| Module | Today | TitanOps Unified |
|--------|-------|-----------------|
| Tlapix | ONNX (local) | ✅ Keep as-is. This is the reference implementation. |
| eBeeControl | Gemini (required) | Refactor: Local rules + ONNX default, Gemini optional for explanations |
| Quack | Splunk AITK (required) | Refactor: Local scoring default, Splunk AITK optional for training |
| Earthworm | Rules only | Add: Local ONNX anomaly model (same as Tlapix approach) |

### Unified Configuration

```yaml
# titanops-values.yaml
ai:
  # Default provider (works offline, free, no vendor dependency)
  provider: local
  local:
    modelPath: /opt/titanops/models/
    # Each module has its own model file:
    # tlapix-anomaly.onnx
    # earthworm-anomaly.onnx
    # ebeecontrol-threat.onnx
    # quack-priority.onnx

  # Optional: Cloud provider for enhanced capabilities
  # Uncomment ONE of the following:

  # cloud:
  #   provider: gemini
  #   gemini:
  #     apiKey: ""
  #     model: "gemini-2.0-flash"
  #
  #   provider: bedrock
  #   bedrock:
  #     region: "us-east-1"
  #     modelId: "anthropic.claude-3-haiku"
  #
  #   provider: vertex
  #   vertex:
  #     project: "my-project"
  #     location: "us-central1"
  #
  #   provider: sagemaker
  #   sagemaker:
  #     region: "us-east-1"
  #     endpointName: "titanops-model"
  #
  #   provider: splunk
  #   splunk:
  #     searchUrl: "https://splunk:8089"
  #     modelName: "titanops_model"

  # What cloud is used for (never the hot path)
  cloudUsage:
    training: true          # Retrain models in the cloud
    explanations: true      # Generate human-readable explanations
    correlation: false      # Keep correlation local (latency-sensitive)
```

### Key Principles

1. **Local-first**: The product works out of the box with zero cloud dependencies. Install via Helm, it runs.
2. **Cloud-optional**: Customers who want better models, explanations, or training pipelines can plug in their preferred cloud AI.
3. **Vendor-neutral**: We don't pick the cloud for them. Gemini, Bedrock, Vertex, SageMaker, Splunk AITK - all supported.
4. **Hot path is always local**: Inference, decisions, and actions never depend on network calls. Cloud is only for offline training and optional enrichment.
5. **Graceful degradation**: If cloud is configured but unavailable, fall back to local models (same pattern Tlapix already implements).

### Why This Matters Strategically

- **No vendor lock-in for customers**: They choose their cloud. Or no cloud at all.
- **No vendor lock-in for us**: We're not dependent on Google, AWS, or Splunk for our core product to work.
- **Enterprise-friendly**: Large companies already have Bedrock/Vertex/SageMaker. They want TitanOps to use THEIR cloud AI, not bring its own.
- **Startup-friendly**: Small teams with no cloud budget get the full product for free (local ONNX).
- **Air-gap compatible**: Government, defense, regulated industries can run TitanOps without any internet connectivity.

### The Tlapix Model as Reference

Tlapix already implements this correctly:
- Local ONNX Runtime for inference ($0, no dependency)
- Rule-based fallback when model unavailable
- AI backend gated behind a feature flag
- Model trained offline, deployed as a file

This pattern scales to all four modules. Tlapix is the blueprint.

---

## UI Strategy: Product First, Integrations Second

### Priority Order

| Priority | What | Why |
|----------|------|-----|
| **1** | TitanOps React Dashboard | The product. Works standalone. Shows decisions, actions, reasoning. |
| **2** | Integration exports (Prometheus, OTLP, webhooks) | Data flows out to whatever they have. |
| **3** | Intelligence injection into existing platforms | Push AI reasoning INTO their Grafana/Datadog/Splunk - not just metrics. |

### Why Our Own Dashboard First

The TitanOps dashboard shows what no integration can:
- Autonomous decision chain (observation → analysis → action)
- Cross-module correlation timeline
- AI confidence scores and reasoning
- Human override controls
- "Why did TitanOps do X?" explainability

Grafana shows time-series charts. Datadog shows metrics. Our dashboard shows **decisions and actions** - that's the product.

### What the Dashboard Is NOT

- NOT a metrics dashboard (use Grafana/Datadog for that)
- NOT a log viewer (use Loki/Elastic for that)
- NOT a replacement for existing tools

### What the Dashboard IS

A **command center for autonomous operations**:
- Module health status (all four at a glance)
- Recent autonomous actions with reasoning
- Cross-module correlation timeline
- AI predictions and confidence
- Human override / approval controls
- Audit trail for compliance

### Integration as Intelligence Injection

Priority 3 isn't "push metrics to Grafana." It's "push INTELLIGENCE to their tools":

| Platform | What We Push | Value Added |
|----------|-------------|-------------|
| Grafana | Annotations on their panels showing AI decisions | "At 14:32, TitanOps renewed this cert because..." |
| Datadog | Custom events with full reasoning chain | Rich context no other data source provides |
| Splunk | Saved searches powered by our model outputs | AI-driven alerts, not just threshold alerts |
| PagerDuty | Rich alerts with decision chain + confidence | Responders know WHY before they look |

We're not sending numbers. We're sending **decisions with explanations** that no other data source can generate.


---

## Language Strategy: Consolidation ✅ COMPLETED

### Current State (After Consolidation)

| Module | Language | Status |
|--------|----------|--------|
| Tlapix | Rust | eBPF via Aya - no alternative, stays |
| Earthworm | Go | Implements `platform.Module` ✅ |
| eBeeControl | Go | **Rewritten from TypeScript** ✅, implements `platform.Module` ✅ |
| Quack | Go | sched_ext integration |
| OllinAI | Go (planned) | Under construction |
| Dashboard | TypeScript/React | Frontend only |

### What Was Done

- eBeeControl rewritten as `modules/ebeecontrol/` (12 Go files, 2,749 lines)
- Created `shared/titanops-platform/` - formal Module/Kernel contract
- Both Earthworm and eBeeControl implement `platform.Module`
- `cmd/titanops/main.go` uses `RuntimeKernel` to manage all module lifecycle
- All modules share `titanops-ai`, `titanops-k8s`, `titanops-export`, `titanops-config`

### Target Architecture (Achieved)

```
TitanOps Platform
├── Kernel Layer (Rust)
│   └── Tlapix eBPF programs (Aya) - stays Rust, no change
│
├── Platform Layer (Go)
│   ├── Earthworm agent (platform.Module) ✅
│   ├── eBeeControl agent (platform.Module) ✅
│   ├── Quack scheduler service
│   ├── OllinAI deployment verification (planned)
│   ├── Correlation engine ✅
│   ├── TitanOps API gateway ✅
│   ├── RuntimeKernel (module lifecycle) ✅
│   └── Shared libraries:
│       ├── titanops-platform (Module/Kernel contract) ✅
│       ├── titanops-ai (ONNX inference, pluggable cloud backends) ✅
│       ├── titanops-k8s (common K8s client patterns) ✅
│       ├── titanops-export (Prometheus, OTLP, webhooks) ✅
│       └── titanops-config (Unified config loading) ✅
│
└── UI Layer (TypeScript/React)
    └── TitanOps Dashboard
```


---

## Repository Strategy: Hybrid Multi-Repo

### Decision: Keep Modules Separate, Add a Platform Repo

Don't merge repos. Don't copy/paste. Each module keeps its identity, history, and independence. A new `titanops/` repo holds the platform layer (shared libraries, correlation engine, dashboard, umbrella Helm chart).

### Repository Structure

```
github.com/mercadoalex/
├── titanops/              (NEW - platform core)
│   ├── shared/            # Shared Go libraries
│   │   ├── titanops-ai/   #   ONNX inference, pluggable cloud backends
│   │   ├── titanops-k8s/  #   Common K8s client patterns
│   │   ├── titanops-ebpf/ #   Common eBPF event handling
│   │   ├── titanops-export/ # Prometheus, OTLP, webhooks
│   │   └── titanops-config/ # Unified config loading
│   ├── correlation/       # Cross-module correlation engine
│   ├── gateway/           # API gateway for the dashboard
│   ├── dashboard/         # TitanOps React UI
│   ├── helm/              # Umbrella Helm chart
│   ├── docs/              # Platform-level documentation
│   └── go.mod             # Go module: github.com/mercadoalex/titanops
│
├── tlapix/                (EXISTING - stays independent)
│   └── imports: github.com/mercadoalex/titanops/shared/titanops-export
│
├── earthworm/             (EXISTING - stays independent)
│   └── imports: github.com/mercadoalex/titanops/shared/titanops-k8s
│
├── ebeecontrol/           (EXISTING → rewrite in Go, then imports shared libs)
│   └── imports: github.com/mercadoalex/titanops/shared/titanops-ai
│
└── quack/                 (EXISTING - stays independent)
    └── imports: github.com/mercadoalex/titanops/shared/titanops-k8s
```

### Why Hybrid (Not Monorepo)

| Concern | Monorepo | Hybrid (our choice) |
|---------|----------|-------------------|
| Module discoverability | Hidden inside one repo | Each module has its own GitHub page, stars, SEO |
| Independent releases | Hard (everything versioned together) | Easy (each module has its own tags) |
| Install just one module | User gets the whole monorepo | User installs only what they need |
| Git history | Lost or complex (subtree merge) | Preserved naturally |
| CI speed | Slow (runs everything on every change) | Fast (each repo has focused CI) |
| Shared code | Easy (local imports) | Clean (Go modules with semver) |
| Cross-repo changes | Atomic (one PR) | Coordinated (multiple PRs, but rare) |

### How Modules Import Shared Libraries

Go modules make this clean:

```go
// In earthworm/server/main.go
import (
    "github.com/mercadoalex/titanops/shared/titanops-export"
    "github.com/mercadoalex/titanops/shared/titanops-k8s"
)
```

```go
// In quack/main.go
import (
    "github.com/mercadoalex/titanops/shared/titanops-ai"
    "github.com/mercadoalex/titanops/shared/titanops-config"
)
```

For Tlapix (Rust), shared integration happens via:
- The Prometheus metrics format (already implemented)
- OTLP export (already implemented)
- The umbrella Helm chart (references Tlapix's chart as a dependency)

### How the Umbrella Helm Chart Works

The TitanOps Helm chart doesn't contain module code. It references each module's chart as a dependency:

```yaml
# titanops/helm/titanops/Chart.yaml
apiVersion: v2
name: titanops
description: Autonomous AiOps modules for Kubernetes
version: 0.1.0

dependencies:
  - name: tlapix
    version: ">=0.1.0"
    repository: "https://mercadoalex.github.io/tlapix/charts"
    condition: tlapix.enabled

  - name: earthworm
    version: ">=0.1.0"
    repository: "https://mercadoalex.github.io/earthworm/charts"
    condition: earthworm.enabled

  - name: ebeecontrol
    version: ">=0.1.0"
    repository: "https://mercadoalex.github.io/ebeecontrol/charts"
    condition: ebeecontrol.enabled

  - name: quack
    version: ">=0.1.0"
    repository: "https://mercadoalex.github.io/quack/charts"
    condition: quack.enabled
```

Each module publishes its own Helm chart to its own GitHub Pages. The umbrella chart pulls them together. No code duplication.

### Installation Paths

| User Wants | How They Install |
|-----------|-----------------|
| Just Tlapix | `helm install tlapix mercadoalex/tlapix` |
| Just Quack | `helm install quack mercadoalex/quack` |
| Full TitanOps platform | `helm install titanops mercadoalex/titanops --set tlapix.enabled=true --set quack.enabled=true` |
| Platform + correlation | `helm install titanops mercadoalex/titanops` (the correlation engine runs inside the platform process, ADR 0004) |

### Versioning Strategy

| Component | Versioning | Release Cadence |
|-----------|-----------|-----------------|
| Each module (tlapix, earthworm, etc.) | Independent semver | When ready |
| Shared libraries (titanops/shared/) | Semver via Go modules | When API changes |
| Umbrella Helm chart | Own semver | When compatibility matrix updates |
| TitanOps Dashboard | Own semver | When UI changes |

### Rules to Avoid Chaos

1. **Shared libraries NEVER import modules** - dependency flows one way only (modules → shared)
2. **Breaking changes in shared libs require a major version bump** - modules pin to compatible versions
3. **Each module's CI tests against the latest shared libs** - catch incompatibilities early
4. **The umbrella chart declares a compatibility matrix** - "tlapix >=0.1.0, earthworm >=0.2.0, etc."
5. **Platform-level features (correlation, dashboard) live in titanops/ repo only** - not scattered across modules


---

## Versioning: Semantic Versioning (Semver)

All TitanOps components follow [Semantic Versioning](https://semver.org/).

### Format: `MAJOR.MINOR.PATCH` → `v1.2.3`

| Part | When to Bump | Meaning | Example |
|------|-------------|---------|---------|
| **PATCH** (1.2.**3**) | Bug fix, no API change | Safe to upgrade blindly | Fixed a log message, patched a race condition |
| **MINOR** (1.**2**.3) | New feature, backwards compatible | Safe to upgrade, new stuff available | Added a new endpoint, new config option |
| **MAJOR** (**1**.2.3) | Breaking change | Requires code changes by consumers | Renamed a function, removed a field, changed behavior |

### The Contract

> "You can upgrade safely within the same major version."

- `v0.2.1` → `v0.2.5`: always safe (patches only)
- `v0.2.1` → `v0.3.0`: safe but check release notes (new features, possible deprecations)
- `v0.2.1` → `v1.0.0`: breaking - read migration guide before upgrading

### How It Works in Practice (Go Modules)

Shared libraries in `titanops/` are versioned via git tags:

```bash
# After making a bug fix to titanops/shared/titanops-ai:
git tag shared/v0.2.2
git push --tags

# Modules update their dependency:
cd ../earthworm
go get github.com/mercadoalex/titanops/shared@v0.2.2
```

No package registry needed. No npm publish. Just git tags. Go's module proxy (`proxy.golang.org`) caches it automatically and makes it available to anyone running `go get`.

### Rules to Avoid Technical Debt

1. **Never release v1.0.0 until the API is stable** - stay on v0.x.x during development (breaking changes are expected in v0.x)
2. **Every breaking change bumps MAJOR** - no exceptions, no "small breaking changes"
3. **Deprecate before removing** - mark as deprecated in v0.3.0, remove in v0.4.0 (give consumers time)
4. **Tag every release** - no "just use main branch" - pinned versions prevent surprise breakage
5. **CHANGELOG.md in every repo** - document what changed and why, every release
6. **CI tests against pinned versions** - modules test against the version they declare, not latest

### Version Status of TitanOps Components

| Component | Current Version | Stability |
|-----------|----------------|-----------|
| Tlapix | v0.1.0 | API unstable (pre-v1, expect changes) |
| Earthworm | v0.1.0 | API unstable |
| eBeeControl | v0.1.0 | API unstable (will be rewritten in Go) |
| Quack | v0.1.0 | API unstable |
| TitanOps shared libs | Not yet released | Design phase |
| TitanOps Dashboard | Not yet started | - |
| Umbrella Helm chart | v0.1.0 | Tracks module compatibility |

All components start at `v0.1.0`. The `v0.x` prefix signals: "this is under active development, APIs may change." When the platform stabilizes, individual components graduate to `v1.0.0` independently.

---

## Infrastructure Strategy: One Shared EKS Cluster

### Decision: Single Cluster for All Modules

All four TitanOps modules run on one shared EKS cluster. Separate clusters per module are rejected because:

- The Correlation Engine needs sub-second access to events from all modules - cross-cluster communication adds latency and complexity
- eBPF probes from Earthworm, Tlapix, eBeeControl, and Quack all need to run on the same kernel (same node) to observe the same workloads
- One DaemonSet loading all eBPF programs is cheaper than four separate DaemonSets across four clusters
- The umbrella Helm chart is designed for exactly this - one `helm install` into one cluster
- EKS control plane cost: $0.10/hour × 1 cluster vs × 4 clusters = 75% savings on control plane alone

### Cost Comparison

| Approach | Control Plane | Nodes | Networking | Complexity |
|----------|--------------|-------|------------|------------|
| 4 separate clusters | $292/mo | 4+ nodes minimum (1 per cluster) | Cross-cluster VPC peering for correlation | High |
| 1 shared cluster | $73/mo | 1-2 nodes (all modules share) | In-cluster gRPC, zero extra networking | Low |

### Terraform Location

Infrastructure lives in the `titanops` platform repo - not in individual module repos:

```
github.com/mercadoalex/titanops/
├── infra/
│   ├── terraform/
│   │   ├── environments/
│   │   │   ├── dev/
│   │   │   │   ├── main.tf
│   │   │   │   ├── variables.tf
│   │   │   │   ├── outputs.tf
│   │   │   │   └── terraform.tfvars
│   │   │   ├── staging/
│   │   │   └── prod/
│   │   ├── modules/
│   │   │   ├── eks/              # EKS cluster + node groups
│   │   │   ├── vpc/              # VPC, subnets, security groups
│   │   │   ├── iam/              # Shared IAM roles for all modules
│   │   │   ├── ecr/              # Container registries (one per module)
│   │   │   ├── s3/               # Model storage (ONNX files)
│   │   │   └── monitoring/       # CloudWatch, Prometheus remote write
│   │   └── backend.tf            # S3 + DynamoDB state backend
│   └── scripts/
│       ├── bootstrap.sh          # First-time setup
│       └── destroy.sh            # Teardown
```

**Why in `titanops/` and not in each module repo:**
- Infrastructure is platform-level - it serves all modules equally
- One state file, one plan, one apply - no coordination across repos
- Module repos stay focused on application code
- Matches the principle: "platform-level concerns live in titanops/"

### Cost Optimization Strategies

| Strategy | Savings | How |
|----------|---------|-----|
| Spot instances for non-prod | 60-70% on compute | Node group with spot + on-demand fallback |
| Karpenter autoscaling | Scale to zero when idle | Nodes spin down when no workload |
| ARM instances (Graviton) | 20% cheaper than x86 | All Go binaries cross-compile trivially |
| Fargate for Dashboard | No idle node cost | Dashboard pod runs on-demand only |
| Single NAT Gateway | $32/mo saved per extra | One AZ for dev, multi-AZ for prod |

### Environment Sizing

| Environment | Nodes | Instance Type | Estimated Cost |
|-------------|-------|---------------|----------------|
| Dev | 1 | t3.medium (spot) | ~$100-150/mo |
| Staging | 2 | t3.large (spot + on-demand) | ~$200-300/mo |
| Prod | 3+ | m6g.large (Graviton, multi-AZ) | ~$400-600/mo |

### Key Principle

> "One cluster, one Helm install, one state file. Modules share compute, not just code."

Individual module repos contain zero infrastructure code. All Terraform, all cluster config, all shared IAM - it lives in `titanops/infra/`. When you `terraform apply`, you get one EKS cluster ready for `helm install titanops`.

---

## Research: Semantic Vector Search for Unknown Threat Detection

### The Problem: Unknown Unknowns

Current TitanOps detection relies on:
- ONNX anomaly models (trained on known patterns)
- Rule-based detection (Tetragon/Falco rules, static thresholds)
- Correlation rules (explicit "if A + B + C → incident" patterns)

All three approaches share a blind spot: they only catch what they've been taught to recognize. Sophisticated attackers deliberately operate below these detection thresholds - they don't trigger rules because no rule exists for their specific technique.

### The Insight: Semantic Similarity as a Detection Layer

Instead of asking "does this event match a rule?", ask "is this event semantically similar to things we've previously confirmed as malicious?"

The approach (inspired by [Finding the Unknown Unknowns in Cybersecurity](https://medium.com/@jeffrey.sam/finding-the-unknown-unknowns-in-cybersecurity-7fdc6a63652d)):

1. Convert each eBPF/kernel event into a structured "event narrative" (human-readable description of actor, action, outcome)
2. Embed that narrative into a high-dimensional vector using an embedding model
3. Build a vector index over historical events (both malicious and benign)
4. For each new event, find its k-nearest neighbors in vector space
5. If neighbors include confirmed malicious events → flag as suspicious
6. Continual learning: when an analyst confirms a finding, the vector index immediately catches similar future events without retraining

### Key Results from Reference Implementation

- Filtered millions of BPF log records down to 17 potential false negatives for human review
- Accuracy: 99.9%, Recall: 99.46%, Precision: 94.31%
- k=5 neighbors with majority voting provides best balance of sensitivity and stability
- Continual learning without model retraining - just add confirmed threats to the index

### Which TitanOps Modules Benefit

| Module | Impact | Rationale |
|--------|--------|-----------|
| **eBeeControl** | **Highest** | Same domain - threat detection from kernel events. Catches novel honeytoken access patterns that Tetragon rules miss. New attack vectors flagged by semantic similarity to known threats. |
| **Correlation Engine** | **High** | Adds vector similarity as a correlation dimension. Events that are semantically related (not just attribute-matched) can be correlated. "This looks like what happened before the crypto-miner incident." |
| **Earthworm** | **Medium** | Node degradation patterns embedded and searched. "This node's behavior looks like what node Y did before it died" - catches patterns the ONNX model hasn't seen. |
| **Tlapix** | **Lower** | Certificate lifecycle is deterministic. Vector search adds less value where the problem space is well-defined. |
| **Quack** | **Lower** | CPU scheduling is numeric/algorithmic. Less semantic nuance in scheduling events. |

### Proposed Architecture

```
eBPF event → Event Schema (protobuf) → Module AI (ONNX scoring) [fast path, μs]
                                           │
                                           ↓ (parallel, cold path)
                                    Embed event narrative [ms]
                                           │
                                           ↓
                                    Vector Store (in-cluster)
                                           │
                                           ↓
                                    k-NN similarity search
                                           │
                                           ↓
                              "Semantically similar to known threat?"
                                           │
                                      yes? → Boost confidence score
                                           → Feed to Correlation Engine
                                           → Alert with context
```

This does NOT replace the ONNX model. It augments it as a secondary enrichment layer:
- ONNX model: fast path (microseconds), handles known patterns
- Vector search: cold path (milliseconds), catches unknown-unknowns

### Vector Store Options

| Option | Deployment | Fit for TitanOps |
|--------|-----------|-----------------|
| **Qdrant** (recommended) | In-cluster pod via Helm | Rust-based, low footprint, HNSW index, open source, no cloud dependency |
| OpenSearch | In-cluster or managed | Already a target integration, supports k-NN natively |
| pgvector | In-cluster PostgreSQL | Simplest for <10M vectors, not purpose-built |
| Pinecone | Cloud-only | Managed, fast - but violates local-first principle |
| BigQuery Vector Search | Google Cloud | Scales massively, serverless - but cloud-only |
| Milvus | In-cluster | CNCF project, scales well - heavier resource footprint |

**Recommendation:** Qdrant in-cluster (same pattern as NATS event bus). Toggled via `vectorSearch.enabled` in Helm values. For Pro/Enterprise tier, optionally connect to managed OpenSearch or BigQuery.

### Key Design Decisions (To Be Resolved)

1. **Embedding model**: Local (sentence-transformers, ~384 dimensions) vs cloud (gemini-embedding-001, 3072 dimensions). Local-first principle suggests a local model as default with cloud as optional enhancement.
2. **Event narrative format**: Standardize how eBPF events are converted to text for embedding. Needs: actor (process), action (syscall), target (file/network), outcome (return value), context (namespace, pod).
3. **Index update frequency**: Real-time (every event) vs batch (daily/hourly). Batch aligns with "cold path" approach.
4. **Feedback loop**: How confirmed threats flow from the Dashboard back to the vector index. Needs API endpoint in the gateway.
5. **Storage**: Vectors are large (3072 × 4 bytes = 12KB per event). At 1000 events/sec, that's ~1TB/day. Need retention policy.

### Timeline

| Phase | Action |
|-------|--------|
| Phase 5 (Correlation Engine) | Design the vector search integration points |
| Phase 6+ | Implement as an optional platform capability |
| Future | Evaluate as a differentiator for Pro tier |

### Reference

- [Finding the Unknown Unknowns in Cybersecurity](https://medium.com/@jeffrey.sam/finding-the-unknown-unknowns-in-cybersecurity-7fdc6a63652d) - Jeffrey Sam, 2025
- [BigQuery Vector Search implementation](https://github.com/pvotal-tech/bigquery-vector-search-2025)
- [BETH cybersecurity dataset](https://www.kaggle.com/datasets/katehighnam/beth-dataset) - BPF log records for training/validation

---

## Phase 7: Competitive Intelligence & Platform Hardening (Metoro-Inspired)

### Context

Analysis of [Metoro.io](https://metoro.io) (AI SRE Agent for Kubernetes) reveals capabilities that validate our market thesis while highlighting areas where TitanOps can strengthen its position. Metoro collects full telemetry (logs, metrics, traces, profiling) via eBPF and uses AI to detect issues, investigate alerts, verify deployments, and open fix PRs.

**Key insight:** Metoro attacks from the observability side (see everything, suggest fixes). TitanOps attacks from the autonomy side (fix things, report what happened). These are complementary, not competitive.

### 7.1 OllinAI: AI Deployment Verification (High Priority)

**Inspired by:** Metoro's deployment verification that returns a verdict in under 60 seconds.

Build OllinAI as the deployment risk module using this 4-step pattern:

| Step | What | How |
|------|------|-----|
| 1. Detect change | Watch for image tag, env var, replica, probe, or rollout-strategy diffs | K8s watch on Deployments/StatefulSets/DaemonSets |
| 2. Plan checks | Classify change type and select signals to compare | Rules engine: image→error rate+latency, env→config branches+restarts, resource→throttling+OOM |
| 3. Run verification | Compare pre/post telemetry across live traffic | Baseline window (5min before) vs post-deploy window (1-2min after) |
| 4. Return verdict | Healthy / Regression / Inconclusive with evidence | Emit event to correlation engine + send notification |

**Change classification matrix:**

| Change Type | Signals to Check | Check Window | Severity |
|-------------|-----------------|--------------|----------|
| Image / code | Error rate, new error types, latency, downstream regressions | 30-90s | High |
| Env var | Affected paths, config-driven branches, restart loops | 20-60s | High |
| Resource limits | CPU throttling, OOMKills, p99 latency | 60-120s | Medium |
| Replica scale | Per-pod warmup, cache hit recovery, downstream load | 20s | Low |
| Probe change | Liveness/readiness flapping, traffic loss | 30-60s | High |
| Rollout strategy | Surge/unavailable behavior during rollout | rollout duration | Medium |

**Implementation:** Go module at `modules/ollinai/`, implements `platform.Module`, emits `deployment_verification` events.

**Timeline:** 3-4 weeks

### 7.2 Evidence Trail for Every Autonomous Action (High Priority)

**Inspired by:** Metoro's evidence trail where every verdict is fully sourced with the checks that ran, baselines, post-deploy values, and underlying signals.

Extend the `ForensicReport` pattern (currently in eBeeControl only) to all modules:

| Module | Autonomous Actions | Evidence Trail Needed |
|--------|-------------------|---------------------|
| Earthworm | Pod restart, node cordon, workload reschedule | Heartbeat metrics, anomaly score, rule/AI path, action outcome |
| eBeeControl | Pod isolation, IP block, honeytoken deploy | Access event, threat inputs, classification reasoning, response result |
| Quack | CPU rebalance, priority adjustment | Scheduling metrics, model confidence, before/after latency |
| OllinAI | Rollback PR, alert | Pre/post telemetry comparison, change diff, signal baselines |

**Structure:** Each module's `ResponseAction` (or equivalent) must include:
- What triggered it (input data)
- What was decided (reasoning chain)
- What was done (action taken)
- What happened (outcome measurement)
- How to investigate (link to relevant logs/metrics)

**Implementation:** Add `EvidenceTrail` struct to `shared/titanops-platform`, require all modules to populate it on every autonomous action.

**Timeline:** 1-2 weeks

### 7.3 Slack/Teams Notification with Context (Medium Priority)

**Inspired by:** Metoro's Slack threads that show change detected → reason → ETA → verdict with one-click drill-down.

When TitanOps takes an autonomous action, the notification should include:

```
🚨 TitanOps | eBeeControl | Critical Threat Detected

Pod: api-server-7b4c (production/payments)
Action: Pod isolated + IP blocked
Classification: Critical (production + anomaly 0.92 + criticality 5)
Confidence: 97%

Evidence:
• Honeytoken /var/run/secrets/token accessed by unknown process (PID 4521)
• Process binary: /tmp/.hidden/scanner
• Namespace: production (criticality 5, anomaly score 0.92)

Timeline:
  14:32:01 - Honeytoken access detected
  14:32:01 - Threat classified as critical
  14:32:02 - Pod isolated (NetworkPolicy applied)
  14:32:03 - IP blocked
  14:32:04 - 2 additional honeytokens deployed

[View Full Evidence] [Override Action] [Mark False Positive]
```

**Implementation:**
- Add webhook notification adapter to `shared/titanops-export` (Slack/Teams/PagerDuty)
- Template system for formatting evidence trails into rich Slack blocks
- Buttons for override/false-positive that feed back to the learning loop

**Timeline:** 1-2 weeks

### 7.4 TitanOps MCP Server (Medium Priority)

**Inspired by:** Metoro's MCP server that lets AI assistants query K8s cluster state, logs, and events.

BrainOps was retired ([brainops-retired.md](brainops-retired.md)). Its successor is a single Go MCP server (`cmd/titanops-mcp`, now read-only and wired to the gateway `/v1` API, 🟡 built, see [mcp-server.md](mcp-server.md)) that exposes TitanOps platform data to AI agents (Claude, GPT, Gemini, etc.):

| MCP Tool | What It Exposes | Use Case |
|----------|----------------|----------|
| `get_module_health` | All module health status | AI investigates platform health |
| `get_recent_incidents` | Correlated incidents from the correlation engine | AI analyzes incident patterns |
| `get_audit_trail` | Autonomous decision history | AI explains why actions were taken |
| `get_deployment_verdicts` | OllinAI deployment verification results | AI investigates deploy regressions |
| `search_events` | Query the event store by time/module/severity | AI finds relevant events during investigation |
| `get_honeytoken_map` | Active honeytoken positions and status | AI understands deception coverage |
| `explain_action` | Full evidence trail for any autonomous action | AI provides natural-language explanation to humans |

**Implementation:** Single Go binary using the official Go SDK `github.com/modelcontextprotocol/go-sdk` (decision A23, Proposed, [library choice](mcp-server.md#library-choice)). The earlier text named `metoro-io/mcp-golang`: its last commit on the default branch is 2025-09-02, so it was not chosen. Replaced the TypeScript `brainops/` directory, which is now deleted. **Status:** the tool list built is not the table above. The built tools are `get_platform_info`, `get_module_health`, `get_recent_incidents`, `list_actions`, `explain_action`, `get_audit_trail` and `get_deployment_risk` (`get_deployment_verdicts` was renamed, because the gateway returns risk scores). `search_events` waits for `GET /v1/events` (`501` today). `get_honeytoken_map` is not planned in the gateway API. The server is read-only. The propose tool is ⚪ F4.

**Timeline:** 2-3 weeks

### 7.5 5-Minute Install Goal (Medium Priority)

**Inspired by:** Metoro's "One Helm install. No code changes. Operational in under 5 minutes" narrative.

Target for TitanOps umbrella chart:

| Time | Milestone |
|------|-----------|
| 0:00 | `helm install titanops titanops/titanops` |
| 0:30 | DaemonSet ready, kernel hooked (eBPF probes loaded) |
| 1:00 | Modules registered, kernel started |
| 2:00 | Discovery cycle complete, honeytokens deployed, heartbeat monitoring active |
| 3:00 | First events flowing to correlation engine |
| 5:00 | Dashboard accessible, autonomous actions enabled |

**Requirements:**
- Zero mandatory config (sane defaults for everything)
- Auto-detect cluster capabilities (Tetragon available? Cilium present? etc.)
- Single `values.yaml` with module toggles, everything else optional
- Health endpoint passes within 60 seconds

**Timeline:** 1-2 weeks (after Helm chart stabilization)

### 7.6 Kill BrainOps TypeScript (Done: code deleted, BrainOps retired)

The TypeScript `brainops/` directory (LangGraph agent, NATS subscriber, MCP server) is eliminated by implementing 7.4 (TitanOps MCP Server in Go). This removes the last TypeScript backend from the monorepo.

**What gets replaced:**
- `brainops/src/agent/` → Correlation engine + `titanops-ai` handles reasoning
- `brainops/src/mcp/` → New Go MCP server (7.4)
- `brainops/src/nats/` → Kernel's event routing handles subscription
- `brainops/src/self-optimization/` → Trainer in each module handles learning

**Status (2026-12-31):** done. The TypeScript code was deleted in commit `3f60e24` and BrainOps, with its CockroachDB Cloud memory, is retired ([brainops-retired.md](brainops-retired.md)). The successor is the Go MCP server of 7.4 (open PR #12). The mapping above is historical.

---

## Updated Phase Summary

| Phase | Duration | Status | Outcome |
|-------|----------|--------|---------|
| 1. Individual modules ready | 2-3 weeks | 🟡 In Progress | Each module installable and demo-able |
| 2. Unified chart | 1-2 weeks | 🟡 In Progress | One `helm install` for everything |
| 3. Grafana dashboards | 1 week | ❌ Not Started | Visual proof of value |
| 4. Integration adapters | 2-3 weeks | 🟡 Partial | Works with any backend |
| 5. Correlation engine | 3-4 weeks | ✅ Done | Cross-module intelligence |
| 6. Go-to-market | Ongoing | 🟡 Ongoing | Visibility and adoption |
| **7. Platform hardening** | **6-8 weeks** | **❌ New** | **Metoro-inspired competitive features** |

### Phase 7 Sub-task Priority

| Priority | Task | Duration | Impact |
|----------|------|----------|--------|
| 🔴 High | 7.1 OllinAI deployment verification | 3-4 weeks | New module, fills biggest feature gap |
| 🔴 High | 7.2 Evidence trails for all actions | 1-2 weeks | Platform-wide quality improvement |
| 🟡 Medium | 7.3 Slack/Teams notifications with context | 1-2 weeks | User experience, reduces time-to-awareness |
| 🟡 Medium | 7.4 TitanOps MCP Server (successor of the retired BrainOps) | 2-3 weeks | AI integration, eliminates TypeScript |
| 🟡 Medium | 7.5 5-minute install goal | 1-2 weeks | Developer experience, adoption |
| ✅ Done | 7.6 Delete BrainOps | 1 day | The TypeScript code was deleted (commit `3f60e24`). BrainOps is retired, see [brainops-retired.md](brainops-retired.md) |

**Total Phase 7: ~8-10 weeks of work (parallelizable to ~6 weeks with 2 tracks)**
