# Move export, kernel bus, correlation and gateway incidents to the events types (F2.2) (v2)

Commit 083c8ae addresses the five issues from the v1 review. The auto-action decision now uses a score computed over trusted events only. `FromLegacy` adds a `deployment` evidence item for `ollinai.deployment_risk`, so the risk bonus survives the kernel edge. `emitIncident` logs validation failures, decision A14 records why the `.v2` rule is waived, and the inventory traces `Emit` error handling in the three modules. I found no regression. `go vet` and `go test -count=1` pass in titanops-events, titanops-export, titanops-platform, correlation, gateway, ollinai, earthworm and ebeecontrol (run per module with GOTOOLCHAIN=auto). `docs/api-standard.md`, `api/openapi` and `helm/` have no changes against main.

Watch for: (1) the incident's displayed confidence still counts unauthenticated events while the action decision does not, so an incident can show a score at or above the threshold and run no action (confirmed, display only); (2) the `Emit` error inventory rests on a reading of the callers, not a test (possible).

**Verdict**: APPROVED

## High-level view

The action decision is now `guardOK && actionScore >= threshold`, where `actionScore` is `CalculateConfidence` over `trustedEvents(group.events)`. An unauthenticated event can no longer add a module bonus or the ollinai risk bonus to a decision. The incident record and narrative still carry the score over all events.

`FromLegacy` parses the ollinai payload JSON and adds a `deployment` evidence item with `risk_score` 0 to 100 and optional `service`, `commit_sha` and `deployer`. A payload that is not JSON, or a score outside 0 to 100, earns no bonus. The strings are duplicated between the export and correlation modules, and a correlation test fails if they drift.

Documentation now states the waiver of the `.v2` rule (in `cloudevents.go` and A14) and the error handling of `Emit` callers.

<details>
<summary>Issues (2)</summary>

1. **Displayed score differs from the decision score** — an incident can show confidence at or above the threshold and run no action when the gap comes from unauthenticated events. Either note this in the narrative (the `unauthenticatedNote` may already cover it, check it fires in this case) or state it in A15. Non-blocking. (confirmed)
2. **Emit error inventory is not tested** — the claim that no caller ignores the `Emit` error was traced by reading. A grep-based or unit check per module would keep it true. Non-blocking. (possible)

</details>

<details>
<summary>Details</summary>

## Action score over trusted events

The v1 hole is closed in `engine.go`. The new `TestScoreForActionIgnoresUnauthenticatedEvents` covers the mixed group that v1 noted was missing. The guard still takes the strongest trust per module, and `trustedEvents` uses the same rank threshold (`channel_authenticated` or higher), so the two checks agree on what counts as trusted.

The residual effect is on display. `incident.Confidence` is derived from `score` (all events), while the action uses `actionScore`. Once F3.8 authenticates senders, an operator can see 75 on an incident whose action did not run because the trusted-only score was 55. The reason is not visible from the confidence alone.

## Deployment evidence from FromLegacy

Evidence is built only for module `ollinai` and type `ollinai.deployment_risk`. If the candidate event fails `events.Check` (for example a secret-looking service name), the code retries with `risk_score` alone, and if that fails too it keeps the event without the item. The bonus is therefore never traded against dropping the event. Free-text attributes go through `cleanText` and are cut to 128 bytes on a rune boundary. Because `FromLegacy` stamps `internal` trust, an in-process emitter naming `ollinai` can earn the bonus. That was already the stated trust model for the converter, and wire input does not use it.

## Incident export logging

The `emitIncident` log prints the incident id and the validation error. The error text comes from `events.Check`, which the converter's contract says never contains rejected values. `TestEmitIncidentLogsValidationFailure` covers it. It uses the standard `log` package, which is the only logger the correlation package uses.

## Scope

Untracked binaries `integration/validator/validator` and `tools/chartcheck/chartcheck` remain in the working tree and must not be committed. `go test ./...` at the repository root fails by design under `go.work`, so tests must run per module.

</details>

<details>
<summary>File map</summary>

Full diff: `git diff main...HEAD` in `titanops`; this pass is `git diff 083c8ae~1 083c8ae`.

- `correlation/engine.go`: `trustedEvents`, `actionScore`, log line in `emitIncident`
- `correlation/ingest_test.go`: tests for action score, deployment convention drift, incident log
- `shared/titanops-export/legacy.go`, `legacy_test.go`: ollinai `deployment` evidence in `FromLegacy`
- `shared/titanops-export/cloudevents.go`: comment recording the `.v2` waiver
- `docs/decisions.md`, `docs/f2-2-event-inventory.md`: A14 waiver, A15 action score, Emit error handling

</details>

**Verdict**: APPROVED
