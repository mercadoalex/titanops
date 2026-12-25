# Generated TypeScript /v1 client in the dashboard, and 410 Gone for legacy /api/overrides (v1)

The dashboard now calls only `/v1`, through a client table generated from `api/openapi/titanops-v1.yaml` by an in-repo Go tool (`tools/openapits`). A hand-written wrapper adds bearer token handling, Idempotency-Key, mandatory If-Match on approve, problem+json errors and a cooldown after 429/503. The only write path without If-Match, `POST /api/overrides`, now answers 410 Gone after authentication. The environment variable `TITANOPS_GATEWAY_LEGACY_OVERRIDES=enabled` restores it for rollback. The approval flow in the browser is sound. The change cannot merge as is, because three test fixtures trip the `secrets` CI job.

Watch for: (1) gitleaks reports 3 `generic-api-key` findings in the commit range, which fail the `secrets` job (confirmed). (2) A 503 `pagination_unavailable` or `not_ready` on any list call blocks approve/reject for the cooldown too (likely). (3) The jsdom tests do not cover a real browser, CSP enforcement or the built bundle (confirmed).

**Verdict**: NEEDS_CHANGES

## High-level view

The generator emits a typed operation table (method, path, parameter rules, required headers) for built legacy-free operations only, and fails on unknown OpenAPI keywords. A CI job regenerates and diffs it, so the spec and the client cannot drift silently. The wrapper trusts that table and refuses to send what the spec requires but the caller omitted, such as approve without an ETag.

The approval flow follows a review-then-confirm design. The ETag comes from the explanation the operator is looking at. Each confirmation gets one fresh key, and nothing is retried automatically. After 412, 428 or 409 the view reloads and the operator must confirm again. Incident approve/reject was removed, which fixes the old bug where incident ids were sent as action ids.

On the gateway, the legacy handler is swapped for a 410 problem+json handler behind the existing role check. It reads no body and touches no store or audit log. The rollback flag matches the exact string `enabled` and logs a startup warning. Remaining legacy GET aliases keep their sunset date.

Supply-chain changes are an allowlist addition (BlueOak-1.0.0), an expiring npm-audit exception for the vite dev-server advisory with a loopback-only mitigation, and a pinned test toolchain. They are documented with the rejected alternatives.

<details>
<summary>Issues (5)</summary>

1. **gitleaks failures** — Add per-file, exact-value allowlist entries to `.gitleaks.toml` for `TOKEN` in `dashboard/src/api/client.test.ts:66` and `ExplainView.test.tsx:12`, and for the example key at `docs/gateway-auth.md:177`. Alternatively change the values so they no longer match. Rewriting commits is not needed if the allowlist is used.
2. **Cooldown scope** — A 503 (including `pagination_unavailable`, a configuration state, or `not_ready`) starts a client-wide cooldown, 30 s by default and up to 300 s. During it approve, reject, pause and resume fail without a request. Scope the cooldown to 429, or to the failing operation or group.
3. **Stale ETag while reloading** — After a decision or a 412/428/409, `ExplainView` keeps the old `detail` and `etag` until the reload returns. Clear or disable the controls while `loading` is true. The gateway refuses a stale ETag, so the effect is a wasted confirmation, not a wrong decision.
4. **Dropped OllinAI deployment panel** — `ExplainView` no longer shows deployment metadata (service, commit, risk score). Confirm this loss is intended and state it in the commit or STATUS.
5. **CSP is build-only and unverified** — The meta CSP is never exercised by a test or a browser run, and `frame-ancestors` cannot be set through a meta tag. Add a build-output assertion (meta present, no inline script) and name the gap in the threat model.

</details>

<details>
<summary>Details</summary>

## Secret scanner failures in test fixtures

Running `gitleaks git --config .gitleaks.toml --log-opts=main..HEAD` reports 3 leaks (confirmed): `TOKEN = 'REDACTED'` in `client.test.ts` and `ExplainView.test.tsx`, and an example UUID Idempotency-Key (value redacted) in `docs/gateway-auth.md`. The repo's config deliberately demands a per-file plus exact-value allowlist entry, and earlier fixtures follow that pattern. None of these are real credentials, but the `secrets` job would fail on the PR, and the blocking CI check is the reason for the verdict.

## Approval flow in OverrideControls and the client

Approve is gated three times: the button is disabled unless the outcome is `pending` and an ETag is present, the wrapper throws a local `precondition_required` error when `ifMatch` is empty, and the gateway answers 428. A ref guards against a double click. The key is created at confirmation and never reused, and a test confirms that a double click sends one POST. One consequence: after a network error, the operator's next confirmation gets a new key, so idempotency does not cover that retry. The gateway's `state_conflict` check on decided actions is what prevents a double decision, which is acceptable.

The cooldown is module-level and shared by every call. It makes sense for 429, which is per client. For 503 it is too broad (likely): `pagination_unavailable` means no cursor key is configured, which is a stable condition, yet it blocks decisions on the action being reviewed for 30 s or the `Retry-After` value. Reads and writes should not share fate here.

After a decision, `ExplainView` does not clear the previous ETag. Between the reload request and its response the operator can click Approve again with the old ETag. The gateway rejects it, as intended. Disabling controls during `loading` would remove the confusing error.

The sessionStorage token remains readable by any script on the page, which is the reason the CSP matters.

## Content-Security-Policy through a vite plugin

The CSP is injected as a meta tag only in `vite build`. `style-src 'self'` is safe today (no `style=` attributes or `dangerouslySetInnerHTML` in components), but no test builds the bundle and checks it, so a future inline style would break the page silently in production only. Meta CSP cannot carry `frame-ancestors`; the gateway sets that header only on its own responses, not on the static dashboard host (possible gap, depends on how the dashboard is served).

## 410 Gone on /api/overrides and the rollback flag

The 410 handler sits inside `Protect(lr.Min, ...)`, so unauthenticated callers get 401 and under-privileged callers get 403, not 410. This path returns problem+json while other legacy routes keep plain-text errors. The comment on `RegisterRoutes` still says legacy routes keep plain-text errors, which is now out of date for this route. When the flag is enabled, the unguarded handler returns with only a log warning at startup.

The flag is read once in `NewGateway`, so changing it needs a restart. The `cmd/titanops/main.go` diff also includes unrelated gofmt reflow of the backend stubs and import order.

## Generator strictness and the supply-chain changes

The generator rejects unknown keywords, emits only built operations, and has a golden test plus `--check` in CI.

The vite critical advisory exception is time-limited (2027-03-22), names an owner and a mitigation, and `vite.config.ts` binds dev and preview to 127.0.0.1 with `strictPort`. The proxy change from `/api` to `/v1` is consistent. The exception covers a pre-existing failure on main, and it is recorded as such. The BlueOak-1.0.0 allowlist addition is justified by jsdom's nested lru-cache. npm install runs with `--ignore-scripts` in CI, which suits the large new test dependency tree (639 lock lines).

## Test meaningfulness

The 57 node:test cases exercise the real wrapper and components with a fake fetch, and assert on request method, headers, count of calls and rendered messages, so reverting If-Match, the key or the cooldown would fail them. They run in jsdom, so nothing covers a real browser, the built bundle or the CSP. The helm RBAC check was not run (helm absent; helm/ unchanged).

## Documentation status labels

STATUS, api-standard, gateway-auth, threat-model and the plan documents describe `/api/overrides` as 410 and the remaining aliases as sunsetting 2027-06-30. The CSP and dashboard approval rows should say "build-only meta CSP, jsdom-tested" so they do not read as browser-verified.

</details>

<details>
<summary>File map</summary>

Full diff: `git diff main...HEAD` in the `titanops` repository.

- `tools/openapits/*`, `scripts/gen-dashboard-client.sh`, `go.work`: generator, golden test, wrapper script
- `dashboard/src/api/generated/titanops-v1.ts`: generated operation table and types
- `dashboard/src/api/client.ts`, `client.test.ts`: /v1 wrapper and tests
- `dashboard/src/components/*`: migrated to /v1, OverrideControls moved into ExplainView, incident approve/reject removed
- `dashboard/src/types/index.ts`: deleted
- `dashboard/scripts/run-tests.mjs`, `src/test/*`, `package.json`, `package-lock.json`: test harness
- `dashboard/vite.config.ts`: loopback-only servers, /v1 proxy, build CSP
- `gateway/overrides.go`, `gateway.go`, `problem.go`: 410 handler, flag, `gone` code
- `gateway/*_test.go`: 410 and flag tests, adjusted existing tests
- `api/openapi/*`: `gone` code in Problem enum, decision notes
- `cmd/titanops/main.go`: startup warning, route log, gofmt noise
- `.github/*`: dashboard CI job, license allowlist, npm-audit exception, dependabot
- `docs/*`: status and standards updates

</details>

**Verdict**: NEEDS_CHANGES
