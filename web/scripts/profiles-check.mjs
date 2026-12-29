// A real-browser check of profiles (server/docs/profiles.md) against a build
// (dist/) and a made-up /api/v1 built from the contract's fixtures
// (src/test/profiles-fixtures): Sam (a grown-up with PIN 4821), Alex (a
// grown-up without one) and Mia (kids). At a computer's and a phone's width:
//
// - with the capability off, no picker and no person in the header;
// - "Who's watching?" at launch, Sam's PIN, and no picker again in the tab;
// - the header's person and its menu, Settings, Profiles and its add form;
// - switching to Mia: the header follows, another tab leaves its player and
//   asks who is watching, Settings waits for a grown-up's PIN, and leaving
//   Mia takes one;
// - a switch whose answers are lost: everything is covered, nothing opens
//   without a PIN, and it can be finished;
// - axe-core (WCAG 2.x A/AA) on the picker, the menu, Profiles and the kids lock.
//
//   npm run build && node scripts/profiles-check.mjs        (from web/, with Playwright installed)
//   OUT=/tmp/shots node scripts/profiles-check.mjs           also writes screenshots
//
// Playwright isn't one of the app's dependencies: run it where it is. Exits 1 on any failed check.

/* global process, console, URL, document, window, axe, sessionStorage */

import { createServer } from 'node:http';
import { createReadStream, existsSync, mkdirSync, readFileSync, statSync } from 'node:fs';
import { createRequire } from 'node:module';
import { extname, join, resolve } from 'node:path';

const require = createRequire(import.meta.url);
const { chromium } = require('playwright');

const DIST = resolve(process.env.DIST || 'dist');
const OUT = process.env.OUT || '';
const FIX = resolve('src/test/profiles-fixtures');
const AXE = readFileSync(require.resolve('axe-core/axe.min.js'), 'utf8');
const TYPES = { '.js': 'text/javascript', '.css': 'text/css', '.html': 'text/html', '.svg': 'image/svg+xml', '.woff2': 'font/woff2', '.png': 'image/png', '.webmanifest': 'application/manifest+json' };
const fixture = (n) => JSON.parse(readFileSync(join(FIX, n + '.json'), 'utf8'));

/** One household's state, shared by every tab of a browser, as the server's would be. */
function household(on) {
  const server = on ? fixture('server') : { ...fixture('server'), capabilities: [] };
  const list = fixture('profiles');
  const grown = fixture('me-grown-up');
  const PINS = { pr_01JF3QA: '4821' };
  let active = list.active_profile_id;
  let prepared = null;
  let made = 0;
  const me = () => {
    if (!on) return { ...grown, household: undefined, profile: undefined, permissions: undefined, grant: undefined };
    const p = list.profiles.find((x) => x.id === active);
    const kids = p.kind === 'kids';
    return {
      ...grown,
      kids: kids || undefined,
      pin_set: p.pin_set,
      profile: p,
      permissions: { manage_profiles: !kids, record: !kids, keep: !kids, report_problems: !kids, admin: false },
    };
  };
  const err = (status, code, message) => ({ status, json: { error: { code, message } } });
  return {
    handle(method, path, body) {
      if (path === '/server') return { json: server };
      if (path === '/me') return { json: me() };
      if (path === '/auth/refresh') return { json: { expires_in: 3600, refresh_expires_in: 86400, session_id: 's' } };
      if (!on && path.startsWith('/profiles')) return err(404, 'profiles_off', 'profiles are off');
      if (path === '/profiles' && method === 'GET') return { json: { ...list, active_profile_id: active } };
      if (path === '/profiles/switch') {
        const to = list.profiles.find((x) => x.id === body.profile_id);
        const from = list.profiles.find((x) => x.id === active);
        if (!to) return err(404, 'profile_not_found', 'no such profile');
        if (to.kind === 'grown_up' && to.pin_set) {
          if (!body.pin) return err(403, 'pin_required', 'PIN needed');
          if (body.pin !== PINS[to.id]) return err(403, 'wrong_pin', 'wrong PIN');
        } else if (from.kind === 'kids' && from.id !== to.id) {
          if (!body.pin) return err(403, 'grown_up_pin_required', "leaving a kids profile needs a grown-up's PIN");
          if (!Object.values(PINS).includes(body.pin)) return err(403, 'wrong_pin', 'wrong PIN');
        }
        prepared = { token: 'ks_' + ++made, to: to.id, done: false };
        return { json: { switch_token: prepared.token, expires_in: 120, profile: to } };
      }
      if (path === '/profiles/switch/confirm') {
        if (body.switch_token !== prepared?.token) return err(404, 'switch_not_found', 'no such switch');
        prepared.done = true;
        active = prepared.to;
        return { json: { expires_in: 900, refresh_expires_in: 2592000, session_id: prepared.token, user: me() } };
      }
      if (path === '/profiles/switch/cancel') {
        const status = body.switch_token !== prepared?.token ? 'unknown' : prepared.done ? 'committed' : 'canceled';
        if (status === 'canceled') prepared = null;
        return { json: { status } };
      }
      if (path === '/me/pin/verify') return body.pin === PINS[active] ? { status: 204 } : err(403, 'wrong_pin', 'wrong PIN');
      if (path === '/profiles/grown-up-pin/verify') return Object.values(PINS).includes(body.pin) ? { status: 204 } : err(403, 'wrong_pin', 'wrong PIN');
      if (path === '/me/preferences') return { json: { first_run_done: true } };
      if (path === '/me/notifications') return { json: { unseen: 0, items: [], push: false } };
      if (path === '/categories') return { json: { categories: [{ id: 'k', name: 'Kids' }, { id: 'f', name: 'Family' }, { id: 'n', name: 'News' }] } };
      if (path === '/guide') return { json: { channels: [] } };
      if (path === '/sports') return { json: { scores_source: '', sports: [], games: [] } };
      if (path === '/dvr') return { json: { enabled: false } };
      if (path === '/home') return { json: { rows: [] } };
      if (method !== 'GET') return { status: 204 };
      return { json: { items: [] } };
    },
  };
}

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

/** net.down: what a request comes to while the connection is out, by its path; null lets it through. */
async function context(browser, w, on, net = { down: () => null }) {
  const ctx = await browser.newContext({ viewport: { width: w.width, height: w.height }, isMobile: w.phone, hasTouch: w.phone, reducedMotion: 'reduce' });
  const h = household(on);
  await ctx.route('**/api/v1/**', (route) => {
    const req = route.request();
    const p = new URL(req.url()).pathname.replace('/api/v1', '');
    if (p.startsWith('/image')) return route.fulfill({ status: 404, body: '' });
    const lost = net.down(p);
    if (lost === 'request') return route.abort();
    let body;
    try {
      body = req.postDataJSON() ?? {};
    } catch {
      body = {};
    }
    const r = h.handle(req.method(), p, body);
    if (lost === 'answer') return route.abort();
    return r.json !== undefined ? route.fulfill({ status: r.status ?? 200, json: r.json }) : route.fulfill({ status: r.status ?? 204, body: '' });
  });
  // No launch intro (lib/intro.ts): it covers the first load.
  await ctx.addInitScript(() => {
    try {
      sessionStorage.setItem('reeltinee.introShown', '1');
    } catch {
      // Storage off.
    }
  });
  return ctx;
}

/** axe on what this check is about (`within`, a selector): the pages behind it have their own checks. */
async function axeCheck(page, what, within) {
  await page.addScriptTag({ content: AXE });
  const r = await page.evaluate(async (sel) => {
    const res = await axe.run(sel ? { include: [sel] } : document, { resultTypes: ['violations'], runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] } });
    return res.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(' ')).join(', ')}`);
  }, within ?? null);
  check(r.length === 0, `${what}: axe ${r.length ? r.join('; ') : 'clean'}`);
}

async function shot(page, name) {
  if (!OUT) return;
  mkdirSync(OUT, { recursive: true });
  await page.screenshot({ path: join(OUT, name + '.png') });
}

/** Types in the dialog on top; one below it can't be used. */
async function enterPin(page, pin) {
  await page.getByLabel('PIN', { exact: true }).last().fill(pin);
  await page.getByRole('button', { name: 'Continue' }).last().click();
}

const visible = (page, name) => page.getByRole('button', { name }).locator('visible=true');

const WIDTHS = [
  { name: 'computer', width: 1440, height: 900, phone: false },
  { name: 'phone', width: 390, height: 844, phone: true },
];

const server = await serve();
const origin = `http://127.0.0.1:${server.address().port}`;
const browser = await chromium.launch();
try {
  for (const w of WIDTHS) {
    const tag = (s) => `${w.name}: ${s}`;
    // The capability off: today's app.
    {
      const ctx = await context(browser, w, false);
      const page = await ctx.newPage();
      await page.goto(origin + '/search');
      await page.getByRole('link', { name: 'Settings' }).first().waitFor();
      await page.waitForTimeout(400);
      check((await page.getByRole('dialog', { name: "Who's watching?" }).count()) === 0, tag('off: no picker'));
      check((await page.getByRole('button', { name: /profile menu/ }).count()) === 0, tag('off: no person in the header'));
      await ctx.close();
    }

    const net = { down: () => null };
    const ctx = await context(browser, w, true, net);
    const page = await ctx.newPage();
    const errors = [];
    page.on('pageerror', (e) => errors.push(String(e)));
    await page.goto(origin + '/search');
    const picker = page.getByRole('dialog', { name: "Who's watching?" });
    await picker.waitFor();
    await page.locator('[data-profile]').first().waitFor();
    await page.getByRole('button', { name: 'Sam, PIN' }).waitFor();
    await shot(page, `${w.name}-1-picker`);
    await axeCheck(page, tag('picker'), '[role="dialog"]');
    const targets = await page.locator('[data-profile]').evaluateAll((els) => els.map((e) => e.getBoundingClientRect()).map((r) => Math.min(r.width, r.height)));
    check(targets.every((t) => t >= 44), tag(`picker targets at least 44 px (${targets.map(Math.round).join(', ')})`));

    await page.getByRole('button', { name: 'Sam, PIN' }).click();
    await page.getByRole('heading', { name: "Enter Sam's PIN" }).waitFor();
    await shot(page, `${w.name}-2-pin`);
    await enterPin(page, '1111');
    await page.getByText("That PIN isn't right. Try again.").waitFor();
    check(true, tag('a wrong PIN is refused'));
    await enterPin(page, '4821');
    await picker.waitFor({ state: 'detached' });
    check(true, tag("Sam's PIN closes the picker"));
    await page.reload();
    await visible(page, 'Sam, profile menu').waitFor();
    await page.waitForTimeout(400);
    check((await picker.count()) === 0, tag('no picker again in this tab'));

    // The header's person and its menu.
    await visible(page, 'Sam, profile menu').click();
    const menu = page.getByRole('menu', { name: 'Profile' });
    await menu.waitFor();
    const items = await menu.getByRole('menuitem').allTextContents();
    check(JSON.stringify(items) === JSON.stringify(['Switch profile', 'Manage profiles', 'Account']), tag(`menu ${JSON.stringify(items)}`));
    await shot(page, `${w.name}-3-menu`);
    await axeCheck(page, tag('menu'), '[role="menu"]');
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    check(overflow <= 0, tag(`no sideways scroll with the menu open (${overflow} px)`));
    await menu.getByRole('menuitem', { name: 'Manage profiles' }).click();
    await page.getByRole('list', { name: 'Profiles' }).waitFor();
    await shot(page, `${w.name}-4-profiles`);
    await axeCheck(page, tag('Settings, Profiles'));
    await page.getByRole('button', { name: 'Add profile' }).click();
    const form = page.getByRole('form', { name: 'Add a profile' });
    await form.getByLabel('Name').fill('Leo');
    await form.getByRole('radio', { name: 'Kids' }).click();
    await form.getByRole('radio', { name: 'panda' }).click();
    await form.getByRole('checkbox', { name: 'Kids' }).waitFor();
    await form.scrollIntoViewIfNeeded();
    await shot(page, `${w.name}-5-add`);
    await axeCheck(page, tag('add a profile'));
    await form.getByRole('button', { name: 'Cancel' }).click();

    // A second tab, playing something, follows a switch.
    const other = await ctx.newPage();
    // Its player's own errors don't count: the made-up API has no film for it to play.
    await other.goto(origin + '/play/src:m1');
    await other.waitForTimeout(800);

    // Switch to Mia from the menu: no PIN needed from a grown-up.
    await visible(page, 'Sam, profile menu').click();
    await page.getByRole('menuitem', { name: 'Switch profile' }).click();
    await page.getByRole('button', { name: 'Mia Kids' }).click();
    await visible(page, 'Mia, profile menu').waitFor();
    check(true, tag('the header follows the switch to Mia'));
    await other.waitForURL(origin + '/', { timeout: 5000 }).catch(() => {});
    check(new URL(other.url()).pathname === '/', tag(`the other tab left its player (${new URL(other.url()).pathname})`));
    // It asks who is watching, as every tab does once its session has changed (lib/profiles.ts wantsPicker).
    await other.getByRole('button', { name: 'Mia Kids' }).click();
    await visible(other, 'Mia, profile menu').waitFor({ timeout: 5000 }).catch(() => {});
    check((await visible(other, 'Mia, profile menu').count()) > 0, tag('the other tab is on Mia too'));
    await other.close();

    // The kids lock on Settings.
    await page.goto(origin + '/settings');
    await page.getByRole('heading', { name: 'Ask a grown-up' }).waitFor();
    await shot(page, `${w.name}-6-kids-lock`);
    await axeCheck(page, tag('kids lock'));
    await page.getByRole('button', { name: "Enter a grown-up's PIN" }).click();
    await enterPin(page, '4821');
    await page.getByRole('navigation', { name: 'Settings' }).waitFor();
    const tabs = await page.getByRole('navigation', { name: 'Settings' }).getByRole('link').allTextContents();
    check(!tabs.includes('Profiles'), tag(`a kids profile has no Profiles tab (${tabs.join(', ')})`));

    // Leaving Mia needs a grown-up's PIN.
    await page.goto(origin + '/search');
    await visible(page, 'Mia, profile menu').click();
    await page.getByRole('menuitem', { name: 'Switch profile' }).click();
    await page.getByRole('button', { name: 'Alex', exact: true }).click();
    await page.getByRole('heading', { name: "Enter a grown-up's PIN" }).waitFor();
    await enterPin(page, '4821');
    await visible(page, 'Alex, profile menu').waitFor();
    check(true, tag("leaving Mia took a grown-up's PIN"));

    // A switch whose answers are lost: from Alex to Mia, then back with a grown-up's PIN.
    await visible(page, 'Alex, profile menu').click();
    await page.getByRole('menuitem', { name: 'Switch profile' }).click();
    await page.getByRole('button', { name: 'Mia Kids' }).click();
    await visible(page, 'Mia, profile menu').waitFor();
    await visible(page, 'Mia, profile menu').click();
    await page.getByRole('menuitem', { name: 'Switch profile' }).click();
    await page.getByRole('button', { name: 'Alex', exact: true }).click();
    net.down = (p) => (p.endsWith('/confirm') ? 'answer' : null);
    await enterPin(page, '4821');
    const cover = page.locator('dialog[aria-labelledby="switch-title"]');
    await page.getByRole('heading', { name: 'Switching to Alex…' }).waitFor();
    const covers = await page.evaluate(() => {
      const c = document.querySelector('dialog[aria-labelledby="switch-title"]');
      const r = c.getBoundingClientRect();
      const at = [[2, 2], [window.innerWidth / 2, window.innerHeight / 2], [window.innerWidth - 2, window.innerHeight - 2]];
      return r.width >= window.innerWidth && r.height >= window.innerHeight && at.every(([x, y]) => c.contains(document.elementFromPoint(x, y))) && window.getComputedStyle(c).backgroundColor;
    });
    check(covers && !/, 0(\.\d+)?\)$/.test(covers), tag(`the whole page is covered, the PIN dialog too (${covers})`));
    await page.getByRole('button', { name: 'Try again' }).waitFor({ timeout: 40000 });
    await page.keyboard.press('Escape');
    await page.keyboard.press('Escape');
    await page.keyboard.press('Escape');
    check(await cover.isVisible(), tag("Escape doesn't uncover the page"));
    await shot(page, `${w.name}-7-lost`);
    await axeCheck(page, tag('no connection'), 'dialog[aria-labelledby="switch-title"]');
    net.down = () => null;
    await page.getByRole('button', { name: 'Try again' }).click();
    await page.getByRole('heading', { name: "This is Alex's profile now" }).waitFor();
    check((await visible(page, 'Alex, profile menu').count()) === 0, tag('a late switch out of kids waits for a PIN'));
    await shot(page, `${w.name}-8-gate`);
    await axeCheck(page, tag('gate'), 'dialog[aria-labelledby="switch-title"]');
    await page.reload();
    await page.getByRole('heading', { name: "This is Alex's profile now" }).waitFor();
    await page.getByRole('button', { name: "Enter a grown-up's PIN" }).click();
    await enterPin(page, '4821');
    await visible(page, 'Alex, profile menu').waitFor();
    check(true, tag('and opens with it, after a reload too'));
    check(errors.length === 0, tag(`no page errors ${errors.join('; ')}`));
    await ctx.close();
  }
} finally {
  await browser.close();
  server.close();
}
if (failures.length) {
  console.log(`\n${failures.length} failed`);
  process.exit(1);
}
console.log('\nall checks passed');
