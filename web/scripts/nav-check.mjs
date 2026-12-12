// A real-browser check of the app's navigation at computer and phone widths,
// against a build (dist/) and a made-up /api/v1, with no server: the top
// bar's Home, Live TV, Movies and Shows, then Search and Settings, all on
// screen and in that order with nothing overflowing; a phone's bottom bar of
// the same four with touch-sized targets; each section current where it
// should be; and old /library addresses landing on Movies or Shows.
//
//   npm run build && node scripts/nav-check.mjs              (from web/, with Playwright installed)
//   OUT=/tmp/shots node scripts/nav-check.mjs                 also writes a screenshot per width
//
// Playwright isn't one of the app's dependencies: run it where it is (the
// product host has it preinstalled). Exits 1 on any failed check.

/* global process, console, URL, document, window */

import { createServer } from 'node:http';
import { createReadStream, existsSync, mkdirSync, statSync } from 'node:fs';
import { createRequire } from 'node:module';
import { extname, join, resolve } from 'node:path';

// require() rather than import: it also finds a Playwright installed globally (NODE_PATH).
const { chromium } = createRequire(import.meta.url)('playwright');

const DIST = resolve(process.env.DIST || 'dist');
const OUT = process.env.OUT || '';
const TYPES = { '.js': 'text/javascript', '.css': 'text/css', '.html': 'text/html', '.svg': 'image/svg+xml', '.woff2': 'font/woff2', '.png': 'image/png', '.webmanifest': 'application/manifest+json' };

const source = { id: 'src', name: 'Made-up source', kind: 'fake' };
const film = (n) => ({ ref: `src:m${n}`, kind: 'movie', title: `Film ${n}`, source });
const API = {
  '/server': { name: 'Reeltinee', version: 'check' },
  '/me': { id: 'u1', username: 'sam', display_name: 'Sam Rivera', email: '', is_admin: false },
  '/me/preferences': { first_run_done: true, intro: 'off' },
  '/me/notifications': { unseen: 0, items: [], push: false },
  '/home': { rows: [{ id: 'favorites', title: 'Favorites', items: Array.from({ length: 10 }, (_, i) => film(i + 1)) }] },
  '/library/landing': {
    genres: [{ name: 'Comedy', count: 4 }],
    decades: [{ decade: 1990, label: '1990s', count: 2 }],
    collections: [{ ref: 'src:bs1', name: 'A Collection', count: 2, owned_count: 2, images: [], source }],
    favorites_count: 10,
  },
  '/sports': { scores_source: '', sports: [], games: [] },
  '/favorites': { items: Array.from({ length: 10 }, (_, i) => film(i + 1)) },
  '/guide': { channels: [] },
  '/categories': { categories: [] },
  '/dvr': { enabled: false },
};

function serve() {
  return new Promise((ok) => {
    const s = createServer((req, res) => {
      let f = join(DIST, decodeURIComponent(req.url.split('?')[0]));
      if (!f.startsWith(DIST) || !existsSync(f) || statSync(f).isDirectory()) f = join(DIST, 'index.html');
      res.writeHead(200, { 'content-type': TYPES[extname(f)] || 'application/octet-stream' });
      createReadStream(f).pipe(res);
    }).listen(0, '127.0.0.1', () => ok(s));
  });
}

const failures = [];
function check(ok, what) {
  console.log((ok ? 'ok   ' : 'FAIL ') + what);
  if (!ok) failures.push(what);
}

const WIDTHS = [
  { name: 'computer 1440', width: 1440, height: 900, phone: false },
  { name: 'laptop 1024', width: 1024, height: 768, phone: false },
  { name: 'narrow 640', width: 640, height: 800, phone: false },
  { name: 'phone 390', width: 390, height: 844, phone: true },
];
const SECTIONS = ['Home', 'Live TV', 'Movies', 'Shows'];

const server = await serve();
const origin = `http://127.0.0.1:${server.address().port}`;
const browser = await chromium.launch();
try {
  for (const w of WIDTHS) {
    const ctx = await browser.newContext({ viewport: { width: w.width, height: w.height }, isMobile: w.phone, hasTouch: w.phone });
    await ctx.route('**/api/v1/**', (route) => {
      const p = new URL(route.request().url()).pathname.replace('/api/v1', '');
      if (p === '/auth/refresh') return route.fulfill({ json: { expires_in: 3600 } });
      if (route.request().method() !== 'GET') return route.fulfill({ status: 204 });
      if (p in API) return route.fulfill({ json: API[p] });
      if (p.startsWith('/images/') || p.startsWith('/image')) return route.fulfill({ status: 404, body: '' });
      return route.fulfill({ json: { items: [] } });
    });
    const page = await ctx.newPage();
    const errors = [];
    page.on('pageerror', (e) => errors.push(process.env.STACKS ? e.stack : String(e)));
    await page.goto(origin + '/');
    const bar = w.phone ? page.locator('nav[aria-label="Main"]').last() : page.locator('header nav[aria-label="Main"]').first();
    await bar.waitFor();

    const names = await bar.evaluate((nav) =>
      [...nav.querySelectorAll('a')].filter((a) => a.offsetParent !== null).map((a) => a.getAttribute('aria-label') || a.textContent.trim()),
    );
    const want = w.phone ? SECTIONS : [...SECTIONS, 'Search', 'Settings'];
    check(JSON.stringify(names) === JSON.stringify(want), `${w.name}: links ${JSON.stringify(names)}`);

    const boxes = await bar.evaluate((nav) =>
      [...nav.querySelectorAll('a')].filter((a) => a.offsetParent !== null).map((a) => {
        const r = a.getBoundingClientRect();
        return { left: r.left, right: r.right, width: r.width, height: r.height };
      }),
    );
    check(boxes.every((b) => b.left >= 0 && b.right <= w.width), `${w.name}: every link on screen`);
    check(boxes.every((b, i) => i === 0 || b.left >= boxes[i - 1].right), `${w.name}: no link overlaps the one before`);
    if (w.phone) check(boxes.every((b) => b.width >= 44 && b.height >= 44), `${w.name}: tabs at least 44 px`);
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    check(overflow <= 0, `${w.name}: no sideways scroll (${overflow} px)`);
    if (w.phone) {
      const header = await page.evaluate(() => [...document.querySelectorAll('a[aria-label="Search"], a[aria-label="Settings"]')].filter((a) => a.offsetParent !== null).length);
      check(header === 2, `${w.name}: search and Settings in the phone's header`);
    }
    if (OUT) {
      mkdirSync(OUT, { recursive: true });
      await page.screenshot({ path: join(OUT, `nav-${w.width}.png`) });
    }

    const current = () => bar.evaluate((nav) => [...nav.querySelectorAll('a[aria-current="page"]')].map((a) => a.textContent.trim()));
    check(JSON.stringify(await current()) === '["Home"]', `${w.name}: Home current on Home`);
    await bar.getByRole('link', { name: 'Movies', exact: true }).click();
    await page.waitForURL('**/movies');
    check(JSON.stringify(await current()) === '["Movies"]', `${w.name}: Movies opens /movies, current`);
    check((await page.locator('h1').first().textContent()).trim() === 'Movies', `${w.name}: the Movies page`);
    await bar.getByRole('link', { name: 'Shows', exact: true }).click();
    await page.waitForURL('**/series');
    check(JSON.stringify(await current()) === '["Shows"]', `${w.name}: Shows opens /series, current`);
    await bar.getByRole('link', { name: 'Live TV', exact: true }).click();
    await page.waitForURL('**/channels*');
    check(JSON.stringify(await current()) === '["Live TV"]', `${w.name}: Live TV opens the guide, current`);

    await page.goto(origin + '/library?show=series&favorites=1');
    await page.waitForURL('**/series?favorites=1');
    check(true, `${w.name}: /library?show=series&favorites=1 lands on /series?favorites=1`);
    await page.goto(origin + '/library');
    await page.waitForURL(/\/movies$/);
    check(true, `${w.name}: /library lands on /movies`);
    check(errors.length === 0, `${w.name}: no page errors ${errors.join('; ')}`);
    await ctx.close();
  }
} catch (e) {
  failures.push(String(e));
  console.log('FAIL ' + e);
} finally {
  await browser.close();
  server.close();
}
if (failures.length) {
  console.log(`${failures.length} failed`);
  process.exit(1);
}
console.log('all passed');
