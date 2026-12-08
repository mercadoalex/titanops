# ADR 0003: SaaS on AWS first, and one technology policy for the portfolio

- Status: Proposed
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
  as code in HCL (Terraform or OpenTofu).
- **AWS-native edges, behind a thin interface:** object storage (S3), queues (SQS, EventBridge), key
  management (KMS, Secrets Manager), DNS and certificates (Route 53, ACM), CDN and WAF (CloudFront, WAF).
  Business code talks to the interface, so a later Azure or Google adapter replaces one file, not the system.

### 3. Compute: Amazon EKS with Auto Mode

The control plane of the SaaS runs on Kubernetes. Reasons: we build Kubernetes software and need the skills
anyway, the same Helm charts later deploy to AKS or GKE, we test our product on EKS already (tier T3 in
ADR 0002), and we dogfood. EKS Auto Mode has AWS run the node layer, which removes most of the operating
cost that made ECS look simpler.

Condition: if the team that will operate it is one to three people and has no Kubernetes operations
experience, use **ECS Fargate** first and move later. See the options below.

### 4. Language policy

| Use | Language |
|---|---|
| Backend services, controllers, gateway, CLIs, anything that runs in a cluster | **Go** |
| Web UI | **TypeScript + React** |
| eBPF kernel programs | **C** |
| eBPF userspace agents that already exist (Tlapix, OllinAI agent) | **Rust**, kept as is. No new Rust components |
| Tooling, scripts, ML experiments | Python, never shipped as a service |

No new language without an ADR. **Existing code is not rewritten because of this policy.** The exceptions
(eBeeControl in TypeScript, OllinAI's backend in TypeScript) are listed with an owner and a review date in
the migration plan, and they are reviewed after the eBeeControl wedge proof and after there are customers.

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
- Images in ECR, signed and scanned. Deploys by GitOps (Argo CD or Flux), decided in Phase 1.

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
| **EKS Auto Mode** (chosen) | Same Helm charts everywhere. Dogfooding. Portable to AKS and GKE. AWS manages nodes, scaling and patching | Kubernetes skills needed. Control plane fee. Auto Mode adds a per-node fee and gives up some tuning control |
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
- We take on operations (a cluster, a database, upgrades, on-call). Mitigated by managed services (Auto Mode,
  Aurora) and by keeping the first production footprint small.
- The migration touches a service with open security fixes. It is sequenced after those fixes ship.
- The database decision is the expensive one to reverse. It is gated and reversible until OllinAI's data moves.
- The open-core plus SaaS model needs a **license decision** first. A permissive license lets cloud providers
  resell the hosted product. This must be settled before the SaaS launch.

## Open decisions

1. **Team size and Kubernetes experience** of whoever operates the SaaS (EKS Auto Mode versus ECS Fargate).
2. **Database:** accept PostgreSQL as primary, and when to migrate OllinAI (the gate).
3. **Authentication provider.**
4. **GitOps tool** (Argo CD or Flux) and **Terraform versus OpenTofu**.
5. **License** for the open-source parts.
6. **Region(s)** and data-residency promises. OllinAI's design mentions cross-account residency. That is not
   audited here.
7. **Whether the TypeScript exceptions** (eBeeControl, OllinAI backend) move to Go, and when.
