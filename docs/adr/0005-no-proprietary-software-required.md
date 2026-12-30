# ADR 0005: No proprietary software is required to run TitanOps

- Status: Proposed. The owner decided the rule on 2026-12-30 (accepted in principle). The design details, the
  inventory actions and the DynamoDB question are open
- Date: 2026-12-30
- Deciders: project owner
- Related: [ADR 0001](0001-vendor-neutral-integration.md) (neutral integrations),
  [ADR 0002](0002-kubernetes-scope.md) (Kubernetes only),
  [ADR 0003](0003-saas-on-aws-and-tech-alignment.md) (SaaS on AWS, technology policy),
  [ADR 0004](0004-core-topology.md) (core topology),
  [third-party code policy](../third-party-code-policy.md),
  [DynamoDB evaluation](../dynamodb-evaluation.md)

## Context

TitanOps is one modular product. The `titanops` repository is the integrator and core. Each module
(Earthworm, Tlapix, eBeeControl, Quack, OllinAI, Lactifluus and others) can be developed and run on its own,
and the strategy is that they complement each other.

The product is open core under Apache-2.0 ([ADR 0003](0003-saas-on-aws-and-tech-alignment.md), decision L1 in
the [decision log](../decisions.md)). ADR 0001 already makes outputs vendor-neutral: OTLP and Prometheus in,
CloudEvents out, and `Sink`, `Source` and `Enricher` as the extension points. The code does not fully follow
that yet. Some modules cannot start, or cannot ship their chart, without a commercial product. The inventory
below, taken from `main` of each repository, shows where.

The owner's decision on 2026-12-30:

1. Remove every proprietary dependency from what TitanOps needs in order to run.
2. Splunk and Dynatrace may stay as **optional integrations**. They are not a priority.
3. DynamoDB is different from the others and must be **evaluated**, not removed by rule. The evaluation is in
   [dynamodb-evaluation.md](../dynamodb-evaluation.md). This ADR does not decide it.

## Decision (proposed)

### 1. The rule

**A user must be able to install, run, test and operate every TitanOps module, and the platform as a whole,
using only open-source software and open protocols, on any conformant Kubernetes cluster.**

A proprietary product may appear only as an **optional adapter**: off by default, not imported by any
default code path, not needed by any test that gates a merge, and removable without changing core behavior.

### 2. What counts as proprietary

| Counts as proprietary | Example in the TitanOps modules |
|---|---|
| Closed-source software or service | Splunk Enterprise and its search and HEC APIs, Dynatrace, Datadog |
| A service whose API only one vendor implements, so the vendor cannot be replaced | Vercel KV, Amazon DynamoDB, Amazon SQS and EventBridge, Gemini API |
| A source-available licence that is not approved by the Open Source Initiative, such as BSL, SSPL, the Elastic licence, Commons Clause, or a vendor licence with usage limits or telemetry conditions | CockroachDB since 24.3 ([licensing FAQ](https://docs.cockroachlabs.com/docs/stable/licensing-faqs)), ScyllaDB since 2025.1 ([ScyllaDB announcement](https://www.scylladb.com/2024/12/18/why-were-moving-to-a-source-available-license/)), HashiCorp Terraform (already excluded by ADR 0003) |
| A hosting platform that the product cannot run without | Vercel, for the OllinAI web app |

| Does not count as proprietary | Why |
|---|---|
| Open-source licences approved by the OSI, including copyleft ones (AGPL, GPL, MPL) | They are open. The [third-party code policy](../third-party-code-policy.md) still decides how we may use them. For example Koney (AGPL-3.0, [project page](https://github.com/dynatrace-oss/koney)) is open source, and we only talk to it through its Kubernetes resources |
| Tools that speak an open protocol, whoever runs them | A customer may send OTLP to Datadog. TitanOps does not depend on Datadog for that |
| A cloud provider as a place to run the open-source product | Running on AWS is a hosting choice (section 4). Requiring an AWS API in the core is not |
| Commercial support or a managed offering of open-source software | Buying a managed PostgreSQL is fine. The software is the same |

When a case is unclear, apply one test: **can a third party replace this component with an open-source one
without changing TitanOps code, only configuration?** If not, it is proprietary for this rule.

### 3. Open protocols and formats we build on

These are the allowed contracts. Anything else must sit behind an adapter.

| Need | Open choice |
|---|---|
| Metrics, traces, logs in | OpenTelemetry (OTLP), Prometheus exposition and remote write |
| Events out | CloudEvents (ADR 0001), webhooks over HTTPS, OTLP logs |
| Primary store | PostgreSQL (proposed in ADR 0003 and decision A10) |
| Queue and bus | NATS (ADR 0004) or a Postgres-backed queue. A queue interface for the SaaS edge |
| Identity | OIDC, SAML, Kubernetes ServiceAccount tokens, SPIFFE-style short-lived identities |
| Secrets and keys | Kubernetes Secrets with an external-secrets interface, cert-manager |
| Infrastructure as code | OpenTofu (ADR 0003) |
| Packaging | Helm charts, OCI images |
| AI and models | Local ONNX or other local inference by default. Hosted models only as adapters |

### 4. Hosting is a deployment choice

Where we run the hosted SaaS is separate from what the product requires. ADR 0003 stays valid: the SaaS runs
on AWS first and leaves Vercel. The rule adds one condition: the hosted SaaS may use AWS-native services, but
only **behind an interface that has an open default**, as ADR 0003 already requires for queues, object storage
and keys. The open-source distribution never needs them. The product does not need a hosting vendor's CI,
registry or runtime to start.

GitHub and GitHub Actions are the development platform (decision S7). They are outside this rule, because a
user does not need them to run TitanOps. If the owner wants the build itself to be reproducible without GitHub,
that is a separate decision.

### 5. Consequences

Good:

- A customer can adopt TitanOps with no purchase, and a security team can review every component.
- The claim "open source, vendor-neutral" becomes checkable instead of aspirational.
- Optional adapters stay useful for customers who already run Splunk, Dynatrace or Datadog.

Costs:

- Quack, eBeeControl and OllinAI need code changes (inventory below). The estimate is in section 8.
- Features that exist only because of a proprietary product (for example Davis AI context from Dynatrace, or the
  Splunk AITK scoring mode in Quack) become adapters or are dropped from the default path.
- Some hackathon-era choices are reversed: Dynatrace as eBeeControl's context source, CockroachDB Serverless
  for BrainOps memory, Gemini as the default report generator.
- DynamoDB stays unresolved until the evaluation has numbers. Until then OllinAI keeps using it and the SaaS
  work that depends on it should not be started blindly.

### 6. Rejected alternatives

| Alternative | Why rejected |
|---|---|
| Keep the status quo and call the integrations "optional" in the docs | Quack refuses to start without Splunk settings and the eBeeControl chart always reads a Dynatrace token. The docs would be false |
| Ban every commercial vendor, including as adapters | Customers already run Splunk, Dynatrace and Datadog. Sinks and enrichers for them serve adoption and keep ADR 0001 true. The owner chose to keep them as optional integrations |
| Ban all AWS services | The SaaS runs on AWS (ADR 0003). Banning the provider adds cost without helping the open-source user |
| Decide DynamoDB now by rule | The owner asked for a fair evaluation. A rule would pre-empt it |
| Allow source-available databases because they are free to download | The licences add conditions (revenue limits, telemetry, hosting limits) that an Apache-2.0 product cannot pass on to users |

### 7. Enforcement design: an "independence check" in CI (design only)

Nothing below is built. It is the design for the follow-up work.

1. **Denylist scan of default paths.** A script in `scripts/` reads a versioned denylist file
   (`docs/independence/denylist.yaml`) with Go import prefixes, npm and crate names, container image names,
   hostnames and environment variable prefixes: for example `@vercel/`, `@aws-sdk/client-dynamodb`,
   `dynatrace.com`, `SPLUNK_`, `DT_`, `DD_API_KEY`, `cockroachlabs`. It fails if any appears in code or config
   outside the allowed adapter directories (`**/adapters/**`, `shared/titanops-export/<vendor>*.go`).
2. **Adapter boundary.** Each adapter lives in its own package or module, registered by name and disabled by
   default. A Go `depguard` rule (or the equivalent for each language) forbids the core packages from importing
   an adapter package.
3. **Chart renders clean.** `helm template` runs with default values and with no vendor values. The check fails
   if the output mentions a denylisted name, mounts a vendor Secret, or sets a vendor environment variable.
4. **Dependency licence gate.** The licence scanner from decision F1.12 (go-licenses, cargo-deny, an npm
   equivalent) fails on BSL, SSPL, Elastic, Commons Clause and unknown licences. The allowed list is the one in
   the third-party code policy.
5. **End-to-end with every adapter off.** The existing kind workflow
   (`.github/workflows/e2e-kind.yml`, see [e2e-kind.md](../e2e-kind.md)) is the base. It must pass with all
   vendor adapters disabled and no vendor credentials in the environment. A second, optional job enables an
   adapter against a mock server to prove the adapter still works.
6. **Default-start test per module.** Each module has a test that starts it with an empty configuration and
   asserts that it reaches Ready. This catches the Quack case, where `Validate()` rejects an empty Splunk URL.
7. **Exception process.** A proprietary dependency in a default path needs an entry in
   `docs/independence/exceptions.md` with owner, reason, the open replacement, and an **expiry date**, the same
   model as the security exceptions. CI fails when an exception is past its expiry. Exceptions are reviewed by
   the project owner.

The check starts as a non-blocking report in each repository, then becomes blocking per repository when its
inventory rows are closed.

### 8. Effort estimate

These are rough engineering days for one person who knows the code. They are estimates, not measurements, and
the uncertainty is wide, especially for OllinAI.

| Work | Estimate | Notes |
|---|---|---|
| Independence check (items 1 to 4, 6, 7 above) | 4 to 6 days | Plus 1 to 2 days per repository to wire it in |
| Quack: make Splunk an adapter, remove it from `Validate()`, keep the neutral emitter as default | 4 to 6 days | `neutral/` already exists. The Splunk app and AITK mode move to an adapter folder |
| eBeeControl: replace Dynatrace as required context and sink with Kubernetes and Tetragon context, keep Dynatrace as an enricher and sink | 6 to 10 days | Chart secret becomes conditional. The largest code surface (see inventory) |
| eBeeControl: Gemini behind a model interface, local or rule-based default | 2 to 3 days | A fallback already exists |
| titanops: BrainOps memory store on PostgreSQL instead of CockroachDB Serverless, or drop the Terraform resource | 2 to 4 days | Depends on whether BrainOps is built |
| OllinAI: leave Vercel (rate limit store, env sync, URLs, deploy) | 5 to 10 days | Largely covered by the [migration plan](../saas-aws-migration-plan.md) |
| OllinAI: DynamoDB | Not estimated here | Depends on the option chosen in the [evaluation](../dynamodb-evaluation.md). Between nearly zero and many weeks |
| Total without DynamoDB | about 25 to 40 days | |

## Appendix A: Inventory of proprietary and source-available dependencies

Method: fresh shallow clones of `origin/main` for each repository on 2026-12-30, then a text search of code,
configuration, charts, Terraform and workflows for `vercel`, `dynatrace`, `splunk`, `datadog`, `dynamodb`,
`gemini|vertex|bedrock`, `cockroach` and AWS SDK names. Lock files were excluded. The commits are Quack
`d629ab8`, Earthworm `712d4c7`, eBeeControl `144bddd`, OllinAI `b024bf3`, db-sensor-operator `2a1df7a`, Tlapix
`c328685`, and titanops `origin/main` `80bd230`. Counts of files are for orientation and include docs. The path
is the evidence.

Classes:

- **REQUIRED**: the component cannot start, or the chart or deploy cannot complete, without it.
- **DEFAULT PATH**: on by default, or imported by the default build, but a fallback or switch exists.
- **OPTIONAL ADAPTER**: off by default and isolated. Allowed by this ADR.

| # | Repository | Dependency | Class | Evidence (path in that repository) | Openness | Action |
|---|---|---|---|---|---|---|
| 1 | quack | Splunk HEC and Search | REQUIRED | `config/config.go:88-96` (`Validate()` returns an error if `SPLUNK_HEC_URL`, `SPLUNK_HEC_TOKEN` or `SPLUNK_SEARCH_URL` is empty; called at `config/config.go:79`). `splunk/` package, `main.go:52` | Closed source, vendor-only API | Move to adapter, drop from `Validate()` |
| 2 | quack | Splunk AITK/DSDL scoring (mode B) | OPTIONAL ADAPTER | `engine/scorer_aitk.go`, `main.go:58-62` (only when `ScoringMode == "aitk"`). Local scorer is the other mode (`engine/scorer_local.go`) | Closed source | Keep as adapter, move out of `engine/` |
| 3 | quack | Splunk app and dashboards | REQUIRED for the dashboard path | `splunk-app/`, `scripts/upload-metrics-to-splunk.sh`, `scripts/populate-dashboard.sh`. Go module name `github.com/patos-ufscar/ai-splunk-scheduler-priority` (`go.mod:1`) | Closed source | Move to an `integrations/splunk/` folder, replace the default dashboard with Grafana-compatible or the TitanOps dashboard |
| 4 | quack | DynamoDB table for Terraform state locks | DEFAULT PATH (deploy tooling only) | `infra/main.tf:19-20` (`dynamodb_table = "quack-terraform-locks"`) | Vendor-only API | Replace the lock with the backend's native locking, or document an open backend. Minor |
| 5 | ebeecontrol | Dynatrace (service context, MCP client, metrics and log ingestion, event feed) | REQUIRED | `src/index.ts:11,17,23-24,36,48-49`, `src/dynatrace/`, `src/dynatrace-ingestion/`, `src/context/dynatrace-enricher.ts`; `src/config.ts:63,105` | Closed source | Make the enricher and ingestion optional adapters, default to Kubernetes context |
| 6 | ebeecontrol | Dynatrace API token Secret in the chart | REQUIRED | `helm/ebeecontrol/templates/deployment.yaml:52-57` (unconditional `secretKeyRef`), `helm/ebeecontrol/values.yaml:111-121`, `helm/ebeecontrol/templates/secret.yaml` | Closed source | Render only when the adapter is enabled |
| 7 | ebeecontrol | Dynatrace secrets in CI and deploy | DEFAULT PATH | `.github/workflows/deploy.yml:100-102,113-115,211-212`; dashboard JSON `k8s/dynatrace/dashboard.json` | Closed source | Move to the adapter's own workflow |
| 8 | ebeecontrol | Gemini API and Vertex AI SDK | DEFAULT PATH (a fallback exists) | `package.json` (`@google/genai`, `@google-cloud/vertexai`), `src/index.ts:28,151` (`createGeminiClientWithFallback`), `src/agent/gemini-report-generator.ts`, `process.env.GEMINI_API_KEY` | Vendor-only API | Put behind a model interface. Default to rule-based or local inference. Gemini becomes an adapter |
| 9 | ebeecontrol | Google Cloud (GKE) Terraform | DEFAULT PATH (reference deploy) | `terraform/main.tf:12-30,66` (`hashicorp/google` provider, `google_container_cluster`) | Provider is MPL-2.0. The platform is a hosting choice | Keep as an example. Do not make it the only deploy path |
| 10 | ebeecontrol | Koney (AGPL-3.0) and Tetragon (Apache-2.0) | Not proprietary | Used as separate programs (decision P9). Koney licence: [project page](https://github.com/dynatrace-oss/koney). Koney is a research project and is not officially supported by Dynatrace (same page) | Open source | None. Keep the "talk to" rule |
| 11 | ebeecontrol | `ollin-ai.vercel.app` URL in CI | DEFAULT PATH (CI) | `.github/workflows/ci.yml:56` | Hosting | Use a configurable URL |
| 12 | OllinAI- | Vercel as production runtime | REQUIRED for the hosted SaaS | `.vercelignore`, `scripts/sync-vercel-env.sh`, `infra/terraform/vercel_iam.tf`, `.github/workflows/ci.yml:71` (hardcoded `curl` to the Vercel-hosted `ollin-ai.vercel.app` webhook URL), `docs/architecture-decisions/001-nextjs-vercel.md` | Hosting platform | Covered by decision S2 and the migration plan |
| 13 | OllinAI- | Vercel KV for rate limiting | DEFAULT PATH (dynamic import, in-memory fallback) | `src/lib/middleware/rate-limit.ts:65,89-91` (`@vercel/kv`) | Vendor-only API | Replace with a Redis-compatible store behind an interface. Note: the in-memory fallback does not work across stateless instances |
| 14 | OllinAI- | Vercel environment variables and URLs in code | DEFAULT PATH | `src/app/api/health/route.ts:11` (`VERCEL_GIT_COMMIT_SHA`), `src/app/api/onboarding/snippet/route.ts:66` (default URL `https://ollin-ai.vercel.app`), `src/app/api/integrations/route.ts:189` | Hosting | Read from neutral env vars |
| 15 | OllinAI- | Amazon DynamoDB (5 tables in `TableNames`; the Terraform also defines `attestations` and `ml`) | REQUIRED | `infra/terraform/dynamodb.tf`, `src/lib/dynamo/client.ts:152-158`, `src/lib/dynamo/tenant-scope.ts`. 46 non-test files under `src/` (53 with 7 tests) import `@aws-sdk/lib-dynamodb` or `@/lib/dynamo` (route handlers, 6 Lambdas, metrics computers) | Vendor-only API | **Not decided.** See [dynamodb-evaluation.md](../dynamodb-evaluation.md) |
| 16 | OllinAI- | Amazon SQS, EventBridge, Lambda, ECR, DAX | REQUIRED for the processing pipeline | `infra/terraform/sqs.tf`, `eventbridge.tf`, `lambda.tf`, `ecr.tf`; `src/lambdas/*` (11 handlers); `src/lib/sqs/`; `src/lib/dynamo/client.ts:5-9` (DAX option) | Vendor-only APIs | ADR 0003 allows these as AWS-native edges behind interfaces. Add the interfaces and an open default (NATS or Postgres queue) |
| 17 | OllinAI- | CI source integrations: Azure DevOps, CircleCI, Harness, Jenkins, Argo CD | OPTIONAL ADAPTER | `integrations/azure-devops/`, `integrations/circleci/`, `integrations/harness/`, `integrations/jenkins/`, `integrations/argocd/` (webhook senders) | Mixed (Harness and CircleCI are commercial services) | None. They are inbound webhook senders. OllinAI also accepts inbound incident sources such as PagerDuty (`src/app/api/integrations/route.ts:36`, `src/app/api/webhooks/incidents/route.ts`), which are inbound adapters of the same kind |
| 18 | db-sensor-operator | Datadog sink | OPTIONAL ADAPTER | `internal/sink/datadog.go`, `api/v1/databasesensor_types.go:109-158` (`Datadog *DatadogSink`, enum `prometheus;datadog;webhook;all`), disabled unless `enabled` | Closed source service. Operator is Apache-2.0 (`LICENSE`) | Keep. Confirm the default sink is Prometheus |
| 19 | titanops | Splunk, Dynatrace, Datadog export backends | OPTIONAL ADAPTER | `shared/titanops-export/backends.go` (names `splunk`, `dynatrace`), `shared/titanops-export/datadog.go`, `helm/titanops/values.yaml:223-230` (both `enabled: false`), `cmd/titanops/main.go:560-565` (only when `Enabled`) | Closed source services | Keep as adapters. Add them to the denylist exception list for `shared/titanops-export/` |
| 20 | titanops | `modules/ebeecontrol` Dynatrace client and config | DEFAULT PATH | `modules/ebeecontrol/dynatrace.go`, `modules/ebeecontrol/config.go:19,93-99` (`DynatraceIngestion`), `modules/ebeecontrol/agent.go` | Closed source | Follows row 5. ADR 0001 already notes this coupling |
| 21 | titanops | Gemini, Bedrock and Vertex backends | OPTIONAL ADAPTER (stubs) | `shared/titanops-ai/backends.go:19-21` (stubs that return "not configured"). `provider.go` says inference is local-first with optional cloud delegation | Vendor-only APIs | Keep as adapters |
| 22 | titanops | CockroachDB Serverless for BrainOps memory | REMOVED (2026-12-31; was OPTIONAL, off by default) | `infra/cockroachdb.tf` (`count = var.enable_cockroachdb ? 1 : 0`), `infra/variables.tf:164-168` (default `false`), `infra/variables.tf:158` (`enable_brainops` requires it), `docs/archive/brainops/brainops-architecture-decisions.md` | CockroachDB Software License since 24.3 ([licensing FAQ](https://docs.cockroachlabs.com/docs/stable/licensing-faqs)). Not OSI open | Replace by PostgreSQL (decision A10) before BrainOps ships. The doc names CockroachDB as a hackathon alignment, which conflicts with this rule. **Update 2026-12-31:** removed. BrainOps is retired and `infra/cockroachdb.tf`, `enable_brainops`, `enable_cockroachdb` and the CockroachDB variables are deleted ([brainops-retired.md](../brainops-retired.md), decision I7). The paths in this row are historical |
| 23 | titanops | Terraform provider `cockroachdb/cockroach`, `hashicorp/aws` | Not proprietary as a provider interface, except the Cockroach resource in row 22 | `infra/main.tf:4-18` | Provider licence not checked here | Follows row 22. **Update 2026-12-31:** the `cockroachdb/cockroach` provider is removed from `infra/main.tf`; only `hashicorp/aws`, `tls` and `helm` remain |
| 24 | tlapix | None in code | None | `config/tlapix.toml:119` only mentions that OTLP works with Datadog, Dynatrace, Splunk and Grafana. Apache-2.0 (`LICENSE`) | Open | None |
| 25 | earthworm | None in code | None | No match in code or config. Apache-2.0 (`LICENSE`) | Open | None |
| 26 | all | GitHub Actions | Out of scope (development platform) | `.github/workflows/*` in every repository (decision S7) | Hosted service | Owner may decide separately |

Open components checked against their projects: Tetragon and Cilium are Apache-2.0 (checked through the GitHub
repository licence field of [cilium/tetragon](https://github.com/cilium/tetragon) and
[cilium/cilium](https://github.com/cilium/cilium)), kind is Apache-2.0
([kubernetes-sigs/kind](https://github.com/kubernetes-sigs/kind)), Next.js is MIT
([vercel/next.js](https://github.com/vercel/next.js)), LangGraph is MIT
([langchain-ai/langgraph](https://github.com/langchain-ai/langgraph)), NATS server is Apache-2.0
([nats-io/nats-server](https://github.com/nats-io/nats-server)), OpenTofu is MPL-2.0
([opentofu/opentofu](https://github.com/opentofu/opentofu)). Grafana moved from Apache-2.0 to AGPLv3 in 2021
([Grafana licensing](https://grafana.com/licensing/)), so it is open source but copyleft: run it, do not import it.
Next.js is MIT even though Vercel sells hosting for it, so using Next.js is not a Vercel dependency.

### Not verified

- Which of the Dynatrace calls in eBeeControl have a working open-source equivalent today (service topology,
  anomaly scores). Row 5 may hide features with no replacement.
- Whether Quack's dashboard needs Splunk in practice (row 3) or only for the demo.
- The licences of the Terraform providers in row 23.
- Whether the e2e workflow can run with all adapters off today. Not run for this ADR.

## Open questions for the owner

1. Is GitHub Actions in scope of the rule (row 26)? Recommendation: no.
2. Which open dashboard replaces the Splunk dashboard for Quack: the TitanOps dashboard, Grafana, or both?
3. Is BrainOps going to be built? If yes, row 22 must move to PostgreSQL first.
4. DynamoDB: see the decision list in [dynamodb-evaluation.md](../dynamodb-evaluation.md).
