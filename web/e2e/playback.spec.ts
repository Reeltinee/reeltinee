import { existsSync } from 'node:fs';
import { join } from 'node:path';
import { expect, test, type Page, type TestInfo } from '@playwright/test';
import { readManifest, type FixtureEntry } from './fixtures';
import type { FixtureResult, PlayOptions } from './playback/page';

/**
 * The playback matrix (server/internal/playback/testdata/fixtures): every
 * delivery mode the web app is handed, played through its own player in
 * headless Chromium, in hls.js (or the video element, for a file) and in the
 * Reeltinee engine. Each must show its first picture and send sound within
 * START_MS, then play on.
 */
const START_MS = 8000;
const ENGINE_START_MS = 15_000;

/**
 * The modes the engine plays: a channel's raw ingest (every channel, when the
 * engine is on), a catch-up copy, a file (lib/player.ts start: forNew).
 */
const ENGINE = ['live-raw', 'vod-copy-ts', 'direct'];
/** Modes only the engine is ever handed, with why. */
const ENGINE_ONLY: Record<string, string> = {
  'live-raw': 'raw ingest is asked for (raw) only when the engine is on',
  'vod-copy-ts': 'a catch-up copy plays only in the engine',
};

const modes = readManifest().modes;
const engineFiles = existsSync(join(import.meta.dirname, '../public/webgpu/reeltinee-webgpu.js'));

test('every delivery mode is played', () => {
  const played = new Set([...modes.filter((e) => !(e.mode in ENGINE_ONLY)).map((e) => e.mode), ...ENGINE]);
  for (const e of modes) expect(played.has(e.mode), `${e.mode} is in no matrix`).toBe(true);
  for (const m of ENGINE) expect(modes.map((e) => e.mode)).toContain(m);
});

async function play(page: Page, info: TestInfo, e: FixtureEntry, ticket: Record<string, unknown>, opts: PlayOptions, startMs: number) {
  await page.goto('/e2e/playback/');
  await page.evaluate(([t, o]) => window.armFixture(t, o), [ticket, opts] as const);
  await page.click('#go');
  const read = () => page.evaluate(() => window.fx);
  let fx: FixtureResult = await read();
  const sound = (r: FixtureResult) => (opts.engine ? r.audioPeak > 0.05 : r.audioBytes > 0);
  await expect
    .poll(async () => {
      fx = await read();
      if (fx.error) return 'error: ' + fx.error;
      // A channel's position in the engine is the window's: its sound runs on instead.
      const moving = opts.engine && e.live ? fx.soundMs >= 500 : fx.currentTime > 0.5;
      return fx.firstFrameMs !== null && sound(fx) && moving ? 'playing' : 'waiting';
    }, { timeout: startMs, intervals: [100] })
    .toBe('playing')
    .catch((err: unknown) => {
      throw new Error(`${e.mode} didn't start within ${startMs} ms: ${JSON.stringify(fx)}`, { cause: err });
    });
  // It plays on: another second of picture and sound.
  const t = fx.currentTime;
  const bytes = fx.audioBytes;
  const sounded = fx.soundMs;
  if (!(opts.engine && e.live)) {
    await expect.poll(async () => ((fx = await read()), fx.currentTime - t), { timeout: 4000 }).toBeGreaterThan(0.9);
  }
  if (opts.engine) {
    await expect.poll(async () => ((fx = await read()), fx.soundMs - sounded), { timeout: 4000 }).toBeGreaterThanOrEqual(900);
  } else {
    expect(fx.audioBytes).toBeGreaterThan(bytes);
  }
  expect(fx.error).toBe('');
  info.annotations.push({ type: 'first frame', description: `${fx.firstFrameMs} ms (${fx.mode})` });
  console.log(`${e.mode}: first picture ${fx.firstFrameMs} ms in ${fx.mode}, sound ${opts.engine ? 'peak ' + fx.audioPeak.toFixed(2) : fx.audioBytes + ' bytes'}`);
  return fx;
}

const base = (e: FixtureEntry, info: TestInfo) => `/fx/${info.workerIndex}-${info.retry}-${Date.now()}/${e.mode}/`;

test.describe('hls.js and the video element', () => {
  for (const e of modes.filter((e) => !(e.mode in ENGINE_ONLY))) {
    test(`${e.mode}: ${e.summary}`, async ({ page }, info) => {
      const b = base(e, info);
      const ticket: Record<string, unknown> = { ...e.ticket, id: e.mode, url: b + String(e.ticket.url), duration_ms: e.live ? 0 : Math.round(e.duration_seconds * 1000) };
      delete ticket.raw_url;
      delete ticket.probe_url;
      const fx = await play(page, info, e, ticket, {}, START_MS);
      expect(fx.mode).toBe(e.ticket.method === 'direct' ? 'direct' : 'hls.js');
      expect([fx.width, fx.height]).toEqual([e.video.width, e.video.height]);
    });
  }
});

test.describe('the Reeltinee engine', () => {
  test.skip(!engineFiles && !process.env.CI, 'the engine is not unpacked in web/public/webgpu');
  for (const e of modes.filter((e) => ENGINE.includes(e.mode))) {
    test(`${e.mode} in the engine: ${e.summary}`, async ({ page }, info) => {
      expect(engineFiles, 'web/public/webgpu holds the engine').toBe(true);
      expect(e.probe, `${e.mode} has the server's probe answers`).toBeTruthy();
      const b = base(e, info);
      const url = b + String(e.ticket.url);
      const ticket: Record<string, unknown> = {
        ...e.ticket, id: e.mode, url, raw_url: url, probe_url: b + String(e.probe),
        duration_ms: e.live ? 0 : Math.round(e.duration_seconds * 1000),
      };
      const fx = await play(page, info, e, ticket, { engine: true, catchup: e.mode === 'vod-copy-ts' }, ENGINE_START_MS);
      expect(fx.mode).toBe('webgpu');
      expect(fx.picture).toBe('picture');
    });
  }
});
