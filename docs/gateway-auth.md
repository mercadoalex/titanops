# Gateway Authentication

The platform's HTTP API (`/api/*`) requires a bearer token. Only `/healthz` is public, and it reveals nothing.

## Behavior

| Situation | Result |
|---|---|
| No token configuration at startup | The platform **refuses to start** with an error that names the settings. It never comes up open by accident. |
| Request without a valid token | `401` with `WWW-Authenticate: Bearer` |
| Valid token, role too low | `403` |
| Token in a URL query string | Not accepted. Only the `Authorization` header counts. |

Roles:

| Role | Allowed |
|---|---|
| `viewer` | All `GET` routes: health, actions, correlations, audit, explain, OllinAI, `/api/info`, `/api/modules/health` |
| `operator` | Everything a viewer can, plus `POST /api/overrides` (approve, reject, pause, resume) |

The audit trail records the **token's identity**. A client-supplied `operator_id` is never trusted: it may be left out, and if it is sent it must match the token's identity or the request is rejected with `400`.

## Create tokens

A token is a long random string. The gateway stores only its SHA-256, so a leaked configuration file does not reveal a usable token.

```bash
# Generate a token (keep it secret) and its hash
TOKEN=$(python3 -c 'import secrets; print(secrets.token_hex(32))')
HASH=$(printf %s "$TOKEN" | sha256sum | cut -d' ' -f1)      # macOS: shasum -a 256
echo "token: $TOKEN"
echo "sha256: $HASH"
```

Configuration file (a JSON list):

```json
[
  { "id": "alice", "role": "operator", "sha256": "<hex>" },
  { "id": "grafana-readonly", "role": "viewer", "sha256": "<hex>" }
]
```

`id` is the name that appears in the audit trail (letters, digits, `.`, `_`, `@`, `-`, up to 64). Ids must be unique. Use one token per person or system, so the audit trail says who acted and a single token can be revoked.

## Configure

| Variable | Meaning |
|---|---|
| `TITANOPS_GATEWAY_TOKENS_FILE` | Path to the JSON file. Preferred: mount it from a Kubernetes Secret. |
| `TITANOPS_GATEWAY_TOKENS` | The same JSON inline. Takes effect only if no file is set. |
| `TITANOPS_GATEWAY_AUTH=disabled` | Turns authentication off. Accepted **only** when `TITANOPS_HTTP_ADDR` is a loopback address such as `127.0.0.1:8080`. Every request is then treated as operator `anonymous-dev`, and a warning is logged. |

Local development:

```bash
TITANOPS_MODE=mock TITANOPS_GATEWAY_AUTH=disabled TITANOPS_HTTP_ADDR=127.0.0.1:8080 go run ./cmd/titanops
```

### Kubernetes

```bash
kubectl create secret generic titanops-gateway-tokens \
  --from-file=tokens.json=./tokens.json
helm install titanops ./helm/titanops --set gateway.auth.existingSecret=titanops-gateway-tokens
```

The chart mounts the Secret read-only and sets `TITANOPS_GATEWAY_TOKENS_FILE`. Without `gateway.auth.existingSecret` the gateway pod will not start, and the install notes say so.

## Dashboard

The dashboard shows a sign-in screen and asks for a token. It checks the token against the gateway before keeping it, and stores it in `sessionStorage` (cleared when the tab closes, not shared between tabs). A `401` signs the user out. "Sign out" clears the token.

## Calling the API

```bash
curl -H "Authorization: Bearer $TOKEN" https://titanops.example.com/api/health
curl -X POST -H "Authorization: Bearer $TOKEN" -d '{"operation":"pause","module_id":"earthworm"}' \
     https://titanops.example.com/api/overrides
```

## Limits to know about

- **Use TLS.** The gateway serves plain HTTP. Terminate TLS at an ingress or service mesh, or tokens cross the network in clear text.
- Tokens are static. There is no expiry, and changing the file needs a restart (no hot reload). Rotate by issuing a new token, updating the Secret and restarting.
- No per-client rate limiting or lockout. Tokens are 256-bit random values, so guessing is not practical, but do not use short or human-chosen tokens.
- No OIDC/SSO and no per-action approval policy yet. The operator role can approve or reject any action.
- The dashboard's `sessionStorage` token can be read by script running in the page, so keep third-party scripts out of the dashboard.
- Gateway state (actions, audit) is in memory and not persisted. The audit trail resets on restart.
- The module ingestion paths (agents sending events to the platform) are not covered by this change.
