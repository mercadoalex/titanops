# OpenAPI description of the gateway

[titanops-v1.yaml](titanops-v1.yaml) describes the **proposed `/v1` shape** of the gateway API (OpenAPI 3.1). The rules behind it are in
[docs/api-standard.md](../../docs/api-standard.md). Status: ⚪ proposal (F2.4a). The gateway serves no `/v1` route yet. It serves `/api/*`.

Each operation carries two extensions:

| Extension | Values |
|---|---|
| `x-status` | `built-legacy`: an equivalent route exists today under `/api/*` (🟡). `planned`: nothing equivalent exists (⚪) |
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

What the check does not do: it does not compare the file with the gateway code (F2.4b adds that), and it does not test examples.
