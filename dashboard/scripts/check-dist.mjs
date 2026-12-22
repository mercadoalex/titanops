// Asserts the built dashboard keeps its Content-Security-Policy (threat model B2): dist/index.html has the
// meta CSP, the policy has no 'unsafe-inline' or 'unsafe-eval', and the page has no inline script, inline
// style or event-handler attribute. Run after `vite build` (npm run build does this).
import { readFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const html = readFileSync(join(root, 'dist', 'index.html'), 'utf8');
const problems = [];

const meta = html.match(/<meta[^>]*http-equiv="Content-Security-Policy"[^>]*>/i);
const content = meta ? meta[0].match(/content="([^"]*)"/i) : null;
if (!content) problems.push('no <meta http-equiv="Content-Security-Policy"> with content');
else {
  const csp = content[1];
  for (const want of ["default-src 'self'", "script-src 'self'", "style-src 'self'", "object-src 'none'"]) {
    if (!csp.includes(want)) problems.push(`policy lacks ${want}`);
  }
  if (/unsafe-inline|unsafe-eval/.test(csp)) problems.push('policy allows unsafe-inline or unsafe-eval');
}
for (const m of html.matchAll(/<script\b([^>]*)>/gi)) {
  if (!/\bsrc="/.test(m[1])) problems.push('inline <script> in index.html');
}
if (/<style\b/i.test(html)) problems.push('inline <style> in index.html');
if (/\sstyle=/i.test(html)) problems.push('style attribute in index.html');
if (/\son[a-z]+=/i.test(html)) problems.push('event-handler attribute in index.html');

if (problems.length > 0) {
  console.error('dist/index.html check failed:\n- ' + problems.join('\n- '));
  process.exit(1);
}
console.log('dist/index.html: CSP meta present, no inline script or style');
