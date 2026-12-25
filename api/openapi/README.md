# OpenAPI description of the gateway

[titanops-v1.yaml](titanops-v1.yaml) describes the `/v1` shape of the gateway API (OpenAPI 3.1). The rules behind it are in
[docs/api-standard.md](../../docs/api-standard.md). Status: **provisional** (owner accepted the proposals as provisional on 2026-12-10). Since F2.4b PR 4b-1 the
gateway serves every `built-legacy` operation under `/v1` (🟡) and answers `501` on the `planned` ones. The legacy `/api/*` routes are deprecated aliases, except `POST /api/overrides`, which answers `410 Gone` since F2.4c.

Each operation carries two extensions:

| Extension | Values |
|---|---|
| `x-status` | `built-legacy`: an equivalent route exists or existed under `/api/*` (🟡; the `/api/overrides` one answers `410` since F2.4c). `planned`: nothing equivalent exists (⚪) |
| `x-required-scopes` | The scopes the caller needs. Static tokens get them by role (see the `bearerAuth` description) |

Planned routes also sit in tags that start with `Planned-` (events, propose and undo), so a client generator can leave them out.

## Validate

```bash
scripts/check-openapi.sh
```

It runs Redocly CLI, pinned to one version, with [redocly.yaml](redocly.yaml). **This is a manual check.** `npx` downloads the tool from
the npm registry, so it cannot run offline, and there is no lockfile or checksum for the tool yet. For that reason there is no CI job.
A CI job should wait for a lockfile that passes the npm audit and license checks in
[supply-chain-security](../../docs/supply-chain-security.md), or for a release binary with a pinned SHA-256 in
`scripts/install-verified.sh`.

What the check does not do: it does not compare the file with the gateway code, and it does not test examples.

## Conformance test (CI)

`gateway/openapi_conformance_test.go` runs with `go test` in the CI build-and-test job. It loads this file and checks that:

- the gateway route table and the patterns registered on the mux are exactly the paths of this file (plus the `/v1/` catch-all and the legacy aliases), with the
  same operation ids, `x-status`, and `x-required-scopes`;
- every `built-legacy` operation answers `200` and the real response validates against the response schema, as `{items}` envelopes where the spec says so;
- missing and bad tokens give `401`, a viewer on a write route gives `403 insufficient_scope` naming the scope, and every status that comes back is documented;
- every `planned` operation answers `501` (`not_implemented`) with a valid problem body and serves no data;
- the error model (`400`, `404`, `405`, `413`, `414`, `415`, `429`, `503`) returns problems that validate against `Problem`, carry the request id, and send no CORS header;
- mutation tests build a gateway with a guard removed (no authentication, no scope check, wrong scope, plain text errors, a missing or extra route) and assert that the checks fail.

The test reads the file with `gopkg.in/yaml.v3` (already used elsewhere in the workspace) and a small JSON Schema checker in `gateway/openapi_schema_test.go`. It supports only the
keywords this file uses and fails on any other, so it cannot skip a rule silently. [kin-openapi](https://github.com/getkin/kin-openapi) (MIT) was considered and not used: it adds a tree of
transitive modules and a newer Go version than CI uses, and a supply-chain review for a check that needs a dozen keywords. The checker does not validate the OpenAPI document itself
(that is the Redocly lint above) and does not cover `format` values other than `date-time`.

## TypeScript client (F2.4c)

🟡 Built, not run against a live gateway. The dashboard talks to `/v1` through a client generated from this file.

```
bash scripts/gen-dashboard-client.sh            # regenerate dashboard/src/api/generated/titanops-v1.ts
bash scripts/gen-dashboard-client.sh --check    # CI: fail if the committed file is stale
```

The generator is `tools/openapits` (Go, `gopkg.in/yaml.v3`). It writes the TypeScript types of the schemas reachable
from the `x-status: built-legacy` operations (plus `Problem`) and a typed operation table (method, path, scopes, path and
query parameters, `Idempotency-Key` and `If-Match` rules, pagination, ETag). The dashboard wrapper
(`dashboard/src/api/client.ts`) is hand-written over that table. The generated file is committed, and `go test` in
`tools/openapits` also fails when it does not match this file.

**Decision.** `openapi-typescript` 7.13 (MIT) was considered. It pulls `@redocly/openapi-core` and its tree
(`yargs-parser`, `change-case`, `parse-json`, `supports-color`, `ansi-colors`, `js-yaml`, `minimatch`...) into the dashboard
lockfile, for a spec that uses a small subset of keywords. `openapi-fetch` would add a runtime dependency. The Go
generator adds no npm package, runs offline once the Go module cache is warm, follows the approach of the conformance
checker in `gateway/` (it supports only the keywords this file uses and fails on any other, so it cannot drop a rule
silently), and its output is committed and checked in CI. `vitest` was rejected for the tests: 2.x pulls `tinypool`
(critical advisories) and 4.x needs `vite` 6 or later. The dashboard tests use `node:test`, `esbuild` and `jsdom`.

What it does not do:

* It does not validate responses at run time. The types describe what the gateway promises, not what arrived.
* It does not enforce schema constraints (`pattern`, `minimum`, `maxLength`...). The gateway does. Only the pattern of
  path parameters is copied into the table, so the client refuses an id such as `a/b` before sending it.
* It leaves out planned operations (`x-status: planned`, tags `Planned-*`). Fields whose description starts with
  `⚪ Planned` stay optional and carry a `@planned` JSDoc tag.
* It fails, naming the keyword and its JSON pointer, on any keyword it does not know in a schema, a parameter or an
  operation it reads. Adding such a keyword to this file means teaching the generator first.

## Where the code differs from the original proposal

PR 4b-1, 4b-2 and 4b-3 changed the file where the code legitimately differs. Each item is also in the `description` of the operation or schema it affects.

| Change | Why |
|---|---|
| `page_size`, `cursor`: no longer marked planned (PR 4b-2). New problem code `pagination_unavailable` (503) when the gateway has no cursor key | Cursor pagination is built. Without a key the gateway fails closed instead of serving unsigned or unpaged lists |
| `Idempotency-Key`: `required: true` (PR 4b-2), no longer planned. Planned `POST` routes list it but answer `501` and do not check it | The standard requires it on state-changing `POST`. The store is in gateway memory (lost on restart, per replica, 10000 keys) |
| `If-Match`: `IfMatchRequired` (required) on approve, optional `IfMatch` on reject and undo. New `If-None-Match` and `ETag` on the explanation route, with `304` | The explanation is the only built read of a single action. `GET /v1/actions/{id}` is still planned |
| `Confidence` is the integer 0 to 100 on actions, explanations and audit entries. `ActionConfidence` (0 to 1) is removed | The briefing for F2.4b fixed 0 to 100 for v1. The gateway converts the stored float only at the `/v1` edge |
| `ActionOutcome` gains `resumed` | The audit trail records `resumed` |
| `ActionOutcome` gains `denied` (PR 4b-3). `AuditEntry.request_id` is no longer only planned: it is set on `denied` entries | A write denied with `403` is audited (api-standard §15). The enum is open |
| `RateLimit-Limit`, `RateLimit-Remaining`, `RateLimit-Reset`: `x-status: built` (PR 4b-3), declared on every 2xx response of an authenticated operation and on the shared error responses | The gateway sends them from the per-identity bucket. Not sent on `401`, on probes or on the legacy routes |
| Problem code `gone` (410) added in F2.4c. Only legacy `POST /api/overrides` answers it, so no `/v1` operation lists it. The descriptions of approve, reject, pause and resume say that the legacy route is gone | `TITANOPS_GATEWAY_LEGACY_OVERRIDES=enabled` restores the legacy handler for rollback only. The conformance test checks the `410` body against `Problem` |
| `DeploymentRiskEntry.time` and `DORAMetrics.updated_at` are plain strings | The stored values are free strings. F2.5 repairs the OllinAI contract |
| Problem codes `not_implemented` (501) and `uri_too_long` (414) added. New responses `NotImplemented`, `UnsupportedMediaType`, `MethodNotAllowed`, `UriTooLong`, `ServiceUnavailable`, `InternalError` | The code answers with them. `405`, `414`, `500` and `503` are listed once as `x-global-responses` |
| `501` added to every planned operation, `415` to the POST operations, `400` to the three operations without parameters, `503` to `GET /v1/info` | Unknown query parameters are `400` on every route. `/v1/info` has no data source in the gateway package |
| `/v1/modules/health` description says the gateway holds no health data and answers `503` until `SetModuleHealthSource` is called (F3.3). `503` added to the operation | `cmd/titanops` backs the source with the kernel. A module that is not running is `unhealthy`, with its lifecycle state in `message`. The `HealthState` enum is unchanged |
| `/v1/info` description says it answers `503` until `SetInfoProvider` is called | `cmd/titanops` calls it since PR 4b-3, so the real binary serves data. A gateway built without a provider still answers `503` |
| Pause and resume: a module id that is not in the registry is `404` | The standard says so. The legacy route accepted any id |
| `reason` in the optional body is validated and not stored | The audit entry has no field for it until F3.7 |
