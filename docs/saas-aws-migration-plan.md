# Plan: move the SaaS from Vercel to AWS and align the stack

Implements [ADR 0003](adr/0003-saas-on-aws-and-tech-alignment.md) (**Proposed**; this plan is a draft until the
ADR is accepted). Date: 2026-12-08.

Sizes are rough guesses for one or two engineers, to be replaced with real estimates after Phase 0:
**S** = days, **M** = one to three weeks, **L** = more than a month.

## Principles

1. **Security fixes first.** OllinAI PR #7 closes forged-tenant collector access and a plaintext-secret
   problem. It ships before the migration starts, not after.
2. **Strangler, not big bang.** Run both hosts against the **same DynamoDB tables**, shift traffic by DNS
   weight, and keep the old host until the new one has proven itself. No data migration is needed for the cutover.
3. **No rewrites for alignment's sake.** The language and data policies apply to new work. Existing code moves
   only through a gate with an owner and a date.
4. **Every phase has an exit test and a rollback.**
5. **The wedge continues in parallel.** eBeeControl M1 to M8 runs in customer clusters and does not depend on
   any of this.

## Phase 0: decide and inventory (S)

| Task | Output |
|---|---|
| Accept or amend ADR 0003; answer its open decisions 1 to 3 | ADR status Accepted |
| Set `INTEGRATION_SECRET_ENCRYPTION_KEY` in Vercel as the **interim** key, merge OllinAI PR #7, run the secret migration | Fix live. KMS replaces the key in Phase 2 |
| Inventory what exists: AWS accounts and regions, OpenTofu or Terraform state and where it lives, DynamoDB tables and sizes, Lambda functions, EventBridge rules, SQS queues, the IAM user whose keys Vercel holds, domains and DNS, Vercel project settings, every environment variable, every URL customers call (webhooks, collector) | A one-page inventory. Anything not found is listed as unknown |
| Budgets and alarms on the AWS account(s) | Spend cap and alert |
| Start the license decision (ADR 0003, open decision 5) | Owner and date |
| Freeze new technologies until the policy is accepted | Rule recorded |

**Exit:** inventory reviewed; no unknown that blocks Phase 1.

## Phase 1: AWS foundation (M)

| Task | Notes |
|---|---|
| Account structure: production, staging, tooling, test clusters (for tier T3) | AWS Organizations |
| Infrastructure as code in one repository layout, remote state with locking | OpenTofu (decided). Reuse `OllinAI-/infra/terraform` where it fits, after checking that it runs unchanged. Modules follow the Cloud API contract in ADR 0003 |
| Network: VPC across zones, private subnets, endpoints for AWS APIs | |
| EKS cluster with Karpenter and Cilium in staging, then production | Verify the Cilium-on-Auto-Mode question first (ADR decision 9). Fall back to ECS Fargate if ADR open decision 1 says so |
| ECR, with image scanning and signing | |
| Route 53 and ACM for the domains; CloudFront and WAF in front | |
| GitHub Actions to AWS by OIDC; no static keys in CI. Delivery is push-based (`helm upgrade` by an assumed role) | Needs the shared `.github` repository for reusable workflows |
| Secrets Manager and KMS; a key for integration secrets | |
| Logging, metrics and alarms baseline (OpenTelemetry to CloudWatch or managed Prometheus) | |
| Backups for DynamoDB (point-in-time recovery on) and a restore test | RPO and RTO targets set by the owner |
| Break-glass access and an access review | |

**Exit:** a hello-world service deployed to staging by pipeline, reachable over HTTPS, reading a secret by
role, with logs and an alarm that fires in a test.

## Phase 2: containerize and stage OllinAI (M)

| Task | Notes |
|---|---|
| Next.js `standalone` output, Dockerfile, health and readiness endpoints | |
| Helm chart and deploy to staging | Same chart shape the customer-facing components use |
| Replace the IAM user keys with a role (EKS Pod Identity) for DynamoDB, SQS, EventBridge | The Vercel keys are not copied over |
| Move integration-secret encryption to **KMS envelope encryption**; keep decryption of ciphertext made with the interim key until all rows are re-encrypted | Code change in `src/lib/integrations/secret.ts` and `secret-box.ts`, with tests |
| Run the unit tests, the Playwright suite and a webhook and collector signature check against staging | Signatures must stay valid so senders change nothing |
| Compare latency and error rate with the Vercel deployment under the same load | Record p50, p95, p99 |
| Resolve Vercel-specific behavior: revalidation, function time limits (webhooks 10 s, collector 10 s), middleware, preview deployments | Replace previews with per-PR environments only if wanted |

**Exit:** the staging deployment passes the full suite, signed collector and webhook requests succeed, p95 is
within an agreed margin of Vercel, and no static AWS key exists in staging.

## Phase 3: cutover (S to M)

1. Lower DNS TTLs a few days before.
2. Deploy to production on AWS, pointing at the **same** DynamoDB tables as Vercel.
3. Route 53 weighted records: 5%, then 25%, then 50%, then 100%, holding at each step while watching error
   rate, p95 and the signature-failure rate.
4. **Rollback** at any step: set the AWS weight to 0. This works because both hosts use the same data.
5. Keep Vercel serving for at least two weeks after 100%.
6. Then: delete the Vercel project and its environment variables, **revoke the IAM user keys**, and rotate
   the interim encryption key out in favor of KMS.

**Exit:** two weeks at 100% with error rate and latency within targets, Vercel removed, no static cloud keys left.

## Phase 4: align and converge (L, gated)

Each item is a **decision gate**, not a promise.

| Gate | Question | Trigger |
|---|---|---|
| Data access | Put OllinAI's DynamoDB access behind a repository interface | Start after Phase 3 |
| Platform persistence | PostgreSQL for incidents, audit and approvals in the platform (needed by the self-hosted edition too) | When the wedge needs durable approvals (eBeeControl M5) |
| OllinAI data | Move OllinAI from DynamoDB to PostgreSQL? | A customer needs a self-hosted OllinAI, or Azure or GCP is requested, or cost data says so |
| UI | One React SPA for the in-cluster and SaaS dashboards | When the multi-cluster view is built |
| TypeScript exceptions | Port eBeeControl and OllinAI's backend to Go? | After the wedge proof and first customers; review date set in Phase 0 |
| Other clouds | Azure or Google Cloud adapters | A paying customer asks |

## Risks

| Risk | Mitigation |
|---|---|
| Migration delays the security fixes | Principle 1: ship PR #7 first |
| Operating a cluster and a database is new load | Managed options (Karpenter, Aurora), small footprint, runbooks, and the ECS fallback |
| Latency or behavior differences from Vercel | Phase 2 comparison and weighted cutover |
| Unknown infrastructure surfaces during inventory | Phase 0 exit criterion |
| Cost surprises | Budgets in Phase 0, cost review at each exit |
| License decision blocks the SaaS launch | Started in Phase 0 |
| Team capacity: SaaS migration competes with the eBeeControl wedge | The two have separate owners or are sequenced explicitly. The wedge keeps priority until its first proof |

## Not covered here

SOC 2 or other compliance, billing and metering, SSO and SCIM (needs the authentication ADR), multi-region
disaster recovery, and the multi-cluster dashboard design. Each needs its own plan.

## What has not been checked

This plan was written from the repository contents. I have not seen the AWS accounts, the Vercel project
settings, the OpenTofu or Terraform state or any cost data. Phase 0 exists to replace those assumptions with facts.
