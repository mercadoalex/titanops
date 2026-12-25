# Move export, kernel bus, correlation and gateway incidents to the events types (F2.2) (v1)

The export pipeline, the platform kernel bus, the correlation engine and the gateway incident store now use `events.Event` and the new `events.Incident` instead of `export.Event` and their own incident shapes. In-repo modules still build the legacy `export.Event`; `export.FromLegacy` converts it at `kernel.Emit` and `ToLegacy` goes back for vendor formats. The correlation engine gets three ingest entry points: `IngestWire` and `IngestCloudEvent` (identity applied, then `CheckWire`) and an internal-only `Ingest`. A guard blocks auto-actions unless the group has at least two modules with authenticated or internal events. `go vet` and `go test` pass in the 8 modules I ran, and the REST JSON is held by a golden file.

Watch for: (1) the guard counts trusted modules but the confidence score is still computed over unauthenticated events, so an unauthenticated event can push a group over the action threshold (likely); (2) `FromLegacy` does not produce the `deployment` evidence the scorer now reads, so the OllinAI risk bonus is silently lost for events arriving through the kernel (likely); (3) the CloudEvents `data` shape changed under the unchanged type `io.titanops.event.v1`, against the rule stated in the code comment this PR deleted (confirmed, documented as A14).

**Verdict**: NEEDS_CHANGES

## High-level view

The migration keeps a lossy legacy converter at the edge so modules do not change until F2.3. Conversion validates with `events.Check` and drops anything that fails, so the kernel now rejects events that previously flowed (unknown module, bad namespace, secret-looking payload).

The correlation ingest path is well built against the spoofing cases in the brief. Identity overwrites `trust_level`, and for authenticated senders `source.module` and `source.instance`. `CheckWire` rejects a wire `internal`. The dedup cache cannot be used to hide a genuine event behind an earlier unauthenticated claim. The guard itself is the weak part: it gates on module count but not on which events feed the score.

Incidents become `events.Incident` with UUID v7 ids and confidence 0 to 100, validated before export and before the gateway stores them. The REST shape is rebuilt by `gateway.FromIncident` and is unchanged.

Docs are mostly candid: H1 is labelled not met, and "not run end to end, not on GitHub Actions" is stated. The 16-module claim matches `go.work`. No files under `docs/api-standard.md`, `api/openapi` or `helm/` changed. The gitleaks allowlist entry is scoped to one test file and one string, and gitleaks reports no leaks with the file applied.

<details>
<summary>Issues (5)</summary>

1. **Score computed over unauthenticated events** — in `Correlate`, compute the confidence used for the auto-action decision from trusted events only (or require the threshold to hold without unauthenticated events). Add a test: two authenticated modules below threshold plus one unauthenticated event that lifts the score over it must not run the action. (likely)
2. **OllinAI risk bonus lost through the kernel** — `FromLegacy` copies labels and emits only `legacy_payload` evidence, while `extractRiskScore` reads a `deployment` evidence item. Either map ollinai's `risk_score` into that evidence in the converter or document the loss in the inventory. (likely)
3. **CloudEvents breaking change under the same type** — the deleted comment said a breaking change to `data` publishes `.v2`. A14 records the choice, but the type string should either change or the A14 reasoning should say why the convention is waived. (confirmed, non-blocking)
4. **Silent drop in `emitIncident`** — an incident that fails `ToIncident` validation is returned by `Correlate` but never exported, with no log or counter. Log the violation fields. (confirmed)
5. **Kernel now rejects previously accepted events** — `Emit` drops events with modules outside `DefaultModules` or invalid namespaces and returns an error. Callers that ignore the `Emit` error lose events with only a log line. Check the in-repo modules' error handling. (possible: not traced through the modules)

</details>

<details>
<summary>Details</summary>

## Guard gates on module count, not on the events that make the score

The guard is `len(trusted) >= MinTrustedModules` where `trusted` comes from `moduleTrustOf`, which takes the strongest trust per module name. But `group.events` includes every event in the window for that node, pod and namespace, and `CalculateConfidence(group.events, ...)` counts all of them: distinct module names (so a spoofed third module name adds the module bonus), and the deployment risk bonus from any `ollinai` `deployment_risk` event with a `deployment` evidence item, up to +20. Neither check looks at trust.

```
earthworm (auth) + tlapix (auth)   -> score 55, threshold 60, guard OK, no action
+ unauthenticated "ollinai" event
  with risk_score evidence 100     -> score 75, guard OK, action runs
```

The numbers are illustrative; the mechanism is in `engine.go` (`score := CalculateConfidence(group.events, ...)` followed by `guardOK && score >= threshold`). The stated invariant is that unauthenticated events cannot trigger auto-actions. Here an unauthenticated event cannot start one alone but can tip one. Today nothing authenticates a sender (F3.8), so no external event is trusted and the path is closed in practice; the hole opens when F3.8 lands, which is when this guard is supposed to matter. I did not execute this scenario; the confidence is from reading the code.

I reverted the guard three ways (removed `guardOK &&`, forced `guardOK := true`, counted unauthenticated as trusted) and each failed `TestSpoofingGuard_UnauthenticatedEventsNeverExecuteAction`. Skipping `ApplyIdentity` in `IngestWire` fails seven tests. Dropping the trust comparison in the dedup cache fails `TestDedup_UnauthenticatedClaimCannotHideAuthenticatedEvent`. None of them covers a mixed group where the unauthenticated event changes the score.

## Legacy conversion drops what the scorer now reads

`FromLegacy` emits only a `legacy_payload` evidence item for the payload. The scorer's comment says "the legacy converter or the module sets" the `deployment` evidence, but the converter does not. Every `ollinai.deployment_risk` event that reaches the correlation engine from the kernel therefore scores with a bonus of 0, and the narrative loses the deployment sentence. Nothing feeds the engine in the binary yet, so there is no live regression, but the inventory doc should say the bonus is dead until F2.3 or the converter should populate the evidence.

`FromLegacy` stamps `TrustInternal` on anything an in-process module hands to `kernel.Emit`, including a module naming another module as its `Module`. That is consistent with in-process trust and the doc says wire input must not use it. It means the guard treats any in-process module as able to vouch for any module name.

## Kernel edge now validates and drops

`Emit` converts, logs only violation fields and returns an error on failure. The subscriber filter now matches either the full type or the type without the module prefix, which keeps existing subscribers working. The behavioral change is that events from modules outside `DefaultModules`, or with non-conforming namespaces, labels or event types, no longer reach the emitter. `db-sensor-operator` is in the registry; the sibling repos are not touched here.

## CloudEvents wire change and incident export

The `data` object now has the events shape under the same `io.titanops.event.v1`. A14 argues no receiver ever consumed the old shape. The code comment removed in this diff stated the opposite rule, so the decision should be explicit in `cloudevents.go` too.

`emitIncident` runs `ToIncident` and returns without a trace when validation fails (for example a confidence outside 0 to 100, or an id that is not a v7). Failed auto-action events are handled better: `actionFailureEvent` cleans and bounds the executor's error text and falls back to a generic summary if the cleaned text still does not validate.

## Scope

Touched outside the stated areas: `eval/runner/main.go`, `cmd/titanops/main.go` (type updates), the module `go.mod` files, `modules/ollinai/nats_wire_compat_test.go` and `docs/threat-model.md`. All follow from the type change. Untracked `integration/validator/validator` and `tools/chartcheck/chartcheck` binaries are in the working tree and not in the diff; do not commit them.

</details>

<details>
<summary>File map</summary>

Full diff: `git diff main...HEAD` in `titanops` (65 files).

- `shared/titanops-events/incident.go`, `uuid.go`, tests, testdata: `Incident` domain type, `NewUUIDv7`
- `shared/titanops-export/legacy.go`, `legacy_test.go`: `FromLegacy` and `ToLegacy` edge converters
- `shared/titanops-export/*.go`: pipeline, backends, buffer, CloudEvents mapping moved to `events.Event`
- `shared/titanops-platform/kernel.go`, `platform.go`: kernel bus on `events.Event`, conversion at `Emit`
- `correlation/engine.go`, `dedup.go`, `scoring.go`, `narrative.go`: events types, ingest paths, spoofing guard, trust-aware dedup
- `correlation/ingest_test.go`, `engine_test.go`, `property_test.go`: ingest, guard and property tests
- `gateway/correlations.go`, `convert.go`, tests, golden: incident store on `events.Incident`
- `cmd/titanops/main.go`, `eval/runner/main.go`, `modules/*/go.mod`, other `go.mod`/`go.sum`: type and dependency updates
- `.gitleaks.toml`: allowlist for a fake token fixture
- `docs/*`: STATUS, decisions A14/A15, plan, contract plan, inventory, export-sinks, threat model

</details>

**Verdict**: NEEDS_CHANGES
