# Gateway Authentication

The platform's HTTP API requires a bearer token: the `/v1` routes and the legacy `/api/*` aliases (deprecated, sunset 2027-06-30). Only the probes are public, and they reveal nothing: `/livez` and `/readyz` (🟡 built in F3.4), and `/healthz`, a deprecated alias of `/livez` kept for one release. `/readyz` answers `503` until the process finished starting and during shutdown.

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
| `operator` | Everything a viewer can, plus the `/v1` decision routes (approve, reject, pause, resume). Approve and reject work only on a `pending` action (`409` otherwise). Producers must emit `pending` for actions awaiting a human (F4). Since F2.4c the legacy `POST /api/overrides` answers `410 Gone` (🟡 unit tested). `TITANOPS_GATEWAY_LEGACY_OVERRIDES=enabled` re-enables it for rollback only: it has no `If-Match` and its audit entries are marked legacy |

### Scopes (`/v1` routes)

The `/v1` routes are authorized per **scope** ([api-standard §9](api-standard.md#9-authorization-scopes), decision A16, provisional). A token still
carries one role. The gateway maps the role to scopes with a fixed table (`gateway/scopes.go`, `ScopesFor`), and each route lists the one scope it needs.

| Scope | Route | `viewer` | `operator` |
|---|---|---|---|
| `health:read` | `GET /v1/info`, `GET /v1/modules/health` | yes | yes |
| `incidents:read` | `GET /v1/incidents` | yes | yes |
| `actions:read` | `GET /v1/actions`, `GET /v1/actions/{action_id}/explanation` | yes | yes |
| `audit:read` | `GET /v1/audit-entries` | yes | yes |
| `integrations:read` | `GET /v1/integrations/ollinai` | yes | yes |
| `events:read` | `GET /v1/events` (planned, `501`) | yes | yes |
| `modules:pause` | `POST /v1/modules/{module_id}/pause` | no | yes |
| `modules:resume` | `POST /v1/modules/{module_id}/resume` | no | yes |
| `actions:approve` | `POST /v1/actions/{action_id}/approve` | no | yes |
| `actions:reject` | `POST /v1/actions/{action_id}/reject` | no | yes |
| `actions:propose` | `POST /v1/actions` (planned, F4) | no | no |
| `actions:undo` | `POST /v1/actions/{action_id}/undo` (planned, F4) | no | no |

A planned route needs a valid token and no scope (it serves nothing). No scope executes an action, there is no wildcard and no admin scope.
A valid token without the scope gets `403` with the problem code `insufficient_scope` and `required_scope` naming the scope. The legacy routes keep their
role check (the `/v1` decision routes and the legacy `/api/overrides` need `operator`, the rest `viewer`), which is the same decision as the table.

Scopes are fixed per role. A token cannot carry its own scopes yet. `NewAuthenticator` rejects a role table in which one role holds both `actions:propose` and
`actions:approve` (separation of duties, api-standard §9). Today that cannot happen with the shipped table, so the check only protects a future edit or per-token scopes.

A write that an authenticated caller makes without the scope also writes an audit entry with `outcome: denied`, the token id, the request id and the missing scope in
the reasoning (never the token). Unauthenticated and rate limited calls add no entry. See api-standard §15.

### Responses on `/v1`

Errors are `application/problem+json` ([api-standard §5](api-standard.md#5-error-model)): `401` (`unauthenticated`, with `WWW-Authenticate`), `403`, `429` (`rate_limited`,
with `Retry-After`) and `503` (`auth_not_configured`, when no authenticator is set). The detail text is fixed and never echoes the token or other input.
Every response carries `X-Request-Id` (a new UUID v7), `Cache-Control: no-store`, `X-Content-Type-Options`, `X-Frame-Options`, `Content-Security-Policy`,
`Referrer-Policy` and, when the gateway serves TLS or `TITANOPS_GATEWAY_BEHIND_TLS_PROXY=true`, `Strict-Transport-Security`. There is no CORS: no `Access-Control-*` header
is sent and `OPTIONS` answers `405` before authentication. Request bodies are limited to 16 KiB (`413`), must be `application/json` (`415`) and are parsed strictly
(unknown fields and trailing data are `400`). The URI is limited to 4 KiB (`414`). The rate limits and the failed-authentication limits apply to `/v1` as they do to `/api/*`.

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
| `TITANOPS_GATEWAY_CURSOR_KEY` | HMAC key that signs pagination cursors, at least 32 bytes (`openssl rand -hex 32`), the same on every replica. The check is a sanity check against obviously weak keys, not proof of entropy. A weak key (one repeated byte, a repeating pattern of 4 bytes or less, a placeholder such as `changeme`, fewer than 16 distinct byte values, under 2.5 bits of Shannon entropy per byte) is refused like a missing one. Without a usable key, `GET /v1/incidents`, `/v1/actions` and `/v1/audit-entries` answer `503 pagination_unavailable` (fail closed, the gateway still starts) and the gateway logs an `ERROR` at start that says unset, too short or too weak, without echoing the key. Rotating it makes open cursors answer `400 invalid_cursor`. |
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

For pagination, create a second Secret and pass it too:

```bash
kubectl create secret generic titanops-gateway-cursor --from-literal=cursor-key="$(openssl rand -hex 32)"
helm upgrade titanops ./helm/titanops --set gateway.auth.existingSecret=titanops-gateway-tokens \
  --set gateway.cursorKey.existingSecret=titanops-gateway-cursor
```

The chart sets `TITANOPS_GATEWAY_CURSOR_KEY` from that Secret (`secretKeyRef`, not optional: the pod does not start if the Secret or key is missing). Without
`gateway.cursorKey.existingSecret` the pod starts, the paginated routes answer `503`, and the install notes say so.

The chart mounts the Secret read-only and sets `TITANOPS_GATEWAY_TOKENS_FILE`. Without `gateway.auth.existingSecret` the gateway pod will not start, and the install notes say so.

## TLS, rate limiting and failed-login logging

| Item | Status |
|---|---|
| Optional TLS on the listener, minimum TLS 1.2 (1.3 selectable), tested with a real TLS handshake | 🟡 Built |
| Optional mTLS (client certificates verified against a CA bundle) | 🟡 Built, unit tests only, not tried against a real client in a cluster |
| Warning at startup when serving plain HTTP on a non-loopback address | 🟡 Built |
| Log of failed authentication (401, 403) with client IP and identity | 🟡 Built |
| Token-bucket limits per client IP, per identity, and for failed attempts per IP, with 429 and `Retry-After` | 🟡 Built |
| Helm values for the TLS Secret and the limits | 🟡 Built: rendered with `helm template` and linted, not installed in a cluster |
| Certificate reload without restart, shared limits across replicas | ⚪ Not built |

### TLS

| Variable | Meaning |
|---|---|
| `TITANOPS_GATEWAY_TLS_CERT_FILE`, `TITANOPS_GATEWAY_TLS_KEY_FILE` | PEM certificate chain and key. Set both or neither. With both, the gateway serves HTTPS. |
| `TITANOPS_GATEWAY_TLS_MIN_VERSION` | `1.2` (default) or `1.3`. |
| `TITANOPS_GATEWAY_TLS_CLIENT_CA_FILE` | CA bundle. When set, every client must present a certificate signed by it (mTLS). |
| `TITANOPS_GATEWAY_BEHIND_TLS_PROXY=true` | States that an ingress or mesh terminates TLS. Silences the plain HTTP warning. |

Certificates are read at start. Restart the pods after a renewal. In Helm set `gateway.tls.existingSecret` to a `kubernetes.io/tls` Secret (for example from cert-manager). With `gateway.tls.clientCAKey` the probes become TCP checks because kubelet cannot present a client certificate.

### Failed login log

Each failure writes one line, for example:

```
auth: failed ip=203.0.113.9 claimed_identity=unknown status=401 method=GET path="/api/health"
auth: forbidden ip=198.51.100.2 identity=viewer-vic status=403 role=viewer required=operator method=POST path="/api/overrides"
```

The token is never logged. For a 401 the caller has no verified identity, so `claimed_identity` is whatever it sends in the `X-Titanops-Identity` header (only if it matches the identity pattern, else `unknown`). Treat it as a hint, not as proof. For a 403 the identity comes from the verified token.

### Rate limits

All are token buckets; `0` disables a limit. Defaults are safe for a dashboard polling every few seconds.

| Variable | Default | Applies to |
|---|---|---|
| `TITANOPS_GATEWAY_RATE_IP_RPS` / `_BURST` | 20 / 40 | all requests per client IP |
| `TITANOPS_GATEWAY_RATE_IDENTITY_RPS` / `_BURST` | 10 / 20 | authenticated requests per identity |
| `TITANOPS_GATEWAY_RATE_FAIL_PER_MIN` / `_FAIL_BURST` | 5 / 5 | failed authentication per client IP |
| `TITANOPS_GATEWAY_RATE_MAX_KEYS` | 10000 | entries per limiter. The least recently used key is evicted. |
| `TITANOPS_GATEWAY_TRUSTED_PROXIES` | empty | CIDRs whose `X-Forwarded-For` is trusted |

Over the limit the gateway answers `429` with `Retry-After`. Every authenticated `/v1` response also carries `RateLimit-Limit` (the identity burst), `RateLimit-Remaining` and `RateLimit-Reset` (seconds until the bucket is full), when the identity limit is on. The names come from an IETF draft and may change. The legacy `/api/*` routes do not send them. Once an IP exhausts its failed-attempt budget it gets 429 even with a valid token until the bucket refills. Behind a NAT or proxy many users share one IP. Unless `TITANOPS_GATEWAY_TRUSTED_PROXIES` lists the proxy, they are all counted as the proxy's address. `X-Forwarded-For` is ignored by default; when the peer is a trusted proxy the right-most address that is not itself a trusted proxy is used. `/healthz` is not limited. Limits are per replica and reset on restart.

## Dashboard

The dashboard shows a sign-in screen and asks for a token. It checks the token against the gateway before keeping it, and stores it in `sessionStorage` (cleared when the tab closes, not shared between tabs). A `401` signs the user out. "Sign out" clears the token.

## Calling the API

```bash
curl -H "Authorization: Bearer $TOKEN" https://titanops.example.com/v1/modules/health
curl -X POST -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: $(uuidgen)" \
     https://titanops.example.com/v1/modules/earthworm/pause
```

## Limits to know about

- **Use TLS.** Without a certificate the gateway serves plain HTTP and logs a warning on any non-loopback address. See [TLS, rate limiting and logging](#tls-rate-limiting-and-failed-login-logging).
- Tokens are static. There is no expiry, and changing the file needs a restart (no hot reload). Rotate by issuing a new token, updating the Secret and restarting.
- Rate limits are per gateway replica and in memory (see below). Tokens are 256-bit random values, so guessing is not practical, but do not use short or human-chosen tokens.
- No OIDC/SSO and no per-action approval policy yet. The operator role can approve or reject any action.
- The dashboard's `sessionStorage` token can be read by script running in the page, so keep third-party scripts out of the dashboard.
- Idempotency keys (state-changing `/v1` POST routes) are kept in gateway memory for 24 hours, at most 10000 of them and at most 1000 per identity (a caller over its quota loses its own oldest finished key, or gets `429` when all its keys are running; it cannot evict another identity's keys). A replay carries `Idempotent-Replayed: true`, its own `X-Request-Id` and `X-Original-Request-Id`. They are lost on restart and not shared between replicas, so a retry that lands on another replica runs again. Until the durable store (F3.6), do not rely on them across restarts.
- Gateway state (actions, audit) is in memory and not persisted. The audit trail resets on restart. The trail is capped at 100000 entries: denied entries are evicted first (at most a quarter of the slots), the rest oldest first, and the eviction is shown by `X-Audit-Evicted-Total` and an `audit_evicted` marker entry on `/v1/audit-entries`. A rate limit set to `0` is no limit, so the cap is the bound on memory. The persistent hash-chained audit store is F3.6 and F3.7 (⚪).
- The module ingestion paths (agents sending events to the platform) are not covered by this change.
