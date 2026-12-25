# Generated TypeScript /v1 client in the dashboard, and 410 Gone for legacy /api/overrides (v2)

The dashboard calls only `/v1` through a client table generated from `api/openapi/titanops-v1.yaml` by `tools/openapits`, wrapped by a hand-written layer (bearer token, Idempotency-Key, mandatory If-Match on approve, problem+json errors, 429 cooldown). `POST /api/overrides`, the only write path without If-Match, now answers 410 Gone after the role check, with `TITANOPS_GATEWAY_LEGACY_OVERRIDES=enabled` as a rollback switch. Commit 37e6ee4 and the rewritten gateway commit address all five v1 findings. I re-ran the dashboard `npm test` (59 pass), `typecheck` and `npm run build` (including the new dist check); all pass. The `gitleaks` binary is not available here, so the allowlist fix is verified by reading, not by running it.

Watch for: (1) the allowlist regex targets only the `match`, which is the pattern earlier entries use, so I expect it to work, but the coder's gitleaks run is the only evidence (likely). (2) When a reload fails after a decision, `ExplainView` re-enables the controls with the old ETag (confirmed, low). (3) The curl example added in `docs/gateway-auth.md` puts `$(uuidgen)` inside single quotes, so it sends the literal text (confirmed, doc only).

**Verdict**: APPROVED

## High-level view

The generator emits an operation table for built, non-legacy operations and fails on unknown OpenAPI keywords. CI regenerates it and diffs, so spec and client cannot drift. The wrapper refuses to send what the spec requires but the caller omitted.

Approval is review-then-confirm. The ETag comes from the explanation on screen, each confirmation gets one fresh Idempotency-Key, and nothing is retried. After 412, 428 or 409 the view reloads and the operator confirms again. Controls are now disabled for the whole reload, so the old ETag cannot be confirmed. The cooldown is 429-only, so a 503 on a list route no longer blocks decisions.

The gateway swaps the legacy handler for a 410 problem+json handler behind the existing role check. It reads no body and touches no store or audit log. The CSP is a build-time meta tag. `npm run build` now fails if it is missing or if `index.html` has inline script or style. It is not browser-tested and cannot carry `frame-ancestors`, and the docs say both.

The OllinAI deployment panel was dropped on purpose because the `/v1` ActionExplanation has no deployment metadata. STATUS and the commit message say so.

<details>
<summary>Issues (3)</summary>

1. **Stale ETag after a failed reload** (confirmed, low) — In `ExplainView`, a failed reload sets `loading` false and keeps the old `detail` and `etag`, so the controls come back enabled. The gateway refuses the stale ETag, so the cost is one wasted confirmation. Optionally clear `etag` in the catch branch.
2. **curl example does not expand** (confirmed, doc only) — `docs/gateway-auth.md` uses `-H 'Idempotency-Key: $(uuidgen)'`. Use double quotes.
3. **Gitleaks fix unverified here** (possible) — Run `gitleaks git --config .gitleaks.toml --log-opts=main..HEAD` in CI or locally. The coder reports no leaks.

</details>

<details>
<summary>Details</summary>

## v1 findings: verification

The two test-token allowlist entries in `.gitleaks.toml` are per file and exact value, the same shape as the existing `sk_live_REDACTED` entry. The doc example key is replaced with a shell expansion, which removes the third finding. This introduced the quoting slip in Issue 2.

The cooldown code now has one status (429) and one default (1 s). The `case 503` left in the message table is the user text for a 503 response and does not start a cooldown. The jsdom test for disabled controls holds the reload GET open and asserts all four buttons are disabled and then re-enabled, so reverting `disabled={loading}` fails it.

`check-dist.mjs` checks the CSP meta (default, script, style, object sources), rejects `unsafe-inline` and `unsafe-eval`, and rejects inline script, style, `style=` and `on*=` in `dist/index.html`. It is regex-based, which is enough for the Vite output it guards. It runs at the end of `npm run build`, and CI's dashboard job runs that build, so it is enforced.

## Reload failure leaves the old ETag

`loading` only covers the in-flight window. If the reload fails (network error, 5xx), the catch branch sets an error but keeps `detail` and `etag`, and `loading` returns to false. The operator can start a new confirmation with the stale ETag. The gateway answers 412, so no wrong decision happens. It is a UX loop, not a safety gap.

## 410 on /api/overrides

Unchanged from v1 and still sound: 401/403 take precedence over 410, no body is read, no store or audit write happens. The `RegisterRoutes` comment now mentions the exception. The rollback flag matches only `enabled` and the legacy handler keeps its lack of If-Match, which STATUS states.

## Regression check

The unrelated working-tree changes (deleted PNGs, mode-only script changes) are not part of the branch diff. The `cmd/titanops/main.go` diff still contains some gofmt reflow bundled with the change. No new concerns in the generator, wrapper or CI job beyond v1.

</details>

<details>
<summary>File map</summary>

Full diff: `git diff main...HEAD` in the `titanops` repository.

- `tools/openapits/*`, `scripts/gen-dashboard-client.sh`, `go.work`: generator, golden test, wrapper script
- `dashboard/src/api/*`: generated table, wrapper, tests
- `dashboard/src/components/*`: migrated to the client, OverrideControls disabled while reloading
- `dashboard/scripts/*`, `vite.config.ts`, `package.json`: test runner, CSP plugin, dist check
- `gateway/*`: 410 handler, rollback flag, `gone` problem code, tests
- `.gitleaks.toml`, `.github/*`: fixture allowlist, dashboard CI job, license and audit exceptions
- `docs/*`, `api/openapi/*`: status, threat model, API standard, gateway auth

</details>
