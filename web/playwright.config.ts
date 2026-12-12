import { dirname, join } from 'node:path';
import { chromium, defineConfig } from '@playwright/test';

// The playback matrix (e2e/playback.spec.ts): the server's playback fixtures
// through the web app's player in headless Chromium, in hls.js ("video") and
// in the Reeltinee engine on SwiftShader's software WebGPU ("engine"; the
// engine unpacked in public/webgpu). `npm run e2e`; CI runs it in the
// Playwright image (server-ci.yml's web-playback job). CHROMIUM_PATH picks
// another Playwright's browser.
const port = Number(process.env.E2E_PORT ?? 5199);
const executablePath = process.env.CHROMIUM_PATH ?? chromium.executablePath();
// The play starts with sound, as after a viewer's press of play.
const common = ['--autoplay-policy=no-user-gesture-required'];

export default defineConfig({
  testDir: 'e2e',
  timeout: 45_000,
  workers: 2,
  reporter: [['list']],
  use: { baseURL: `http://127.0.0.1:${port}`, trace: 'off' },
  projects: [
    { name: 'video', grepInvert: /the Reeltinee engine/, use: { launchOptions: { executablePath, args: common } } },
    {
      name: 'engine',
      grep: /the Reeltinee engine/,
      use: {
        launchOptions: {
          executablePath,
          args: [...common, '--enable-unsafe-webgpu', '--enable-features=Vulkan', '--use-angle=swiftshader',
            '--use-webgpu-adapter=swiftshader', '--use-vulkan=swiftshader', '--enable-unsafe-swiftshader'],
          env: { ...process.env, VK_ICD_FILENAMES: join(dirname(executablePath), 'vk_swiftshader_icd.json') },
        },
      },
    },
  ],
  webServer: {
    command: `npx vite --config e2e/vite.config.ts`,
    url: `http://127.0.0.1:${port}/`,
    reuseExistingServer: false,
    timeout: 60_000,
  },
});
