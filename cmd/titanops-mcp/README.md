# titanops-mcp

A read-only MCP server (stdio) for the TitanOps gateway. Every tool calls the gateway `/v1`
API over HTTPS (HTTP only on a loopback address) with a bearer token. Use a token of the
`viewer` role: the server needs no more, and the gateway then refuses any write even if a
bug tried one.

The server has seven tools and no tool that changes anything:

| Tool | Route |
|------|-------|
| `get_platform_info` | `GET /v1/info` |
| `get_module_health` | `GET /v1/modules/health` |
| `get_recent_incidents` | `GET /v1/incidents` |
| `list_actions` | `GET /v1/actions` |
| `explain_action` | `GET /v1/actions/{action_id}/explanation` |
| `get_audit_trail` | `GET /v1/audit-entries` |
| `get_deployment_risk` | `GET /v1/integrations/ollinai` (contract provisional, F2.5) |

Every result is one JSON envelope: `source`, `api`, `note`, `retrieved_at`, `data`,
`untrusted_fields` (JSON paths into the envelope, starting with `data.` or `meta.`, with
`~keys` for map keys and `meta.next_cursor` for the cursor), and `meta`. Every gateway string
in the result is covered. The text in `untrusted_fields` comes from monitored systems and may
be written by an attacker. The server removes control, bidi, zero-width, variation selector,
filler and tag characters, bounds every string, and caps a result at 64 KiB. It
cannot make the text safe to obey. Errors have `isError` set and a fixed message per kind.

## Configuration

Environment variables only. The token is never a flag, because a flag shows in `ps`.

| Variable | Meaning |
|----------|---------|
| `TITANOPS_MCP_BASE_URL` | Required. `https://host[:port]`, or `http://` for localhost, 127.0.0.0/8 or `::1`. No path, userinfo, query or fragment. |
| `TITANOPS_MCP_TOKEN_FILE` | Preferred. File with the token. On unix it must not be readable by group or others (mode 0600 or 0400). |
| `TITANOPS_MCP_TOKEN` | The token itself. It is visible in the process environment. Set only one of the two. |
| `TITANOPS_MCP_CA_FILE` | Extra CA bundle (PEM), added to the system roots. |
| `TITANOPS_MCP_TLS_SERVER_NAME` | Verify the certificate against this name, for a port-forward to localhost. |
| `TITANOPS_MCP_TIMEOUT` | Per request, default 10s, at most 60s. |
| `TITANOPS_MCP_MAX_RESPONSE_BYTES` | Default 1 MiB, at most 8 MiB. |
| `TITANOPS_MCP_MAX_PAGES` | Gateway pages followed per tool call, default 1, at most 5. |
| `TITANOPS_MCP_MAX_RETRIES` | Default 1, at most 3. Only GET, only on 429 or 503 with `Retry-After` of 5s or less. |
| `TITANOPS_MCP_CALL_TIMEOUT` | Whole tool call (all pages, retries and waits), default 30s, at most 5m. |

There is no switch that turns TLS verification off. `HTTP_PROXY` and `HTTPS_PROXY` are ignored.

`titanops-mcp --check` calls `GET /v1/info` once, prints `OK` or the error kind on stderr,
and exits 0 or 1. `titanops-mcp --version` prints the version.

## Tests

```sh
export GOTOOLCHAIN=go1.26.12
cd cmd/titanops-mcp
go vet ./... && go test -race -count=1 ./...
go test -run xxx -fuzz FuzzText -fuzztime 20s ./internal/sanitize
```

The integration tests import `gateway` and run the tools against the real gateway handlers.
Only test files import it: the binary does not link the gateway package.

## Mutation checks

`scripts/mutation-check-mcp.py` removes one guard at a time (redirect refusal, the loopback
rule for http, the sanitizer tables, the response size cap, the retry cap, the GET-only
method, token redaction, the output cap, strict arguments and others) and expects the tests
to fail. It takes a few minutes and is not part of CI.

```sh
GOTOOLCHAIN=go1.26.12 scripts/mutation-check-mcp.py                  # all mutants
scripts/mutation-check-mcp.py redirect-followed write-method-allowed # some
```

A `SURVIVED` line with a note is a layer that another layer backs up. Without a note it
means a guard has no test that needs it.
