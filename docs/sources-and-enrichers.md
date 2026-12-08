# Sources and Enrichers

Work-plan items 4 and 5 of [ADR 0001](adr/0001-vendor-neutral-integration.md). Code:
`shared/titanops-context` (package `observe`). The TypeScript counterpart for ebeecontrol is
mercadoalex/ebeecontrol PR #2.

## Interfaces

| Interface | Reads | Example |
|---|---|---|
| `Source` | Signals: `Query(ctx, SignalQuery) (SignalResult, error)` | Prometheus |
| `Enricher` | Facts about a workload: `Enrich(ctx, Subject) Enrichment` | criticality, namespace class, anomaly score, owner |

Both declare `Capabilities`, so features degrade by what is present rather than by vendor name.
`Registry` holds named Sources and Enrichers and wraps every Enricher in `Guard`.

## The quality rule

An `Enrichment` is `present`, `stale` or `missing`. **Only `present` context with a value may drive a
disruptive action** (`Enrichment.AllowsDisruptiveAction`). `Assess` and `Guard` enforce it for every
Enricher:

- a present answer with no context, or with values out of range (criticality outside 0 to 5, anomaly
  score outside 0 to 1 or NaN, unknown namespace class), becomes `missing`;
- a present answer older than the freshness limit becomes `stale` and keeps its data for alerting;
- a panic inside an Enricher becomes `missing`.

`None` is the Enricher for "no provider configured". It is always `missing`, so disruptive actions stay
withheld and the platform still works without any vendor.

## Prometheus Source

`NewPrometheusSource(PrometheusConfig{URL, BearerToken}, opts...)` runs instant queries against
`/api/v1/query` (Prometheus, Mimir, VictoriaMetrics). Vector and scalar results are supported.

- Same network rules as the sinks (https only, no metadata or private addresses by default, no
  redirects, no proxy, bounded time and retries), through `export.Fetcher`.
- Response bodies are limited to 4 MiB, queries to 8 KiB, results to 10,000 samples. NaN and malformed
  samples are dropped and counted in `Dropped`.
- Errors carry the HTTP status or the Prometheus error type only. The query text, token and server
  error text are never echoed.

`export.Fetcher` (`shared/titanops-export/fetch.go`) is the shared read-side transport: `Get` and `Post`
with a response size limit, for any Source or Enricher.

## Not done

- **OTLP receiver Source** (the other half of work-plan item 5). Not started: it needs an HTTP/gRPC
  listener, authentication, and protobuf decoding, which should be its own change.
- No Enricher implementation in Go yet. The interfaces and rules are here; ebeecontrol's Dynatrace
  adapter is in TypeScript (ebeecontrol PR #2).
- The Prometheus Source has not been run against a real Prometheus. The request and response shapes
  follow the documented HTTP API and are tested against a local server.
- Nothing in the platform calls a Source or Enricher yet (correlation is still not fed; see STATUS).
