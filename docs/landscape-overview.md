# TitanOps - Architecture Overview

> "Your observability stack tells you what's wrong. TitanOps fixes it."

**TitanOps** is an autonomous AiOps platform for Kubernetes. It doesn't replace your observability stack - it adds autonomous capabilities that plug into whatever tools you already use. eBPF observes the kernel. AI decides what to do. Actions execute at kernel speed.

---

## Platform At a Glance

```
┌──────────────────────────────────────────────────────────────────────────────────────────┐
│                              TITANOPS PLATFORM                                            │
│         Autonomous AiOps Modules for Kubernetes                                          │
│         Position: Observability tells you what's wrong. TitanOps fixes it.               │
│                                                                                          │
│   Core Pattern:  eBPF (kernel observation) → AI (analysis/decision) → Autonomous Action  │
│   Core Tech:     Go · Rust · TypeScript/React · eBPF · ONNX · Helm · NATS               │
│   Architecture:  Local-first AI · Cloud-optional · Vendor-neutral                        │
└──────────────────────────────────────────────────────────────────────────────────────────┘
```

---

## High-Level Architecture Diagram

```mermaid
graph TB
    %% === CORE PLATFORM (center) ===
    subgraph TITANOPS["🏛️ TITANOPS PLATFORM CORE"]
        direction TB
        
        subgraph CMD["cmd/titanops - Entry Point"]
            MAIN["main.go<br/>Platform wiring & orchestration"]
        end
        
        subgraph CORR["correlation/ - Correlation Engine"]
            CE["Cross-Module Signal Correlation<br/>─────────────────────<br/>• Time-windowed event matching<br/>• Confidence scoring<br/>• Incident narrative generation<br/>• Auto-action orchestration<br/>─────────────────────<br/>Go · NATS pub/sub · Protobuf events"]
        end
        
        subgraph GW["gateway/ - API Gateway"]
            GWS["REST API for Dashboard<br/>─────────────────────<br/>• /api/actions - Actions feed<br/>• /api/correlations - Timeline<br/>• /api/overrides - Human controls<br/>• /api/audit - Compliance trail<br/>• /api/explain - AI reasoning<br/>─────────────────────<br/>Go · net/http · JSON"]
        end
        
        subgraph MCPS["cmd/titanops-mcp - MCP Server (read-only, 🟡 built)"]
            MCP["Read-only AI agent interface (stdio)<br/>─────────────────────<br/>• 7 tools, GET /v1 only<br/>• Untrusted-output envelope<br/>• Viewer token<br/>─────────────────────<br/>Go · modelcontextprotocol/go-sdk<br/>Propose tool: ⚪ planned (F4)"]
        end
        
        subgraph DASH["dashboard/ - Command Center UI"]
            UI["Autonomous Operations Dashboard<br/>─────────────────────<br/>• Module health status<br/>• Cross-module correlation timeline<br/>• AI decision reasoning (explainability)<br/>• Human override controls<br/>• Audit trail for compliance<br/>─────────────────────<br/>TypeScript · React 18 · Vite 5"]
        end
    end

    %% === MODULES (surrounding) ===
    subgraph EARTHWORM["🪱 EARTHWORM - Health"]
        EW["K8s Cluster Heartbeat Monitoring<br/>─────────────────────<br/>• Node cardiogram via eBPF<br/>• Anomaly detection & prediction<br/>• Autonomous remediation<br/>• Rule-based + ML scoring<br/>─────────────────────<br/>Go · cilium/ebpf · ONNX<br/>Status: Helm ✅ · Prometheus ✅"]
    end

    subgraph TLAPIX["🦡 TLAPIX - Security/Compliance"]
        TL["Autonomous TLS Certificate Guardian<br/>─────────────────────<br/>• Certificate lifecycle management<br/>• Shadow cert detection<br/>• Expiry prediction & auto-renewal<br/>• Anomaly scoring via ONNX<br/>─────────────────────<br/>Rust · Aya (eBPF) · ONNX Runtime<br/>Status: Helm ✅ · Prometheus ✅ · OTLP ✅"]
    end

    subgraph EBEECONTROL["🐝 eBeeControl - Threat Detection"]
        EB["Autonomous Deception Engine<br/>─────────────────────<br/>• Honeytoken deployment in pods<br/>• Kernel-level file access monitoring<br/>• AI threat classification<br/>• Auto pod isolation & IP blocking<br/>─────────────────────<br/>TypeScript → Go (rewrite planned)<br/>Tetragon/eBPF · Gemini (optional)<br/>Status: Helm ✅ · Dynatrace ✅"]
    end

    subgraph QUACK["🦆 QUACK - Performance"]
        QK["AI-Powered Container CPU Scheduling<br/>─────────────────────<br/>• sched_ext kernel scheduler<br/>• Priority scoring via ML model<br/>• Latency-aware decisions<br/>• Autonomous CPU allocation<br/>─────────────────────<br/>Go · sched_ext · ONNX<br/>Status: Splunk ✅ (Helm planned)"]
    end

    subgraph OLLINAI["🔮 OllinAI - Change Intelligence 🚧"]
        OL["Deployment Risk & DORA Metrics Platform<br/>─────────────────────<br/>• Real-time DORA metrics computation<br/>• ML-powered deployment risk scoring<br/>• Incident-deployment correlation<br/>• eBPF CI/CD supply chain security<br/>• Build attestation (in-toto)<br/>─────────────────────<br/>TypeScript · Next.js · Rust (eBPF agent)<br/>AWS Lambda · DynamoDB · SageMaker<br/>Status: 🚧 Under Construction"]
    end

    %% === SHARED LIBRARIES ===
    subgraph SHARED["📦 SHARED LIBRARIES"]
        direction LR
        AI["titanops-ai<br/>───────<br/>ONNX inference<br/>Pluggable cloud<br/>backends<br/>(Gemini, Bedrock,<br/>Vertex, SageMaker)"]
        K8S["titanops-k8s<br/>───────<br/>K8s client<br/>Secret reading<br/>Pod operations<br/>Common patterns"]
        EXP["titanops-export<br/>───────<br/>Prometheus metrics<br/>OTLP export<br/>Splunk HEC<br/>Dynatrace API<br/>Webhooks<br/>Ring buffer"]
        CFG["titanops-config<br/>───────<br/>Unified config<br/>loading<br/>Validation<br/>Hot reload"]
    end

    %% === INFRASTRUCTURE ===
    subgraph INFRA["🔧 INFRASTRUCTURE"]
        direction LR
        HELM["Umbrella Helm Chart<br/>───────<br/>One-command install<br/>Module toggles<br/>Shared RBAC<br/>Shared ConfigMap"]
        GRAF["Grafana Dashboards<br/>───────<br/>Overview · Certs<br/>Heartbeat · Deception<br/>Scheduling · Correlation"]
        NATS["NATS Event Bus<br/>───────<br/>In-cluster pub/sub<br/>~15MB RAM<br/>JetStream optional<br/>No external deps"]
    end

    %% === CONNECTIONS ===
    
    %% Modules feed events into correlation
    EW -->|"heartbeat events"| CE
    TL -->|"cert events"| CE
    EB -->|"threat events"| CE
    QK -->|"scheduling events"| CE
    OL -->|"deployment risk events"| CE
    
    %% Correlation flows to gateway/dashboard
    CE --> GWS
    GWS --> UI
    
    %% Read-only MCP server calls the gateway /v1 API
    MCP -.->|"GET /v1"| GWS
    
    %% Shared library usage
    AI -.->|"inference"| EW
    AI -.->|"inference"| TL
    AI -.->|"inference"| EB
    AI -.->|"inference"| QK
    AI -.->|"inference"| OL
    AI -.->|"inference"| CE
    
    K8S -.->|"K8s ops"| EW
    K8S -.->|"K8s ops"| EB
    K8S -.->|"K8s ops"| QK
    
    EXP -.->|"telemetry"| EW
    EXP -.->|"telemetry"| TL
    EXP -.->|"telemetry"| EB
    EXP -.->|"telemetry"| QK
    EXP -.->|"telemetry"| OL
    EXP -.->|"telemetry"| CE
    
    CFG -.->|"config"| EW
    CFG -.->|"config"| TL
    CFG -.->|"config"| EB
    CFG -.->|"config"| QK
    CFG -.->|"config"| CE

    %% NATS as event transport
    NATS ---|"event transport"| CE

    %% Styling
    classDef platform fill:#1a1a2e,stroke:#16213e,color:#e0e0e0
    classDef module fill:#0f3460,stroke:#1a1a2e,color:#e0e0e0
    classDef shared fill:#533483,stroke:#1a1a2e,color:#e0e0e0
    classDef infra fill:#2c3e50,stroke:#1a1a2e,color:#e0e0e0
    
    class TITANOPS platform
    class EARTHWORM,TLAPIX,EBEECONTROL,QUACK,OLLINAI module
    class SHARED shared
    class INFRA infra
```

---

## Data Flow: From Kernel to Dashboard

```mermaid
flowchart LR
    subgraph KERNEL["Linux Kernel"]
        BPF["eBPF Programs<br/>(observation)"]
    end

    subgraph USERSPACE["Userspace Agents"]
        DECODE["Decode<br/>Events"]
        INFER["AI Inference<br/>(Local ONNX)"]
        DECIDE["Decision<br/>Engine"]
        ACT["Action<br/>Execution"]
    end

    subgraph PLATFORM["TitanOps Platform"]
        BUS["NATS<br/>Event Bus"]
        CORR2["Correlation<br/>Engine"]
        GW2["API<br/>Gateway"]
        DASH2["React<br/>Dashboard"]
    end

    subgraph EXPORT["Export Backends"]
        PROM["Prometheus"]
        OTLP["OTLP/OTel"]
        SPLK["Splunk"]
        DT["Dynatrace"]
        WH["Webhooks<br/>(Slack/PagerDuty)"]
    end

    BPF --> DECODE --> INFER --> DECIDE --> ACT
    ACT -->|"emit event"| BUS
    BUS --> CORR2
    CORR2 --> GW2 --> DASH2
    CORR2 --> PROM
    CORR2 --> OTLP
    CORR2 --> SPLK
    CORR2 --> DT
    CORR2 --> WH
```

---

## Module Summary Matrix

| Module | Domain | What It Does | Core Tech | eBPF Framework | AI Model | Status |
|--------|--------|-------------|-----------|----------------|----------|--------|
| **Earthworm** 🪱 | Health | K8s cluster heartbeat monitoring, anomaly detection & auto-remediation | Go | cilium/ebpf | ONNX (anomaly) | Helm ✅, Prometheus ✅ |
| **Tlapix** 🦡 | Security | Autonomous TLS certificate lifecycle - detect, predict, renew | Rust | Aya | ONNX (anomaly) | Helm ✅, Prometheus ✅, OTLP ✅ |
| **eBeeControl** 🐝 | Threat | Deception engine - honeytokens, threat classification, pod isolation | TS → Go | Tetragon | Gemini (optional) | Helm ✅, Dynatrace ✅ |
| **Quack** 🦆 | Performance | AI-powered sched_ext CPU scheduling for containers | Go | sched_ext | ONNX (priority) | Splunk ✅ (Helm planned) |
| **OllinAI** 🔮 | Change Intelligence | Deployment risk scoring, DORA metrics, incident correlation, CI/CD supply chain security | TypeScript + Rust | libbpf (agent) | SageMaker (ML) | 🚧 Under Construction |

---

## Shared Libraries (Go)

| Library | Responsibility | Consumers |
|---------|---------------|-----------|
| `titanops-ai` | ONNX inference, pluggable cloud AI backends (Gemini, Bedrock, Vertex, SageMaker) | All modules + Correlation |
| `titanops-k8s` | K8s client, secret reading, pod operations, common patterns | Earthworm, eBeeControl, Quack |
| `titanops-export` | Prometheus metrics, OTLP, Splunk HEC, Dynatrace API, webhooks, ring buffer | All modules + Correlation |
| `titanops-config` | Unified config loading, struct validation, hot reload | All modules + Correlation |

---

## Platform Components

| Component | Purpose | Tech |
|-----------|---------|------|
| `cmd/titanops` | Entry point - wires correlation, gateway, AI, export | Go |
| `correlation/` | Cross-module event correlation, confidence scoring, auto-actions | Go, NATS, Protobuf |
| `gateway/` | REST API serving decisions, actions, audit trail to the dashboard | Go, net/http |
| `cmd/titanops-mcp` | Read-only MCP server (stdio) for AI agents. Calls the gateway `/v1` API with a viewer token. 🟡 Built, not run on a cluster ([mcp-server](mcp-server.md)) | Go, modelcontextprotocol/go-sdk |
| `dashboard/` | Autonomous operations command center (not a metrics dashboard) | React 18, TypeScript, Vite 5 |
| Umbrella Helm chart | One `helm install` for the full platform, modules toggleable | Helm 3, sub-charts |
| NATS event bus | In-cluster pub/sub for real-time module communication (~15MB RAM) | NATS (in Helm) |
| Grafana dashboards | Pre-built JSON dashboards for each module + correlation overview | Grafana JSON |

---

## AI Strategy: Local-First, Cloud-Optional

```
┌──────────────────────────────────────────────────────────┐
│                  TitanOps AI Layer                         │
│                                                           │
│        ┌──────────────────────────────────┐              │
│        │      AI Provider Interface        │              │
│        │  train() · predict() · explain()  │              │
│        └──────┬───────┬───────┬───────┬───┘              │
│               │       │       │       │                   │
│          ┌────┴──┐ ┌──┴───┐ ┌─┴────┐ ┌┴─────┐           │
│          │ Local │ │Gemini│ │Bedrock│ │Vertex│            │
│          │ ONNX  │ │      │ │      │ │      │            │
│          └───────┘ └──────┘ └──────┘ └──────┘            │
│                                                           │
│  Default: Local ONNX ($0, private, no internet needed)    │
│  Optional: Cloud for training & explanations              │
└──────────────────────────────────────────────────────────┘
```

| Tier | Backend | Cost | Use Case |
|------|---------|------|----------|
| 1 (default) | Local ONNX | $0 | Inference, decisions, actions - always works offline |
| 2 (optional) | Cloud ML (Bedrock, Vertex, SageMaker) | $$ | Model training at scale |
| 3 (optional) | LLM (Gemini, Claude, GPT) | $$$ | Natural language explanations, incident reports |

---

## Repository & Versioning Strategy

```
github.com/mercadoalex/
├── titanops/           ← Platform core (this repo)
│   ├── shared/         Shared Go libraries (AI, K8s, Export, Config)
│   ├── correlation/    Cross-module correlation engine
│   ├── gateway/        REST API gateway
│   ├── dashboard/      React command center
│   ├── helm/           Umbrella Helm chart
│   ├── modules/        Platform-managed modules (Earthworm)
│   └── cmd/            Platform entry point
│
├── tlapix/             ← Independent (Rust, Aya eBPF)
├── earthworm/          ← Independent (Go, cilium/ebpf)  
├── ebeecontrol/        ← Independent (TypeScript → Go rewrite planned)
├── quack/              ← Independent (Go, sched_ext)
└── OllinAI-/           ← Independent (TypeScript + Rust, B2B SaaS) 🚧
```

- **Hybrid multi-repo**: each module keeps its identity, history, stars, and independent release cycle
- **Shared libraries** via Go modules with semver (`github.com/mercadoalex/titanops/shared/...`)
- **Umbrella Helm chart** pulls module sub-charts as dependencies
- **One-way dependency**: modules import shared libs → shared libs never import modules

---

## Key Architectural Principles

1. **Pipeline-first**: All data flows as `eBPF Event → Decode → Infer → Decide → Act → Emit → Export`
2. **Lock-free hot path**: No mutexes between kernel event and action execution
3. **Zero-copy internally**: Pass struct pointers through pipeline, serialize only at boundaries
4. **Batch at boundaries**: Accumulate events, flush in batches to export backends
5. **Idempotent exports**: Every event has a UUID - backends can deduplicate safely
6. **Graceful degradation**: If cloud AI is down, fall back to local ONNX; if ONNX unavailable, fall back to rules
7. **Vendor-neutral**: Customer picks their observability backend - we export to all of them

---

## Related open-source projects

The maintained version of this section, with more projects, license notes and a watch list, is [competitive-landscape.md](competitive-landscape.md) (Spanish). The numbers below were verified on the same date and stay as they are.

Verified on **2026-12-30** with `gh api repos/<owner>/<repo>` (stars, license, latest release) and the README of each project
(features). A number can change daily. A claim that was not checked is marked "not verified". This is not a feature
comparison: TitanOps rows use the status labels of [STATUS.md](STATUS.md).

| Project | Stars | License | Latest release | What it is (from its README) | MCP |
|---|---|---|---|---|---|
| [kagent](https://github.com/kagent-dev/kagent) | 4874 | Apache-2.0 | v1.1.1 (2026-12-23) | Kubernetes-native framework for building and running AI agents. Lists itself as a CNCF project (maturity level not verified) | Agents use MCP servers as tools. Ships an MCP server with tools for Kubernetes, Istio, Helm, Argo, Prometheus, Grafana, Cilium. The controller exposes an MCP API |
| [HolmesGPT](https://github.com/HolmesGPT/holmesgpt) (earlier `robusta-dev/holmesgpt`) | 4292 | Apache-2.0 | 0.50.0 (2026-12-19) | Open-source agent that investigates incidents and finds root causes. README: CNCF Sandbox project. Has an operator mode for background health checks and deployment verification | Uses MCP servers as data sources (AWS, Azure, GitHub, GitLab, Confluence and others) |
| [k8sgpt](https://github.com/k8sgpt-ai/k8sgpt) | 8417 | Apache-2.0 | v0.4.41 (2026-10-21) | Scans a cluster with analyzers and uses an LLM to explain the findings | `k8sgpt serve --mcp` (stdio or HTTP) |
| [Inspektor Gadget](https://github.com/inspektor-gadget/inspektor-gadget) | 2999 | Apache-2.0 | v0.59.1 (2026-12-11) | eBPF gadgets for data collection and inspection on Kubernetes and Linux | Separate repository [ig-mcp-server](https://github.com/inspektor-gadget/ig-mcp-server) (29 stars, v0.0.1-beta.5, 2026-05-18): each gadget becomes an MCP tool. README lists a read-only mode and stdio or HTTP |
| [Coroot](https://github.com/coroot/coroot) | 8075 | Apache-2.0 | v1.30.4 (2026-12-21) | Open-source observability with eBPF instrumentation, SLO checks, deployment tracking and AI-assisted root cause analysis | Not verified |

MCP libraries for Go, from the same check (the decision is [A23](decisions.md)):

| Library | Stars | License | Latest release | Last commit (default branch) |
|---|---|---|---|---|
| [modelcontextprotocol/go-sdk](https://github.com/modelcontextprotocol/go-sdk) | 5530 | GitHub shows NOASSERTION. The license file says Apache-2.0 for new contributions and MIT for older ones | v1.9.1 (2026-12-07) | 2026-12-29 |
| [mark3labs/mcp-go](https://github.com/mark3labs/mcp-go) | 9310 | MIT | v1.10.0 (2026-12-16) | 2026-12-30 |
| [metoro-io/mcp-golang](https://github.com/metoro-io/mcp-golang) | 1233 | MIT | v0.16.1 (2026-02-25) | 2025-09-02 |

**Where TitanOps differs, and where it does not.** Several of these projects already expose or consume MCP, and all of them
do some form of AI investigation. TitanOps does not compete there ([decision P4](decisions.md)). The intended difference is on
the action side, and most of it is not built yet:

- Propose and approve are separate permissions (🟡 built in the gateway as scopes, [A16](decisions.md)), and the gateway refuses a role
  that holds both. The tool that lets an agent propose is ⚪ planned (F4). The MCP server that exists today is read-only
  ([mcp-server](mcp-server.md)).
- Signals from kernel-level sources (eBPF, decoys) as input to the same pipeline. Inspektor Gadget and Coroot also use eBPF,
  so the source alone is not a difference. The combination with decoys and human-approved response is the claim of
  [strategy §9](strategy-positioning.md), and it is not demonstrated end to end (⚪).
- The autonomy ladder L0 to L4 ([strategy §4](strategy-positioning.md)) is a design. Ladder enforcement is ⚪ planned.

Whether any of the five projects has a propose-then-approve flow was not checked here. Do not read this table as a claim that
none has.

---

## Business Model

| Tier | Includes | Price |
|------|----------|-------|
| **Open Source** | All 5 modules, Helm charts, Grafana dashboards | Free |
| **Pro** | Correlation engine, managed AI models, priority support | $/node/month |
| **Enterprise** | Custom integrations, SLA, dedicated support, training | Contact |

The open-source modules drive adoption. The correlation engine drives revenue.
