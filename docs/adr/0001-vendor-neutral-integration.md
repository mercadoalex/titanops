# ADR 0001: Vendor-neutral integration with different formats for different jobs

- Status: **Accepted** by the project owner on 2026-12-08
- Date: 2026-12-08
- Deciders: project owner
- Scope: titanops (integrator) and the modules it connects (earthworm, tlapix, ebeecontrol, quack, OllinAI, Lactifluus)

## Context

TitanOps must work with whatever observability backend a customer already runs (Dynatrace,
Datadog, Splunk, Grafana/Prometheus, others) and must ship its own dashboards and a small set of
integrations that work out of the box. It must also work with no vendor attached.

Where the code stands today (checked against `main`):

| Area | State |
|---|---|
| `shared/titanops-export` | `Backend` interface (`Name`, `IsEnabled`, `Send`), `MultiExporter` with per-backend failure isolation and buffering. Formatters for Prometheus text, OTLP logs (JSON), Splunk HEC, Dynatrace events. A `WebhookBackend` type exists. |
| Transport | **The backends format the event and return. None of them performs an HTTP request yet** (the code comments say so). |
| Datadog | No backend in titanops. Lactifluus has a Datadog sink. |
| Event model | `proto/titanops/events/v1/events.proto`: `Event`, `CorrelatedIncident`, `AutoAction`. |
| Dynatrace coupling | ebeecontrol's planner and executor take Dynatrace-specific context. |
| Inputs and enrichment | No `Source` or `Enricher` abstraction exists. |

## Decision

Use a different wire format for each job. Keep one neutral model inside TitanOps and translate at
the edge.

| Job | Format | Why |
|---|---|---|
| Metrics, logs, traces | **OTLP/HTTP** (protobuf, JSON accepted) | Accepted directly by the major vendors and by collectors. |
| Metrics for customers without OTel | **Prometheus** `/metrics` (scrape) | Present in most clusters, needs no collector. |
| Findings and actions (anomaly, correlated incident, action proposed, executed, skipped) | **CloudEvents 1.0**, JSON, with the neutral `Event` / `CorrelatedIncident` / `AutoAction` payload | Standard envelope for discrete events. Carries trace context so events link to telemetry. |
| Zero-dependency fallback | **Signed webhook** carrying the same CloudEvents, signed with [Standard Webhooks](https://www.standardwebhooks.com) | Any tool can receive it. Same signing scheme as Lactifluus `/cdc`. |
| Vendor-specific needs | **Adapter** mapping from the neutral model to the vendor API | Only where OTLP or CloudEvents cannot carry what the vendor needs. |

### Provider interfaces

Three small interfaces, each with a registry. Core code depends on these, never on a vendor package.

```go
// Sink sends findings and actions out. Evolves the existing export.Backend.
type Sink interface {
    Name() string
    Capabilities() Capabilities
    Send(ctx context.Context, ev Event) error
}

// Source reads signals in (Prometheus, OTLP receiver, vendor API).
type Source interface {
    Name() string
    Capabilities() Capabilities
    Query(ctx context.Context, q SignalQuery) (SignalResult, error)
}

// Enricher adds context: topology, ownership, service criticality.
type Enricher interface {
    Name() string
    Capabilities() Capabilities
    Enrich(ctx context.Context, subject Subject) (Context, error)
}
```

`Capabilities` is a set of flags (for example `Topology`, `EventsIngest`, `MetricsQuery`). Features
degrade by capability, not by vendor name.

### Rules

1. **Our dashboards read only from the neutral store.** They never call a vendor API. With no
   vendor attached, the product still works.
2. **Safety never depends on a vendor name.** Guardrails depend on declared context quality
   (`present`, `stale`, `missing`). ebeecontrol's current rule "withhold isolation when Dynatrace
   context is unavailable" becomes "withhold isolation when no enricher supplies the required
   context". Defaults stay observe-first, and a skipped action is never reported as success.
3. **No lowest-common-denominator ceiling.** Vendor-specific fields go into an `extensions` map on
   the event. They are not promised to other backends.
4. **Every outbound adapter follows the same network rules** as Lactifluus webhooks: https only,
   destination allowlist, link-local and metadata addresses always blocked, address re-checked at
   dial time, no redirects, no proxy from environment, secrets referenced and never embedded.
5. **Schema is defined once** (proto in `proto/titanops/events/v1`) and versioned. CloudEvents
   `type` carries the version, for example `io.titanops.finding.v1`.
6. **Out-of-the-box set is kept small:** OTLP, Prometheus, signed webhook, Datadog, Dynatrace,
   Splunk HEC. Anything else is a community adapter that must pass the same conformance suite.

## Consequences

Good:
- A customer with only Prometheus or only a webhook receiver works on day one.
- Adding a vendor means one adapter and one conformance run, not changes in the core.
- Safety decisions are testable without any vendor.

Costs and risks:
- Several formats multiply the test surface. Mitigation: one conformance suite that every `Sink`
  runs against golden events, and schema-driven round-trip tests per format.
- Format translation can lose fidelity. Mitigation: `extensions` map, and each adapter documents
  what it drops.
- The existing "backends" look finished but only format payloads. Until transport exists, they must
  not be described as working integrations (status: Built, not Measured).

## Work plan (each item is a separate PR)

1. Conformance test suite for `Sink`, with golden events. Includes the network rules in 4.
2. Real HTTP transport for the OTLP, Splunk HEC, Dynatrace and webhook sinks, with timeouts, bounded
   retries and bounded body size. Add a Datadog sink.
3. CloudEvents envelope and Standard Webhooks signing for the webhook sink.
4. `Enricher` interface in titanops, then move ebeecontrol's Dynatrace coupling behind it and change
   the "withhold" rule as in rule 2. Depends on ebeecontrol PR #1 being merged.
5. `Source` interface with Prometheus and OTLP-receiver implementations.
6. Neutral store and the first dashboard reading from it (see open questions).

## Open questions

- ~~Where do the first dashboards run?~~ **Decided: in the cluster first.** Reasons: incident and
  action data stays with the customer, the gateway already has sign-in, roles and an audit trail,
  and approvals sit next to the executor. OllinAI becomes an optional multi-cluster view later, fed
  by the signed webhook sink, after its tenancy, rate-limiting and CSP work is done.
- Is gRPC OTLP needed, or is OTLP/HTTP enough? The decision above assumes HTTP only.
- Retention and tenant boundaries for the neutral store.

## Alternatives considered

- **OTLP for everything.** No standard model for findings and actions, so we would invent a
  convention on top of log records.
- **Prometheus only.** Metrics only, cannot carry findings.
- **Kafka or NATS as the bus.** Adds infrastructure customers may not have. Can be added later as a
  `Sink`.
- **Vendor-native APIs as the core.** Ties the product to one vendor, which this ADR exists to avoid.
