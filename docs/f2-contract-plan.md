# F2 implementation plan: event contract and API standard

Status: **proposal**, written 2026-12-10 with the first PR of F2. Source plan:
[plan-security-wiring-apis.md](plan-security-wiring-apis.md), section "F2". Gates: H1 ("one event schema") needs
F2.1 and F2.2. H2 needs all of F2.

Labels: 🟢 measured, 🟡 built (code and tests exist, not run end to end), ⚪ planned.

## Decisions this plan relies on

- Contract first. Events are defined before the wiring (F3).
- One event schema. Go backend. The proto file is the source and the Go code is generated.
- Findings and actions travel as CloudEvents 1.0 (ADR 0001). A signed Standard Webhooks style request is the fallback.
- An event is observed data. It is never a command, and its fields are untrusted input (ADR 0004, threat model B1 and B4).
- The API standard (versioned `/v1`, error model, pagination, idempotency, auth, OpenAPI) is written down in F2.4 before the gateway changes.

## Pull requests

| PR | Scope | Repo | Depends on | Status |
|---|---|---|---|---|
| 1 | **F2.1** `shared/titanops-events`: proto schema, generated Go, domain types, validation, protobuf codec, CloudEvents mapping, golden and property tests, CI check that generated code is current | titanops | none | 🟡 this PR |
| 2 | **F2.2** Migrate `export.Event` (and its validator and CloudEvents code), `correlation` types and `gateway` types to `titanops-events`. Edge converters for the old shapes. New incident type (confidence 0 to 100, UUID v7 id, replacing `inc-<UnixNano>`). Adds a UUID v7 generator to `titanops-events` | titanops | 1 | 🟡 split into four chained PRs (2a to 2d), partial (see "State after PR 2") |
| 3a | **F2.3** tlapix: convert output to the neutral event (severity scale 0 to 3 to the five levels) | tlapix | `shared/titanops-events/v0.2.0` tag | 🟡 Built, branch `feat/f2-3-neutral-event`, commit `1d7e69c`, not pushed, not merged, not run end to end. Only action events wired; analyzer mappers not called. |
| 3b | **F2.3** quack: same | quack | `shared/titanops-events/v0.2.0` tag | 🟡 Built, branch `feat/f2-3-neutral-event`, commit `f0c74bf`, not pushed, not merged, not run end to end. |
| 3c | **F2.3** earthworm: same (severity 0 to 5 and free strings) | earthworm | `shared/titanops-events/v0.2.0` tag | 🟡 Built, branch `feat/f2-3-neutral-event`, commit `f0ed568`, not pushed, not merged, not run end to end. Causal chains not mapped. |
| 3d | **F2.3** db-sensor-operator: same | db-sensor-operator | `shared/titanops-events/v0.2.0` tag | 🟡 Built, branch `feat/f2-3-neutral-event`, commit `5d6388c`, not pushed, not merged, not run end to end. Phase change event not done; envtest suite not run. |
| 4a | **F2.4** API standard document (`docs/api-standard.md`) and OpenAPI file for the existing gateway routes. No behavior change | titanops | none (can start in parallel with 2) | ⚪ Proposal written ([api-standard](api-standard.md), [OpenAPI](../api/openapi/titanops-v1.yaml)), proposal only, OpenAPI linted manually |
| 4b | **F2.4** Gateway `/v1`: problem+json errors, cursor pagination, `Idempotency-Key`, `DisallowUnknownFields`, `/livez` and `/readyz`. Old `/api/*` kept for one release, then removed | titanops | 2, 4a | 🟡 split in two. **4b-1** built on branch `feat/f2-4b-1-gateway-v1` (not pushed, not run on a cluster): `/v1` routes for every `built-legacy` operation, problem+json, scopes, `{items}` envelope, limits, security headers, no CORS, `DisallowUnknownFields` on bodies, deprecation headers on `/api/*` (sunset 2027-06-30), `501` for planned routes including `/livez` and `/readyz` (not implemented, so they answer `501`), OpenAPI conformance test in CI. **4b-2** 🟡 built on branch `feat/f2-4b-2-pagination-idempotency` (not pushed, not run on a cluster): cursor pagination (signed key from `TITANOPS_GATEWAY_CURSOR_KEY`, chart Secret reference), `Idempotency-Key` on approve, reject, pause and resume (in memory, lost on restart, per replica), `ETag` and `If-Match` (required on approve). **4b-3** 🟡 built on branch `feat/f2-4b-3-authz-scopes` (not pushed, not run on a cluster): audit entry for every write denied with `403` (identity, request id, `outcome: denied`), `RateLimit-Limit`, `RateLimit-Remaining` and `RateLimit-Reset` on authenticated `/v1` responses, role table check against holding `actions:propose` and `actions:approve` together (future-proofing), per-route scope matrix test, `/v1/info` data wired from `cmd/titanops`. **Still ⚪:** working `/livez` and `/readyz` (`501`), audit entries for failed writes, durable idempotency store and audit trail (F3.6), `RateLimit-Policy`, scopes per token, F2.4c client, F2.5, F4, F3 |
| 4c | **F2.4** Generated TypeScript client in `dashboard/` replaces the hand-copied types | titanops | 4b | 🟡 Built on branches `feat/f2-4c-dashboard-client` and `feat/f2-4c-2-legacy-overrides-gone` (not pushed, not run in a browser or on a cluster). The dashboard calls `/v1` only. Legacy `POST /api/overrides` answers `410`; the read-only `GET` aliases stay until 2027-06-30 |
| 5 | **F2.5** OllinAI: real endpoints and API-key authentication. The titanops adapter is aligned to them | ollinai, titanops | 2, and the OllinAI stub decision (S9, plan section 4) | ⚪ |

Each PR leaves `main` green. PRs 3a to 3d are independent of each other and can run in parallel after a
`shared/titanops-events` tag exists (the sibling repos use `v0.2.0`). Without the tag, a sibling repo can test against a local checkout with a
`replace` directive, but cannot merge that.

### Known limits of the v1 schema

v1 has no numeric or unit fields. Measurements (tlapix risk scores, quack latency, earthworm heartbeat gaps) travel as
strings in evidence attributes, at most 512 bytes each, with the unit in the key name (for example `gap_seconds`). F2.3
must confirm, for each of tlapix, quack, earthworm and db-sensor-operator, that this fits before the
`shared/titanops-events/v0.1.0` tag is cut. If it does not, add typed fields to v1 (additive) before the tag.

`trust_level` and `source.module` on the wire are claims. F2.2 must call `events.ApplyIdentity` and then
`events.CheckWire` on every event from outside the core, with a test that an `internal` claim is replaced or rejected.
Nothing authenticates a sender on `main`. F3.8 (🟡, branch `feat/f3-8-agent-channel`, not merged) adds the authenticated channel that calls `ApplyIdentity` and `CheckWire` on every event ([agent-channel](agent-channel.md)).

### State after PR 3a to 3d (F2.3, 🟡 built, not run end to end)

Each sibling repo has a branch `feat/f2-3-neutral-event`. **None is pushed or merged.** All four depend on
`shared/titanops-events/v0.2.0` (tag at titanops `71721f5`). The Go repos resolved it from the Go proxy without a
`replace`. tlapix is Rust and ports the validation, CloudEvents and UUID v7 code, checked against the Go goldens and a
screen reference table.

| Repo | Commit | Event types | Severity mapping |
|---|---|---|---|
| quack | `f0c74bf` | `quack.priority.decided`, `quack.safe_mode.entered`, `quack.metrics.query_failed` | decision applied `informational`, not applied `low`, safe mode and query failure `medium` |
| earthworm | `f0ed568` | `earthworm.heartbeat.gap` | warning `medium`, critical `high`, unknown fails |
| db-sensor-operator | `5d6388c` | `db_sensor_operator.alert.fired` | warning `medium`, critical `high` |
| tlapix | `1d7e69c` | `tlapix.certificate.risk_detected`, `.protected`, `.isolated`, `tlapix.renewal.executed`, `tlapix.renewal.failed`, `tlapix.action.failed`, `tlapix.certificate.expiring` (mapper only) | 0 to 3 maps to `low`, `medium`, `high`, `critical`; unknown fails; `informational` is not produced |

Common behavior:

- Default mode is `disabled`: no queue, task or network call. Other modes are `dryrun` or `log` (varies by repo) and
  `http`. An unknown mode stops startup.
- Configuration comes from `TITANOPS_EVENTS_MODE`, `TITANOPS_EVENTS_URL` and `TITANOPS_EVENTS_TOKEN_FILE`. HTTP needs
  `https` (or `http` on loopback only), a readable token file, and follows no redirect. No token means no request.
- Every event is `trust_level: unauthenticated`. An emitter refuses `internal`. Each event passes `events.Check` (or the
  Rust port) before it is sent. Delivery is through a bounded queue of 64 that drops and counts on overflow.
- Free text is sanitized (control and format characters, UTF-8 safe truncation) and an event with a secret-like key or
  value is dropped.

Not done, so **H1 is still not met**:

- Nothing on `main` receives these events. (Since F3.8, branch `feat/f3-8-agent-channel`, not merged, the core has an authenticated ingest channel, off by default, and no sibling client uses it yet.) The
  HTTP emitters were tested against local mock servers only.
- The in-repo modules (earthworm, ebeecontrol, ollinai under `modules/`), `eval/runner` and `testutil` still build
  `export.Event`. `export.FromLegacy` and `export.ToLegacy` stay until no caller remains.
- db-sensor-operator phase change event, earthworm causal chains and the tlapix near-expiry and shadow-risk events are
  not emitted. The db-sensor-operator envtest suite did not run (no etcd binary), so its controller wiring is only
  compile-checked.
- In the sandbox, `go-licenses` failed on the Go 1.26 stdlib in the Go repos (also on the base commit) and `govulncheck`
  reports only stdlib findings that are the same as on base. Licenses were checked by hand.

### Known limit confirmed: measurements as strings

The v1 limit above holds for all four modules. Strings in evidence attributes fit: quack, earthworm and
db-sensor-operator carry seconds as strings (for example `gap_seconds`, `value_seconds`, `threshold_seconds`), and tlapix
carries days to expiry and risk levels as strings (`days_to_expiry`, `risk_level`). No typed field is needed, so v1 stays
as it is. The cost is that a receiver cannot compare values without parsing them.

### What can run offline here

Everything in PRs 1, 2 and 4a: Go build, vet and tests use the local module cache. Code generation needs `buf` and
`protoc-gen-go` installed once with `go install` (a network step). After that `scripts/gen-events.sh` runs offline.
In this environment the install worked because the Go proxy was reachable, so the tools were installed into
`/projects/sandbox/.tools/bin` (outside the repository). PRs 3a to 3d need the tag (network, or a `replace`). PR 4c needs
`npm` and an OpenAPI generator, which is not verified yet. PR 5 needs the OllinAI repository's own toolchain.

## PR 1 (F2.1): what it adds

| Item | Where | Status |
|---|---|---|
| Schema (`Event`, `Source`, `Subject`, `Evidence`, `Severity`, `TrustLevel`) | `proto/titanops/events/v1/events.proto` | 🟡 |
| Generated Go (protoc-gen-go v1.34.2) | `shared/titanops-events/gen/titanops/events/v1/events.pb.go` | 🟡 |
| Domain types, no I/O | `shared/titanops-events/event.go` | 🟡 |
| `Validate` and `Check`: required fields, formats, enums, size limits, secret screening, time window | `validate.go` | 🟡 |
| Protobuf codec with size limit and unknown-enum rejection | `proto.go` | 🟡 |
| CloudEvents 1.0 mapping with strict parsing | `cloudevents.go` | 🟡 |
| Golden files (CloudEvents JSON, protobuf bytes) and rapid property tests | `*_test.go`, `testdata/` | 🟡 |
| CI job `events-codegen`: `buf lint` and "generated code is current" | `.github/workflows/ci.yml`, `scripts/gen-events.sh --check` | 🟡 (not run on GitHub Actions yet) |

### Differences from the F2 table in the plan

| Plan said | PR 1 does | Why |
|---|---|---|
| UUID v7 for event ids | Accepts lower-case UUID v4 or v7 | Existing emitters use v4. v7 generation (`NewUUIDv7`) and v7 incident ids arrived in PR 2. Event ids still accept v4 or v7. Tighten to v7 once all emitters are converted |
| `module` as a string validated against a registry | Same. Registry is `events.DefaultModules` and `Options.Modules` | As planned |
| Generated code in Go and TypeScript | Go only | TypeScript belongs to F2.4 |
| Confidence 0 to 100 everywhere | Not in PR 1 | The incident type is in PR 2 (done: `events.Incident`). The REST action and audit `confidence` is still 0 to 1 and the incident one 0 to 100. See decision A18 |
| `module` set by the core from the authenticated identity | The schema has `trust_level`. The code that sets it is the ingest channel (F3.8) | Nothing in PR 1 authenticates anyone. `TrustChannelAuthenticated` is a label that only the future channel may set |
| (not in the plan) | No free-form `payload`. Evidence is a bounded list of small key/value records | A payload of 64 KB of arbitrary bytes was the old shape. It cannot be screened for secrets or injected text |

### Validation rules in PR 1

- Required: schema version 1, id, time, type, severity, source module, trust level, at least one subject field.
- Formats: id is a lower-case UUID v4 or v7. Type is 2 to 6 dotted lower-case words. Namespace is a DNS label.
  Node, pod and resource names are DNS-style. Label keys and values follow Kubernetes rules.
- Limits: 16 evidence items, 16 attributes each, 32 labels, summary 1024 bytes, attribute value 512 bytes, 64 KiB for
  the sum of all fields and for any encoded form (CloudEvents JSON allows 128 KiB for escaping overhead).
- Text: valid UTF-8, no control characters.
- Time: at most 5 minutes in the future and at most 1 hour old, judged against the receiver's clock. Defaults are
  starting values. F3.8 (branch, not merged) keeps them and adds id deduplication per identity with a 65 minute replay window in the receiver ([agent-channel](agent-channel.md)).
- Secrets: attribute and label keys that contain `password`, `secret`, `token`, `apikey`, `authorization`,
  `credential`, `privatekey`, `cookie` or `bearer` are rejected. Values that look like a PEM private key, a bearer token,
  an AWS access key id, a JWT or `password=...` are rejected. This is a screen for obvious mistakes. It does not make
  an event safe to carry a secret, and it can reject a legitimate key such as `secret_name` (use another key).
- Errors never contain the rejected value, and keys that are not plain identifiers are not echoed.

### Not done in PR 1

- `titanops-export`, `correlation` and `gateway` still use their own types (PR 2, see "State after PR 2"). Until then
  there are still several event definitions in the repository, so **H1 is not met**.
- No module emitted this event in PR 1. See "State after PR 3a to 3d" for the sibling repos.
- `buf breaking` was not enabled in PR 1. It is enabled now (job `events-codegen`: against `main` on PRs, against the
  previous commit on pushes to `main`). The golden protobuf files must also keep decoding.
- The CI job has not run on GitHub Actions. It ran locally with buf v1.50.0.
- Nothing publishes the schema to a registry. The earlier `proto/README.md` described pushing to the Buf Schema
  Registry. That was never done, and the README is corrected.

## State after PR 2 (F2.2, 🟡 built, not run end to end)

F2.2 is delivered as four chained PRs (2a events and incident type, 2b export and kernel bus, 2c correlation, 2d gateway). This section describes the code at the end of step 2d.

Done (code and tests, `go vet` and `go test -race -count=1` pass per module, not on GitHub Actions):

- `events.NewUUIDv7`, `events.NewUUIDv7At` and `events.Incident` (confidence 0 to 100, UUID v7 id) exist in `shared/titanops-events`. The incident maps to an ordinary event of type `correlation.incident.detected` with at most 15 `event_ref` links. Nothing uses them yet (2b to 2d).
- `titanops-export` and the kernel bus use `events.Event`. `export.FromLegacy` and `export.ToLegacy` are the edge converters.
- The export `data` shape of CloudEvents changed under the same `type` string ([export-sinks](export-sinks.md)).
- `correlation` uses `events.Event` and `events.Incident`. `events.NewUUIDv7` replaces `inc-<UnixNano>` in the engine.
- `correlation` ingest runs `ApplyIdentity` then `CheckWire` for wire input and `Check` for core input. An event that is not authenticated cannot trigger an automatic action.
- `GET /api/correlations` keeps its JSON (golden test). The gateway store keeps `events.Incident` and rejects an invalid one. `gateway.FromIncident` builds the REST shape.

Not done, so **H1 is not met** (one event schema is not yet the only one in use):

- The in-repo modules (earthworm, ebeecontrol, ollinai), `eval/runner` and `testutil` still build `export.Event`. It is
  converted at `kernel.Emit`. Moving them is F2.3 for the modules.
- The module repos tlapix, quack, earthworm (its own repo) and db-sensor-operator: built on branches, see "State after PR 3a to 3d".
- REST `AutonomousAction`, `AuditEntry` (confidence 0 to 1) and the dashboard copies of the REST types: F2.4b and F2.4c (🟡 both built, see row 4c).
- The NATS body of `titanops.ollinai.events` and the module payload structs inside `legacy_payload` evidence.
- (State when F2 was written.) The gateway had no event ingest endpoint and nothing called `Engine.Ingest` or `CorrelationStore.AddIncident` in
  `cmd/titanops`. The wiring is F3. Sender authentication is F3.8 (🟡 built on a branch, not merged).
- The CloudEvents `data` change was never tried against a real receiver.

## Risks

| Risk | Mitigation |
|---|---|
| Sibling repos cannot depend on a Go module that is not tagged | The orchestrator tags `shared/titanops-events/v0.1.0` after PR 1 merges (see `scripts/release.sh`) |
| Secret screening gives false confidence | Documented as a screen. The rule for emitters stays "do not put secrets in events". Redaction policy is the open privacy decision (D12) |
| Replay window and clock skew defaults are guesses | Marked as defaults. Tested with the options. Revisit in F3.8 |
| Dropping the free-form payload breaks emitters that need it | PR 3 converts each emitter and records what evidence it needs. Add typed evidence kinds, not a bytes field |
