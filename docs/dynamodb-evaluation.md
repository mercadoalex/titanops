# DynamoDB evaluation for OllinAI

- Status: Evaluation. **No decision.** The owner decides (section 9)
- Date: 2026-12-30
- Related: [ADR 0005](adr/0005-no-proprietary-software-required.md) (no proprietary software required),
  [ADR 0003](adr/0003-saas-on-aws-and-tech-alignment.md) (SaaS on AWS, PostgreSQL as primary store, portable core),
  [decision log](decisions.md) (A10, S1, S3, S8)

## 1. Why this is evaluated and not decided by rule

ADR 0005 removes proprietary dependencies from what TitanOps needs to run. Amazon DynamoDB is a managed service
whose API only AWS implements, so it is proprietary under that rule. It is also different from Splunk or Vercel
in three ways:

1. OllinAI, the module that uses it, is the hosted SaaS side of the product, and the SaaS runs on AWS first
   (decision S1).
2. DynamoDB is not a convenience wrapper. The data model, the processing pipeline and the cost model of OllinAI
   were designed around it.
3. ADR 0003 section 2 allows AWS-native services "at the edges, behind a thin interface". The edges list (S3, SQS,
   EventBridge, KMS, DNS, CDN) names no database, so it does not cover one that 46 non-test source files (53 with
   tests) call directly. ADR 0003 section 5 (Proposed) goes further: it makes PostgreSQL the primary store and
   keeps OllinAI on DynamoDB only until a decision gate and behind a repository interface. Its "Options
   considered > Data" table rejects "Keep DynamoDB everywhere", and its "Where the coupling to AWS actually is"
   table calls DynamoDB "the real lock-in".

The owner asked for a fair evaluation. This document gives the facts, the status quo plus four options, a recommendation, and the
list of things only the owner can decide. It does not pick for the owner.

## 2. What OllinAI uses today

Evidence is from `origin/main` of the OllinAI repository (`b024bf3`, 2026-12-30).

### 2.1 Tables and keys

All tables use a string `PK` and a string `SK`, billed on demand (`billing_mode = var.dynamodb_billing_mode`)
with point-in-time recovery on. Source: `infra/terraform/dynamodb.tf`.

| Table | Extra indexes | Notes |
|---|---|---|
| `events` | GSI1 `GSI1-CorrelationLookup` (ALL), GSI2 `GSI2-TeamView` (ALL), GSI3 `GSI3-Deduplication` (KEYS_ONLY) | Streams on (`NEW_AND_OLD_IMAGES`). Optional replicas for Global Tables (`var.enable_global_tables`) |
| `incidents` | GSI1 `GSI1-TimeRange` (ALL) | |
| `metrics` | none | Computed DORA and risk data |
| `config` | none | Single-table design: users, teams, services, integrations, subscription, onboarding state, settings |
| `audit` | none | No TTL. 365-day retention is enforced in application code (`src/lib/audit/logger.ts:65-66`) |
| `attestations`, `ml` | none | Defined in Terraform only. `TableNames` in `src/lib/dynamo/client.ts:152-158` lists the first five tables |

Key shapes found in code (`src/lib/dynamo/tenant-scope.ts`, route handlers and Lambdas):

- Partition keys start with `TENANT#{tenantId}`, then add scope: `#SVC#{serviceId}` for events and incidents,
  `#TEAM#{teamId}` for the team view.
- Sort keys are typed prefixes: `DEPLOY#{createdAt}...`, `INC#{iso}...`, `USER#`, `TEAM#`, `SVC#`,
  `INTEGRATION#`, `REC#`, `PERIOD#`, `SUBSCRIPTION#current`, `AUDIT#{timestamp}#{id}`.
- Global entities without a tenant use fixed partitions such as `EMAIL_INDEX` and `RESET_TOKEN` (login lookup, reset token).

### 2.2 Access patterns visible in code

| Pattern | Where | DynamoDB feature used |
|---|---|---|
| List by tenant and entity type | route handlers under `src/app/api/` | `Query` on PK with `begins_with(SK, ...)` |
| Deployments and incidents in a time range for a team | DORA computer, team dashboard (`IndexName: "GSI2-TeamView"` appears 23 times in non-test `src/`, 27 with tests) | GSI range query |
| Correlate a deployment with incidents | correlator Lambda (`GSI1-CorrelationLookup`) | GSI query |
| Deduplicate webhooks | `src/app/api/webhooks/deployments/route.ts:182` (`GSI3-Deduplication`) | GSI query |
| Incidents in a time window | `GSI1-TimeRange`, 9 uses in non-test `src/` (11 with tests) | GSI range query |
| Create integration and audit entry atomically | `src/app/api/integrations/route.ts` | `TransactWriteItems` across two tables |
| Guard against overwrites | 34 non-test source files use `ConditionExpression` | Conditional writes |
| Counters and partial updates | 7 non-test files use `UpdateExpression` | `UpdateItem` |
| Discover every tenant, then archive old data | `src/lambdas/retention-archiver/handler.ts` (`ScanCommand` on `config`, `events` and `incidents`, lines 135, 239, 291) | Full-table `Scan` |
| Password reset token expiry | `src/lib/auth/users.ts:239` writes a `TTL` attribute on the reset-token item in the `config` table (`TableNames.CONFIG`) | Item TTL. No `ttl` block exists in the Terraform, so whether TTL is enabled on the deployed `config` table is unverified |

There is no repository layer. 46 non-test source files (53 with the 7 tests under `src/`) import `@aws-sdk/lib-dynamodb` or `@/lib/dynamo`: route
handlers, pages, six Lambdas, the metrics computers, authentication and middleware. The only abstraction is
`withTenantScope` in `src/lib/dynamo/tenant-scope.ts`, which builds tenant-prefixed keys but still returns
DynamoDB command inputs. 28 test files under `tests/` also reference the Dynamo module.

### 2.3 Coupled AWS services

| Service | Role | Evidence |
|---|---|---|
| SQS | Deployment events, incidents and agent telemetry queues, each with a dead-letter queue | `infra/terraform/sqs.tf`, `src/lib/sqs/` |
| Lambda | 11 handlers: correlator, risk scorer, DORA computer, recommendation engine, telemetry processor, retention archiver, ml-inference, ml-training, remediation, residency-processor, rule-publisher | `src/lambdas/`, `infra/terraform/lambda.tf` |
| EventBridge | A bus with rules that chain correlation to DORA and recommendations, high-risk to recommendations, and a 24-hour schedule for the archiver (`rate(24 hours)`) | `infra/terraform/eventbridge.tf` |
| DynamoDB Streams | Defined on `events`. The Streams trigger for the risk scorer exists but is `enabled = false`. SQS is the live trigger | `infra/terraform/lambda.tf:157-163` |
| DAX | Optional read cache in the client factory | `src/lib/dynamo/client.ts` |
| Global Tables | Optional, for data residency | `infra/terraform/dynamodb.tf`, `variables.tf` |

OllinAI PR #9 (draft, "IAM and Terraform without long-lived keys") removes the IAM user and uses Vercel OIDC. It
also keeps `dynamodb:Scan` for the retention archiver as a documented exception. Two points matter here. The
Vercel OIDC part conflicts with ADR 0005 and decision S2 (leaving Vercel), so it should be reviewed against
the migration plan before it merges. The `Scan` exception is the same access pattern that a PostgreSQL design
removes.

### 2.4 What the repository says about why DynamoDB

OllinAI's own `docs/dynamodb-strategic-usage.md` argues for DynamoDB on scale-to-zero cost, no capacity planning,
single-table flexibility, transactions, Streams, TTL and Global Tables. Its cost table claims about 0.50 USD per
month for 10,000 deployment events with DynamoDB against about 100 USD or more for a managed PostgreSQL
instance. That figure is an estimate in the document. It has not been checked against real traffic or current
AWS pricing, and it compares a pay-per-request table with a fixed instance, not with a serverless or shared
PostgreSQL option. It is one of the numbers section 8 asks to measure.

## 3. Options

All options assume the first step in section 7: put a repository interface in front of the data access. That
step is needed whichever option wins.

### Option A: DynamoDB stays as an optional adapter for the hosted SaaS, PostgreSQL is the default

- The product defines a repository interface per aggregate (events, incidents, tenants and users, integrations,
  audit, metrics).
- A PostgreSQL implementation is the default, used by the open-source distribution and by tests.
- A DynamoDB implementation stays for the hosted SaaS, if measurements justify running two implementations.
- Fits ADR 0005 (proprietary only as an optional adapter). It is not covered by the ADR 0003 edges clause, which
  names no database. ADR 0003 section 5 uses the interface so the store can change, not to keep DynamoDB as a
  long-term adapter. The same "Options considered > Data" table rejects "Both, permanently" as "the complexity
  this ADR exists to avoid", and a retained DynamoDB adapter is that case. Option A therefore needs an explicit
  exception to a Proposed ADR, not only its own justification.

### Option B: PostgreSQL only

Replace DynamoDB entirely. PostgreSQL is already proposed as the primary store (decision A10), so one engine
serves the in-cluster product and the SaaS. A mapping of each DynamoDB feature:

| DynamoDB feature in use | PostgreSQL replacement | Cost of the replacement |
|---|---|---|
| `PK` plus `SK` keys with `TENANT#` prefix | `tenant_id` column on every table, composite primary keys | Mechanical |
| Tenant isolation by key prefix, enforced in application code | Row-level security with a `tenant_id` policy plus the application check. Stronger: the database enforces it | Needs a connection-per-request setting (`SET LOCAL`) and tests that attempt a cross-tenant read |
| GSI1, GSI2, GSI3, `GSI1-TimeRange` | Ordinary indexes, including `(tenant_id, team_id, created_at)` | Less design effort than DynamoDB |
| Typed entity prefixes in `config` (single-table design) | Real tables per entity, or one table with JSONB for settings | Removes the single-table workaround |
| Correlation and DORA joins | SQL joins and window functions | Simpler than the current multi-query code |
| `TransactWriteItems` across tables | One SQL transaction | Simpler |
| Conditional writes | `INSERT ... ON CONFLICT`, `WHERE` guards, unique indexes | Mechanical |
| Streams to Lambda | `LISTEN/NOTIFY`, logical decoding, or a transactional outbox table read by workers | Needs design. The Streams trigger is already disabled, so the live path is SQS |
| TTL | A scheduled `DELETE`, or partition drop | Small |
| Retention archiver with `Scan` | Time-partitioned tables, `DROP PARTITION` per retention class, one query to list tenants | Removes the `Scan` exception |
| Point-in-time recovery | Managed PostgreSQL PITR, or WAL archiving | Operations cost (section 6) |
| On-demand billing | Serverless or shared instances. A fixed monthly floor | Cost floor. See section 8 |
| Global Tables for residency | One regional database per residency region (cell design), or logical replication | A design task. Not equivalent to active-active |
| DAX | Application cache or read replicas | Only if needed |
| SQS and EventBridge between Lambdas | NATS or a Postgres-backed queue behind the interface that ADR 0003 asks for | Separate work, not caused by the database choice |

### Option C: an open, DynamoDB-compatible store

Keep the DynamoDB API in the code and swap the engine.

| Candidate | Licence | Finding |
|---|---|---|
| ScyllaDB Alternator | ScyllaDB moved to a source-available licence from release 2025.1. The 6.2 AGPL release is the last open-source one ([ScyllaDB announcement](https://www.scylladb.com/2024/12/18/why-were-moving-to-a-source-available-license/)). The Alternator feature adds DynamoDB API compatibility, and its goal is that unmodified DynamoDB applications run against it ([Alternator docs](https://docs.scylladb.com/manual/stable/alternator/alternator.html)) | Fails the ADR 0005 licence test for current versions. Only the frozen 6.2 AGPL line is open source, and it is end of line |
| ExtendDB (AWS) | Apache-2.0, "released by AWS". It serves the DynamoDB API from SQLite or PostgreSQL ([AWS page](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/ExtendDB.html), [DynamoDB local page](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/DynamoDBLocal.html)) | Open. The AWS page tells users to use the `extenddb-dev` image for local development and CI only, "not for production or shared networks". Whether a production-grade mode exists is not established here |
| DynamoDB Local (AWS) | AWS-distributed download, requires a JRE. Not shown as open source on the AWS page | Test use only. This is what OllinAI's scripts use (`scripts/create-local-tables.ts`) |
| LocalStack | The README says Apache-2.0 and also says that using it means agreeing to an End-User License Agreement ([README](https://github.com/localstack/localstack)) | Test tool only. Not for production. Check the EULA before relying on it |

Conclusion for C: no open store that speaks the DynamoDB API is shown to be production-ready under a
suitable licence. C helps tests and local development. It does not answer the production question.

### Option D: other open stores

| Candidate | Licence | Fit |
|---|---|---|
| Apache Cassandra | Apache-2.0 (GitHub licence field of [apache/cassandra](https://github.com/apache/cassandra)) | Same key-based, query-first model as the current design. Needs a cluster to run and tune, with a different API, so most data access still has to be rewritten. High operations cost for a small team |
| FoundationDB | Apache-2.0 ([apple/foundationdb](https://github.com/apple/foundationdb)) | Ordered key-value store with transactions. No SQL, no secondary indexes. We would build those. Not justified here |
| CockroachDB | Source-available since 24.3 ([licensing FAQ](https://docs.cockroachlabs.com/docs/stable/licensing-faqs)) | Fails the ADR 0005 licence test |
| PostgreSQL-compatible distributed stores | Varies | Not evaluated. Only worth a look if Option B fails on scale |

No option D candidate beats PostgreSQL for this workload on the facts available.

## 4. Criteria

| Criterion | 0: Keep DynamoDB (status quo) | A: Postgres default, DynamoDB optional | B: PostgreSQL only | C: DynamoDB-compatible open | D: other open stores |
|---|---|---|---|---|---|
| Openness and portability (ADR 0003 portable core, ADR 0005) | Weak. Vendor-only API, needs an ADR 0005 exception with an expiry | Good. Default is open | Best | Weak for production today | Good |
| Tenant isolation | As today, application enforced | Good. RLS on the default, key prefix on DynamoDB | Good. RLS in the database | As today, application enforced | As today, application enforced |
| Operations cost | Lowest: no database servers to patch, back up or size | Highest: two implementations to run and test | Medium: someone patches, backs up and monitors PostgreSQL, or buys it managed | High if self-run | High |
| Query needs (correlation, DORA joins, ad hoc reports) | As today. Joins in code, `Scan` for tenant discovery | Joins on the default. Same limits as today on DynamoDB | Best. Joins and aggregates are native | As today. Joins done in code | Weak |
| Migration effort and risk | None | Medium. Interface first, new implementation second, old one kept | Highest of the two main options: all 46 non-test files change and data moves | Low for code, high for the engine risk | High |
| Volume and performance | Unknown, but scales without tuning | Unknown for both. Needs measurement | Unknown. Likely adequate at current volumes, but not shown | As DynamoDB | Good at very large scale, which we do not have |
| Team size | Easiest: one data path, no database operations | Hardest for a small team: two data paths | One engine to learn. Matches the in-cluster product | Depends | Hard |
| SaaS on AWS reality | Best fit today | Best fit: AWS-native where it pays, open elsewhere | Fine. Aurora or RDS PostgreSQL is AWS-native hosting of an open engine | Poor | Poor |
| Cost floor (unmeasured, see section 8 item 5) | Scales to zero, pay per request | A PostgreSQL instance for the default path plus DynamoDB usage | Serverless or smallest managed PostgreSQL has a monthly floor. In-cluster has none beyond the cluster | Unknown | Unknown |

## 5. Recommendation

This is a recommendation, with the uncertainty stated. The owner decides.

1. **Do now, under any option: put a repository interface in front of DynamoDB.** Define one interface per
   aggregate, move the 46 non-test files that call it behind it, and keep DynamoDB as the only implementation. This changes no
   behavior, removes `withTenantScope` returning raw DynamoDB inputs, and makes both A and B possible. It is the
   only step that does not depend on the answer.
2. **Treat PostgreSQL as the target default** (Option A as the working plan, Option B as where it ends if
   DynamoDB never earns its place). Reasons: ADR 0003 and decision A10 already propose PostgreSQL for the
   product, so a second data path exists only for OllinAI; the access patterns in section 2.2 are ordinary
   relational queries with four secondary indexes; the `Scan` in the archiver, the single-table `config`
   design and the cross-table transaction are workarounds that PostgreSQL does not need; and the open-source
   user needs a store that runs in their cluster, which DynamoDB cannot do.
   Note on independence: this recommendation matches ADR 0003 section 5, which is itself Proposed and predates this
   evaluation. The evaluation is therefore not an independent check of the PostgreSQL lean, and the owner should
   weigh it as a confirmation of existing direction, not as new evidence.
3. **Do not rule DynamoDB out for the hosted SaaS yet.** Its real advantages are scale-to-zero cost and no
   database operations. Those matter when the team is one to three people and traffic is small. Whether the
   advantage is worth maintaining a second implementation depends on numbers we do not have (section 8).
4. **Do not pick Option C or D.** Section 3 shows no production-ready open store with the DynamoDB API, and
   Cassandra or FoundationDB would cost more than moving to PostgreSQL.

Confidence: high that the interface step is right and that C and D are not worth pursuing. Moderate that
PostgreSQL should be the default. Low on whether the SaaS should keep a DynamoDB adapter, because that turns on
cost and operations numbers.

## 6. Risks of each main path

| Path | Main risks |
|---|---|
| Keep DynamoDB only (status quo) | Breaks ADR 0005 for OllinAI. The open-source distribution of OllinAI cannot run in a customer's cluster. The `Scan` exception stays. Hard to test without an emulator |
| A: two implementations | Behavior drift between stores. Twice the tests. Complexity for a small team. Needs a conformance test suite that runs against both |
| B: PostgreSQL only | Operating the database becomes our job unless we pay for a managed one. Fixed cost floor. Migration of live data and cutover risk. Residency across regions is a design task |

## 7. Plan if the owner accepts the recommendation

These steps are ordered so each is safe to stop after.

1. Inventory the access patterns (section 8, item 1). This is the gate input.
2. Introduce repository interfaces and move call sites. Keep DynamoDB behind them. Run the existing 28 tests
   plus new conformance tests written against the interface.
3. Write the PostgreSQL implementation for one aggregate with low risk, such as `audit`, with the same
   conformance tests.
4. Spike (about two weeks): all aggregates on PostgreSQL in staging, with RLS and a cross-tenant leak test,
   and a load test at the measured volume.
5. Decision gate (section 8). Then either retire DynamoDB (B) or keep it as an adapter (A).
6. Only after the gate, decide the queue and processing path (SQS, EventBridge, Lambda versus NATS and
   workers), because the database choice changes how events are triggered.

Effort is not estimated here. Step 2 touches 46 non-test files (53 with tests) and is the bulk of the work. A first estimate should come
from the access-pattern inventory.

## 8. What to measure, and the decision gate

| # | Measure | Why | How |
|---|---|---|---|
| 1 | Access-pattern inventory: every query, with table, index, key, frequency, consistency need, and whether it uses a transaction or condition | The base for either option | Script over `src/` plus a review. Section 2.2 is the start |
| 2 | Data size per table and growth per tenant per month | Decides Postgres sizing and whether partitioning is needed | `DescribeTable` and CloudWatch storage metrics on the production tables |
| 3 | Request rates: reads and writes per second, peak and average, per table and index | Shows whether PostgreSQL on a small instance suffices | CloudWatch consumed capacity metrics |
| 4 | Monthly DynamoDB bill by table, including GSIs, PITR, Streams, DAX, Lambda and SQS | Tests the 0.50 USD claim against real data | AWS Cost Explorer |
| 5 | Equivalent PostgreSQL cost: managed small instance, serverless option, and self-run in our cluster | Fair comparison, including operations time | Price quotes for the same volume |
| 6 | Latency of the dashboard and webhook paths today and in the spike | OllinAI's strategic-usage document states a webhook response target under 100 ms | Load test in staging |
| 7 | Retention archiver cost and duration per run | The `Scan` pattern may be the largest hidden cost | Lambda logs and billed duration |
| 8 | Customers or prospects who need data residency by region | Decides whether Global Tables behavior must be matched | Owner input |
| 9 | Whether the deployed `config` table has TTL enabled (reset tokens live there) | The Terraform has none, the code assumes it | Check the deployed table |

**Decision gate.** Choose to retire DynamoDB (B) if the spike shows that PostgreSQL meets the latency and
volume measured in items 2, 3 and 6, the cost difference at current volume is within an amount the owner accepts
(owner decision), and the team accepts operating or buying PostgreSQL. Choose to keep a DynamoDB adapter (A)
only if cost or operations numbers show a clear gain for the hosted SaaS and the owner accepts the price of two
implementations. Choose neither, and keep the status quo, only through a recorded exception under the ADR 0005
exception process, with an expiry date.

## 9. What the owner must decide

1. Is the hosted SaaS allowed to keep DynamoDB as an optional adapter (Option A), or must the whole product
   have one store (Option B)? This is a business and operations call, not only a technical one.
2. What cost difference is acceptable to give up DynamoDB's scale-to-zero pricing? Give a number per month.
3. Who operates the database for the SaaS, and is buying managed PostgreSQL (RDS or Aurora) acceptable? This
   links to the open question about team size and Kubernetes experience in the decision log.
4. Is the repository interface step approved to start now, before the gate?
5. Is there a real customer or prospect that needs per-region data residency? That affects the design under B.
6. Should the open-source distribution of OllinAI be able to run in a customer's cluster? If yes, a DynamoDB-only
   OllinAI cannot meet it and that bears directly on question 1, together with the cost and operations answers.
7. May the retention archiver `Scan` exception in OllinAI PR #9 stay until the gate, with an expiry date?
8. Should OllinAI PR #9 (Vercel OIDC) be reworked, since it conflicts with leaving Vercel?

## 10. What is not known

- Real traffic, data size and bill. Everything in section 8 is missing, so cost and scale claims in both
  directions are unproven.
- Whether PostgreSQL meets the 100 ms webhook target in that document at peak. Likely, not shown.
- Whether ExtendDB can be used beyond local development and CI.
- Whether any other part of OllinAI reads DynamoDB directly from outside `src/` (scripts, notebooks, ML jobs).
  `scripts/` has demo and backup scripts (`scripts/dynamodb-backup.sh`) that were not reviewed in depth.
- The deployed state. This review read code and Terraform on `main`, not the AWS account.
- The effort of the interface step. The count of 46 non-test files is a lower bound on the touched code. Tests and
  Lambdas add more.
