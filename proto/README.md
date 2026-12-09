# TitanOps event schema (Protobuf)

`titanops/events/v1/events.proto` is the source of truth for the event that crosses a module boundary. The Go
module [`shared/titanops-events`](../shared/titanops-events) holds the generated code, the domain types, validation
and the CloudEvents mapping. Status: 🟡 Built (see [docs/f2-contract-plan.md](../docs/f2-contract-plan.md)).

The schema is not published to any registry. `buf.yaml` carries a module name for a future Buf Schema Registry entry,
and nothing has been pushed.

## Generate and check

Tools (installed once, network needed for the install only):

```bash
go install github.com/bufbuild/buf/cmd/buf@v1.50.0
go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.34.2
```

Then, from the repository root:

```bash
scripts/gen-events.sh           # buf lint, then regenerate shared/titanops-events/gen
scripts/gen-events.sh --check   # buf lint, then fail if the committed generated code differs
```

Breaking changes against `main`:

```bash
scripts/check-events-breaking.sh          # buf breaking vs origin/main (or main), only once main has the v1 contract
```

The script skips (and says so) while the baseline branch does not contain the `schema_version` field, because the PR
that introduced this contract replaced an unreleased draft in place. After that PR merges, every change is compared
with `main` and a removed or renumbered field fails CI. When v0.1.0 is tagged, switch the baseline to the tag with
`EVENTS_BREAKING_BASELINE=refs/tags/<tag>`.

`--check` runs in CI (`events-codegen` job in `.github/workflows/ci.yml`). The `protoc-gen-go` version must match
`google.golang.org/protobuf` in `shared/titanops-events/go.mod`.

## Evolution rules

1. Never remove or renumber a field. Use `reserved`.
2. Never change a field's type. Add a new field.
3. New fields must be safe at their zero value.
4. New enum values can be added. Receivers reject values they do not know (`FromProto` returns an error), so a sender
   must not use a new value before its receivers are upgraded.
5. A breaking change gets a new package (`titanops.events.v2`) and a new CloudEvents type (`io.titanops.event.v2`),
   published next to v1.

The golden files in `shared/titanops-events/testdata/` pin the wire format. Changing them needs `go test -update` and a
reviewed diff.

## Rules for event content

- An event describes something observed. It is never a command.
- Every field is untrusted until `events.Validate` accepts it. Validation bounds size and shape. It does not prove the
  content is true.
- Do not put secrets, tokens or credentials in any field. The validator rejects obvious cases only.
