# TitanOps documentation

Start here. Each document has one job.

## Understand the system

| Document | What it answers |
|---|---|
| [architecture.md](architecture.md) | How the system fits together: diagrams, trust boundaries, identity, stack, component inventory |
| [threat-model.md](threat-model.md) | Initial STRIDE threat model for six trust boundaries, with controls, residual risks and review triggers |
| [f2-contract-plan.md](f2-contract-plan.md) | F2 plan: event contract and API standard, split into pull requests, with what runs offline and what is not done |
| [api-standard.md](api-standard.md) | Proposed standard for the gateway HTTP API (`/v1`): errors, pagination, idempotency, scopes, compatibility with `/api/*`. The OpenAPI file is [api/openapi/titanops-v1.yaml](../api/openapi/titanops-v1.yaml) |
| [STATUS.md](STATUS.md) | What works **today** versus what is planned |
| [decisions.md](decisions.md) | Every decision, its status, and where the reasoning is |

## Decisions in depth (ADRs)

| ADR | Topic | Status |
|---|---|---|
| [0001](adr/0001-vendor-neutral-integration.md) | Vendor-neutral integration and data formats | Accepted |
| [0002](adr/0002-kubernetes-scope.md) | Kubernetes-only scope, support matrix, test tiers | Accepted |
| [0003](adr/0003-saas-on-aws-and-tech-alignment.md) | SaaS on AWS, technology policy, Cloud API model | Proposed, with decided items |
| [0004](adr/0004-core-topology.md) | Core topology, agent channel and identity | Accepted |
| [0005](adr/0005-no-proprietary-software-required.md) | No proprietary software required, optional adapters, independence check | Proposed (rule agreed in principle) |

## Plans and reviews

| Document | What it is |
|---|---|
| [plan-security-wiring-apis.md](plan-security-wiring-apis.md) | The plan: security, wiring, APIs, and the production gate (Spanish) |
| [saas-aws-migration-plan.md](saas-aws-migration-plan.md) | Moving the SaaS from Vercel to AWS |
| [plan-independence-proprietary.md](plan-independence-proprietary.md) | The plan to remove required proprietary software, with order and sizes (Spanish) |
| [dynamodb-evaluation.md](dynamodb-evaluation.md) | Fair evaluation of DynamoDB for OllinAI against ADR 0005, with options and owner decisions |
| [architecture-review-2026-12.md](architecture-review-2026-12.md) | Review of gaps, coupling and security findings (Spanish) |
| [strategy-positioning.md](strategy-positioning.md) | Market, differentiation, wedges (Spanish) |
| [proposals/ai-workloads-module.md](proposals/ai-workloads-module.md) | Proposal for an AI workloads module (Spanish) |
| [portfolio-review-2026-12.md](portfolio-review-2026-12.md) | The original portfolio review |
| [reviews/README.md](reviews/README.md) | Index of independent semantic reviews of pull requests, with verdicts and finding status |

## Operating the pieces

| Document | Topic |
|---|---|
| [gateway-auth.md](gateway-auth.md) | Gateway authentication and tokens |
| [chart-rbac.md](chart-rbac.md) | Helm chart RBAC and its CI check |
| [agent-channel.md](agent-channel.md) | The agent channel to the core (gRPC with mutual TLS): protocol, identity, limits, client contract, operation, what is not proven |
| [configuration.md](configuration.md) | Environment variables of the core binary, defaults and chart values |
| [safety-defaults.md](safety-defaults.md) | Observe-by-default and guardrails |
| [export-sinks.md](export-sinks.md) | Exporters, network rules, conformance suite |
| [sources-and-enrichers.md](sources-and-enrichers.md) | Source and Enricher interfaces |
| [integration-nightly.md](integration-nightly.md) | The nightly integration job |

## Rules for contributors

| Document | Topic |
|---|---|
| [third-party-code-policy.md](third-party-code-policy.md) | Licenses and code that is not ours |
| [engineering-standards.md](engineering-standards.md) | Code standards |

## Pitch

[pitch-35000-feet.md](pitch-35000-feet.md) (English) and [pitch-35000-pies.md](pitch-35000-pies.md) (Spanish).
