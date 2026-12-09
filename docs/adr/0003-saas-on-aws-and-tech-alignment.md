# ADR 0003: SaaS on AWS first, and one technology policy for the portfolio

- Status: Proposed. Stack items marked **Decided** were chosen by the project owner on 2026-12-08
- Date: 2026-12-08
- Deciders: project owner
- Related: [ADR 0001](0001-vendor-neutral-integration.md) (neutral integrations), [ADR 0002](0002-kubernetes-scope.md) (Kubernetes-only), OllinAI ADR-001 (Next.js on Vercel, accepted 2026-06-03, superseded in part by this ADR if accepted)

## Context

Today the technology choices were made per repository, not for the portfolio:

| Area | What exists |
|---|---|
| Platform and gateway | Go. In-cluster dashboard: React + Vite |
| Modules | Go (Earthworm, Quack), Rust (Tlapix, OllinAI agent), TypeScript (eBeeControl), C (eBPF kernel code) |
| OllinAI SaaS | Next.js on Vercel, DynamoDB, SQS, EventBridge, Lambda, ECR. AWS credentials are an IAM user's long-lived keys stored as Vercel environment variables |
| Data | Platform stores are in memory. OllinAI uses DynamoDB. Nothing is shared |

The business model is open core plus a hosted SaaS. The SaaS runs on **AWS first**. Azure and Google Cloud
may come later, if customers ask. Each new repo or service that picks its own stack raises the cost of
every later change, so the choices need one owner and one written policy.

Constraints that shape the options:

- The open-source product runs **in the customer's cluster** ([ADR 0002](0002-kubernetes-scope.md)). Whatever
  it stores must run there. DynamoDB does not.
- AWS App Runner stopped accepting new customers on 2026-04-30, and AWS points to ECS Express Mode
  ([AWS notice](https://docs.aws.amazon.com/apprunner/latest/dg/apprunner-availability-change.html)). It is not an option.
- The security fixes in OllinAI PR #7 should reach production before any migration, so the migration cannot
  block them.

## Decision (proposed)

### 1. Hosting

- The SaaS runs on **AWS**, in separate accounts for production, staging, tooling and test clusters.
- Vercel is retired for production once the migration plan's cutover succeeds.
- Azure and Google Cloud are **not built now**. They are supported only when a paying customer asks, and the
  core is kept portable so that remains possible (see rule 2).

### 2. Portability rule

Be portable where it is cheap, and AWS-native where operations value is high.

- **Portable core:** containers, Kubernetes manifests (Helm), PostgreSQL, OpenTelemetry, OIDC, and infrastructure
  as code in HCL (OpenTofu).
- **AWS-native edges, behind a thin interface:** object storage (S3), queues (SQS, EventBridge), key
  management (KMS, Secrets Manager), DNS and certificates (Route 53, ACM), CDN and WAF (CloudFront, WAF).
  Business code talks to the interface, so a later Azure or Google adapter replaces one file, not the system.

### 3. Compute: Amazon EKS (standard) with Karpenter and Cilium

The control plane of the SaaS runs on Kubernetes. Reasons: we build Kubernetes software and need the skills
anyway, the same Helm charts later deploy to AKS or GKE, we test our product on EKS already (tier T3 in
ADR 0002), and we dogfood.

**Why standard EKS and not Auto Mode.** The owner wants Cilium as the CNI, for one network model and one
NetworkPolicy and observability story across clouds (Azure's AKS offers Azure CNI powered by Cilium, and
GKE's Dataplane V2 is Cilium-based). EKS Auto Mode manages pod networking itself, and its documentation says
the VPC CNI configuration options do not apply
([AWS docs](https://docs.aws.amazon.com/eks/latest/userguide/auto-networking.html)). I found no AWS statement that
lets Cilium replace the networking layer in Auto Mode. **This needs to be verified against current AWS
documentation or a test cluster before the cluster is built**; if Auto Mode does allow it, the choice reopens.
On standard EKS, Cilium either replaces the VPC CNI or runs chained to it, and nodes come from managed node
groups or Karpenter (Bottlerocket or Amazon Linux). The cost is that we patch and upgrade nodes ourselves.

Condition: if the team that will operate it is one to three people and has no Kubernetes operations
experience, use **ECS Fargate** first and move later. See the options below.

### 4. Technology stack

| Use | Choice | Status |
|---|---|---|
| Backend services, controllers, gateway, CLIs, anything that runs in a cluster | **Go** | **Decided** |
| Web UI | **TypeScript + React** | **Decided** |
| eBPF kernel programs | **C** | **Decided** |
| Scripts and utilities | **Python and Bash** (never shipped as a service) | **Decided** |
| Infrastructure as code | **OpenTofu** (open-source fork of Terraform, same HCL). HashiCorp Terraform is no longer open source (BSL), and an open-source project that also sells a SaaS should not depend on it | **Decided** (confirmed by the owner on 2026-12-08) |
| CI/CD | **GitHub Actions** | **Decided** |
| eBPF userspace agents | **Go** (cilium/ebpf with bpf2go). Rust only by a documented exception | **Decided** |

Rules that go with the decisions:

- No new language or build system without an ADR.
- **Existing code is not rewritten because of this policy.** The exceptions (eBeeControl in TypeScript, OllinAI's
  backend in TypeScript, Tlapix and the OllinAI agent in Rust) are listed with an owner and a review date in the
  migration plan.
- Bash: `set -euo pipefail`, checked with ShellCheck, and moved to Python when it grows past a page.
  Python: pinned dependencies, run in CI with a linter.
- OpenTofu: remote state with locking, modules per concern, `tofu fmt` and validation in CI. Providers
  (AWS, Azure, Google) are the same ones Terraform uses. Existing HCL from `OllinAI-/infra/terraform` should run
  unchanged, which Phase 0 checks.
- GitHub Actions: actions pinned by commit SHA, OIDC to AWS (no stored keys), reusable workflows from the shared
  `.github` repository, least-privilege `permissions`. Tests that need a real kernel (tier T2) or a real cluster
  (T3) run on self-hosted or cloud-provisioned runners that the workflow creates through OIDC.
- Delivery to the cluster starts **push-based**: the workflow runs `helm upgrade` with a role it assumes through
  OIDC. Adopting a pull-based GitOps controller (Argo CD or Flux) is deferred until drift or multiple environments
  make it worth a new component.

### 5. Data

- **PostgreSQL is the primary store going forward** (Amazon Aurora PostgreSQL in the SaaS, any Postgres in a
  customer cluster). Tenancy by tenant column plus row-level security, with tests that prove isolation.
- OllinAI stays on DynamoDB **until a decision gate** (see migration plan). Its data access is put behind a
  repository interface first, so the store can change without touching the business code.
- No third store without an ADR.

### 6. Security and delivery basics

- No long-lived cloud keys. GitHub Actions to AWS by OIDC. Workloads use IAM roles for service accounts
  (EKS Pod Identity or IRSA).
- Secrets in AWS Secrets Manager. Encryption keys in **KMS with envelope encryption**. This replaces the single
  `INTEGRATION_SECRET_ENCRYPTION_KEY` environment variable from OllinAI PR #7 once the migration lands.
- Images in ECR, signed and scanned.

## The "Cloud API" model

The owner asked for a Cloud API model so a later move to another cloud is cheap, and confirmed that "Cloud
API" means the **concept** (a stable interface between our stack and any cloud), not an AWS feature. This ADR
defines the concept in three layers and applies it.

| Layer | What it is | Choice |
|---|---|---|
| **Provisioning** | The contract between our stack and a cloud: what a "cluster", "network", "database", "queue", "bucket", "key" and "identity" look like to us | **OpenTofu modules with a fixed interface.** One module per concept, with the same inputs and outputs, and one implementation per cloud (`modules/aws/*` now, `modules/azure/*` and `modules/gcp/*` only when needed). Environment code calls the contract, never a provider resource directly |
| **Application** | What the Go services call at runtime | **Ports and adapters** for the few AWS-native services we use: a queue, a blob store, a key manager. Everything else is a standard protocol (Postgres wire, S3 API, OTLP, OIDC) or Kubernetes-native (cert-manager, external-dns, External Secrets Operator, Cilium) |
| **Control plane** | A Kubernetes API for cloud resources (Crossplane, AWS Controllers for Kubernetes, Cluster API) | **Not now.** Revisit when we need per-tenant dynamic provisioning or customers want the platform deployed in their own cloud account (bring your own cloud) |

Why not Crossplane now: it adds a control plane and provider maintenance that an OpenTofu contract does not
need. Compositions turn groups of cloud resources into one custom API
([Crossplane compared](https://controlplane.com/blog/post/modular-infrastructure-kubernetes-crossplane-kro)).
That is valuable when resources are created on demand, which a first SaaS release does not do. AWS Controllers
for Kubernetes is AWS-only, so it does not help portability. Cluster API manages cluster lifecycle across
clouds and is worth a look for tier T3 test clusters, not for the SaaS control plane.

In AWS terms the "Cloud API" is therefore not an AWS feature. It is the interface we define above, with AWS as
the first implementation.

## Where the coupling to AWS actually is

"Tied to AWS" needs to be concrete. Kubernetes workloads, Helm charts, Postgres, OpenTelemetry and the Go and
TypeScript code are portable. The coupling sits in a short list. Leaving is a bounded piece of work per row, done
only when a customer asks (nothing is built for Azure or Google Cloud now).

| Layer | AWS service | Equivalent elsewhere | Exit cost | How we limit it |
|---|---|---|---|---|
| Cluster | EKS, Karpenter node pools | AKS, GKE | Low to medium: new OpenTofu module and node settings. Charts and the Cilium setup are unchanged | Keep node and Karpenter specifics in one module |
| Workload identity | Pod Identity or IRSA | Azure and GKE workload identity | Low: same idea, different annotations and IaC | One identity module |
| Ingress and DNS | ALB controller, ACM, Route 53 | Application Gateway or Front Door, Cloud Load Balancing | Low to medium: annotations and certificates differ | Prefer the Gateway API where it covers the case |
| **Relational data** | **Aurora PostgreSQL** | Azure Database for PostgreSQL, Cloud SQL, AlloyDB | **Low:** standard SQL and drivers | Use only common Postgres features |
| **Key-value data** | **DynamoDB (OllinAI today)** | No true equivalent (Cosmos DB, Bigtable and Firestore differ in model) | **High:** the data model and access code must change | Repository interface, then the Postgres gate in the plan. **This is the real lock-in** |
| Queues and events | SQS, EventBridge | Service Bus, Event Grid, Pub/Sub | Medium: delivery semantics differ (ordering, dead letters, visibility timeout) | A queue interface with contract tests that pin the semantics we rely on |
| Object storage | S3 | Blob Storage, Cloud Storage | Low | Storage interface |
| Keys and secrets | KMS, Secrets Manager | Key Vault, Cloud KMS and Secret Manager | Low: envelope encryption is the same pattern | Key interface; External Secrets Operator for pod secrets |
| Edge | CloudFront, WAF | Front Door, Cloud CDN and Armor | Medium, configuration only | Keep rules in IaC, not in code |
| Observability | CloudWatch, managed Prometheus | Azure Monitor, Cloud Monitoring | Low if we emit OpenTelemetry and Prometheus formats | Do not call CloudWatch APIs from services |
| IaC | OpenTofu AWS provider | OpenTofu Azure and Google providers | Medium: the HCL is rewritten per cloud, the structure is not | Module boundaries that follow the rows above |
| CI trust | GitHub OIDC to AWS | GitHub OIDC to Azure and Google | Low | Role names and trust policies in one module |

"Until there are adapters" therefore means: until someone writes the Azure or Google module and the three or four
interface implementations (queue, storage, keys, and the data store for OllinAI). It is not a technical barrier,
and for a team that already operates these services it is mostly OpenTofu work and one data-layer decision.

## Options considered

### Hosting

| Option | Pros | Cons |
|---|---|---|
| **A. Stay on Vercel + AWS** | Nothing to do. Fast UI deploys | Two clouds in every request. Long-lived AWS keys. Harder for customers who require VPC, private networking or AWS-only vendors. Does not match the Kubernetes identity or the self-hosted edition |
| **B. All on AWS** (chosen) | One cloud, IAM roles, VPC, one bill, one security story. Matches the buyer base that expects AWS. Possible AWS startup credits (to check) | We operate more. Migration cost. Tied to AWS until adapters exist |
| **C. Multi-cloud from day one** | Maximum reach | Largest cost and slowest start. Premature: no customer has asked |

### Compute on AWS

| Option | Pros | Cons |
|---|---|---|
| **EKS standard + Karpenter + Cilium** (chosen) | Same Helm charts and the same CNI model everywhere. Dogfooding. Portable to AKS and GKE. Full control of the network layer | Kubernetes skills needed. We patch and upgrade nodes. Control plane fee |
| **EKS Auto Mode** | AWS manages nodes, scaling and patching | Manages pod networking itself, so Cilium is not an obvious fit (verify). Per-node management fee. Less tuning control |
| **ECS Fargate** (or ECS Express Mode) | Least operations. No cluster to upgrade | AWS-only deployment definitions. A later Azure or GCP move re-does the deployment layer |
| **Lambda** (for example Next.js through OpenNext) | Scales to zero. Cheap at low volume | Cold starts, execution limits, harder local parity, AWS-only, awkward for long-lived connections |
| **App Runner** | Simple | Closed to new customers since 2026-04-30. Out |

### Frontend delivery

| Option | Pros | Cons |
|---|---|---|
| **Next.js container (standalone output) on EKS** (first step) | Moves OllinAI as is. No rewrite. Keeps server components and revalidation | Next.js server to operate. Two UI stacks remain for now |
| **One React SPA** (Vite) shared by the in-cluster dashboard and the SaaS, served from S3 + CloudFront, against Go APIs | One UI codebase, trivial to self-host, cheap, no Node server | Rewrite of OllinAI's UI and API routes. Loses server rendering (little value behind a login) |
| **Static marketing site apart from the app** | SEO without a server in the app | One more project |

Chosen: take the first step now and keep the SPA convergence as a decision gate, not a promise.

### Data

| Option | Pros | Cons |
|---|---|---|
| **Keep DynamoDB everywhere** | No migration. Partition keys give physical tenant isolation. Very low operations | AWS-only. Does not run in a customer cluster, so the open-source edition needs a second store anyway. Awkward for relational questions (correlation, DORA joins) |
| **PostgreSQL as primary** (chosen) | Runs everywhere, including the customer's cluster. Relational queries. Large ecosystem. Row-level security | Isolation depends on policies and tests, not on the storage layout. Migration cost for OllinAI. Aurora costs more than DynamoDB at low volume |
| **Both, permanently** | Each where it is strongest | The complexity this ADR exists to avoid |

### Messaging

SQS and EventBridge for SaaS ingestion, behind an interface. In the cluster the platform keeps in-process
events now, and NATS stays a later option. Not decided further here.

### Authentication

Open. OllinAI uses NextAuth with JWT. Enterprise SSO and SCIM are on the roadmap. Candidates: Amazon Cognito
(AWS-native, limited UX), a hosted provider such as WorkOS, or Keycloak (portable, more operations). Needs its
own ADR before SSO work starts.

## Consequences

Good:
- One cloud and one set of rules for new work. Fewer places to forget a security control.
- The self-hosted and SaaS editions share a datastore, a UI path and Helm charts.
- No long-lived cloud keys. Key management through KMS.

Costs and risks:
- We take on operations (a cluster, a database, upgrades, on-call). Mitigated by managed services (Karpenter, Aurora) and by keeping the first production footprint small.
- The migration touches a service with open security fixes. It is sequenced after those fixes ship.
- The database decision is the expensive one to reverse. It is gated and reversible until OllinAI's data moves.
- The open-core plus SaaS model needs a **license decision** first. A permissive license lets cloud providers
  resell the hosted product. This must be settled before the SaaS launch.

## Open decisions

1. **Team size and Kubernetes experience** of whoever operates the SaaS (standard EKS versus ECS Fargate).
2. **Database:** accept PostgreSQL as primary, and when to migrate OllinAI (the gate).
3. **Authentication provider.**
4. ~~GitOps tool, IaC and CI/CD~~ **Decided:** OpenTofu, GitHub Actions, push-based delivery first.
5. ~~License for the open-source parts~~ **Decided: Apache License 2.0.** Still open: the copyright holder named in `LICENSE` and `NOTICE`, and the provenance of Quack (see the plan).
6. **Region(s)** and data-residency promises. OllinAI's design mentions cross-account residency. That is not
   audited here.
7. **Whether the TypeScript exceptions** (eBeeControl, OllinAI backend) move to Go, and when.
8. ~~eBPF userspace agents~~ **Decided:** Go. Rust by documented exception. Existing Rust (Tlapix, OllinAI agent) stays until a rewrite is justified.
9. **Cilium on EKS:** confirm whether Auto Mode can host it, then replace-versus-chain on standard EKS.
10. **Meaning of "Cloud API":** confirm that the three layers above match what the owner had in mind.
