import assert from 'node:assert/strict';
import { afterEach, beforeEach, describe, it } from 'node:test';

import '../test/setup-dom';
import { resetClientStateForTests } from '../api/client';
import { setToken } from '../api/auth';
import { ExplainView } from './ExplainView';

// Testing Library reads `document` when it loads, so it is imported after setup-dom (see harness.test.tsx).
const { cleanup, fireEvent, render, screen, waitFor } = await import('@testing-library/react');

const TOKEN = 'tok-0123456789abcdef0123';
const ID = 'act-0001';
const UUID_SHAPE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

interface Call {
  method: string;
  url: string;
  headers: Headers;
}

const realFetch = globalThis.fetch;
let calls: Call[] = [];
let etagCounter = 0;
let outcome = 'pending';
// Handler for POSTs. Return a Response (or a promise of one).
let onPost: (call: Call) => Response | Promise<Response> = () => json(200, {});

function json(status: number, body: unknown, headers: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': status >= 400 ? 'application/problem+json' : 'application/json', ...headers },
  });
}

function problem(status: number, code: string, headers: Record<string, string> = {}): Response {
  return json(status, { type: `urn:titanops:problem:${code}`, title: 'T', status, code }, headers);
}

function explanation(): Response {
  etagCounter++;
  return json(
    200,
    {
      action_id: ID,
      module: 'earthworm',
      confidence: 87,
      reasoning: { observation: 'obs', analysis: 'ana', action: 'act', alternatives: ['alt one'] },
      outcome,
      timestamp: '2026-12-22T00:00:00Z',
    },
    { ETag: `"etag-${etagCounter}"` },
  );
}

beforeEach(() => {
  calls = [];
  etagCounter = 0;
  outcome = 'pending';
  onPost = () => json(200, {});
  sessionStorage.clear();
  setToken(TOKEN);
  resetClientStateForTests();
  globalThis.fetch = (async (input: unknown, init?: RequestInit) => {
    const call = { method: init?.method ?? 'GET', url: String(input), headers: new Headers(init?.headers) };
    calls.push(call);
    if (call.method === 'GET') return explanation();
    return onPost(call);
  }) as typeof fetch;
});

afterEach(() => {
  cleanup();
  globalThis.fetch = realFetch;
  for (const c of calls) assert.ok(!c.url.includes(TOKEN), 'token in url');
});

const posts = () => calls.filter((c) => c.method === 'POST');
const gets = () => calls.filter((c) => c.method === 'GET');

async function open() {
  render(<ExplainView actionId={ID} onClose={() => undefined} />);
  await screen.findByText('Reasoning Chain');
}

function click(name: string) {
  fireEvent.click(screen.getByRole('button', { name }));
}

describe('ExplainView and OverrideControls', () => {
  it('shows the explanation with confidence 0-100 and no trigger event', async () => {
    await open();
    assert.ok(screen.getByText('87%'));
    assert.ok(screen.getByText('alt one'));
    assert.equal(screen.queryByText('Trigger Event'), null);
    assert.equal(gets()[0].url, `/v1/actions/${ID}/explanation`);
  });

  it('approve sends one POST with If-Match from the explanation ETag and an Idempotency-Key', async () => {
    await open();
    click('Approve');
    assert.equal(posts().length, 0, 'nothing is sent before Confirm');
    click('Confirm');
    await screen.findByText('Action approved successfully');
    assert.equal(posts().length, 1);
    const p = posts()[0];
    assert.equal(p.url, `/v1/actions/${ID}/approve`);
    assert.equal(p.headers.get('If-Match'), '"etag-1"');
    assert.match(p.headers.get('Idempotency-Key') ?? '', UUID_SHAPE);
    assert.equal(p.headers.get('Authorization'), `Bearer ${TOKEN}`);
    // The explanation is loaded again after the decision.
    await waitFor(() => assert.equal(gets().length, 2));
  });

  it('reject sends POST /reject with If-Match and a key', async () => {
    await open();
    click('Reject');
    click('Confirm');
    await screen.findByText('Action rejected successfully');
    assert.equal(posts().length, 1);
    assert.equal(posts()[0].url, `/v1/actions/${ID}/reject`);
    assert.equal(posts()[0].headers.get('If-Match'), '"etag-1"');
    assert.match(posts()[0].headers.get('Idempotency-Key') ?? '', UUID_SHAPE);
  });

  it('412 shows the changed message, reloads, and does not send again', async () => {
    onPost = () => problem(412, 'precondition_failed');
    await open();
    click('Approve');
    click('Confirm');
    await screen.findByText('The action changed since you opened it. Review it again.');
    await waitFor(() => assert.equal(gets().length, 2));
    // Let any stray automatic resend happen before counting.
    await new Promise((r) => setTimeout(r, 30));
    assert.equal(posts().length, 1);
    // The operator confirms again on the new state: the new request uses the new ETag and a new key.
    onPost = () => json(200, {});
    await waitFor(() => assert.equal((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled, false));
    click('Approve');
    click('Confirm');
    await screen.findByText('Action approved successfully');
    assert.equal(posts().length, 2);
    assert.equal(posts()[1].headers.get('If-Match'), '"etag-2"');
    assert.notEqual(posts()[1].headers.get('Idempotency-Key'), posts()[0].headers.get('Idempotency-Key'));
  });

  it('controls are disabled while the explanation reloads, so the stale ETag cannot be sent', async () => {
    let release: (r: Response) => void = () => {};
    await open();
    const gate = new Promise<Response>((r) => (release = r));
    const fetchBefore = globalThis.fetch;
    globalThis.fetch = (async (input: unknown, init?: RequestInit) => {
      if ((init?.method ?? 'GET') === 'GET') {
        calls.push({ method: 'GET', url: String(input), headers: new Headers(init?.headers) });
        return gate;
      }
      return fetchBefore(input as RequestInfo, init);
    }) as typeof fetch;
    click('Approve');
    click('Confirm');
    await waitFor(() => assert.equal(gets().length, 2));
    assert.equal(posts().length, 1);
    await screen.findByText('Action approved successfully');
    for (const name of ['Approve', 'Reject', 'Pause', 'Resume']) {
      assert.equal((screen.getByRole('button', { name }) as HTMLButtonElement).disabled, true, name);
    }
    release(explanation());
    await waitFor(() => assert.equal((screen.getByRole('button', { name: 'Pause' }) as HTMLButtonElement).disabled, false));
  });

  it('a failed reload drops the old ETag, so approve stays disabled', async () => {
    await open();
    const fetchBefore = globalThis.fetch;
    globalThis.fetch = (async (input: unknown, init?: RequestInit) => {
      if ((init?.method ?? 'GET') === 'GET') {
        calls.push({ method: 'GET', url: String(input), headers: new Headers(init?.headers) });
        return problem(503, 'unavailable');
      }
      return fetchBefore(input as RequestInfo, init);
    }) as typeof fetch;
    click('Approve');
    click('Confirm');
    await screen.findByText('Action approved successfully');
    await waitFor(() => assert.equal(gets().length, 2));
    await waitFor(() => assert.ok(screen.getAllByRole('alert').some((a) => a.className === 'error-message')));
    await waitFor(() => assert.equal(screen.queryByText('Loading...'), null));
    assert.equal((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled, true);
  });

  it('409 state_conflict shows the conflict message and reloads', async () => {
    onPost = () => problem(409, 'state_conflict');
    await open();
    click('Approve');
    click('Confirm');
    await screen.findByText('This action was already decided. Reload to see its current state.');
    await waitFor(() => assert.equal(gets().length, 2));
    assert.equal(posts().length, 1);
  });

  it('a non-pending action cannot be approved or rejected', async () => {
    outcome = 'success';
    await open();
    assert.ok(screen.getByText('Only pending actions can be approved or rejected.'));
    assert.equal((screen.getByRole('button', { name: 'Approve' }) as HTMLButtonElement).disabled, true);
    assert.equal((screen.getByRole('button', { name: 'Reject' }) as HTMLButtonElement).disabled, true);
    click('Approve');
    click('Reject');
    assert.equal(screen.queryByRole('button', { name: 'Confirm' }), null);
    assert.equal(posts().length, 0);
  });

  it('a double click on Confirm sends one POST', async () => {
    let release: (r: Response) => void = () => undefined;
    onPost = () => new Promise<Response>((res) => (release = res));
    await open();
    click('Approve');
    const confirm = screen.getByRole('button', { name: 'Confirm' });
    fireEvent.click(confirm);
    fireEvent.click(confirm);
    assert.equal(posts().length, 1);
    release(json(200, {}));
    await screen.findByText('Action approved successfully');
    assert.equal(posts().length, 1);
  });

  it('429 shows the Retry-After message and a further action in the cooldown does not call fetch', async () => {
    onPost = () => problem(429, 'rate_limited', { 'Retry-After': '30' });
    await open();
    click('Approve');
    click('Confirm');
    await screen.findByText('Too many requests. Try again in 30 s.');
    const before = calls.length;
    click('Pause');
    click('Confirm');
    await waitFor(() => assert.ok(screen.getByRole('alert').textContent?.startsWith('Too many requests')));
    assert.equal(calls.length, before);
  });

  it('pause calls /v1/modules/<id>/pause with its own key and no If-Match', async () => {
    await open();
    click('Pause');
    click('Confirm');
    await screen.findByText('Module paused successfully');
    assert.equal(posts()[0].url, '/v1/modules/earthworm/pause');
    assert.equal(posts()[0].headers.get('If-Match'), null);
    assert.match(posts()[0].headers.get('Idempotency-Key') ?? '', UUID_SHAPE);
  });
});
