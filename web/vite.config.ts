import { Features } from 'lightningcss';
import tailwindcss from '@tailwindcss/vite';
import { defineConfig } from 'vitest/config';

// The Go server serves dist/ (server/internal/webui). During development,
// `npm run dev` proxies the API to a server on :8080.
export default defineConfig({
  plugins: [tailwindcss()],
  // :dir() must follow the title text. Inferring it from the page language
  // would put the fade on the wrong side for mixed-language libraries.
  css: { lightningcss: { exclude: Features.DirSelector } },
  build: {
    target: 'es2022',
    // No inlined assets: everything is a file under /assets, so the CSP
    // needs no data: or inline sources.
    assetsInlineLimit: 0,
    modulePreload: { polyfill: false },
    // hls.js (about 580 kB, loaded only by the player) is the one big chunk.
    chunkSizeWarningLimit: 600,
  },
  server: {
    proxy: { '/api': 'http://localhost:8080' },
  },
  test: {
    environment: 'jsdom',
    include: ['src/**/*.test.{ts,tsx}'],
    setupFiles: ['src/test/setup.ts'],
    // npm test -- --coverage: a report, never a gate.
    coverage: {
      provider: 'v8',
      include: ['src/**/*.{ts,tsx}'],
      exclude: ['src/**/*.test.{ts,tsx}', 'src/test/**'],
      reporter: ['text-summary', 'json-summary'],
    },
  },
});
