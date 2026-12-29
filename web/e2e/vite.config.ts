import tailwindcss from '@tailwindcss/vite';
import { defineConfig } from 'vite';
import { fixturePlugin } from './fixtures';

// Serve the app and e2e/playback on the same origin as the fixtures and engine.
export default defineConfig({
  root: import.meta.dirname + '/..',
  // The engine's files (web/public/webgpu) are the plugin's to serve.
  publicDir: false,
  plugins: [tailwindcss(), fixturePlugin()],
  server: { port: Number(process.env.E2E_PORT ?? 5199), strictPort: true, host: '127.0.0.1' },
  logLevel: 'warn',
});
