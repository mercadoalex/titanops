import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import type { Plugin } from 'vite';

// Content-Security-Policy for the built dashboard (threat model B2). Build only: the React dev preamble
// is an inline script, so the dev server cannot enforce it. The bundle has no inline script or style, and
// the dashboard talks only to its own origin (/v1).
const CSP = [
  "default-src 'self'",
  "script-src 'self'",
  "style-src 'self'",
  "img-src 'self' data:",
  "connect-src 'self'",
  "object-src 'none'",
  "base-uri 'none'",
  "form-action 'self'",
].join('; ');

function cspPlugin(): Plugin {
  return {
    name: 'titanops-csp',
    apply: 'build',
    transformIndexHtml() {
      return [
        {
          tag: 'meta',
          attrs: { 'http-equiv': 'Content-Security-Policy', content: CSP },
          injectTo: 'head-prepend',
        },
      ];
    },
  };
}

// The dev and preview servers listen on 127.0.0.1 only. vite 5.4 has an advisory for a
// network-exposed dev server (GHSA-p4f5-76q4-ffq7, see .github/security-exceptions.yml), so the
// default must not expose it. Use an SSH tunnel instead of host: true when you need remote access.
export default defineConfig({
  plugins: [react(), cspPlugin()],
  server: {
    host: '127.0.0.1',
    strictPort: true,
    proxy: {
      '/v1': 'http://localhost:8080',
    },
  },
  preview: {
    host: '127.0.0.1',
  },
});
