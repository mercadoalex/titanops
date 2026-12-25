import assert from 'node:assert/strict';
import { afterEach, beforeEach, describe, it } from 'node:test';

import '../test/setup-dom';
import { resetClientStateForTests } from '../api/client';
import { setToken } from '../api/auth';
import { AuditTrail } from './AuditTrail';

const { cleanup, fireEvent, render, screen, waitFor } = await import('@testing-library/react');

const realFetch = globalThis.fetch;
let urls: string[] = [];

function entry(n: number) {
  return { time: '2026-12-22T00:00:00Z', module: 'earthworm', action_type: `type-${n}`, outcome: 'success' };
}

beforeEach(() => {
  urls = [];
  sessionStorage.clear();
  setToken('tok-0123456789abcdef0123');
  resetClientStateForTests();
  globalThis.fetch = (async (input: unknown) => {
    const url = String(input);
    urls.push(url);
    const q = new URL(url, 'http://x').searchParams;
    const cursor = q.get('cursor');
    let body: unknown;
    if (cursor === null) body = { items: [entry(1)], next_cursor: 'c2' };
    else if (cursor === 'c2') body = { items: [entry(2)], next_cursor: 'c3' };
    else body = { items: [entry(3)] };
    return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
  }) as typeof fetch;
});

afterEach(() => {
  cleanup();
  globalThis.fetch = realFetch;
});

const params = (u: string) => new URL(u, 'http://x').searchParams;
const last = () => params(urls[urls.length - 1]);
const btn = (name: RegExp) => screen.getByRole('button', { name }) as HTMLButtonElement;

describe('AuditTrail', () => {
  it('pages with next_cursor, goes back with the cursor stack, and resets on a filter change', async () => {
    render(<AuditTrail />);
    await screen.findByText('type-1');
    assert.equal(last().get('page_size'), '20');
    assert.equal(last().get('cursor'), null);
    assert.equal(btn(/Previous/).disabled, true);

    fireEvent.click(btn(/Next/));
    await screen.findByText('type-2');
    assert.equal(last().get('cursor'), 'c2');

    fireEvent.click(btn(/Next/));
    await screen.findByText('type-3');
    assert.equal(last().get('cursor'), 'c3');
    // The last page has no next_cursor.
    await waitFor(() => assert.equal(btn(/Next/).disabled, true));

    fireEvent.click(btn(/Previous/));
    await screen.findByText('type-2');
    assert.equal(last().get('cursor'), 'c2');

    fireEvent.change(screen.getByLabelText(/Module/), { target: { value: 'tlapix' } });
    await waitFor(() => assert.equal(last().get('module'), 'tlapix'));
    assert.equal(last().get('cursor'), null);
    await screen.findByText('type-1');
    assert.equal(btn(/Previous/).disabled, true);
  });
});
