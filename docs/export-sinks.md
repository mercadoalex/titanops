# Export sinks: transport and conformance

Implements work-plan items 1 and 2 of [ADR 0001](adr/0001-vendor-neutral-integration.md) (the ADR
is in PR #17).

## What each sink sends

| Sink | Request | Auth header | Status |
|---|---|---|---|
| OTLP | `POST {endpoint}/v1/logs`, OTLP/HTTP JSON logs request | none | Format checked against the OTLP/HTTP JSON shape in tests. Not run against a real collector. |
| Splunk HEC | `POST {hecUrl}/services/collector/event` | `Authorization: Splunk <token>` | Not run against a real Splunk. |
| Dynatrace | `POST {apiUrl}/api/v2/events/ingest` | `Authorization: Api-Token <token>` | Not run against a real tenant. `entitySelector` is optional in config and omitted when empty. Some event types may require one. |
| Datadog | `POST {apiUrl}/api/v1/events` | `DD-API-KEY: <key>` | Not run against a real account. |
| Webhook | `POST {endpoint}`, CloudEvents 1.0 structured JSON (`application/cloudevents+json`) by default, `Format: "json"` for the legacy object | Optional Standard Webhooks signature (`SigningSecret`) | Signature checked against the reference test vector. Not run against a real receiver. |
| Prometheus | unchanged | | Still only formats text. Serving `/metrics` is not part of this change. |

A path in the configured URL is used as given. The default path above is added only when the URL
has none.

## Network rules (all sinks)

- https only. `http://` needs `NetworkPolicy{AllowInsecureHTTP: true}`.
- Link-local, unspecified, multicast and metadata destinations (169.254.169.254,
  `metadata.google.internal`) are always refused.
- Loopback, private and CGNAT destinations are refused unless `AllowPrivateNetworks` is set.
- URLs with credentials or a fragment are refused.
- The resolved address is checked again at dial time. Redirects are not followed. Proxy
  environment variables are ignored. TLS 1.2 minimum.
- Defaults: 10 s per request, 2 retries on network error, 408, 429 and 5xx with exponential backoff
  (200 ms, capped at 2 s), 1 MiB request limit. 3xx and other 4xx are not retried.
- Errors contain the status code and `scheme://host/path` only. The response body, query string and
  credentials never appear in errors or in `Name()`.

Pass options to a constructor: `NewSplunkBackend(cfg, WithNetworkPolicy(...), WithTLSConfig(...))`.

## Conformance suite

`shared/titanops-export/exporttest` holds `RunSinkConformance`. Any new sink, including community
adapters, runs it from an external test package; see `conformance_test.go` for the five built-in
sinks. It covers delivery of golden events (including unicode, empty and 64 KiB payloads), credential
placement, error leakage, retry bounds, redirects, timeouts, cancellation, the network rules above,
size limit and concurrent sends.

## Behavior changes

- `Send` on the OTLP, Splunk, Dynatrace and webhook sinks now makes real requests. Before, it only
  formatted the event and returned nil. A configured but unreachable destination now returns errors,
  which the `MultiExporter` buffers and reports.
- `WebhookBackend.Name()` no longer includes the query string or credentials.
- `FormatOTLP` is deprecated: its output is not a valid OTLP request. Use `FormatOTLPLogsRequest`.

## CloudEvents and signed webhooks

- Body: CloudEvents 1.0 structured mode. `type` is `io.titanops.event.v1`, `source` is
  `/titanops/<module>`, `id` is the event ID, and the event is in `data`. `namespace`, `severity` and
  `module` are also extension attributes so receivers can route without parsing `data`. An event with no ID
  is refused, because receivers use it for idempotency.
- Signing: set `WebhookConfig.SigningSecret` (base64 of 24 to 64 random bytes, optional `whsec_`
  prefix). Each request carries `webhook-id` (the event ID, stable across retries),
  `webhook-timestamp` and `webhook-signature` (`v1,` plus HMAC-SHA256 over `id.timestamp.body`). The
  timestamp and signature are recomputed on every retry.
- A configured but invalid secret makes `Send` fail and sends nothing. It never falls back to unsigned.
- `VerifyStandardWebhook` is exported for receivers and tests. It accepts several space-separated
  signatures and a 5-minute clock tolerance. Lactifluus verifies the same scheme on `/cdc`.
- Not done: only `Event` is wrapped. `CorrelatedIncident` and `AutoAction` have no CloudEvents types
  yet. The sender signs with one secret, so rotating on the sender side means a short restart with the new one.
