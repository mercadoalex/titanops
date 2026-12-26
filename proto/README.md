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

Baseline: `EVENTS_BREAKING_BASELINE` if set (for example `refs/tags/<tag>` once v0.1.0 is tagged), else `origin/main`.
On a push to `main` that would compare `main` with itself, so the script uses the commit before the push
(`EVENTS_BREAKING_PUSH_BEFORE`, which CI sets from `github.event.before`, else `HEAD^1`). An explicit baseline that is
missing or lacks the v1 contract **fails** the script. Only the implicit baseline is skipped, with a warning, when it
lacks the `schema_version` field (the PR that introduced this contract replaced an unreleased draft in place).

`--check` runs in CI (`events-codegen` job in `.github/workflows/ci.yml`). The `protoc-gen-go` version must match
`google.golang.org/protobuf` in `shared/titanops-events/go.mod`.

## Agent channel schema

`titanops/agent/v1/agent.proto` defines `AgentChannelService.Ingest`, the stream that node agents and sibling modules use to send events to the core (F3.8, 🟡 Built, not run in a cluster). It imports the event schema above. The generated Go code is in [`shared/titanops-agentchannel/gen`](../shared/titanops-agentchannel/gen). Protocol, identity and limits: [docs/agent-channel.md](../docs/agent-channel.md).

Tools: the ones above plus the gRPC plugin, which must be `v1.5.1`:

```bash
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.5.1
scripts/gen-agentchannel.sh           # regenerate shared/titanops-agentchannel/gen
scripts/gen-agentchannel.sh --check   # fail if the committed generated code differs
```

`--check` runs in CI (job `events-codegen`). The same evolution rules apply, with the package `titanops.agent.v1`.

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
