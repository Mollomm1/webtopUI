import { fileURLToPath, URL } from 'node:url';
import tailwindcss from '@tailwindcss/vite';
import react from '@vitejs/plugin-react';
import { defineConfig, type ProxyOptions } from 'vite';

// The Go manager. Override with WEBTOPUI_DEV_BACKEND=http://host:port.
const backend = process.env.WEBTOPUI_DEV_BACKEND ?? 'http://localhost:8080';

// Keep the browser's Host header so the manager's same-origin (CSRF/Origin)
// checks see the dev server origin.
const proxy: ProxyOptions = { target: backend, ws: true, xfwd: true, changeOrigin: false };

export default defineConfig({
  base: '/',
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) },
  },
  server: {
    port: 5173,
    strictPort: true,
    proxy: {
      '/api': proxy,
      '/s/': proxy,
      '/healthz': proxy,
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    sourcemap: false,
    rolldownOptions: {
      output: {
        // React and TanStack change less often than the app: their own chunk
        // keeps the entry under the size warning and caches across releases.
        codeSplitting: {
          groups: [{ name: 'vendor', test: /node_modules[\\/](react|react-dom|scheduler|@tanstack)[\\/]/ }],
        },
      },
    },
  },
});
