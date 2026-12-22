import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

// The dev and preview servers listen on 127.0.0.1 only. vite 5.4 has an advisory for a
// network-exposed dev server (GHSA-p4f5-76q4-ffq7, see .github/security-exceptions.yml), so the
// default must not expose it. Use an SSH tunnel instead of host: true when you need remote access.
export default defineConfig({
  plugins: [react()],
  server: {
    host: '127.0.0.1',
    strictPort: true,
    proxy: {
      '/v1': 'http://localhost:8080',
      // Legacy aliases, still used until the components move to /v1.
      '/api': 'http://localhost:8080',
    },
  },
  preview: {
    host: '127.0.0.1',
  },
});
