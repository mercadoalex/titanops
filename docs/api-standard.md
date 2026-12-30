# TitanOps API standard

Status: **provisional**. Written for F2.4a ([f2-contract-plan](f2-contract-plan.md), PR 4a). On 2026-12-10 the owner accepted the proposals as
provisional, so F2.4b implements them as written. They are **not Decided**: decisions A14 to A16 read "Proposed (provisional, owner accepted as
provisional 2026-12-10)" in [decisions.md](decisions.md). The machine-readable
description is [api/openapi/titanops-v1.yaml](../api/openapi/titanops-v1.yaml). The gateway implements the standard in F2.4b and
the dashboard uses a generated TypeScript client since F2.4c (🟡 built, not run in a browser).

Labels (same legend as [STATUS.md](STATUS.md)): 🟢 measured, 🟡 built (code and tests exist), ⚪ planned. Each rule also carries a
decision state: **Decided** (the owner chose it, with the source), **Agreed in principle** (direction chosen, details open) or
**Proposed** (written here, not chosen). Proposed rules are in [decisions.md](decisions.md) as A14 to A16.

**What F2.4b PR 4b-1 built (🟡, unit tests only, not run on a cluster):** every `built-legacy` route under `/v1` (list in
[section 13](#13-compatibility-with-todays-routes)), `problem+json` errors with `urn:titanops:problem:*` types, per-route scopes
(`403 insufficient_scope`), the `{items}` envelope, `413`, `414`, `415`, strict JSON request bodies, security headers, no CORS, deprecation
headers on the legacy `/api/*` aliases, and an OpenAPI conformance test that runs in CI (`gateway/openapi_conformance_test.go`). Planned routes
answer `501` (`not_implemented`).

**What F2.4b PR 4b-2 built (🟡, unit tests only, not run on a cluster):** cursor pagination on the three collections that exist (incidents, actions, audit
entries) with the HMAC-signed, filter-bound, 24 hour cursor of [section 6](#6-pagination-filtering-sorting) (`gateway/cursor.go`), `Idempotency-Key` required on
approve, reject, pause and resume with an in-memory store (`gateway/idempotency.go`), and `ETag`, `If-None-Match` and `If-Match` (`gateway/etag.go`).
Details that the standard leaves open, as built:

- The cursor key comes from `TITANOPS_GATEWAY_CURSOR_KEY` (at least 32 bytes). Without a valid key the three paginated routes answer
  `503 pagination_unavailable` with `Retry-After`. They do not serve an unpaged list. A weak key is treated like a missing one (🟢 tested, in memory):
  `ValidateCursorKey` is a sanity check against obviously weak keys. It is not proof of entropy: a readable key such as `abcdefghijklmnopqrstuvwxyz012345` passes. It refuses
  a single repeated byte, a repeating pattern of 4 bytes or less, a placeholder repeated (`changeme`, `password`, `secret`, `example`,
  `test`, `1234`, `qwerty` and similar, case-insensitive), fewer than 16 distinct byte values and a Shannon entropy under 2.5 bits per byte (for a hex key the decoded
  bytes are measured too). Random 32 byte keys in raw, hex and base64 form always pass (rapid and 100000 `crypto/rand` draws). The gateway still
  starts (fail closed, not fatal) and `cmd/titanops` logs an `ERROR` that says whether the key is unset, too short or too weak. The log never contains the key.
  A key from `openssl rand -hex 32` or `crypto/rand` always passes.
- An `ETag` is served where a single action is read today: `GET /v1/actions/{action_id}/explanation` (the `getAction` route is still planned) and the
  approve and reject responses. The tag is a hash of the `/v1` action, so any visible change changes it. Approve requires `If-Match` (`428`), reject accepts it.
  A mismatch is `412`. Comparison is strong: `*` and weak tags never match. The check and the change run under one lock (in the override store, shared with the
  legacy route), so two operators holding the same tag cannot both win.
- Approve and reject follow a state machine (🟢 tested, in memory): only an action whose outcome is `pending` can be decided (`success` on approve, `rejected` on
  reject). Every other outcome (`success`, `failed`, `rejected`, anything else) is final. A decision on such an action is `409 state_conflict` and changes
  nothing, not even when reject is sent without `If-Match`. The change is an atomic compare-and-set in the action store and the audit entry is written only after it
  succeeds. Exactly one of two racing decisions wins. The state lives in memory: a restart loses it until the persistent, hash-chained store (F3.6, F3.7). Modules have no single-resource `GET`, so pause and resume carry no ETag. Undo is planned.
- The idempotency key is stored per identity. The request fingerprint covers the route, the path, the query, `If-Match`, `Content-Type` and the body, so a key
  reused on another route or with another body is `409 idempotency_key_reuse`. Because `If-Match` is in the fingerprint and a `4xx` is stored, a `428` or `412`
  under a key is replayed for that exact request, and the client uses a new key after fixing the request.
- Capacity is bounded per identity and overall (🟢 tested, in memory). One identity holds at most 1000 keys. At that quota the identity's own oldest finished key is
  evicted (its replay protection ends early and no other identity is affected). If all of its keys are still running the call is `429 rate_limited` with
  `Retry-After: 1`. The store holds at most 10000 keys. When it is full, expired keys go first, then the oldest finished key of the identity that holds the most keys
  (only if that identity holds more keys than the caller, or is the caller). If nothing can be evicted the gateway answers `503 not_ready`. Evictions and quota
  rejections are counted inside the gateway (not exported as a metric yet, ⚪). The store keeps no response above 64 KiB. All of this is in gateway memory: lost on
  restart, not shared across replicas (⚪ durable store in F3.6).
- A replay is a new request. Its `X-Request-Id`, and the `request_id` member of a stored `application/problem+json` body, are the replay's own ids. The
  `X-Original-Request-Id` header carries the id of the first response. Other bodies are replayed byte for byte (🟢 tested).
- Unchanged: the legacy `/api/*` routes have no pagination, no idempotency key and no ETag.

**What F2.4b PR 4b-3 built (🟡, unit tests only, not run on a cluster):** the audit of denied writes ([section 15](#15-audit-fields)), the `RateLimit-*`
headers ([section 10](#10-rate-limiting)), the configuration-time separation-of-duties check ([section 9](#9-authorization-scopes)), a per-route scope matrix test
over the spec's `x-required-scopes` with mutation tests of the guard, and `GET /v1/info` data from `cmd/titanops` (`SetInfoProvider`).

**Not built (⚪):** OIDC, scopes carried by a token, the events store, actions and approvals (F4), ingest (F3), single-resource `GET` for incidents and actions,
the OllinAI contract repair (F2.5), a durable audit trail
(F3.6, F3.7), and the audit fields `id`, `identity_kind`, `scope_used`, `idempotency_key_hash`, `source_ip`, `trigger_event_id`, `prev_hash`, `hash`.
`/v1/modules/health` reads a `ModuleHealthSource` that `cmd/titanops` backs with the kernel (F3.3, 🟡). A module that is not running is `unhealthy` with its lifecycle state in `message`. Without a source the route answers `503 not_ready`.
In a table below, a row without a state describes the target and is ⚪ unless it says 🟡.

## 1. Scope and principles

| Principle | Source |
|---|---|
| Contract first: this document and the OpenAPI file come before the gateway change | Decided ([A5](decisions.md), [f2-contract-plan](f2-contract-plan.md)) |
| `/v1`, `application/problem+json`, cursor pagination, `Idempotency-Key`, OpenAPI as the source | Agreed in principle ([A8](decisions.md), [plan F2](plan-security-wiring-apis.md)) |
| An event is observed data, never a command. Its fields are untrusted input | Decided ([ADR 0004](adr/0004-core-topology.md), [A4](decisions.md)) |
| Secure by default: authenticated, least privilege, no cross-origin access, no internals in errors | [threat-model B2](threat-model.md#4-b2-callers-to-the-api) |

The standard covers the **gateway HTTP API** (callers: dashboard, operators, scripts, later AI agents through an MCP server). It does
not cover the agent-to-core channel (gRPC with mTLS, F3.8, [agent-channel](agent-channel.md)) or module-local endpoints.

## 2. Versioning and deprecation

| Rule | Detail | State |
|---|---|---|
| Version in the path: `/v1/...` | One major version at a time in the path. A breaking change creates `/v2` | Agreed in principle |
| Additive changes are not breaking | New optional fields, new routes, new enum values **only where the schema says the enum is open** (see below) | Proposed |
| Breaking changes | Removing or renaming a field, changing a type or meaning, tightening validation, adding a required request field, removing an enum value | Proposed |
| Clients ignore unknown response fields | Servers reject unknown **request** fields (`DisallowUnknownFields`, `400`) | Agreed in principle (request side), Proposed (client rule) |
| Open vs closed enums | Response enums that may grow are marked `x-open-enum: true` in the OpenAPI file. Clients treat unknown values as "other". Request enums are always closed | Proposed |
| Deprecation signals | A deprecated route or field answers with `Deprecation: true` and `Sunset: <HTTP date>` ([RFC 8594](https://www.rfc-editor.org/rfc/rfc8594)), and a `Link: <url>; rel="successor-version"`. OpenAPI marks it `deprecated: true` | Proposed |
| Minimum notice | A deprecated route stays for at least **one tagged release** and at least **90 days** after the release that announces it. Pre-1.0 (`VERSIONING.md` stays on `v0.x`) the 90 days may be shortened by an explicit note in the release notes | Proposed. The numbers are starting values |
| Legacy `/api/*` | Kept for one release after `/v1` ships, then removed ([f2-contract-plan](f2-contract-plan.md) 4b). It carries the deprecation headers from the first `/v1` release. 4b-1 sets `Deprecation: true`, `Sunset: Wed, 30 Jun 2027 00:00:00 GMT` and `Link: <successor>; rel="successor-version"` on every legacy route. The date is about 6.5 months after 2026-12-10: it meets the 90 day minimum and leaves one tagged release and the dashboard switch (F2.4c, done) in between. Bodies and plain text errors of the legacy routes are unchanged | Decided in the plan. 🟡 headers built, removal ⚪ |
| OpenAPI is the source | The file is edited first. The Go handlers and the TypeScript client follow it. A conformance test in the gateway module (`openapi_conformance_test.go`, run by `go test` in CI build-and-test) checks that the gateway matches the file | Agreed in principle. 🟡 test built (4b-1), client ⚪ |

Unauthenticated operational routes (`/livez`, `/readyz`) are **not versioned**. They are for probes and their body is fixed. 🟡 Built in F3.4 (not run in a cluster): `/livez` answers `200 ok` while the process runs. `/readyz` answers `503 not_ready` (`problem+json`, fixed text, no component names) until the process finished starting, and again as soon as a shutdown begins, then `200 ok`. Neither route needs a token or consumes a rate limit bucket.

## 3. Resource naming

| Rule | Example |
|---|---|
| Plural nouns, lower-case, `kebab-case` for multi-word segments | `/v1/audit-entries`, `/v1/incidents` |
| Identifier in the path, never in a query string, never a name that can contain `/` | `/v1/incidents/{incident_id}` |
| Collections are read with `GET`. Items by `GET` on the id | |
| A state change that is not a field edit is a `POST` to a verb sub-resource | `POST /v1/actions/{action_id}/approve` |
| JSON field names are `snake_case` (what the gateway emits today) | `detected_at`, `action_type` |
| Module ids are names from the module registry (`events.DefaultModules`), validated | `earthworm` |
| No trailing slash. A path that ends in `/` is `404`, not a redirect | |
| Query parameter names are `snake_case` | `page_size`, `detected_after` |

The verb sub-resource style (`/approve`) is **Proposed**. The alternative, a single `POST /overrides` with an `operation` field (today),
mixes four permissions into one route and makes per-route scopes impossible ([section 9](#9-authorization-scopes)).

## 4. Requests and responses

### Content

- Requests and responses are JSON (`application/json; charset=utf-8`). A request with a body and another `Content-Type` gets `415`.
- Request bodies are limited and parsed strictly: unknown fields are rejected, trailing data is rejected, strings are valid UTF-8.
  Limit in [section 11](#11-limits).
- Clients send `Accept: application/json`. The only other representation is `application/cloudevents+json` on event routes
  ([section 12](#12-events-and-incidents)).

### Envelope

| Kind | Shape | State |
|---|---|---|
| Single resource | The resource object, no wrapper | Proposed |
| Collection | `{ "items": [ ... ], "next_cursor": "..." }`. `next_cursor` is absent on the last page | Proposed |
| Empty result | `200` with `"items": []`, never `null` and never `404` (the gateway already returns `[]` instead of `null`) | Proposed (🟡 for the empty array) |
| Action result | The updated resource, or `202` with a resource to poll if the work is asynchronous | Proposed |
| No content | `204` for deletes and for idempotent no-ops with nothing to return | Proposed |

A collection is an object, not a bare array, so a field can be added later without breaking clients. This is the main shape change from
today's bare arrays.

### Timestamps

All timestamps are [RFC 3339](https://www.rfc-editor.org/rfc/rfc3339) in **UTC with a `Z` suffix** and up to nanosecond precision, for
example `2026-12-10T14:03:22.514Z`. Query parameters use the same format. A value with an offset is accepted and normalized to UTC.
Durations are an integer number of seconds in a field whose name ends in `_seconds`. Today the gateway parses `since` as RFC 3339 and
`window` as a Go duration (`60m`). `/v1` replaces `window` with `detected_after` ([compatibility](#13-compatibility-with-todays-routes)).

Today's `OllinAIResponse` timestamps are strings and `time.Time` elsewhere. In `/v1` all are RFC 3339 strings with `format: date-time`.

### Identifiers

| Rule | State |
|---|---|
| Resource ids that the platform creates (incidents, actions, approvals, audit entries, events) are **UUID v7**, lower-case, canonical text form | Proposed (A6 in [decisions.md](decisions.md): "UUID v7" is proposed). Partly built (🟡): incident ids are UUID v7 since F2.2 (`inc-<UnixNano>` is gone). Action, approval and audit ids are not: action ids are whatever the caller stores |
| Event ids accept UUID v4 or v7 until all emitters migrate (`shared/titanops-events` v1) | 🟡 Built ([f2-contract-plan](f2-contract-plan.md)) |
| Ids are opaque to clients. Order is not guaranteed by the id, even though v7 sorts by creation time | Proposed |
| Ids from the path are validated against the format before any lookup. A malformed id is `400` (`invalid_id`), an unknown well-formed id is `404` | Proposed |
| Module ids and operator identities use their own patterns (module registry, `[A-Za-z0-9._@-]{1,64}` for identities) | 🟡 Built for identities (`gateway/auth.go`) |

F2.2 added the UUID v7 generator and the new incident type. Incident ids are UUID v7 only: the gateway incident store rejects
any other form, and the OpenAPI file says so. Action ids are still whatever the action store was given, so the file allows a
conservative `string` for them with a description of the target format (see the note in the file).

## 5. Error model

All errors use `application/problem+json` ([RFC 9457](https://www.rfc-editor.org/rfc/rfc9457)). **Proposed** (decision A14). Today the
gateway answers with `http.Error` plain text and the message sometimes contains an internal error string (for example
`action "x" not found` returned from the override store as `404`, and every override failure maps to `404`).

```json
{
  "type": "urn:titanops:problem:validation-failed",
  "title": "Request validation failed",
  "status": 400,
  "code": "validation_failed",
  "detail": "One or more fields are invalid.",
  "instance": "/v1/modules/earthworm/pause",
  "request_id": "0193a6b2-5c1e-7d3a-9b4f-2e8c1a7d5f60",
  "errors": [
    { "field": "page_size", "code": "out_of_range", "detail": "must be between 1 and 200" }
  ]
}
```

| Member | Rule |
|---|---|
| `type` | A stable URN, `urn:titanops:problem:<code with dashes>`, that identifies the problem class. It is an identifier, not a link. A URL under a documentation domain can replace it later without changing `code` |
| `title` | Short, fixed per `code`, English. Not for matching |
| `status` | The HTTP status, repeated |
| `code` | **Stable machine-readable code**, `snake_case`. Clients match on `code`, never on `title` or `detail`. Codes are listed in the OpenAPI file and are part of the contract: adding one is additive, removing or repurposing one is breaking |
| `detail` | Human text for this occurrence. Never contains secrets, tokens, stack traces, file paths, SQL, Kubernetes object names the caller cannot see, or the rejected value of a secret-like field |
| `instance` | The request path, without the query string. Omitted when the path is longer than 256 bytes or has a character outside `[A-Za-z0-9/._~-]`, because a path is attacker-controlled text (4b-1) |
| `request_id` | The id the server also logs, so a user can quote it. UUID v7 |
| `errors` | Optional list for field-level validation. Each entry has `field` (a JSON pointer or a query parameter name), `code`, `detail` |

Mapping (the plan's table, plus what the gateway does today):

| Status | `code` examples | When | Today (🟡) |
|---|---|---|---|
| 400 | `validation_failed`, `invalid_id`, `invalid_cursor`, `malformed_body`, `unknown_field`, `identity_mismatch` | Malformed input | Plain text `400` |
| 401 | `unauthenticated` | No or bad token. `WWW-Authenticate: Bearer realm="titanops"` | 🟡 `/v1` problem+json (4b-1). Legacy: plain text |
| 403 | `forbidden`, `insufficient_scope` | Valid token, missing scope. The body names the required scope (`required_scope`). | 🟡 `/v1` built (4b-1). Legacy: plain text |
| 404 | `not_found` | Unknown id or route. Also used when the caller may not know the resource exists | `404`, but also returned for any override error |
| 405 | `method_not_allowed` | With an `Allow` header | `405` plain text |
| 409 | `state_conflict`, `idempotency_key_reuse` | The resource is in a state that does not allow this, or a key was reused with a different body | none |
| 412 | `precondition_failed` | `If-Match` did not match | none |
| 413 | `body_too_large` | Body over the limit | 🟡 `/v1` built (4b-1). Legacy: `400` |
| 414 | `uri_too_long` | URI over 4 KiB | 🟡 built (4b-1) |
| 415 | `unsupported_media_type` | | 🟡 `/v1` built (4b-1) |
| 501 | `not_implemented` | A route marked `x-status: planned`, after authentication. Never any data | 🟡 built (4b-1) |
| 422 | `semantic_error` | Well-formed but not acceptable (for example approving an action that already expired) | none |
| 428 | `precondition_required` | An `If-Match` is required and missing | none |
| 429 | `rate_limited` | With `Retry-After` | 🟡 `/v1` problem+json (4b-1). Legacy: plain text |
| 500 | `internal_error` | Generic. The detail never describes the cause. The cause is in the server log with the `request_id` | n/a |
| 503 | `not_ready`, `auth_not_configured` | `/readyz` failing, `/v1/info` with no info source, or authenticator not set (fails closed) | 🟡 `/v1` problem+json (4b-1) |

Rules:

1. `404` and `403` do not leak existence of resources across scopes where a role later limits visibility (not needed in v1, noted for
   multi-tenant work).
2. A `5xx` never echoes input. A `4xx` may echo a field name from the OpenAPI schema, never an arbitrary key the caller sent, because
   attacker-controlled text in a message that a UI or an LLM later reads is an injection path ([AI-2](threat-model.md)).
3. Unauthenticated callers get the same `401` for "no token", "unknown token" and "malformed token".

## 6. Pagination, filtering, sorting

**Proposed** (decision A15). Cursor-based, because collections are append-heavy (events, audit, incidents) and offset pagination
skips or repeats rows when new rows arrive.

| Item | Rule |
|---|---|
| Request | `page_size` (integer, default 50, minimum 1, **maximum 200**) and `cursor` (string) |
| Response | `items` and, if more exist, `next_cursor` |
| Cursor | Opaque to the client. The server encodes the sort key and last id, signs it (HMAC) so a client cannot craft one, and bakes in the filter hash so a cursor cannot be reused with different filters. A bad cursor is `400 invalid_cursor` |
| Cursor lifetime | Not guaranteed beyond 24 hours. After that, `400 invalid_cursor` and the client restarts |
| No total count | There is no `total`. Counting is expensive and racy. A `count` route can be added if a need appears |
| Out-of-range `page_size` | `400 validation_failed`, not silent clamping. (Today the gateway silently falls back to the default on a bad `limit`.) |
| Filters | Plain query parameters, exact match unless the name says otherwise. Time ranges use `_after` (exclusive) and `_before` (exclusive). Example: `detected_after`, `module`, `min_confidence` |
| Unknown query parameters | `400 validation_failed` |
| Repeated filters | A repeated parameter means "any of" (`module=a&module=b`), at most 10 values |
| Sorting | `sort` with a field name and an optional `-` prefix for descending, for example `sort=-detected_at`. Each collection lists the sortable fields (a small closed set) and a default. Ties break by id. Free-form sort expressions are not accepted |
| Free text search | Not in v1 |

🟡 Built in PR 4b-2 for incidents, actions and audit entries (see the top of this document for the key and the failure mode). The legacy routes did this:
`GET /api/actions` takes `limit` (no maximum) and `since`. `/api/correlations` takes `window`. `/api/audit` takes `since`,
`module`, `action_type`. None paginates, and all three return everything that matches. `/v1` closes that.

## 7. Idempotency and conditional requests

### Idempotency keys

**Agreed in principle** ([A8](decisions.md)), details Proposed.

| Rule | Detail |
|---|---|
| Header | `Idempotency-Key: <value>`, a UUID (v4 or v7) or a random string of 16 to 64 characters from `[A-Za-z0-9_-]` |
| Required on | Every `POST` that changes state: approve, reject, pause, resume, propose, undo. `400 validation_failed` when missing |
| Not used on | `GET`. (There is no `PUT`, `PATCH` or `DELETE` in v1.) |
| Scope | The key is stored per authenticated identity and route for **24 hours** |
| Replay | Same key, same identity, same route, same body hash: the server returns the stored status and body without running the operation again, and adds `Idempotent-Replayed: true` and `X-Original-Request-Id: <id of the first response>`. `X-Request-Id` and the `request_id` of a problem body are the replay's own |
| Mismatch | Same key and a different body or route: `409 idempotency_key_reuse` |
| In flight | Same key while the first request is still running: `409 state_conflict` with `Retry-After: 1` |
| Quota | At most 1000 keys per identity and 10000 overall. At the quota the identity's own oldest finished key is evicted. All keys running: `429 rate_limited` with `Retry-After: 1` |
| Failures | A `5xx` is not stored, so the client can retry with the same key. A `4xx` is stored |
| Storage | Needs durable state. In memory until F3.6 (PostgreSQL), which means keys are lost on restart and not shared across replicas ⚪ |

Even with a key, operations are written so that repeating them is safe where possible: pausing a paused module is a no-op `200`, not an
error.

### ETags and conditional requests

**Proposed**, applied only where they pay for themselves.

| Where | Rule |
|---|---|
| `GET` on a single resource that changes (action, module state) | Returns a strong `ETag`. `If-None-Match` gets `304` without body |
| State-changing `POST` on an action (approve, reject, undo) | Accepts `If-Match` with the ETag the human saw. A decision on an action that is not `pending` is `409 state_conflict`. Producers must emit outcome `pending` for every action that awaits a human (F4 wires this, 🟡: no code in this repository produces actions yet). If the action changed since (for example it expired or another operator rejected it), `412 precondition_failed`. Required for approve (`428` when missing) so that nobody approves something other than what they read. This is the guard against approval races and some of [AI-6](threat-model.md) |
| Collections | No ETag in v1 |
| Responses carry `Cache-Control: no-store` | 🟡 already set by the gateway on every response (`setSecurityHeaders`). An ETag lets a client revalidate in a client-side cache, but intermediaries must not store |

## 8. Authentication

| Rule | State |
|---|---|
| `Authorization: Bearer <token>`. Tokens are long random strings. The gateway stores SHA-256 only, compares in constant time | 🟡 Built ([gateway-auth](gateway-auth.md), `gateway/auth.go`) |
| A token in a query string is never accepted | 🟡 Built |
| The server refuses to start with no token configuration. Auth can be turned off only on a loopback address | 🟡 Built |
| Each token has an `id` that becomes the identity in the audit trail. A client-supplied operator id is never trusted | 🟡 Built |
| Tokens are static: no expiry, no hot reload, no scopes beyond two roles | 🟡 Built, known limit |
| OIDC for humans (a provider chosen later, own ADR), access tokens validated as JWT bearer, same `Authorization` header | ⚪ Planned. The API does not change: the same header, the same scopes, the identity comes from a claim. Provider and claim mapping are an open question |
| Agent identities for MCP: a registered agent identity with only `*:propose` scopes | ⚪ Planned ([threat-model](threat-model.md) AI-5) |
| mTLS to the gateway as an extra transport control | 🟡 Built, unit tests only |
| Cookies never authenticate an API call | 🟡 Built (header-only bearer) |

The OpenAPI file declares `bearerAuth` (HTTP bearer) and an `oidc` scheme marked planned (`x-status: planned`). Scopes belong to the
`oauth2`-style description of the planned OIDC scheme and to the `x-required-scopes` extension on each operation. Static tokens map to
a fixed scope set by role until tokens can carry explicit scopes.

## 9. Authorization scopes

The owner wants granular control. Today there are two roles (`viewer`, `operator`) and one route requires `operator` (🟡). The standard
fixes **per-route scopes** now, so that the route table does not change when finer roles or OIDC arrive. **Proposed** (decision A16).

Status: 🟡 enforced on every `/v1` route since 4b-1. The role to scope table is in [gateway-auth](gateway-auth.md#scopes-v1-routes). A planned route needs a valid token and no scope, because it serves nothing and no static token holds `actions:propose` or `actions:undo`.

Scope names are `resource:permission`, lower-case. Each `/v1` operation lists the scopes it needs in `x-required-scopes`. A request is
allowed when the caller holds **all** listed scopes (kept simple, no OR).

| Scope | Allows | Roles that hold it today (static tokens) | Route state |
|---|---|---|---|
| `health:read` | `GET /v1/info`, `GET /v1/modules/health` | viewer, operator | Route 🟡 as `/api/*` |
| `incidents:read` | `GET /v1/incidents`, `GET /v1/incidents/{id}` | viewer, operator | 🟡 as `/api/correlations` |
| `events:read` | `GET /v1/events`, `GET /v1/events/{id}` | viewer, operator | ⚪ no event store yet |
| `actions:read` | `GET /v1/actions`, `/{id}`, `/{id}/explanation` | viewer, operator | 🟡 |
| `audit:read` | `GET /v1/audit-entries` | viewer, operator | 🟡 |
| `integrations:read` | `GET /v1/integrations/ollinai` | viewer, operator | 🟡 |
| `modules:pause` | `POST /v1/modules/{id}/pause` | operator | 🟡 as `/api/overrides` |
| `modules:resume` | `POST /v1/modules/{id}/resume` | operator | 🟡 |
| `actions:approve` | `POST /v1/actions/{id}/approve` | operator | 🟡 (writes in-memory state only, no real effect) |
| `actions:reject` | `POST /v1/actions/{id}/reject` | operator | 🟡 (same) |
| `actions:propose` | `POST /v1/actions` | AI agent identities and operators | ⚪ F4 |
| `actions:undo` | `POST /v1/actions/{id}/undo` | operator | ⚪ F4 |

Rules:

- A viewer holds every `*:read`. An operator holds those plus the write scopes above except `actions:propose` unless granted.
- **No scope allows executing an action.** Execution is the actuator's job after approval, never an API call ([section 14](#14-actions-approval-and-undo)).
- `actions:approve` is never given to an AI agent identity, and the gateway rejects a token that holds both `actions:propose` and
  `actions:approve` at configuration time (separation of duties for the same identity). 🟡 Built as future-proofing only: a static token carries one role and no
  scopes, so no token configuration can hold both today. `NewAuthenticator` checks the role to scope table (`checkRoleScopes` in `gateway/scopes.go`) and refuses
  to start if a role holds both, and a test edits the table to prove it. Per-token scopes (OIDC or a token file with a scope list) ⚪ must call the same check.
- A `403` says which scope is missing (`insufficient_scope`, with the scope name). The scope list is public information.
- A route not listed here does not exist. There is no wildcard scope, and no "admin" scope in v1.
- Per-resource limits (for example "approve only in namespace X") are out of scope for v1. They need the policy work in F4 and the
  open question below.

## 10. Rate limiting

🟡 Built per [gateway-auth](gateway-auth.md): token buckets per client IP, per identity and for failed authentication per IP.
Over the limit: `429` with `Retry-After` (seconds). `/livez`, `/readyz` and `/healthz` are not limited.

Standard additions, **Proposed**:

| Item | Rule |
|---|---|
| `RateLimit-Limit`, `RateLimit-Remaining` and `RateLimit-Reset` response headers on every authenticated `/v1` response | 🟡 Built in 4b-3 with the three older names of `draft-ietf-httpapi-ratelimit-headers`. The draft is not an RFC and the names may change (provisional, A16 adjacent). The values come from the per-identity token bucket: `Limit` is its capacity (the burst), `Remaining` the whole tokens left after the request, `Reset` the seconds until the bucket is full again. They are sent on 2xx, 4xx, `429` and `501` answers of an authenticated caller, only when the identity limit is enabled. Not sent on `401`, on `/livez` and `/readyz`, on a `429` that the IP or failed-auth limit gave before authentication, or on the legacy `/api/*` routes. The `RateLimit-Policy` header is ⚪ not built |
| `429` body | `problem+json` with `code: rate_limited` and `Retry-After` |
| Failed-auth bucket | Unchanged. A caller over the failed budget gets `429` even with a valid token until it refills |
| Per replica, in memory | Known limit. Shared limits are ⚪ |
| `Idempotency-Key` replays | Count against the limit |

## 11. Limits

| Limit | Value | State |
|---|---|---|
| Request body, override today | 16 KiB (`maxOverrideBodyBytes`) | 🟡 |
| Request body, `/v1` default | 16 KiB for all `POST` routes unless the route says otherwise. Over the limit: `413 body_too_large` | Proposed. 🟡 built (4b-1) |
| Request headers | 16 KiB (`MaxHeaderBytes`) | 🟡 |
| Header read timeout | 5 s (`ReadHeaderTimeout`) | 🟡 |
| URL length | 4 KiB. Longer: `414` | Proposed. 🟡 built (4b-1) |
| `page_size` | 1 to 200, default 50 | Proposed |
| Repeated filter values | 10 | Proposed |
| Idempotency key length | 16 to 64 characters | Proposed |
| Evidence and event limits | As in `shared/titanops-events`: 16 evidence items, 16 attributes each, 32 labels, summary 1024 bytes, 64 KiB total | 🟡 |

## 12. Events and incidents

### Events

The API exposes events as **read-only observed data**.

| Rule | Detail |
|---|---|
| Type | The JSON form of the `shared/titanops-events` `Event`: `schema_version`, `id`, `time`, `type`, `severity`, `source{module,instance}`, `trust_level`, `subject{...}`, `evidence[]`, `labels{}` | 
| CloudEvents | `Accept: application/cloudevents+json` returns the CloudEvents 1.0 structured form (`type` `io.titanops.event.v1`) produced by `events.MarshalCloudEvent`. Default is the plain JSON form. Proposed |
| No ingest over this API | Events enter through the agent channel (gRPC with mTLS, F3.8), not through `POST /v1/events`. The gateway does not accept an event from a REST caller. A REST ingest route would need its own authentication model and is not planned |
| Untrusted content | Every string in an event (`summary`, attribute values, labels, resource names) is attacker-influenced. The API returns it as data. It is JSON-escaped by the encoder, never concatenated into another string, and clients must escape it when rendering and must not put it in an LLM instruction channel |
| `trust_level` | Reported as stored. `internal` never appears on an event that came from outside. `unauthenticated` events are visible with that label ([A13](decisions.md)) |
| An event is never a command | No route interprets an event's fields as an instruction. Nothing in an event's text can approve, reject, pause or execute. An action is created only by an authenticated `POST /v1/actions` ([section 14](#14-actions-approval-and-undo)) |
| Filters | `type`, `severity` (a minimum rank through `min_severity`), `module`, `namespace`, `time_after`, `time_before`. Sort `time` (default `-time`) |
| State | ⚪ Planned. There is no event store. F3.2 and F3.6 provide one |

### Incidents

An incident is the correlation engine's output: a group of related events across modules.

| Field today (`CorrelatedIncident`) | In `/v1` |
|---|---|
| `incident_id` (UUID v7 since F2.2; it was `inc-<UnixNano>`) | `id`, same UUID v7 |
| `modules`, `matched_attributes`, `narrative` | Same names. `narrative` is **generated text**: it may contain attacker-influenced strings from events and is rendered as plain text only |
| `confidence` (integer, 0 to 100 in the plan) | `confidence`, integer 0 to 100 |
| `detected_at`, `action_taken`, `action_outcome` | Same |
| (none) | `event_ids`: UUIDs of the events that formed it. Added with F3.2, ⚪ |

The route is `GET /v1/incidents` (🟡 served from the correlation engine through the `IncidentStore` port since F3.2; no real module emits yet, see
[STATUS](STATUS.md)). The rename from "correlations" to "incidents" is Proposed.

## 13. Compatibility with today's routes

Current routes (🟡 Built, `gateway/gateway.go`, `cmd/titanops/main.go`) and where they go. "Kept" means the legacy path keeps working
for one release after `/v1` ships.

| Today | Method | Role | `/v1` | Scope | Differences |
|---|---|---|---|---|---|
| `/healthz` | GET | none | `/livez` and `/readyz` (🟡 built in F3.4, not under `/v1`) | none | `/healthz` is a deprecated alias of `/livez` (same body, `Deprecation: true` header), kept one release. `/readyz` reports readiness without internals |
| `/api/info` | GET | viewer | `GET /v1/info` | `health:read` | Version, cluster id, component flags. Same fields |
| `/api/health` | GET | viewer | merged into `GET /v1/modules/health` | `health:read` | Reads the same kernel-backed source as `/v1/modules/health` (F3.3); `unhealthy` is `unavailable` here, and it answers `503` without a source. Two health routes exist with different state words (`operational`/`degraded`/`unavailable` vs `healthy`/`degraded`/`unhealthy`). `/v1` has one, with `healthy`/`degraded`/`unhealthy` (the kernel's words) |
| `/api/modules/health` | GET | viewer | `GET /v1/modules/health` | `health:read` | Today a JSON object keyed by module id. `/v1` returns `items`, each with `module` |
| `/api/correlations?window=60m` | GET | viewer | `GET /v1/incidents?detected_after=...` | `incidents:read` | Renamed. `window` becomes `detected_after`. Paginated. Bare array becomes `items` |
| (none) | GET | viewer | `GET /v1/incidents/{incident_id}` | `incidents:read` | New |
| `/api/actions?limit&since` | GET | viewer | `GET /v1/actions?time_after=...` | `actions:read` | `limit` becomes `page_size` with a maximum. `since` becomes `time_after`. Paginated |
| `/api/explain/{actionID}` | GET | viewer | `GET /v1/actions/{action_id}/explanation` | `actions:read` | Same fields (`action_id`, `module`, `confidence`, `reasoning`, `outcome`, `timestamp`). Today `reasoning` is returned as an object |
| `/api/audit?since&module&action_type` | GET | viewer | `GET /v1/audit-entries?time_after&module&action_type` | `audit:read` | Paginated. Entries gain `id` (UUID v7), `request_id`, `identity`. See [audit fields](#15-audit-fields) |
| `/api/overrides` `{operation:"approve"}` | POST | operator | `POST /v1/actions/{action_id}/approve` | `actions:approve` | `Idempotency-Key` required, `If-Match` required, `409` if the action is not pending. The legacy route answers `410 Gone` since F2.4c (see below). No body, or an optional `reason` |
| `/api/overrides` `{operation:"reject"}` | POST | operator | `POST /v1/actions/{action_id}/reject` | `actions:reject` | Same. Optional `reason`. The legacy route answers `410 Gone` |
| `/api/overrides` `{operation:"pause"}` | POST | operator | `POST /v1/modules/{module_id}/pause` | `modules:pause` | Same. `operator_id` field removed from the body. The identity is the token. The legacy route answers `410 Gone` |
| `/api/overrides` `{operation:"resume"}` | POST | operator | `POST /v1/modules/{module_id}/resume` | `modules:resume` | Same. The legacy route answers `410 Gone` |
| `/api/ollinai` | GET | viewer | `GET /v1/integrations/ollinai` | `integrations:read` | Same data. The OllinAI contract itself is repaired in F2.5, so this route's shape may change again |
| (none) | GET | viewer | `GET /v1/events`, `/v1/events/{event_id}` | `events:read` | ⚪ Planned, no store |
| (none) | POST | operator or agent | `POST /v1/actions` | `actions:propose` | ⚪ Planned (F4) |
| (none) | POST | operator | `POST /v1/actions/{action_id}/undo` | `actions:undo` | ⚪ Planned (F4) |

**Legacy `/api/overrides` answers `410 Gone` since F2.4c (🟡 built, unit tested, in memory).** It was the one decision path without `If-Match` and
`Idempotency-Key`. Now the route answers every method with `application/problem+json` (code `gone`) that names the four `/v1` routes, and it keeps the
`Deprecation`, `Sunset` and `Link` headers. It runs after authentication (an unauthenticated caller still gets `401`, a viewer `403`), reads no body, calls no store
and writes no audit entry, so a decision can only come from the `/v1` routes with their guards. For a version skew with an older dashboard build or a rollback,
setting `TITANOPS_GATEWAY_LEGACY_OVERRIDES=enabled` (the exact value; any other value keeps `410`) re-enables the old handler. The gateway logs a warning at startup when it is on. That handler has no
`If-Match`: it approves and rejects through the same locked, state-checked store path as `/v1`, and its audit entries carry the reasoning `operator override (legacy
/api/overrides, no If-Match)`. Leave the flag unset.

**Decision: the read-only legacy `GET` aliases stay until 2027-06-30.** The dashboard no longer calls them, but `integration-nightly.yml`, the Helm `NOTES.txt` and
unknown external readers do, and a read cannot overwrite a decision. They keep their `Deprecation`, `Sunset` and `Link` headers.

Other changes that apply to every migrated route:

- Errors become `problem+json`.
- `confidence` is an integer 0 to 100 on every resource (incident, action, explanation, audit entry). The action and audit stores keep a float 0 to 1. The gateway converts only at the `/v1` edge, `round(value * 100)` clamped to 0..100. The legacy routes still return the float.
- `timestamp` becomes `time` on actions and audit entries. `operator_id` becomes `identity` on audit entries. `incident_id` becomes `id`. `explanation` keeps `timestamp`.
- Health states are `healthy`, `degraded`, `unhealthy` (`operational` becomes `healthy`, `unavailable` becomes `unhealthy`).
- Unknown query parameters are `400`. `page_size` and `cursor` work since 4b-2 on the three collections. The list filters in the OpenAPI file work (`sort`, `time_after`, `detected_after`, `module`, `outcome`, `min_confidence`, `action_type`). Defaults are `-time` and `-detected_at`, newest first (the legacy `actions` route returned oldest first).
- Bare arrays become `{ "items": [...] }`.
- A `/api` request after the cut-over gets `404`.
- Since F2.4c the dashboard (`dashboard/`) calls `/v1` only, through the generated client (`dashboard/src/api/generated/titanops-v1.ts`, built from the OpenAPI file by `scripts/gen-dashboard-client.sh`). 🟡 Built, unit and jsdom tested, not run in a browser or against a cluster.

## 14. Actions, approval and undo

⚪ **Planned (F4).** This section is the target design from [plan F4](plan-security-wiring-apis.md) and
[architecture §3](architecture.md#authorization-on-each-hop). Nothing here exists. Today `approve` and `reject` change an in-memory
`outcome` and write an audit row, **no actuator runs**, so they must not be presented as a protection ([threat-model](threat-model.md) B2, "Approval does nothing real").

State machine (F4.1): `proposed` to `approved`, `rejected` or `expired`; `approved` to `executing`; `executing` to `succeeded`,
`skipped` or `failed`; `succeeded` to `reverted`. Transitions are validated and every one is audited with identity.

| Step | API | Who | Rule |
|---|---|---|---|
| Propose | `POST /v1/actions` with `action_type`, `target`, `reasoning`, `evidence_event_ids` | Operator, or an AI agent identity with only `actions:propose` | Creates an action in state `proposed`. The server computes the **impact preview** (which pod, which namespace, what is cut), the agent does not supply it (F4.3). Guard checks run now |
| Review | `GET /v1/actions/{id}` and `/explanation` | Viewer | Shows evidence, risk and impact. Returns an `ETag` |
| Approve or reject | `POST /v1/actions/{id}/approve` or `/reject` with `If-Match` and `Idempotency-Key` | Operator with the scope, a human identity | The identity is the verified token or OIDC subject. An AI identity cannot hold `actions:approve`. An expired action returns `422` (`action_expired`) |
| Expire | no call | Timer in the core | A `proposed` action not approved in a set time (the plan suggests 15 minutes) becomes `expired` and never runs |
| Execute | no API route | Actuator, after re-checking the guard | The API cannot trigger execution directly. The core sends a signed request (action, target, expiry) to the actuator |
| Undo | `POST /v1/actions/{id}/undo` | Operator with `actions:undo` | Valid from `succeeded` when an inverse exists. Runs through the same actuator, audited. Records `reverted` |

Rules for AI agents (an MCP action server, [AI-5](threat-model.md)):

1. The agent identity holds `actions:propose` and read scopes only.
2. A model output is never an approval. The approver is a human identity that the server authenticated.
3. A proposal from an agent is marked `proposed_by` with the agent identity, and the dashboard shows it.
4. Proposal rate is limited per identity, and the number of open proposals per identity is capped (approval fatigue, [AI-6](threat-model.md)).
5. Event content that an agent read cannot change the `target` outside what the guard allows. The guard in the actuator re-checks
   protected namespaces, rate limits and cooldowns regardless of the proposal.

The read-only MCP server and the design of the future propose tool are in [mcp-server](mcp-server.md).

Not decided here: the approval expiry value, whether two approvers are needed for high-impact actions (ADR 0004 says a second independent
signal), and the notification channel (signed webhook in F4.2).

## 15. Audit fields

🟡 Today an `AuditEntry` has `timestamp`, `module`, `action_type`, `trigger_event`, `confidence`, `reasoning`, `outcome`,
`operator_id`. It lives in memory and is lost on restart. Target for `/v1` (⚪, with F3.6 and F3.7):

| Field | Meaning |
|---|---|
| `id` | UUID v7 |
| `time` | RFC 3339 UTC |
| `identity` | The authenticated identity (token `id` or OIDC subject). Never taken from the body |
| `identity_kind` | `human`, `service` or `agent` |
| `scope_used` | The scope that allowed the call |
| `action_type`, `module`, `target` | What was done and to what |
| `outcome` | `success`, `failed`, `rejected`, `paused`, ... (open enum) |
| `request_id` | Same id as in error bodies and logs |
| `idempotency_key_hash` | SHA-256 of the key, never the key |
| `source_ip` | Client address as computed by the gateway (honors trusted proxies only) |
| `trigger_event_id` | Event that led to a proposal, if any |
| `prev_hash`, `hash` | Hash chain link (F3.7) |

Every write route records one entry, also when the call is denied (`403`) or fails. Reads are not audited in v1. The gateway never logs or
stores the token.

Status of that rule (🟡, 4b-3):

- A write denied with `403 insufficient_scope` records an entry with `outcome: denied` (a new value of the open enum), `identity` (the token id), `action_type` (the
  verb: `pause`, `resume`, `approve`, `reject`), `module` (from the path, or from the action the path names, else `gateway`), `request_id` (the `X-Request-Id` of the
  response) and a `reasoning` that names the missing scope. The `/v1/audit-entries` projection gains `request_id`, which is empty on other entries.
- Only an authenticated caller that was denied gets an entry. A `401`, a `429` and a planned route add none, so an anonymous caller cannot fill the trail. The
  per-identity rate limit still bounds a token that keeps calling a route it may not use (one entry per request, at most the identity burst and then the refill rate).
  The in-memory trail is capped (🟢 tested) at 100000 entries (`DefaultAuditCapacity`, one slot is the marker below). Entries with outcome `denied` may use at most a
  quarter of the slots and go first, oldest first, so a denied flood cannot push out approvals, rejections, pauses, resumes or autonomous actions. Pause and resume
  entries have their own quarter share and go next, so a pause/resume flood only evicts older pause/resume entries. Only when neither class is left does the oldest other
  entry (approve, reject, autonomous action) go. Eviction is visible: `GET /v1/audit-entries` sends `X-Audit-Evicted-Total` (entries evicted since start) and, once it
  is above 0, the oldest entry is one marker (`action_type` `audit_evicted`, `outcome` `evicted`, the count in `reasoning`, updated in place). Every entry gets a
  monotonic sequence number when it is recorded. It is the pagination tie-break id and does not change when other entries are evicted, so a cursor held across an
  eviction neither repeats nor skips a row (🟢 tested). The marker is sequence 0 and carries the timestamp of the first entry ever evicted, so it does not move. The store is still in memory, capped and not persistent. The
  persistent hash-chained store is F3.6 and F3.7 (⚪). A rate limit of `0` disables that limit (`TITANOPS_GATEWAY_*`, see gateway-auth), and the audit cap is then what bounds
  memory.
- The legacy `/api/audit` JSON is unchanged (`request_id` is not serialized there). A denied entry does appear in it with its outcome and `operator_id`.
- ⚪ Not built: an entry for a write that fails after authorization (validation `4xx`, `404`, `409`, `412`, `428`, `5xx`), entries for `401`, and the fields `id`,
  `identity_kind`, `scope_used`, `idempotency_key_hash`, `source_ip`, `trigger_event_id`, `prev_hash` and `hash`. `request_id` is also absent from the entries of
  successful writes.

## 16. Security headers and CORS

| Header | Value | State |
|---|---|---|
| `Cache-Control` | `no-store` | 🟡 |
| `X-Content-Type-Options` | `nosniff` | 🟡 |
| `X-Frame-Options` | `DENY` | 🟡 |
| `Content-Security-Policy` | `default-src 'none'; frame-ancestors 'none'` on API responses | Proposed. 🟡 built (4b-1, also on legacy routes) |
| `Strict-Transport-Security` | `max-age=31536000` when the gateway serves TLS itself or `TITANOPS_GATEWAY_BEHIND_TLS_PROXY=true` | Proposed. 🟡 built (4b-1) |
| `Referrer-Policy` | `no-referrer` | Proposed. 🟡 built (4b-1) |
| `Server`, `X-Powered-By` | Not set | Proposed. 🟡 built (4b-1) |
| `X-Request-Id` | The request id on every response. A fresh UUID v7. A client-supplied value is ignored | Proposed. 🟡 built (4b-1) |

**CORS: default none.** The gateway sends no `Access-Control-Allow-*` headers and answers cross-origin preflight (`OPTIONS`) with `405`.
The dashboard is served from the same origin, or through a reverse proxy that makes it same-origin. An operator who must allow another
origin configures an explicit list of origins, never `*`, never a reflected `Origin`, and never with credentials other than the header
bearer token. That configuration option does not exist yet ⚪. 4b-1 answers every `OPTIONS` request with `405` before authentication and sets no `Access-Control-*` header (🟡). Because authentication is a header and not a cookie, CORS is not a CSRF
defense here, and the standard does not rely on it for that. 🟡 (header-only bearer.)

## 17. Decisions and open questions

New proposals (in [decisions.md](decisions.md)):

| ID | Proposal |
|---|---|
| A14 | Error model: `application/problem+json` (RFC 9457) with a stable `code`, `request_id` and field `errors` |
| A15 | Pagination: opaque signed cursor, `page_size` 1 to 200, collection envelope `{items, next_cursor}`, no total count, closed sort fields |
| A16 | Authorization: per-route scopes (`resource:permission`) mapped from the two roles today, no execute scope, separation of propose and approve |

Open questions for the owner are listed in the pull request description and not repeated as decisions here: whether `type` should become a URL under a
documentation domain, OIDC provider and claim mapping, deprecation periods, approval expiry and second approver, scope granularity (per
namespace), whether to expose `GET /v1/events` before PostgreSQL exists, and the final names of the rate-limit headers.

## 18. Validation of this document

The OpenAPI file is checked by hand with Redocly ([api/openapi/README.md](../api/openapi/README.md), no CI job) and, since 4b-1, compared with
the gateway code by `gateway/openapi_conformance_test.go`, which CI runs as part of `go test`. See the README for what each one checks and
what neither does.
