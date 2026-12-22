import assert from 'node:assert/strict';
import { afterEach, beforeEach, describe, it } from 'node:test';

import { getToken, onAuthChange, setToken } from './auth';
import {
  ApiError,
  approveAction,
  assertNoCredentialsInUrl,
  call,
  collectPages,
  cooldownRemainingMs,
  getActionExplanation,
  listActions,
  listPage,
  newIdempotencyKey,
  pauseModule,
  rejectAction,
  resetClientStateForTests,
  verifyToken,
} from './client';

// ---- Test doubles -----------------------------------------------------------------------------

const store = new Map<string, string>();
Object.defineProperty(globalThis, 'sessionStorage', {
  configurable: true,
  value: {
    getItem: (k: string) => store.get(k) ?? null,
    setItem: (k: string, v: string) => void store.set(k, v),
    removeItem: (k: string) => void store.delete(k),
  },
});

interface Recorded {
  url: string;
  init: RequestInit;
  headers: Headers;
}

const realFetch = globalThis.fetch;
const realNow = Date.now;
let recorded: Recorded[] = [];
let queue: Array<() => Response | Promise<Response>> = [];
let now = 1_000_000;

function reply(status: number, body?: unknown, headers: Record<string, string> = {}): () => Response {
  return () => {
    const h = new Headers(headers);
    let payload: string | null = null;
    if (body !== undefined) {
      payload = typeof body === 'string' ? body : JSON.stringify(body);
      if (!h.has('Content-Type')) h.set('Content-Type', 'application/json');
    }
    return new Response(status === 304 ? null : payload, { status, headers: h });
  };
}

function problem(status: number, code: string, extra: Record<string, unknown> = {}, headers: Record<string, string> = {}) {
  return reply(
    status,
    { type: `urn:titanops:problem:${code.replace(/_/g, '-')}`, title: 'T', status, code, detail: '<img src=x onerror=alert(1)>', ...extra },
    { 'Content-Type': 'application/problem+json', 'X-Request-Id': '0190f3a0-0000-7000-8000-000000000001', ...headers },
  );
}

const TOKEN = 'tok-0123456789abcdef0123';
const KEY = '0190f3a0-0000-7000-8000-00000000abcd';
const UUID_SHAPE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const ACTION = { id: 'a-1', module: 'earthworm', action_type: 'x', confidence: 90, reasoning: { observation: '', analysis: '', action: '' }, outcome: 'pending', time: '2026-12-22T00:00:00Z' };

beforeEach(() => {
  store.clear();
  recorded = [];
  queue = [];
  now = 1_000_000;
  Date.now = () => now;
  resetClientStateForTests();
  globalThis.fetch = (async (input: unknown, init?: RequestInit) => {
    const url = String(input);
    recorded.push({ url, init: init ?? {}, headers: new Headers(init?.headers) });
    const next = queue.shift();
    if (!next) throw new Error(`unexpected fetch ${url}`);
    return next();
  }) as typeof fetch;
});

afterEach(() => {
  // The token must never appear in any URL, whatever the test did.
  const t = getToken();
  for (const r of recorded) {
    assert.ok(!/token|authorization/i.test(new URL(r.url, 'http://x').search), `credential-like query in ${r.url}`);
    if (t) assert.ok(!r.url.includes(t), `token in url ${r.url}`);
  }
  globalThis.fetch = realFetch;
  Date.now = realNow;
});

async function rejects(p: Promise<unknown>): Promise<ApiError> {
  try {
    await p;
  } catch (e) {
    assert.ok(e instanceof ApiError, `expected ApiError, got ${String(e)}`);
    return e;
  }
  assert.fail('expected the call to reject');
}

// ---- Tests ------------------------------------------------------------------------------------

describe('headers and credentials', () => {
  it('sends the stored token as a bearer header and nothing else that identifies the caller', async () => {
    setToken(TOKEN);
    queue.push(reply(200, { items: [] }));
    await call('listModuleHealth');
    const r = recorded[0];
    assert.equal(r.headers.get('Authorization'), `Bearer ${TOKEN}`);
    assert.equal(r.headers.get('Accept'), 'application/json, application/problem+json');
    assert.equal(r.url, '/v1/modules/health');
    assert.equal(r.init.credentials, 'omit');
    assert.equal(r.init.cache, 'no-store');
    assert.equal(r.init.method, 'GET');
    assert.equal(r.headers.get('Content-Type'), null, 'no Content-Type without a body');
  });

  it('sends no Authorization header when signed out', async () => {
    queue.push(reply(200, { items: [] }));
    await call('listModuleHealth');
    assert.equal(recorded[0].headers.has('Authorization'), false);
  });

  it('refuses a URL that would carry the token', async () => {
    setToken(TOKEN);
    // The token is a valid action id, so only the URL assertion stops it.
    const err = await rejects(call('getActionExplanation', { path: { action_id: TOKEN } }));
    assert.equal(err.code, 'invalid_argument');
    assert.equal(recorded.length, 0);
  });

  it('assertNoCredentialsInUrl rejects credential-like query keys and the token value', () => {
    assert.throws(() => assertNoCredentialsInUrl('/v1/x?access_token=abc', null), ApiError);
    assert.throws(() => assertNoCredentialsInUrl('/v1/x?Authorization=abc', null), ApiError);
    assert.throws(() => assertNoCredentialsInUrl('/v1/x?a=b&token=1', null), ApiError);
    assert.throws(() => assertNoCredentialsInUrl(`/v1/x/${TOKEN}`, TOKEN), ApiError);
    assert.doesNotThrow(() => assertNoCredentialsInUrl('/v1/actions?page_size=5&cursor=abc', TOKEN));
  });
});

describe('401 sign-out', () => {
  it('clears the stored token and notifies listeners', async () => {
    setToken(TOKEN);
    let changes = 0;
    const off = onAuthChange(() => changes++);
    queue.push(problem(401, 'unauthenticated'));
    const err = await rejects(call('listModuleHealth'));
    off();
    assert.equal(err.status, 401);
    assert.equal(err.code, 'unauthenticated');
    assert.equal(err.message, 'Your session is not valid. Sign in again.');
    assert.equal(getToken(), null);
    assert.equal(changes, 1);
  });

  it('keeps the stored token when a candidate token fails verification', async () => {
    setToken(TOKEN);
    queue.push(problem(401, 'unauthenticated'));
    assert.equal(await verifyToken('candidate-token-0123456789'), false);
    assert.equal(recorded[0].headers.get('Authorization'), 'Bearer candidate-token-0123456789');
    assert.equal(getToken(), TOKEN);
  });

  it('verifyToken is true on 200 and rethrows other failures', async () => {
    queue.push(reply(200, { items: [] }));
    assert.equal(await verifyToken('candidate-token-0123456789'), true);
    assert.ok(recorded[recorded.length - 1].url.endsWith('/v1/modules/health'));
    queue.push(problem(500, 'internal_error'));
    await rejects(verifyToken('candidate-token-0123456789'));
  });
});

describe('approve and reject', () => {
  it('approve sends Idempotency-Key and If-Match', async () => {
    setToken(TOKEN);
    const key = newIdempotencyKey();
    assert.match(key, UUID_SHAPE);
    queue.push(reply(200, ACTION, { ETag: '"v2"', 'X-Request-Id': 'r1' }));
    const res = await approveAction('a-1', '"v1"', key);
    const r = recorded[0];
    assert.equal(r.init.method, 'POST');
    assert.equal(r.url, '/v1/actions/a-1/approve');
    assert.equal(r.headers.get('If-Match'), '"v1"');
    assert.equal(r.headers.get('Idempotency-Key'), key);
    assert.equal(r.init.body, undefined);
    assert.equal(res.notModified, false);
    assert.equal(res.etag, '"v2"');
    assert.equal(res.requestId, 'r1');
    assert.equal(res.replayed, false);
  });

  it('approve sends the reason as a JSON body with Content-Type', async () => {
    queue.push(reply(200, ACTION));
    await approveAction('a-1', '"v1"', KEY, { reason: 'checked' });
    assert.equal(recorded[0].headers.get('Content-Type'), 'application/json');
    assert.equal(recorded[0].init.body, JSON.stringify({ reason: 'checked' }));
  });

  it('approve without an ETag is refused before any request', async () => {
    const e1 = await rejects(approveAction('a-1', undefined as unknown as string, KEY));
    assert.equal(e1.code, 'precondition_required');
    const e2 = await rejects(approveAction('a-1', '', KEY));
    assert.equal(e2.code, 'precondition_required');
    assert.equal(recorded.length, 0);
  });

  it('reject without an ETag sends no If-Match, with one it sends it', async () => {
    queue.push(reply(200, ACTION), reply(200, ACTION));
    await rejectAction('a-1', undefined, KEY);
    assert.equal(recorded[0].headers.has('If-Match'), false);
    assert.equal(recorded[0].url, '/v1/actions/a-1/reject');
    await rejectAction('a-1', '"v1"', KEY);
    assert.equal(recorded[1].headers.get('If-Match'), '"v1"');
  });

  it('reports a replayed response', async () => {
    queue.push(reply(200, ACTION, { 'Idempotent-Replayed': 'true' }));
    const res = await approveAction('a-1', '"v1"', KEY);
    assert.equal(res.notModified === false && res.replayed, true);
  });

  it('refuses an unsafe operation without an Idempotency-Key', async () => {
    const e1 = await rejects(call('pauseModule', { path: { module_id: 'earthworm' } }));
    assert.equal(e1.code, 'invalid_argument');
    const e2 = await rejects(call('approveAction', { path: { action_id: 'a-1' }, ifMatch: '"v1"' }));
    assert.equal(e2.code, 'invalid_argument');
    assert.equal(recorded.length, 0);
  });

  it('refuses a malformed Idempotency-Key', async () => {
    await rejects(pauseModule('earthworm', 'short'));
    await rejects(pauseModule('earthworm', 'has spaces in it, not allowed!'));
    assert.equal(recorded.length, 0);
  });

  it('refuses headers an operation does not take', async () => {
    await rejects(call('listModuleHealth', { ifMatch: '"v1"' }));
    await rejects(call('listModuleHealth', { idempotencyKey: KEY }));
    assert.equal(recorded.length, 0);
  });

  it('maps 409, 412 and 428 to plain messages', async () => {
    queue.push(problem(409, 'state_conflict'), problem(412, 'precondition_failed'), problem(428, 'precondition_required'));
    const a = await rejects(approveAction('a-1', '"v1"', KEY));
    assert.equal(a.code, 'state_conflict');
    assert.match(a.message, /already decided/);
    const b = await rejects(approveAction('a-1', '"v1"', KEY));
    assert.equal(b.message, 'The action changed since you opened it. Review it again.');
    const c = await rejects(approveAction('a-1', '"v1"', KEY));
    assert.equal(c.code, 'precondition_required');
    assert.match(c.message, /reviewed again/);
  });
});

describe('errors', () => {
  it('parses problem+json into ApiError and keeps detail out of the message', async () => {
    queue.push(problem(403, 'insufficient_scope', { required_scope: 'actions:approve' }));
    const err = await rejects(call('listActions'));
    assert.equal(err.status, 403);
    assert.equal(err.code, 'insufficient_scope');
    assert.equal(err.requestId, '0190f3a0-0000-7000-8000-000000000001');
    assert.equal(err.problem?.required_scope, 'actions:approve');
    assert.equal(err.message, 'Your role does not allow this action. Required scope: actions:approve.');
    assert.ok(!err.message.includes('<img'), 'detail must not reach the message');
  });

  it('ignores a required_scope that is not a plain scope name', async () => {
    queue.push(problem(403, 'insufficient_scope', { required_scope: '<b>x</b>' }));
    const err = await rejects(call('listActions'));
    assert.equal(err.message, 'Your role does not allow this action.');
  });

  it('gives a generic code for a body that is not a problem', async () => {
    queue.push(reply(502, '<html>bad gateway</html>', { 'Content-Type': 'text/html' }));
    const err = await rejects(call('listActions'));
    assert.equal(err.status, 502);
    assert.equal(err.code, 'unexpected_response');
    assert.equal(err.problem, undefined);
    assert.equal(err.message, 'API error 502.');
  });

  it('gives a generic code for JSON that does not have the Problem shape', async () => {
    queue.push(reply(500, { error: 'boom' }));
    const err = await rejects(call('listActions'));
    assert.equal(err.code, 'unexpected_response');
    assert.equal(err.problem, undefined);
  });

  it('rejects a 200 whose body is not JSON', async () => {
    queue.push(reply(200, 'not json', { 'Content-Type': 'text/plain' }));
    const err = await rejects(call('listModuleHealth'));
    assert.equal(err.code, 'unexpected_response');
  });

  it('maps a network failure to network_error', async () => {
    queue.push(() => {
      throw new TypeError('fetch failed');
    });
    const err = await rejects(call('listModuleHealth'));
    assert.equal(err.code, 'network_error');
    assert.equal(err.status, 0);
  });

  it('rethrows an abort instead of hiding it', async () => {
    const ac = new AbortController();
    ac.abort();
    queue.push(() => {
      throw new DOMException('aborted', 'AbortError');
    });
    await assert.rejects(call('listModuleHealth', { signal: ac.signal }), (e: unknown) => !(e instanceof ApiError));
  });
});

describe('cooldown without retry storms', () => {
  it('429 with Retry-After starts a cooldown and later calls do not reach fetch', async () => {
    queue.push(problem(429, 'rate_limited', {}, { 'Retry-After': '7' }));
    const first = await rejects(call('listModuleHealth'));
    assert.equal(first.status, 429);
    assert.equal(first.retryAfterSeconds, 7);
    assert.equal(first.message, 'Too many requests. Try again in 7 s.');
    assert.equal(cooldownRemainingMs(), 7000);
    assert.equal(recorded.length, 1);

    now += 2000;
    const second = await rejects(call('listActions'));
    assert.equal(second.code, 'rate_limited');
    assert.equal(second.retryAfterSeconds, 5);
    const third = await rejects(approveAction('a-1', '"v1"', KEY));
    assert.equal(third.code, 'rate_limited');
    assert.equal(recorded.length, 1, 'no fetch during the cooldown');

    now += 5000;
    assert.equal(cooldownRemainingMs(), 0);
    queue.push(reply(200, { items: [] }));
    await call('listModuleHealth');
    assert.equal(recorded.length, 2);
  });

  it('caps the cooldown at 300 seconds', async () => {
    queue.push(problem(429, 'rate_limited', {}, { 'Retry-After': '86400' }));
    await rejects(call('listModuleHealth'));
    assert.equal(cooldownRemainingMs(), 300_000);
  });

  it('uses 1 s for a 429 and 30 s for a 503 without Retry-After', async () => {
    queue.push(problem(429, 'rate_limited'));
    await rejects(call('listModuleHealth'));
    assert.equal(cooldownRemainingMs(), 1000);
    resetClientStateForTests();
    queue.push(problem(503, 'not_ready'));
    const err = await rejects(call('listModuleHealth'));
    assert.equal(err.message, 'The gateway is not ready. Try again later.');
    assert.equal(cooldownRemainingMs(), 30_000);
    const during = await rejects(call('listModuleHealth'));
    assert.equal(during.code, 'unavailable');
    assert.equal(during.status, 503);
    assert.equal(recorded.length, 2);
  });

  it('ignores a Retry-After that is not a number of seconds', async () => {
    queue.push(problem(429, 'rate_limited', {}, { 'Retry-After': 'Wed, 21 Oct 2026 07:28:00 GMT' }));
    const err = await rejects(call('listModuleHealth'));
    assert.equal(err.retryAfterSeconds, undefined);
    assert.equal(cooldownRemainingMs(), 1000);
  });

  it('503 pagination_unavailable has its own message and also cools down', async () => {
    queue.push(problem(503, 'pagination_unavailable', {}, { 'Retry-After': '30' }));
    const err = await rejects(listActions());
    assert.equal(err.code, 'pagination_unavailable');
    assert.equal(err.message, 'Listing is unavailable: the gateway has no cursor key configured.');
    assert.equal(err.retryAfterSeconds, 30);
    assert.equal(cooldownRemainingMs(), 30_000);
  });

  it('other statuses do not start a cooldown', async () => {
    queue.push(problem(404, 'not_found'), problem(403, 'insufficient_scope'));
    await rejects(call('getActionExplanation', { path: { action_id: 'a-1' } }));
    await rejects(call('listActions'));
    assert.equal(cooldownRemainingMs(), 0);
  });
});

describe('request building', () => {
  it('encodes path parameters and refuses ids the spec pattern rejects', async () => {
    await rejects(call('getActionExplanation', { path: { action_id: 'a/b' } }));
    await rejects(call('getActionExplanation', { path: { action_id: '../../x' } }));
    await rejects(call('getActionExplanation', { path: { action_id: '..' } }));
    await rejects(call('getActionExplanation', { path: { action_id: '.' } }));
    await rejects(call('getActionExplanation', { path: { action_id: 'a?b=c' } }));
    await rejects(call('getActionExplanation', { path: { action_id: '' } }));
    await rejects(call('pauseModule', { path: { module_id: 'Earth worm' }, idempotencyKey: KEY }));
    assert.equal(recorded.length, 0);
    queue.push(reply(200, {}));
    await call('getActionExplanation', { path: { action_id: 'a.b_c-1' } });
    assert.equal(recorded[0].url, '/v1/actions/a.b_c-1/explanation');
  });

  it('repeats array query parameters and passes scalars', async () => {
    queue.push(reply(200, { items: [] }));
    await listActions({ module: ['earthworm', 'ollinai'], outcome: ['pending'], page_size: 20, sort: '-time' });
    const u = new URL(recorded[0].url, 'http://x');
    assert.deepEqual(u.searchParams.getAll('module'), ['earthworm', 'ollinai']);
    assert.deepEqual(u.searchParams.getAll('outcome'), ['pending']);
    assert.equal(u.searchParams.get('page_size'), '20');
    assert.equal(u.searchParams.get('sort'), '-time');
    assert.match(recorded[0].url, /module=earthworm&module=ollinai/);
  });

  it('refuses unknown query parameters, lists for scalars and non-integers', async () => {
    await rejects(call('listActions', { query: { bogus: 'x' } as never }));
    await rejects(call('listActions', { query: { page_size: 'ten' } as never }));
    await rejects(call('listActions', { query: { page_size: 1.5 } }));
    await rejects(call('listActions', { query: { sort: ['time'] } as never }));
    assert.equal(recorded.length, 0);
  });

  it('sends If-None-Match and returns notModified on 304', async () => {
    queue.push(reply(200, { action_id: 'a-1' }, { ETag: '"v1"' }), reply(304, undefined, { ETag: '"v1"' }));
    const first = await getActionExplanation('a-1');
    assert.equal(first.notModified, false);
    assert.equal(first.etag, '"v1"');
    assert.equal(recorded[0].headers.has('If-None-Match'), false);
    const second = await getActionExplanation('a-1', '"v1"');
    assert.equal(recorded[1].headers.get('If-None-Match'), '"v1"');
    assert.equal(second.notModified, true);
    assert.equal(second.etag, '"v1"');
  });

  it('does not accept 304 for an operation that cannot answer it', async () => {
    queue.push(reply(304));
    const err = await rejects(call('listModuleHealth'));
    assert.equal(err.code, 'unexpected_response');
  });
});

describe('pagination', () => {
  const page = (n: number, next?: string) => reply(200, { items: [{ n }], ...(next ? { next_cursor: next } : {}) });

  it('listPage passes the cursor back unmodified', async () => {
    const cursor = 'eyJ2IjoxfQ+/=.sig-_';
    queue.push(page(1));
    const res = await listPage('listActions', { page_size: 2 }, cursor);
    assert.equal(new URL(recorded[0].url, 'http://x').searchParams.get('cursor'), cursor);
    assert.deepEqual(res, { items: [{ n: 1 }], nextCursor: undefined });
  });

  it('collectPages follows next_cursor and stops on the last page', async () => {
    queue.push(page(1, 'c1'), page(2, 'c2'), page(3));
    const res = await collectPages('listActions', { page_size: 1 });
    assert.deepEqual(res.items, [{ n: 1 }, { n: 2 }, { n: 3 }]);
    assert.equal(res.nextCursor, undefined);
    assert.equal(res.error, undefined);
    assert.equal(new URL(recorded[0].url, 'http://x').searchParams.has('cursor'), false);
    assert.equal(new URL(recorded[1].url, 'http://x').searchParams.get('cursor'), 'c1');
    assert.equal(new URL(recorded[2].url, 'http://x').searchParams.get('cursor'), 'c2');
  });

  it('collectPages stops at maxPages and reports the cursor to continue', async () => {
    queue.push(page(1, 'c1'), page(2, 'c2'), page(3, 'c3'));
    const res = await collectPages('listActions', {}, { maxPages: 2 });
    assert.equal(recorded.length, 2);
    assert.deepEqual(res.items, [{ n: 1 }, { n: 2 }]);
    assert.equal(res.nextCursor, 'c2');
  });

  it('collectPages defaults to 5 pages', async () => {
    for (let i = 1; i <= 8; i++) queue.push(page(i, `c${i}`));
    const res = await collectPages('listActions', {});
    assert.equal(recorded.length, 5);
    assert.equal(res.items.length, 5);
  });

  it('collectPages stops on error and keeps what it has', async () => {
    queue.push(page(1, 'c1'), problem(400, 'invalid_cursor'), page(3));
    const res = await collectPages('listActions', {});
    assert.equal(recorded.length, 2);
    assert.deepEqual(res.items, [{ n: 1 }]);
    assert.equal(res.error?.code, 'invalid_cursor');
  });

  it('collectPages does not loop on a repeated cursor', async () => {
    queue.push(page(1, 'same'), page(2, 'same'), page(3, 'same'));
    const res = await collectPages('listActions', {});
    assert.equal(recorded.length, 2);
    assert.deepEqual(res.items, [{ n: 1 }, { n: 2 }]);
  });

  it('collectPages stops when the gateway has no cursor key', async () => {
    queue.push(problem(503, 'pagination_unavailable', {}, { 'Retry-After': '30' }));
    const res = await collectPages('listIncidents', {});
    assert.equal(res.error?.code, 'pagination_unavailable');
    assert.deepEqual(res.items, []);
  });

  it('listPage rejects a page without items', async () => {
    queue.push(reply(200, { next_cursor: 'x' }));
    const err = await rejects(listPage('listActions', {}));
    assert.equal(err.code, 'unexpected_response');
  });
});

describe('only /v1 paths', () => {
  it('every generated operation path starts with /v1/', async () => {
    const { operations } = await import('./generated/titanops-v1');
    for (const [id, op] of Object.entries(operations)) {
      assert.ok((op as { path: string }).path.startsWith('/v1/'), `${id} is not under /v1`);
    }
  });

  it('the wrapper cannot reach a path outside the table', async () => {
    await rejects(call('legacyHealth' as never));
    assert.equal(recorded.length, 0);
  });
});
