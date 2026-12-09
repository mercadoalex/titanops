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
  values, and credential-like words in keys. Keys match on whole words, so `token_count` and `tokens_per_second` pass
  while `token`, `api_key`, `auth` and `pwd` do not. Control characters, line and paragraph separators, and all
  Unicode format characters (zero-width, bidi controls) are rejected in text and in identifiers. The year must be
  0001 to 9999.
- `MarshalProto` / `UnmarshalProto`: deterministic encoding, 64 KiB input limit, unknown enum values rejected.
- `MarshalCloudEvent` / `ParseCloudEvent`: type `io.titanops.event.v1`. Marshal refuses invalid events (judged at the
  event's own time, so old events can be exported) and its output always parses. A receiver's `Validate` still
  applies the age window. Parse rejects unknown, duplicate and differently cased keys in schema objects, trailing
  data, and an envelope whose `source`, `subject` or extension attributes disagree with `data`.
- `ApplyIdentity`: ingest code must call it on every event from outside the core, before `Validate`. It replaces
  `trust_level` (never `internal`) and, for an authenticated channel, `source.module` and `source.instance`. The
  `trust_level` and `source.module` in a wire event are claims. **Nothing in this module authenticates a sender**:
  until F3.8 (⚪ Planned) provides a channel identity, every ingested event is `unauthenticated`.
- No numeric or unit fields in v1: measurements travel as strings in evidence attributes (max 512 bytes). F2.3 must
  confirm the fit for each module before the first tag.

Tests: `go test -race ./...`. Update golden files after a deliberate format change: `go test -run Golden -update ./...`.
Regenerate protobuf code: `scripts/gen-events.sh` from the repository root.
