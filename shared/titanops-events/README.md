# titanops-events

The neutral TitanOps event: domain types, validation of untrusted events, protobuf codec and CloudEvents 1.0 mapping.
No I/O. Schema: [`proto/titanops/events/v1/events.proto`](../../proto/titanops/events/v1/events.proto). Status: 🟡 Built.
No module emits this event yet. Plan: [docs/f2-contract-plan.md](../../docs/f2-contract-plan.md).

```go
e, err := events.ParseCloudEvent(body) // envelope checks only
if err == nil {
    err = events.Check(e, events.Options{}) // size, shape, enums, time window, secret screen
}
```

- `Validate` / `Check`: every rule and limit are in `validate.go`. Errors never echo the rejected value. The size limit
  is the real protobuf size. The secret screen is best effort: it checks known token shapes (AWS, GitHub, Slack,
  GitLab, `sk-`, JWT, PEM), URLs with `user:pass@`, `Authorization` header values and `password=`-style assignments in
  values, and credential-like words in keys. Key rules: strong words anywhere in the key (`password`, `secret`,
  `credential`, `creds`, `sshkey`, `jwt`, `apikey`, ...) are rejected, except `secretary`; the weak words `token`,
  `tokens`, `auth`, `pwd`, `cookie`, `bearer`, `cred` and a bare `key` are rejected as whole words. They are accepted
  when the next word is a measurement or status (`token_count`, `tokens_per_second`, `token_id`, `tokens_used`,
  `token_budget`, `auth_failures`) and `token`/`tokens` after an LLM usage word (`prompt_tokens`,
  `completion_tokens`, `input_tokens`, `total_tokens`). `api_token`, `access_token`, `auth_token`, `token` and `bearer`
  stay rejected. A word glued into one segment (`tokenvalue`) is not split: the screen is a safety net. Control characters, line and paragraph separators, and all
  Unicode format characters (zero-width, bidi controls) are rejected in text and in identifiers. The year must be
  0001 to 9999. This also rejects ZWJ emoji sequences and ZWNJ in Persian and Indic text (decision A13).
- `ValidateWire` / `CheckWire`: `Validate` plus rejection of `trust_level` `internal`. Ingest code must use these, after
  `ApplyIdentity`, and never plain `Validate`/`Check`, which accept `internal` for events the core built itself.
- `MarshalProto` / `UnmarshalProto`: deterministic encoding, 64 KiB input limit, unknown enum values rejected.
- `MarshalCloudEvent` / `ParseCloudEvent`: type `io.titanops.event.v1`. Marshal refuses invalid events (judged at the
  event's own time, so old events can be exported) and its output always parses. Only `MarshalCloudEvent` guarantees the
  size bound: `ToCloudEvent` followed by plain `json.Marshal` escapes `<`, `>` and `&` to six bytes and can exceed
  `MaxCloudEventBytes`. A receiver's `Validate` still applies the age window. Parse rejects unknown, duplicate and differently cased keys in schema objects, trailing
  data, and an envelope whose `source`, `subject` or extension attributes disagree with `data`.
- `NewUUIDv7` / `NewUUIDv7At`: UUID v7 (RFC 9562) from the stdlib only. `NewUUIDv7` is strictly increasing inside one
  process (same millisecond or a clock step back bumps the 74-bit random part) and returns `""` if `crypto/rand`
  fails, which `Validate` rejects. `NewUUIDv7At(t, r)` takes the time and the random source and returns the error. The
  core generates v7 ids; emitters may still send v4. `Validate` still accepts both for events (not tightened).
- `Incident`, `ValidateIncident` / `CheckIncident`, `Incident.ToEvent`, `IncidentFromEvent`: the domain incident (id
  must be v7, `Confidence` 0 to 100, at least one linked event id, no duplicates, narrative up to 1024 bytes). The
  event form has type `correlation.incident.detected`, module `correlation` and `TrustInternal`, so `CheckWire`
  rejects it. Evidence item 0 (`incident`) carries `confidence`, `events_total` and `modules`; each linked event is an
  `event_ref` item with attribute `id`. **At most 15 links are written** (an event holds 16 evidence items).
  `events_total` keeps the true count, and `IncidentFromEvent` returns it in `EventsTotal`, so a cut list is visible.
  `IncidentFromEvent` only accepts `TrustInternal` events and does not validate; call `CheckIncident` on the result.
  Added in the next minor release (the `v0.1.0` tag is unchanged; no proto change).
- `ApplyIdentity`: ingest code must call it on every event from outside the core, before `Validate`. It replaces
  `trust_level` (never `internal`) and, for an authenticated channel, always `source.module` and `source.instance`
  (an empty identity instance clears the claimed one). Then call `CheckWire`. The
  `trust_level` and `source.module` in a wire event are claims. **Nothing in this module authenticates a sender**:
  until F3.8 (⚪ Planned) provides a channel identity, every ingested event is `unauthenticated`.
- No numeric or unit fields in v1: measurements travel as strings in evidence attributes (max 512 bytes). F2.3 must
  confirm the fit for each module before the first tag.

Users in this repository after F2.2 (🟡 built): `shared/titanops-export` (pipeline and CloudEvents output, with
`FromLegacy` and `ToLegacy` for the old `export.Event`), `shared/titanops-platform` (kernel bus), `correlation`
(ingest and incidents) and `gateway` (incident store). `export.Event` is still built by earthworm, ebeecontrol and
ollinai until F2.3, so this is not yet the only event schema in use. See
[f2-2-event-inventory](../../docs/f2-2-event-inventory.md).

Tests: `go test -race ./...`. Update golden files after a deliberate format change: `go test -run Golden -update ./...`.
Regenerate protobuf code: `scripts/gen-events.sh` from the repository root.
