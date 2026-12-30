# BrainOps: retired

Status: **Retired** on 2026-12-31 by the project owner (decision I7 in the [decision log](decisions.md)).
The code was already deleted in commit `3f60e24` ("platform hardening: delete dead weight"). This PR removes the
CockroachDB Cloud infrastructure, scripts and documents that still pointed to it.

## What it was

BrainOps was a LangGraph.js (TypeScript) agent built for the CockroachDB hackathon. Its loop was receive, search, reason,
act, remember:

- It received incidents from the correlation engine.
- It searched similar past incidents with vector search and looked up resolution playbooks.
- It reasoned with an LLM (Bedrock embeddings and models) and proposed an action behind an approval gate.
- It stored checkpoints so the agent survived pod restarts.
- It used CockroachDB Agent Skills to optimize its own database ("self-optimizing memory").

The old specifications are in [archive/brainops/](archive/brainops/README.md).

## Why it was retired

1. **Licence and vendor.** CockroachDB Cloud is a vendor-hosted service and CockroachDB is source-available since 24.3
   ([licensing FAQ](https://docs.cockroachlabs.com/docs/stable/licensing-faqs)), not OSI open source. Bedrock embeddings
   are proprietary. This conflicts with [ADR 0005](adr/0005-no-proprietary-software-required.md): no proprietary
   software required.
2. **Unnecessary cloud dependency.** An account, an API key and a Terraform provider only to store incident memory.
3. **NATS.** [ADR 0004](adr/0004-core-topology.md) deferred NATS for the core. BrainOps needed it to subscribe to events.
4. **A fourth language.** TypeScript in a Go, Rust and C platform.
5. **Threat model.** Decisions driven by an LLM that reads untrusted data are a risk (AI-1, AI-5 in
   [threat-model.md](threat-model.md)).
6. **It never ran on a cluster.** The spec marked 56 tasks done ([archive](archive/brainops/spec/tasks.md)) for code
   that no longer exists. That status was not evidence.

DynamoDB for OllinAI is a different case. It is still under evaluation ([dynamodb-evaluation.md](dynamodb-evaluation.md))
and this change does not touch it.

## What to keep

The idea of incident memory with similarity search: "have we seen this before, and what resolved it?"

## Successor design note

⚪ **Planned. No commitment, no date, nothing built.**

- Store incident memory in the PostgreSQL store planned in F3.6, with the
  [pgvector](https://github.com/pgvector/pgvector) extension. pgvector is under the PostgreSQL licence (checked in its
  [LICENSE](https://github.com/pgvector/pgvector/blob/master/LICENSE) file: the permissive PostgreSQL licence text,
  "Portions Copyright PostgreSQL Global Development Group"), so it passes the ADR 0005 test.
- Generate embeddings through an optional adapter for a local or open model. It is never mandatory. Without it, search
  falls back to filters on structured fields.
- Recall is advisory only. The output of a model is never an approval ([threat-model.md](threat-model.md) AI-1, AI-5).
  Approval stays in the human flow of F4.
- Expose it through the Go MCP server (`cmd/titanops-mcp`) on top of the gateway `/v1` API and the approval
  flow. The read-only stage of that server is built (🟡, [mcp-server.md](mcp-server.md)). It has no memory tool. The tool
  that proposes actions waits for F4. This is pair A of [strategy-positioning.md](strategy-positioning.md) (safe hands for AI agents). See
  [platform-integration-plan.md](platform-integration-plan.md) section 7.4.
