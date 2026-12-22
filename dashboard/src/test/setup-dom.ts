// A jsdom window as globals, for component tests.
//
// Import it with `import './setup-dom'` and load `@testing-library/react` with a dynamic import
// afterwards (see harness.test.tsx): the test bundler hoists static imports of packages above it.
import { JSDOM } from 'jsdom';

const dom = new JSDOM('<!doctype html><html><body></body></html>', { url: 'http://localhost/' });
const g = globalThis as Record<string, unknown>;
const w = dom.window as unknown as Record<string, unknown>;

for (const name of [
  'window',
  'document',
  'HTMLElement',
  'HTMLInputElement',
  'HTMLButtonElement',
  'HTMLFormElement',
  'Element',
  'Node',
  'Event',
  'KeyboardEvent',
  'MouseEvent',
  'MutationObserver',
  'DocumentFragment',
  'getComputedStyle',
  'sessionStorage',
]) {
  if (name === 'window') g.window = dom.window;
  else if (name === 'document') g.document = dom.window.document;
  else g[name] = w[name];
}
// Node 22+ defines a read-only `navigator` getter on globalThis.
Object.defineProperty(globalThis, 'navigator', { value: dom.window.navigator, configurable: true });
g.IS_REACT_ACT_ENVIRONMENT = true;

export const jsdomWindow = dom.window;
