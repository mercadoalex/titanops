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

Over the limit the gateway answers `429` with `Retry-After`. Once an IP exhausts its failed-attempt budget it gets 429 even with a valid token until the bucket refills. Behind a NAT or proxy many users share one IP. Unless `TITANOPS_GATEWAY_TRUSTED_PROXIES` lists the proxy, they are all counted as the proxy's address. `X-Forwarded-For` is ignored by default; when the peer is a trusted proxy the right-most address that is not itself a trusted proxy is used. `/healthz` is not limited. Limits are per replica and reset on restart.

## Dashboard

The dashboard shows a sign-in screen and asks for a token. It checks the token against the gateway before keeping it, and stores it in `sessionStorage` (cleared when the tab closes, not shared between tabs). A `401` signs the user out. "Sign out" clears the token.

## Calling the API

```bash
curl -H "Authorization: Bearer $TOKEN" https://titanops.example.com/api/health
curl -X POST -H "Authorization: Bearer $TOKEN" -d '{"operation":"pause","module_id":"earthworm"}' \
     https://titanops.example.com/api/overrides
```

## Limits to know about

- **Use TLS.** Without a certificate the gateway serves plain HTTP and logs a warning on any non-loopback address. See [TLS, rate limiting and logging](#tls-rate-limiting-and-failed-login-logging).
- Tokens are static. There is no expiry, and changing the file needs a restart (no hot reload). Rotate by issuing a new token, updating the Secret and restarting.
- Rate limits are per gateway replica and in memory (see below). Tokens are 256-bit random values, so guessing is not practical, but do not use short or human-chosen tokens.
- No OIDC/SSO and no per-action approval policy yet. The operator role can approve or reject any action.
- The dashboard's `sessionStorage` token can be read by script running in the page, so keep third-party scripts out of the dashboard.
- Gateway state (actions, audit) is in memory and not persisted. The audit trail resets on restart.
- The module ingestion paths (agents sending events to the platform) are not covered by this change.
