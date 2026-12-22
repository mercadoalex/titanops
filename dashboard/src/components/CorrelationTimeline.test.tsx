import assert from 'node:assert/strict';
import { afterEach, beforeEach, describe, it } from 'node:test';

import '../test/setup-dom';
import { resetClientStateForTests } from '../api/client';
import { setToken } from '../api/auth';
import { CorrelationTimeline } from './CorrelationTimeline';

const { cleanup, render, screen } = await import('@testing-library/react');

const realFetch = globalThis.fetch;
let urls: string[] = [];

beforeEach(() => {
  urls = [];
  sessionStorage.clear();
  setToken('tok-0123456789abcdef0123');
  resetClientStateForTests();
  globalThis.fetch = (async (input: unknown) => {
    urls.push(String(input));
    const body = {
      items: [
        {
          id: '0190f3a0-0000-7000-8000-000000000001',
          modules: ['earthworm', 'tlapix'],
          confidence: 73,
          narrative: '<img src=x onerror=alert(1)>',
          matched_attributes: ['pod'],
          detected_at: '2026-12-22T00:00:00Z',
          action_taken: false,
        },
      ],
    };
    return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
  }) as typeof fetch;
});

afterEach(() => {
  cleanup();
  globalThis.fetch = realFetch;
});

describe('CorrelationTimeline', () => {
  it('asks /v1/incidents with detected_after and renders the narrative as text without approve controls', async () => {
    const before = Date.now();
    render(<CorrelationTimeline />);
    await screen.findByText('Confidence: 73%');
    const u = new URL(urls[0], 'http://x');
    assert.equal(u.pathname, '/v1/incidents');
    assert.equal(u.searchParams.get('page_size'), '50');
    const after = Date.parse(u.searchParams.get('detected_after') ?? '');
    assert.ok(Math.abs(after - (before - 60 * 60000)) < 5000);
    assert.ok(screen.getByText('<img src=x onerror=alert(1)>'));
    assert.equal(document.querySelector('img'), null);
    assert.equal(screen.queryByRole('button', { name: 'Approve' }), null);
  });
});
