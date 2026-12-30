# TitanOps

![TitanOps](TitanOps.png)

**Autonomous AiOps Modules for Kubernetes**

> "Your observability stack tells you what's wrong. TitanOps fixes it."

TitanOps is one open-source (Apache-2.0) modular product. Its integrator is the `titanops` repo (module kernel, correlation engine, gateway `/v1` with authentication, mTLS agent channel, dashboard, exports). Its modules are eBPF-oriented and plug into your existing observability stack and add a safe-action layer: kernel-level health monitoring, certificate management, deception-based threat detection, CPU scheduling, and deployment risk intelligence, correlated and, by design, acted on only with human approval. Each module is developed in its own repository and can run alone. The added value is in the combination, which is mostly still planned or built but not yet measured; see [STATUS](docs/STATUS.md) for what works today. See [How to talk about TitanOps](docs/README.md#how-to-talk-about-titanops) for the vocabulary.

> [!NOTE]
> **Project status: early development, not production ready.** The text below describes the target design. Each capability is labeled by what exists today:
> 🟢 **Measured** (ran, reproducible result) · 🟡 **Built** (code and tests exist, not yet proven end to end on a real cluster) · ⚪ **Planned** (roadmap, not implemented).
> See [docs/STATUS.md](docs/STATUS.md) for the per-feature breakdown. Several modules can change a cluster, so use test clusters and observe-only settings until the guardrails listed there are built.

---

## Mission

Eliminate human toil in Kubernetes operations by deploying autonomous agents that observe at kernel depth, reason with local AI, and act at machine speed — without replacing the tools teams already trust.

---

## Core Pattern

Every TitanOps module follows the same architecture:

```
eBPF (kernel observation) → AI (analysis/decision) → Autonomous Action
```

- **Observe** at the kernel level via eBPF — no sidecars, no agents polling APIs
- **Decide** locally with ONNX models — zero cloud dependency on the hot path
- **Act** autonomously — cordon nodes, renew certs, isolate pods, rebalance CPU
- **Export** to whatever backend you already use — Prometheus, Datadog, Splunk, Grafana

*This is the target design. Today most modules observe and decide with rules, and autonomous actions are not yet guarded or fully wired (⚪ Planned in [STATUS](docs/STATUS.md)).*

---

## The Modules

The modules are independent and complement each other. They are parts of one product, not a catalogue.

| Module | Domain | What It Does (target) | Tech today | Where it stands |
|--------|--------|-----------------------|------------|-----------------|
| [**Earthworm**](https://github.com/mercadoalex/earthworm) 🪱 | Health | K8s cluster heartbeat monitoring via eBPF, anomaly detection & auto-remediation | Go · C eBPF sources · React UI (ONNX ⚪) | 🟡 Prototype: simulated data; eBPF loading and guarded remediation are ⚪ Planned |
| [**Tlapix**](https://github.com/mercadoalex/tlapix) 🦡 | Security | Autonomous TLS certificate lifecycle guardian — detect shadow certs, predict expiry, auto-renew | Rust · Aya (ONNX Runtime ⚪) | 🟡 Prototype: analysis libraries built; daemon wiring and ACME renewal are ⚪ Planned |
| [**eBeeControl**](https://github.com/mercadoalex/ebeecontrol) 🐝 | Threat | Autonomous deception engine — honeytokens, threat classification, pod isolation | TypeScript (Go port in `modules/ebeecontrol`) · Tetragon | 🟡 Prototype: rule-based classifier and deployer built; live Tetragon and isolation are ⚪ Planned |
| [**Quack**](https://github.com/mercadoalex/quack) 🦆 | Performance | AI-powered container CPU scheduling via sched_ext | Go · C (sched_ext) · Splunk AITK optional (ONNX ⚪) | 🟢 Scheduler benchmark reported by the author; AI-driven actuation is ⚪ Planned. Needs Linux 6.12+ |
| [**OllinAI**](https://github.com/mercadoalex/OllinAI-) 🔮 | Change Intelligence | Deployment risk scoring, DORA metrics, incident correlation, CI/CD supply chain security | TypeScript (Next.js) · AWS Lambda · Rust agent · Go adapter here | 🚧 Under construction: ingestion and scoring built; platform adapter is ⚪ Planned |

Related module (developed and released on its own, not yet wired into the platform): [Lactifluus / db-sensor-operator](https://github.com/mercadoalex/db-sensor-operator), database change-stream observability for PostgreSQL.

--------|--------|-------------|------|--------|
| [**Earthworm**](https://github.com/mercadoalex/earthworm) 🪱 | Health | K8s cluster heartbeat monitoring via eBPF, anomaly detection & auto-remediation | Go · cilium/ebpf · ONNX | ✅ Active |
| [**Tlapix**](https://github.com/mercadoalex/tlapix) 🦡 | Security | Autonomous TLS certificate lifecycle guardian — detect shadow certs, predict expiry, auto-renew | Rust · Aya · ONNX Runtime | ✅ Active |
| [**eBeeControl**](https://github.com/mercadoalex/ebeecontrol) 🐝 | Threat | Autonomous deception engine — honeytokens, threat classification, pod isolation | Go · Tetragon · titanops-ai | ✅ Active |
| [**Quack**](https://github.com/mercadoalex/quack) 🦆 | Performance | AI-powered container CPU scheduling via sched_ext | Go · sched_ext · ONNX | ✅ Active |
| [**OllinAI**](https://github.com/mercadoalex/OllinAI-) 🔮 | Change Intelligence | Deployment risk scoring, DORA metrics, incident correlation, CI/CD supply chain security | Go · AWS | 🚧 Under Construction |

---

## Technical Architecture

```
┌─────────────────────────────────────────────────────────────────────────┐
│                         TitanOps Platform Core                           │
│                                                                          │
│  cmd/titanops ─── RuntimeKernel ─── Correlation Engine ─── API Gateway  │
│       │                │                    │                   │         │
│       │        Module Lifecycle             │              Dashboard     │
│       │       (Start/Stop/Health)    NATS Event Bus        React 18     │
│       │                │                    │              Vite 5        │
│  ┌────┴────────────────┴────────────────────┴───────────────────┘        │
│  │                    Shared Go Libraries                                │
│  │  titanops-platform · titanops-ai · titanops-k8s                       │
│  │  titanops-export · titanops-config                                    │
│  └──────────────────────────────────────────────────────────────────── │
└─────────────────────────────────────────────────────────────────────────┘
         │              │               │              │           │
    Earthworm       Tlapix        eBeeControl       Quack      OllinAI
      (Go)          (Rust)          (Go)            (Go)        (Go)
         │              │               │              │           │
    ┌────┴──────────────┴───────────────┴──────────────┴───────────┘
    │                    Linux Kernel (eBPF)                         │
    │  cilium/ebpf · Aya · Tetragon · sched_ext · libbpf            │
    └───────────────────────────────────────────────────────────────┘
```

### Platform Kernel (Module/Kernel Contract)

Every module implements a formal `platform.Module` interface. The kernel manages lifecycle with fault isolation:

```go
// Every module satisfies this contract:
type Module interface {
    ID() string
    Version() string
    Start(ctx context.Context, kernel Kernel) error
    Stop(ctx context.Context) error
    HealthCheck(ctx context.Context) HealthStatus
}

// The kernel provides shared services:
type Kernel interface {
    Emit(ctx context.Context, event export.Event) error
    Subscribe(filter EventFilter, handler EventHandler) Subscription
    K8sClient() k8s.Client
    AIProvider() ai.Provider
    ModuleConfig(moduleID string) json.RawMessage
    GetModule(id string) Module
}
```

Benefits:
- **Panic isolation** — a crashing module never takes down the platform
- **Unified health** — `/api/modules/health` aggregates all module status
- **Shared services** — one K8s client, one AI provider, one event bus
- **Compile-time safety** — modules are Go packages, not dynamic plugins

### Data Flow

```
Kernel eBPF → Userspace Decode → Local AI Inference → Decision → Action
                                                          │
                                                     Event Emit
                                                          │
                                              Platform Kernel (routing)
                                                          │
                                                 Correlation Engine
                                                    │         │
                                              API Gateway   Export Backends
                                                    │         │
                                              Dashboard    Prometheus / OTLP
                                                           Splunk / Datadog
                                                           Webhooks (Slack,
                                                           PagerDuty)
```

### Platform Components

| Component | Purpose | Tech | Status |
|-----------|---------|------|--------|
| `cmd/titanops` | Platform entry point — creates kernel, registers modules, starts all | Go | 🟡 Built (correlation not yet fed; exporters and executor are placeholders) |
| `shared/titanops-platform` | Module/Kernel contract + RuntimeKernel implementation | Go | 🟡 Built |
| `correlation/` | Cross-module event correlation, confidence scoring, auto-actions | Go, Protobuf | 🟡 Built as a library |
| `gateway/` | REST API serving decisions, actions, audit trail | Go, net/http | 🟡 Built (health from the kernel; see STATUS) |
| `dashboard/` | Autonomous operations command center | React 18, TypeScript, Vite 5 | 🟡 Built |
| `shared/titanops-ai` | ONNX inference + pluggable cloud backends (Gemini, Bedrock, Vertex) | Go | ⚪ Planned (placeholder scoring today) |
| `shared/titanops-k8s` | Common K8s client, secret reading, pod operations | Go | 🟡 Built |
| `shared/titanops-export` | Fan-out export: Prometheus, OTLP, Splunk HEC, Dynatrace, webhooks | Go | 🟡 Built as a library; not wired in `cmd/titanops` |
| `shared/titanops-config` | Unified config loading, validation, hot reload | Go | 🟡 Built |
| `helm/titanops` | Umbrella Helm chart — one install for the full platform | Helm 3 | 🟡 Built (images not published yet) |
| NATS event bus | In-cluster pub/sub (~15MB RAM), JetStream optional | NATS | ⚪ Planned (events are in-process today) |

### AI Strategy: Local-First, Cloud-Optional

| Tier | Backend | Cost | Use Case |
|------|---------|------|----------|
| 1 (default) | Local ONNX | $0 | Inference, decisions, actions — always works offline & air-gapped |
| 2 (optional) | Cloud ML (Bedrock, Vertex, SageMaker) | $$ | Model training at scale |
| 3 (optional) | LLM (Gemini, Claude, GPT) | $$$ | Natural language explanations, incident reports |

The hot path (inference → decision → action) **never** depends on network calls. Cloud is only for offline training and optional enrichment.

> ⚪ **Planned.** Today `shared/titanops-ai` is a placeholder that scores by averaging the input features, and modules fall back to threshold rules. Do not treat its scores as model output.

---

## Language Strategy

**Target: Go everywhere except Rust where eBPF demands it, TypeScript only for the dashboard.**

> Today eBeeControl and OllinAI are TypeScript, and Tlapix is Rust. The Go versions of eBeeControl and OllinAI in `modules/` are ports or adapters. Moving to the target is tracked in [the product review](docs/product-review-2026-12.md).

| Layer | Language | Rationale |
|-------|----------|-----------|
| Platform core | Go | Single binary, goroutines, client-go native |
| All modules (except Tlapix) | Go | Shared libs work directly, one toolchain |
| Tlapix eBPF probes | Rust | Aya requires Rust for eBPF programs |
| Dashboard | TypeScript/React | Standard for frontend |

This eliminates:
- `node_modules` from any backend service
- Multi-language Docker images
- Duplicate dependency management across ecosystems
- Context switching between TypeScript and Go patterns

---

## Strategic Plan

### Phase Roadmap

| Phase | Duration | Outcome |
|-------|----------|---------|
| 1. Individual modules | 2-3 weeks | Each module independently installable via `helm install` |
| 2. Unified Helm chart | 1-2 weeks | One command installs the full platform with module toggles |
| 3. Grafana dashboards | 1 week | Pre-built visual proof-of-value for each module |
| 4. Integration adapters | 2-3 weeks | Every module exports to every backend (Prometheus, OTLP, Splunk, etc.) |
| 5. Correlation engine | 3-4 weeks | Cross-module intelligence — the paid differentiator |
| 6. Go-to-market | Ongoing | CNCF landscape, Artifact Hub, KubeCon, Hacker News |

### Business Model

| Tier | Includes | Price |
|------|----------|-------|
| **Open Source** | All modules, Helm charts, Grafana dashboards | Free |
| **Pro** | Correlation engine, managed AI models, priority support | $/node/month |
| **Enterprise** | Custom integrations, SLA, dedicated support, training | Contact |

### The Moat

Each capability on its own has open-source and commercial alternatives (see the comparison below). The bet is the combination: high-precision signals (decoys, kernel, certificates, changes), correlated in one place, with a human-approved response, under Apache-2.0 and vendor-neutral. This is a design goal. The correlation engine is a library that the platform binary does not feed yet (see [STATUS](docs/STATUS.md)). See [strategy](docs/strategy-positioning.md).

---

## Comparison

> Last checked: 2026-12-09. Competitor cells list only what vendor documentation or project pages state (sources below). Where we could not verify a claim, the cell says **not verified**. An empty feature in a cell means "not found in the sources we read", not "does not exist". The TitanOps column uses the [STATUS](docs/STATUS.md) labels: 🟢 Measured, 🟡 Built (unit-tested code, not shown end to end on a real cluster), ⚪ Planned.

| Capability | Datadog | Grafana | Splunk | Falco | **TitanOps** |
|------------|---------|---------|--------|-------|-------------|
| eBPF kernel observation | Yes: Workload Protection uses an eBPF agent on Linux [1] | Yes: Beyla does eBPF auto-instrumentation, donated to OpenTelemetry as OBI [2] | Not verified | Yes: eBPF-based runtime detection [3] | 🟡 eBPF probe sources exist (Earthworm, Tlapix); ⚪ the loaders do not load them yet |
| Certificate renewal | Not verified | Not verified | Not verified | Not its scope | ⚪ Planned (Tlapix). Analysis rules are 🟡; ACME renewal is not implemented. cert-manager already renews certificates in Kubernetes [4] |
| Deception / honeytokens | Not verified | Not verified | Not verified | Not its focus | 🟡 Honeytoken Secrets are created but not mounted where Tetragon watches; ⚪ live event stream. Koney (AGPL-3.0) is an open-source Kubernetes deception operator [6] |
| CPU scheduling | Not verified | Not verified | Not verified | Not its scope | 🟡 sched_ext scheduler built (Quack); 🟢 priority gain reported by the author on one EKS run; ⚪ AI decisions are not applied to the scheduler. Gthulhu already does Kubernetes-aware sched_ext scheduling with eBPF [5] |
| Cluster heartbeat + remediation | Not verified | Not verified | Not verified | Not its focus (see Talon below) | 🟡 Heartbeat server and remediation (cordon, pod restart) built (Earthworm), run on simulated data, no guardrails yet |
| Deployment risk scoring + DORA | Not verified | Not verified | Not verified | Not its scope | 🟡 Built (OllinAI); some pages use sample data; ⚪ platform adapter |
| Cross-module signal correlation | Correlates security signals with its own metrics, traces and logs [1]. Other cases not verified | Not verified | Not verified | Not verified | 🟡 Correlation engine is a library; ⚪ not running in the platform binary |
| Local-first AI (no cloud required) | Not verified | Not verified | Not verified | Not applicable (rule-based) | ⚪ Planned. The local inference stub returns the mean of its inputs, not a model score |
| Works alongside your existing stack | Not verified | Not verified | Not verified | Not verified | 🟡 Export library built (OTLP, Splunk HEC, Datadog, Dynatrace, webhook); ⚪ not wired into the platform binary |
| Automated response actions | Yes: the agent can terminate a process or container, or block traffic with an eBPF filter, automated or manual [1] | Not verified | Not verified | Core Falco detects; Falco Talon reacts to Falco events in Kubernetes [3] | ⚪ Planned. The production executor is a no-op; Earthworm remediation is 🟡 without guardrails |

**Sources**

1. Datadog Workload Protection: <https://docs.datadoghq.com/security/workload_protection/>
2. Grafana Beyla: <https://grafana.com/docs/beyla/latest/>
3. Falco Talon: <https://github.com/falcosecurity/falco-talon>
4. cert-manager: <https://cert-manager.io/docs/>
5. Gthulhu: <https://github.com/gthulhu/gthulhu>
6. Koney: <https://github.com/dynatrace-oss/koney>

Splunk could not be checked, so every Splunk cell is unverified. Corrections are welcome as pull requests with a source link.

**Positioning**: TitanOps does not replace your observability stack (see [ADR 0001](docs/adr/0001-vendor-neutral-integration.md)). Keep Grafana, Prometheus and your alerts. TitanOps aims to add a safe-action layer next to them. It does not try to compete on AI root-cause analysis. The differentiation is the combination of signals, human-approved response, Apache-2.0 licensing and neutrality, and most of it is not built yet.

---

## Quick Start

> ⚪ **Not yet installable end to end.** The umbrella chart references images that are not published, and not all modules have working charts. The commands below show the intended interface.

```bash
# Install the full platform (modules are toggleable)
helm install titanops titanops/titanops \
  --set earthworm.enabled=true \
  --set tlapix.enabled=true \
  --set ebeecontrol.enabled=true \
  --set quack.enabled=true

# Or install a single module
helm install earthworm titanops/earthworm
```

### Development Setup

```bash
# Clone
git clone https://github.com/mercadoalex/titanops.git
cd titanops

# Build all Go modules (including ebeecontrol, earthworm, platform)
go work sync
go build ./...

# Run tests (with race detector)
go test -race ./...

# Run property-based tests
go test -run Property ./... -count=1

# Run the platform locally
go run ./cmd/titanops

# Dashboard development
cd dashboard && npm install && npm run dev
```

---

## Repository Structure

```
titanops/
├── cmd/titanops/              # Platform entry point (kernel + modules + gateway)
├── correlation/               # Cross-module correlation engine
├── gateway/                   # REST API gateway
├── dashboard/                 # React command center UI
├── modules/
│   ├── earthworm/             # Heartbeat monitoring module (platform.Module)
│   ├── ebeecontrol/           # Deception engine module (platform.Module)
│   └── ollinai/               # Deployment risk module (platform.Module)
├── shared/
│   ├── titanops-platform/     # Module/Kernel contract + RuntimeKernel
│   ├── titanops-ai/           # ONNX + pluggable cloud AI
│   ├── titanops-k8s/          # Common K8s patterns
│   ├── titanops-export/       # Multi-backend export (Prometheus, OTLP, etc.)
│   └── titanops-config/       # Config loading & validation
├── helm/
│   ├── titanops/              # Umbrella Helm chart
│   └── charts/                # Module sub-charts
├── grafana/                   # Pre-built dashboard JSON files
├── proto/                     # Protobuf event schema definitions
├── docs/                      # Platform documentation
├── infra/                     # Infrastructure definitions
├── scripts/                   # Build & release scripts
├── go.work                    # Go workspace (multi-module)
└── VERSIONING.md              # Semver policy
```

---

## Key Principles

1. **Pipeline-first** — All data flows as: eBPF Event → Decode → Infer → Decide → Act → Emit → Export
2. **Module contract** — Every module implements `platform.Module`; the kernel manages lifecycle
3. **Fault isolation** — A panicking module is caught and reported, never propagated
4. **Lock-free hot path** — No mutexes between kernel event and action execution
5. **Zero-copy internally** — Pass struct pointers through pipeline, serialize only at boundaries
6. **Batch at boundaries** — Accumulate events, flush in batches to export backends
7. **Idempotent exports** — Every event has a UUID; backends can deduplicate safely
8. **Graceful degradation** — Cloud AI down → local ONNX → rule-based fallback
9. **Vendor-neutral** — Customer picks their observability backend; we export to all of them
10. **Go-first** — One language for the backend eliminates toolchain sprawl

---

## Documentation

| Document | Description |
|----------|-------------|
| [Feature Status](docs/STATUS.md) | What is Measured, Built, or Planned today |
| [Product Review (2026-12)](docs/product-review-2026-12.md) | Architecture, security, and product-fit review of TitanOps and its modules (formerly "portfolio review") |
| [Platform Integration Plan](docs/platform-integration-plan.md) | Full strategic plan, phases, integrations, AI/ML strategy |
| [Engineering Standards](docs/engineering-standards.md) | Code patterns, testing strategy, quality bar (inspired by Cilium, CockroachDB, NATS) |
| [Landscape Overview](docs/landscape-overview.md) | Visual architecture diagram with Mermaid charts |
| [Versioning Policy](VERSIONING.md) | Semver strategy across all components |

---

## Contributing

1. `modules/` currently holds Go adapters and ports. Each module's canonical agent is moving to (or staying in) its own repository, with this repo owning the platform, protocol, and integration. Do not add features to both copies.
2. Platform-level work (correlation, gateway, dashboard, shared libs) lives here
3. Run `go test -race ./...` before submitting PRs
4. Property-based tests are mandatory for correctness-critical code
5. New modules must implement `platform.Module` — see `modules/earthworm/module.go` for the pattern
6. See [Engineering Standards](docs/engineering-standards.md) for the full quality bar

---

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).

Code that is not ours keeps its own license and notice. The rules for bringing in third-party code are in
[docs/third-party-code-policy.md](docs/third-party-code-policy.md).

---

## Platform Landscape

![TitanOps Platform View](TitanOps_view.png)
