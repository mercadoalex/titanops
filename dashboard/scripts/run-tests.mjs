// Test runner without a test framework dependency: bundle every src/**/*.test.ts(x) with esbuild
// (the version Vite already ships) and run the bundles with `node --test`.
import { spawnSync } from 'node:child_process';
import { readdirSync, rmSync, statSync } from 'node:fs';
import { dirname, join, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { build } from 'esbuild';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const srcDir = join(root, 'src');
const outDir = join(root, '.test-build');

function findTests(dir) {
  const found = [];
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) found.push(...findTests(p));
    else if (/\.test\.tsx?$/.test(name)) found.push(p);
  }
  return found;
}

const filter = process.argv.slice(2);
const entries = findTests(srcDir).filter((f) => filter.length === 0 || filter.some((x) => f.includes(x)));
if (entries.length === 0) {
  console.error('no test files found');
  process.exit(1);
}

rmSync(outDir, { recursive: true, force: true });
await build({
  entryPoints: entries,
  outdir: outDir,
  outbase: srcDir,
  bundle: true,
  platform: 'node',
  format: 'esm',
  target: 'node22',
  // Dependencies (react, jsdom, @testing-library) stay in node_modules; only our code is bundled.
  packages: 'external',
  jsx: 'automatic',
  sourcemap: 'inline',
  logLevel: 'warning',
  outExtension: { '.js': '.mjs' },
});

const outputs = entries.map((f) => join(outDir, relative(srcDir, f)).replace(/\.tsx?$/, '.mjs'));
const res = spawnSync(process.execPath, ['--enable-source-maps', '--test', ...outputs], { stdio: 'inherit', cwd: root });
rmSync(outDir, { recursive: true, force: true });
process.exit(res.status ?? 1);
