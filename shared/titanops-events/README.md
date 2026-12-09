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

- `Validate` / `Check`: every rule and limit are in `validate.go`. Errors never echo the rejected value.
- `MarshalProto` / `UnmarshalProto`: deterministic encoding, 64 KiB input limit, unknown enum values rejected.
- `MarshalCloudEvent` / `ParseCloudEvent`: type `io.titanops.event.v1`. Marshal refuses invalid events. Parse rejects
  unknown fields, trailing data, and an envelope whose `source` or extension attributes disagree with `data`.
- `Source.Module` from the wire is a claim. Only the ingest channel (F3.8, ⚪ Planned) may set
  `TrustChannelAuthenticated`, from the authenticated identity.

Tests: `go test -race ./...`. Update golden files after a deliberate format change: `go test -run Golden -update ./...`.
Regenerate protobuf code: `scripts/gen-events.sh` from the repository root.
