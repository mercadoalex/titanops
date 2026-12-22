import assert from 'node:assert/strict';
import { it } from 'node:test';
import { useState } from 'react';

import './setup-dom';

// The bundler hoists external imports above local ones, so Testing Library (which reads `document`
// when it loads) must be imported dynamically, after setup-dom has installed the globals.
const { cleanup, fireEvent, render, screen } = await import('@testing-library/react');

function Counter() {
  const [n, setN] = useState(0);
  return <button onClick={() => setN(n + 1)}>clicks: {n}</button>;
}

// Proves the jsdom + React Testing Library harness works, so component tests can rely on it.
it('renders and reacts to a click in jsdom', () => {
  render(<Counter />);
  fireEvent.click(screen.getByRole('button'));
  assert.equal(screen.getByRole('button').textContent, 'clicks: 1');
  cleanup();
});

it('escapes text that looks like markup', () => {
  render(<p>{'<img src=x onerror=alert(1)>'}</p>);
  assert.equal(document.querySelector('img'), null);
  cleanup();
});
