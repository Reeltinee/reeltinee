import { defineConfig } from 'vite';
import { fixturePlugin } from './fixtures';

// The playback matrix's page (playback/index.html), with the fixtures and the
// engine on the same origin. Started by playwright.config.ts.
export default defineConfig({
  root: import.meta.dirname + '/playback',
  // The engine's files (web/public/webgpu) are the plugin's to serve.
  publicDir: false,
  plugins: [fixturePlugin()],
  server: { port: Number(process.env.E2E_PORT ?? 5199), strictPort: true, host: '127.0.0.1' },
  logLevel: 'warn',
});
