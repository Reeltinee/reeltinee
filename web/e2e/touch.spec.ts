import { expect, test, type Page } from '@playwright/test';

test.use({ hasTouch: true, isMobile: true, viewport: { width: 393, height: 852 } });

test('touch fields stay at least 16px and focus stays on the field', async ({ page }) => {
  await page.route('**/api/v1/**', (route) => route.fulfill({
    status: route.request().url().endsWith('/server') ? 200 : 401,
    json: { sign_in: ['password'] },
  }));
  await page.goto('/login');
  await page.locator('#username').tap();
  await page.setViewportSize({ width: 393, height: 480 });
  await page.locator('#password').tap();
  await expect(page.locator('.focus-line:visible')).toHaveCount(0);
  await expect(page.locator('#password')).toBeFocused();
  // Exercise the actual cascade with the other controls and compact
  // Settings utilities, even when sign-in is the only page available.
  const small = await page.evaluate(() => {
    document.querySelector('#app')!.insertAdjacentHTML('beforeend', `
      <div class="screen">
        <input class="field text-sm"><textarea class="field text-sm"></textarea>
        <select class="select text-sm"></select>
        <div class="filter-body"><input class="field"><select class="select"></select></div>
        <div class="search-page"><input class="field" type="search"></div>
      </div>`);
    return Array.from(document.querySelectorAll('input,select,textarea'))
      .filter(el => parseFloat(getComputedStyle(el).fontSize) < 16)
      .map(el => [el.tagName, el.className, getComputedStyle(el).fontSize]);
  });
  expect(small).toEqual([]);
});

async function openLivePlayer(page: Page, address = '/play/tv1?from=guide&start=0', details = true, recording = false) {
  const channel = { ref: 'tv1', kind: 'channel', title: 'Channel one', source: { id: 'tv', name: 'TV', kind: 'hdhr' } };
  const responses: Record<string, unknown> = {
    server: { capabilities: [] },
    'auth/refresh': { expires_in: 3600 },
    me: { id: 'viewer', username: 'Viewer', library: 'connected' },
    channels: { items: [channel, ...[2, 3, 4, 5].map(n => ({ ...channel, ref: 'tv' + n, title: 'Channel ' + n }))] },
    home: { rows: [] },
    'channels/now': { channels: {} },
    'channels/tv1/now': { channel, now: {
      title: 'Live program', start: new Date(Date.now() - 300000), stop: new Date(Date.now() + 600000), start_over: true,
    } },
    'items/tv1': channel,
    'channels/tv2/now': { channel: { ...channel, ref: 'tv2', title: 'Channel 2' } },
    'channels/tv3/now': { channel: { ...channel, ref: 'tv3', title: 'Channel 3' } },
    recordings: { recordings: recording ? [{
      item: 'rec', state: 'recording', channel: 'tv1', title: 'The News', start: new Date(Date.now() - 300000).toISOString(),
    }] : [] },
    favorites: { items: [] },
    playback: {
      id: 'live', live: true, method: 'remux', passthrough: true,
      url: '/fx/phone/live-pass/master.m3u8', duration_ms: 0, start_offset_ms: 0,
      tracks: { audio: [], subtitles: [] }, reasons: [],
    },
  };
  await page.route('**/api/v1/**', route => {
    const key = new URL(route.request().url()).pathname.slice('/api/v1/'.length);
    if (recording && key === 'playback' && route.request().postDataJSON().item === 'rec') {
      return route.fulfill({ json: { id: 'rec', method: 'direct', url: '/fx/movie/direct/film.mp4',
        reasons: [], duration_ms: 10000, start_offset_ms: 0, tracks: { audio: [], subtitles: [] } } });
    }
    if (!details && key === 'items/tv1') return route.fulfill({ status: 404, json: {} });
    return route.fulfill({ json: responses[key] ?? {} });
  });
  // Reserve space for the Safari output option on the Chromium test runner.
  await page.addInitScript(() => Object.defineProperty(window, 'WebKitPlaybackTargetAvailabilityEvent', { value: class {} }));
  await page.goto(address);
}

for (const details of [true, false]) {
  test('a direct live address enables wide-screen channel keys and buttons with details ' + details, async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await openLivePlayer(page, '/play/tv1?start=0', details);
    const next = page.getByRole('button', { name: 'Next channel' });
    await expect(next).toBeVisible({ timeout: 10000 });
    if (details) await page.keyboard.press('PageUp');
    else {
      // The controls hide by themselves: wake them again if the machine is slow.
      await expect(async () => {
        await page.mouse.move(500, 400);
        await page.mouse.move(520, 410);
        await next.click({ timeout: 1000 });
      }).toPass({ timeout: 15000 });
    }
    await expect(page).toHaveURL(/play\/tv2\?/);
    await expect(page.locator('.player-top h1')).toHaveText('Channel 2');
  });
}

test('expanding preserves a resumed movie but Play from the start starts a new play', async ({ page }) => {
  const movie = { ref: 'm1', title: 'Spring', kind: 'movie', resume_seconds: 3, runtime_seconds: 10,
    source: { id: 'films', name: 'Films', kind: 'jellyfin' } };
  const starts: number[] = [];
  const responses: Record<string, unknown> = {
    server: { capabilities: [] }, 'auth/refresh': { expires_in: 3600 },
    me: { id: 'viewer', username: 'Viewer', library: 'connected' },
    'items/m1': movie, 'items/m1/similar': { items: [] }, favorites: { items: [] },
  };
  await page.route('**/api/v1/**', route => {
    const key = new URL(route.request().url()).pathname.slice('/api/v1/'.length);
    if (key === 'playback') {
      starts.push(route.request().postDataJSON().start_ms);
      return route.fulfill({ json: { id: 'film' + starts.length, method: 'direct',
        url: '/fx/movie/direct/film.mp4', reasons: [], duration_ms: 10000, start_offset_ms: 0, tracks: { audio: [], subtitles: [] } } });
    }
    return route.fulfill({ json: responses[key] ?? {} });
  });
  await page.goto('/movies/m1');
  await page.getByRole('link', { name: /Resume from/ }).tap();
  await expect.poll(() => starts).toEqual([3000]);
  const minimize = page.getByRole('button', { name: 'Small player' });
  await minimize.tap();
  await page.getByRole('button', { name: 'Expand player' }).tap();
  await minimize.tap();
  await page.getByRole('link', { name: 'Play from the start' }).tap();
  await expect.poll(() => starts).toEqual([3000, 0]);
});

test('expanding keeps a recording but selecting the same live channel asks again', async ({ page }) => {
  const opened: string[] = [];
  page.on('request', req => {
    if (req.url().endsWith('/playback') && req.method() === 'POST') opened.push(req.postDataJSON().item);
  });
  await openLivePlayer(page, '/play/tv1?from=guide&start=0', true, true);
  const choice = page.getByRole('dialog', { name: 'Start over?' });
  await choice.getByRole('button', { name: 'Start over' }).tap();
  await expect.poll(() => opened).toEqual(['rec']);
  const minimize = page.getByRole('button', { name: 'Small player', exact: true });
  await minimize.tap();
  await page.getByRole('button', { name: 'Expand player' }).tap();
  await expect(minimize).toBeVisible();
  await minimize.tap();
  await page.locator('a[href^="/play/tv1"]').first().tap();
  await expect(choice).toBeVisible();
  await choice.getByRole('button', { name: 'Watch live' }).tap();
  await expect.poll(() => opened).toEqual(['rec', 'tv1']);
});

test('Back releases a minimized channel reopened from Home', async ({ page }) => {
  const released: string[] = [];
  page.on('request', req => {
    if (req.method() === 'DELETE' && req.url().endsWith('/playback/live')) released.push(req.url());
  });
  await openLivePlayer(page);
  await expect.poll(() => page.evaluate(() => document.querySelector('video')?.currentTime ?? 0)).toBeGreaterThan(0);
  await page.getByRole('button', { name: 'Small player', exact: true }).tap();
  await expect(page.locator('.mini')).toBeVisible();
  await page.locator('a[href^="/play/tv1"]').first().tap();
  await expect(page.locator('.watch-player.upright')).toBeVisible();
  await page.goBack();
  await expect(page.locator('.player-screen')).toHaveCount(0);
  await expect.poll(() => released.length).toBe(1);
});

for (const gesture of ['short touch', 'long touch', 'mouse']) {
  test('small player edge drag consumes only its own click by ' + gesture, async ({ page }) => {
    await openLivePlayer(page);
    await page.getByRole('button', { name: 'Small player', exact: true }).tap();
    const handle = page.locator('.mini-handle');
    await expect(handle).toBeVisible();
    const rect = (await handle.boundingBox())!;
    const y = rect.y + rect.height / 2;
    const end = page.viewportSize()!.width - 11;
    // A 10px drag dismisses the player but Chromium still sends a click
    // at the touch start. A longer drag can end without a click at all.
    const start = end - (gesture === 'long touch' ? 90 : 10);
    await page.evaluate(() => {
      const host = document.querySelector('.mini')!.parentElement!;
      for (const side of ['right', 'left']) {
        const button = document.createElement('button');
        button.id = 'target-' + side;
        button.style.cssText = 'position:fixed;top:0;bottom:0;width:120px;z-index:29;' + side + ':0';
        button.onclick = () => { button.textContent += 'clicked'; };
        host.appendChild(button);
      }
    });
    expect(await page.evaluate(({ start, y }) => document.elementFromPoint(start, y)?.className, { start, y })).toContain('mini-handle');
    if (gesture === 'mouse') {
      await page.mouse.move(start, y);
      await page.mouse.down();
      await page.mouse.move(end, y);
      await page.mouse.up();
    } else {
      const session = await page.context().newCDPSession(page);
      await session.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: start, y }] });
      await session.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: end, y }] });
      await session.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
    }
    await expect(handle).toHaveCount(0);
    if (gesture === 'mouse') await page.mouse.click(60, y);
    else await page.touchscreen.tap(60, y);
    await expect(page.locator('#target-left')).toHaveText('clicked');
    await expect(page.locator('#target-right')).toBeEmpty();
  });
}

test('upright live playback has two rows of touch targets and keeps the lineup visible', async ({ page }) => {
  await openLivePlayer(page);
  const video = await page.locator('video').first().elementHandle();
  await page.getByRole('button', { name: 'Controls', exact: true }).tap();
  await expect.poll(() => page.evaluate(() => document.querySelector('video')?.currentTime ?? 0)).toBeGreaterThan(0);
  await expect(page.getByRole('button', { name: 'Pause', exact: true })).toBeEnabled();
  await expect(page.getByTestId('loading-spinner')).toHaveCount(0);

  // Even a synthesized mouse hover after a tap must leave an ordinary row
  // clear. The pressed color lasts only until release or scroll cancellation.
  const row = page.locator('.watch-list .channel-line:not([aria-current])').first();
  await row.hover();
  await expect(row).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  const session = await page.context().newCDPSession(page);
  const box = (await row.boundingBox())!;
  await session.send('Input.dispatchTouchEvent', {
    type: 'touchStart', touchPoints: [{ x: box.x + box.width / 2, y: box.y + box.height / 2 }],
  });
  await expect(row).not.toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  await session.send('Input.dispatchTouchEvent', { type: 'touchCancel', touchPoints: [] });
  await expect(row).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  await expect(page.locator('.watch-list .channel-line[aria-current]')).toHaveCount(1);

  await expect(page.getByTestId('start-over')).toBeVisible();
  // Hold the live edge ahead of playback, independently of fixture duration.
  await video!.evaluate(el => {
    Object.defineProperty(el, 'seekable', { configurable: true, value: { length: 1, start: () => 0, end: () => 180 } });
    el.dispatchEvent(new Event('timeupdate'));
  });
  const jump = page.getByRole('button', { name: 'Jump to live' });
  await expect(jump).toBeVisible();
  for (const [width, height] of [[320, 640], [375, 667], [393, 852], [400, 850], [424, 900], [440, 956]] as const) {
    await page.setViewportSize({ width, height });
    const buttons = await page.locator('.transport button:visible').evaluateAll(els => els.map(el => el.getBoundingClientRect().toJSON()));
    expect(new Set(buttons.map(b => b.top)).size).toBe(2);
    expect(buttons.map(b => b.y)).toEqual(buttons.map(b => b.y).sort((a, b) => a - b));
    for (const b of [...buttons, (await jump.boundingBox())!]) {
      expect(Math.min(b.width, b.height)).toBeGreaterThanOrEqual(44);
      expect(Math.min(b.x, width - b.x - b.width)).toBeGreaterThanOrEqual(16);
    }
    await expect(page.locator('.channel-line').first()).toBeInViewport();
    for (const selector of ['[aria-label="Close player"]', '[aria-label="Live position"]', '[data-testid="live-pill"]']) {
      const box = await page.locator(selector).boundingBox();
      expect(Math.min(box!.x, width - box!.x - box!.width)).toBeGreaterThanOrEqual(16);
    }
  }
  await page.setViewportSize({ width: 393, height: 852 });
  const controls = page.locator('.player-top button:enabled, .player-controls :is(button,input):enabled').filter({ visible: true });
  await controls.first().focus();
  for (const control of (await controls.all()).slice(1)) {
    await page.keyboard.press('Tab');
    await expect(control).toBeFocused();
  }
  await page.keyboard.press('Tab');
  await expect(page.locator('.channel-line').first()).toBeFocused();
  expect(await video!.evaluate(el => el === document.querySelector('video'))).toBe(true);
  await page.getByRole('button', { name: 'Small player', exact: true }).tap();
  await page.getByRole('button', { name: 'Expand player' }).tap();
  await expect(page.locator('.watch-player.upright')).toBeVisible();
  await expect(page).toHaveURL(/\/play\/tv1\?/);
  expect(await video!.evaluate(el => el === document.querySelector('video'))).toBe(true);
});

test('card titles stay on one line and scroll only on highlight unless motion is reduced', async ({ page }) => {
  const items = ['Spring', 'The extraordinary adventures of a very small dragon'].map((title, i) => ({
    ref: 'm' + i, kind: 'movie', title, position_ms: 60000, duration_ms: 600000,
    source: { id: 'films', name: 'Films', kind: 'jellyfin' },
  }));
  const responses: Record<string, unknown> = {
    server: { capabilities: [] },
    'auth/refresh': { expires_in: 3600 },
    me: { id: 'viewer', username: 'Viewer', library: 'connected' },
    home: { rows: [{ id: 'continue_watching', items }] },
  };
  await page.route('**/api/v1/**', route => {
    const key = new URL(route.request().url()).pathname.slice('/api/v1/'.length);
    return route.fulfill({ json: responses[key] ?? {} });
  });
  await page.goto('/continue');
  const titles = page.locator('.shelf .card-title');
  await expect(titles).toHaveCount(2);
  await page.evaluate(() => document.fonts.ready);
  for (const [width, height] of [[393, 852], [1440, 900]] as const) {
    await page.setViewportSize({ width, height });
    const cards = await titles.evaluateAll(els => els.map(el => {
      const picture = el.previousElementSibling!.getBoundingClientRect();
      const title = el.getBoundingClientRect();
      const info = el.nextElementSibling!.getBoundingClientRect();
      return { top: picture.top, lines: Math.round(title.height / parseFloat(getComputedStyle(el).lineHeight)), gap: info.top - title.bottom };
    }));
    expect(cards.map(c => c.lines)).toEqual([1, 1]);
    expect(cards[0]!.top).toBe(cards[1]!.top);
    expect(cards.map(c => c.gap)).toEqual([0, 0]);
  }

  await page.setViewportSize({ width: 393, height: 852 });
  const cards = page.locator('.shelf .card');
  const moving = () => titles.evaluateAll(els => els.map(el => el.getAnimations({ subtree: true }).length));
  await expect(titles.last()).toHaveCSS('text-overflow', 'clip');
  await expect(cards.last()).toHaveAccessibleName(new RegExp(items[1]!.title));
  await expect(cards.last()).toHaveCSS('user-select', 'none');
  expect(await moving()).toEqual([0, 0]);

  // A real touch sequence exercises the compatibility click after release.
  await expect(page.getByTestId('launch-intro')).toBeHidden();
  await cards.last().tap({ trial: true });
  const session = await page.context().newCDPSession(page);
  const box = (await cards.last().boundingBox())!;
  await session.send('Input.dispatchTouchEvent', {
    type: 'touchStart', touchPoints: [{ x: box.x + 20, y: box.y + 20 }],
  });
  await expect.poll(() => titles.last().evaluate(el => getComputedStyle(el.firstElementChild!.firstElementChild!).transform))
    .toMatch(/^matrix\(1, 0, 0, 1, -/);
  expect(await moving()).toEqual([0, 1]);
  await session.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
  expect(await moving()).toEqual([0, 0]);
  await expect(page).toHaveURL(/\/continue$/);

  await page.keyboard.press('ArrowLeft');
  await cards.first().focus();
  await expect(cards.first()).toBeFocused();
  await page.waitForTimeout(1100);
  expect(await moving()).toEqual([0, 0]);
  await cards.last().focus();
  await expect.poll(moving).toEqual([0, 1]);
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.addStyleTag({ content: 'html {font-size:200%}' });
  await expect.poll(moving).toEqual([0, 0]);
  expect(await titles.last().evaluate(el => el.clientHeight / parseFloat(getComputedStyle(el).lineHeight))).toBeGreaterThan(2);
  await cards.last().tap();
  await expect(page).toHaveURL(/\/play\/m1/);
});

test('place headings align with Back and phone Search shares the wall margins', async ({ page }) => {
  const channel = {
    ref: 'live', kind: 'channel', number: 105, title: 'Window on the World',
    source: { id: 'tv', name: 'TV', kind: 'hdhr' },
    now: { title: 'Man with a Movie Camera', start: new Date(Date.now() - 60000), stop: new Date(Date.now() + 60000) },
  };
  const responses: Record<string, unknown> = {
    server: { capabilities: [] },
    'auth/refresh': { expires_in: 3600 },
    me: { id: 'viewer', username: 'Viewer', library: 'connected' },
    home: { rows: [] },
    search: { items: [channel] },
  };
  await page.route('**/api/v1/**', route => {
    const key = new URL(route.request().url()).pathname.slice('/api/v1/'.length);
    return route.fulfill({ json: responses[key] ?? { items: [] } });
  });
  for (const path of ['/series', '/suggestions', '/continue', '/search?q=the']) {
    await page.goto(path);
    const heading = page.locator('h1.place-name');
    await expect(heading).toBeVisible();
    await expect(page.getByTestId('launch-intro')).toBeHidden();
    const title = (await heading.boundingBox())!;
    const back = (await page.locator('.close-place').boundingBox())!;
    expect(title.x).toBe(16);
    expect(title.y + title.height / 2).toBeCloseTo(back.y + back.height / 2);
  }
  const result = page.locator('.search-results .card');
  await expect(result.locator('.card-title')).toHaveText(['105 Window on the World', channel.now.title]);
  for (const el of [page.locator('#search-q'), page.locator('.chip').first(), result]) {
    expect((await el.boundingBox())!.x).toBe(16);
  }
  const chip = page.locator('label.chip').first();
  await page.locator('button[type=submit]').focus();
  await page.keyboard.press('Tab');
  await expect(chip.locator('input')).toBeFocused();
  await expect(chip).toHaveCSS('outline-style', 'solid');
  await chip.tap();
  await expect(chip).toHaveCSS('outline-style', 'none');
  await chip.tap();
  await page.keyboard.press('Tab');
  await result.focus();
  const moving = () => result.locator('.card-title').evaluateAll(els => els.map(el => el.getAnimations({ subtree: true }).length));
  await expect.poll(moving).toEqual([1, 0]);
  await result.evaluate(el => el.getAnimations({ subtree: true })[0]!.finish());
  await expect.poll(moving).toEqual([0, 1]);
});

test('all hover styles require a hover-capable pointer', async ({ page }) => {
  await page.route('**/api/v1/**', route => route.fulfill({
    status: route.request().url().endsWith('/server') ? 200 : 401,
    json: { sign_in: ['password'] },
  }));
  await page.goto('/login');
  await expect(page.locator('#username')).toBeVisible();
  const unguarded = await page.evaluate(() => {
    const found: string[] = [];
    function inspect(rules: CSSRuleList) {
      for (const rule of rules) {
        if (rule instanceof CSSMediaRule && /\(hover:\s*hover\)/.test(rule.conditionText)) continue;
        if (rule instanceof CSSStyleRule && rule.selectorText.includes(':hover')) found.push(rule.selectorText);
        if (rule instanceof CSSGroupingRule) inspect(rule.cssRules);
      }
    }
    for (const sheet of document.styleSheets) inspect(sheet.cssRules);
    return found;
  });
  expect(unguarded).toEqual([]);
});

test('only visible episodes fetch missing seasons and a focused RTL title stops off screen', async ({ page }) => {
  const items = Array.from({ length: 40 }, (_, i) => ({
    ref: 'ep' + i, parent: 'season' + i, kind: 'episode', number: 4,
    title: i ? 'Spring' : 'رحلة المغامرات الطويلة إلى أعماق المحيط في ليلة صيفية هادئة',
    source: { id: 'films', name: 'Films', kind: 'jellyfin' },
  }));
  const responses: Record<string, unknown> = {
    server: { capabilities: [] },
    'auth/refresh': { expires_in: 3600 },
    me: { id: 'viewer', username: 'Viewer', library: 'connected' },
    home: { rows: [{ id: 'continue_watching', items }] },
  };
  const seasons: string[] = [];
  await page.route('**/api/v1/**', route => {
    const key = new URL(route.request().url()).pathname.slice('/api/v1/'.length);
    if (key.startsWith('items/season')) {
      seasons.push(key);
      return route.fulfill({ json: { ref: key.slice(6), number: 2 } });
    }
    return route.fulfill({ json: responses[key] ?? {} });
  });
  await page.goto('/continue');
  const cards = page.locator('.shelf .card');
  const first = cards.first();
  await expect(first).toContainText('S2 E4');
  await expect(page.getByTestId('launch-intro')).toBeHidden();
  expect(seasons).not.toContain('items/season39');
  await page.keyboard.press('Tab');
  await first.focus();
  const track = first.locator('.card-title > span');
  await expect(track).toHaveCSS('direction', 'rtl');
  await expect(track).toHaveCSS('mask-image', /to left/);
  const animationCount = () => track.evaluate(el => el.getAnimations({ subtree: true }).length);
  await expect.poll(animationCount).toBe(1);
  const end = await track.evaluate(el => {
    const animation = el.getAnimations({ subtree: true })[0]!;
    return (animation.effect as KeyframeEffect).getKeyframes().at(-1)!.transform;
  });
  expect(end).toMatch(/^translateX\([1-9]/);
  await cards.last().scrollIntoViewIfNeeded();
  await expect(first).toBeFocused();
  await expect.poll(animationCount).toBe(0);
  await expect(cards.last()).toContainText('S2 E4');
  expect(seasons).toContain('items/season39');
  await first.scrollIntoViewIfNeeded();
  await expect.poll(animationCount).toBe(1);
});

test('a touch hold also suppresses the release click on cards without captions', async ({ page }) => {
  await page.route('**/api/v1/**', route => route.fulfill({
    status: route.request().url().endsWith('/server') ? 200 : 401,
    json: { sign_in: ['password'] },
  }));
  await page.goto('/login');
  await expect(page.locator('#username')).toBeVisible();
  await page.evaluate(() => {
    const card = document.createElement('button');
    card.className = 'card';
    card.style.cssText = 'position:fixed;inset:0 auto auto 0;width:120px;height:80px;z-index:99';
    card.textContent = 'Follow';
    card.onclick = () => { card.textContent = 'Opened'; };
    document.body.appendChild(card);
  });
  const session = await page.context().newCDPSession(page);
  await session.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: 40, y: 40 }] });
  await page.waitForTimeout(600);
  await session.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
  const card = page.getByRole('button', { name: 'Follow' });
  await expect(card).toBeVisible();
  await card.tap();
  await expect(page.getByRole('button', { name: 'Opened' })).toBeVisible();
});

test('rapid channel keys skip pending lookups and open only the final tuner', async ({ page }) => {
  const opened: string[] = [], closed: string[] = [];
  page.on('request', req => {
    if (req.url().endsWith('/playback') && req.method() === 'POST') opened.push(req.postDataJSON().item);
    if (req.method() === 'DELETE') closed.push(new URL(req.url()).pathname);
  });
  await openLivePlayer(page);
  await expect(page.locator('.channel-line[aria-current]')).toBeVisible();
  let finish!: () => void;
  const held = new Promise<void>(resolve => { finish = resolve; });
  await page.route('**/api/v1/recordings?**', async route => {
    await held;
    await route.fulfill({ json: { recordings: [] } });
  }, { times: 1 });
  const lookup = page.waitForRequest('**/api/v1/recordings?**');
  await page.keyboard.press('PageUp');
  await lookup;
  await page.keyboard.press('PageUp');
  await page.keyboard.press('PageUp');
  await page.keyboard.press('PageDown');
  finish();
  await expect(page).toHaveURL(/play\/tv3\?/);
  await expect(page.locator('.channel-line[aria-current]')).toContainText('Channel 3');
  await expect.poll(() => opened).toEqual(['tv1', 'tv3']);
  await expect.poll(() => closed).toEqual(['/api/v1/playback/live']);
});

test('Back after a channel change returns to the exact All channels row even when it also becomes recent', async ({ page }) => {
  const items = Array.from({ length: 45 }, (_, i) => ({
    ref: 'tv' + i, kind: 'channel', title: 'Station ' + i, number: i,
    source: { id: 'tv', name: 'TV', kind: 'hdhr' },
  }));
  let opened = false;
  await page.route('**/api/v1/**', route => {
    const key = new URL(route.request().url()).pathname.slice('/api/v1/'.length);
    if (key === 'playback') opened = true;
    const responses: Record<string, unknown> = {
      server: { capabilities: [] }, 'auth/refresh': { expires_in: 3600 },
      me: { id: 'viewer', username: 'Viewer', library: 'not_connected' },
      channels: { items }, 'channels/now': { channels: {} },
      home: { rows: [{ id: 'recent_channels', items: [items[opened ? 31 : 9]] }] },
      favorites: { items: [] }, recordings: { recordings: [] },
      'items/tv31': items[31], 'items/tv32': items[32],
      'channels/tv31/now': { channel: items[31] }, 'channels/tv32/now': { channel: items[32] },
      playback: { id: 'live', live: true, method: 'remux', passthrough: true,
        url: '/fx/phone/live-pass/master.m3u8', duration_ms: 0, start_offset_ms: 0,
        tracks: { audio: [], subtitles: [] }, reasons: [] },
    };
    return route.fulfill({ json: responses[key] ?? {} });
  });
  await page.goto('/live');
  await expect(page.getByTestId('launch-intro')).toBeHidden();
  await expect(page.locator('#app #shelf-recent_channels')).toBeVisible();
  const card = page.locator('#app .channel-list a[href*="/play/tv31?"]');
  await card.evaluate(el => el.scrollIntoView({ block: 'center' }));
  await card.focus();
  const scroll = () => page.locator('#app main').evaluate(el => el.scrollTop);
  const top = await scroll();
  expect(top).toBeGreaterThan(0);
  await card.press('Enter');
  await expect(page.locator('.channel-line[aria-current]')).toContainText('Station 31');
  await page.keyboard.press('PageUp');
  await expect(page.locator('.channel-line[aria-current]')).toContainText('Station 32');
  await page.goBack();
  await expect(page.locator('#app a[href*="/play/tv31?"]')).toHaveCount(2);
  await expect(card).toBeFocused();
  await expect.poll(scroll).toBe(top);
});

test('Close player restores the recording even when its resume URL has changed', async ({ page }) => {
  const recording = {
    id: 'done', item: 'r1', title: 'News', state: 'completed', channel_name: 'Station',
    programme_start: '2026-11-16T20:00:00Z', programme_stop: '2026-11-16T21:00:00Z',
  };
  const responses: Record<string, unknown> = {
    server: { capabilities: [] }, 'auth/refresh': { expires_in: 3600 },
    me: { id: 'viewer', username: 'Viewer', library: 'not_connected' },
    home: { rows: [] }, channels: { items: [] }, dvr: { enabled: true, can_record: false },
    'items/r1': { kind: 'recording', ref: 'r1', title: 'News' },
    playback: { id: 'play1', method: 'direct', url: '/fx/movie/direct/film.mp4', duration_ms: 10000,
      start_offset_ms: 0, tracks: { audio: [], subtitles: [] }, reasons: [] },
  };
  let position = 0;
  await page.route('**/api/v1/**', route => {
    const key = new URL(route.request().url()).pathname.slice('/api/v1/'.length);
    if (key === 'playback') position = 3000;
    if (key === 'recordings') return route.fulfill({ json: { recordings: [{ ...recording, position_ms: position }] } });
    return route.fulfill({ json: responses[key] ?? {} });
  });
  await page.goto('/recordings');
  const play = page.locator('#app [data-testid=recording-row] a');
  await expect(play).toHaveAttribute('href', '/play/r1?start=0');
  await play.click();
  await page.getByRole('button', { name: 'Close player' }).click();
  await expect(play).toHaveAttribute('href', '/play/r1?start=3000');
  await expect(play).toBeFocused();
});

test('the small player clears the dock when larger text wraps the shortcuts', async ({ page }) => {
  await openLivePlayer(page);
  await page.getByRole('button', { name: 'Small player', exact: true }).tap();
  await expect(page.locator('.mini')).toBeVisible();
  await expect(page.locator('.dock')).toBeVisible();
  for (const px of [16, 32, 16]) {
    await page.evaluate(size => { document.documentElement.style.fontSize = size + 'px'; }, px);
    await expect.poll(() => page.evaluate(() =>
      document.querySelector('.dock')!.getBoundingClientRect().top - document.querySelector('.mini')!.getBoundingClientRect().bottom,
    )).toBeGreaterThanOrEqual(8);
  }
});

test('closing a direct player link goes Home even with unrelated browser history', async ({ page }) => {
  await page.goto('data:text/html,<p>Previous page</p>');
  await openLivePlayer(page);
  await page.getByRole('button', { name: 'Controls', exact: true }).tap();
  await page.getByRole('button', { name: 'Close player', exact: true }).tap();
  await expect(page).toHaveURL('/');
  await expect(page.locator('.player-screen')).toHaveCount(0);
});
