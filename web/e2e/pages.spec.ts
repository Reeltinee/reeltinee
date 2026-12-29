import { expect, test, type Page } from '@playwright/test';

async function library(page: Page, extra: Record<string, unknown> = {}) {
  const movies = Array.from({ length: 1080 }, (_, i) => ({
    kind: 'movie', title: 'Film ' + i, ref: 'm' + i, source: { id: 'films', name: 'Films', kind: 'jellyfin' },
  }));
  const responses: Record<string, unknown> = {
    server: { capabilities: [] }, 'auth/refresh': { expires_in: 3600 },
    me: { id: 'viewer', username: 'Viewer', library: 'connected' }, ...extra,
  };
  let requests = 0;
  await page.route('**/api/v1/**', route => {
    const url = new URL(route.request().url());
    const key = url.pathname.slice('/api/v1/'.length);
    const limit = Number(url.searchParams.get('limit'));
    if (key === 'search') return route.fulfill({ json: { items: movies.slice(0, limit), more: ['movie'] } });
    if (key === 'movies') {
      requests++;
      const start = Number(url.searchParams.get('cursor'));
      const end = start + limit;
      return route.fulfill({ json: { items: movies.slice(start, end), next: end < movies.length ? String(end) : undefined } });
    }
    if (key.startsWith('items/')) return route.fulfill({ json: movies[Number(key.slice(7))] ?? {} });
    return route.fulfill({ json: responses[key] ?? {} });
  });
  return () => requests;
}

for (const search of [true, false]) {
  test('Back restores the card and scroll position in ' + (search ? 'expanded Search' : 'an old multi-page wall'), async ({ page }) => {
    const count = await library(page);
    await page.goto(search ? '/search?q=Film' : '/movies');
    await expect(page.getByTestId('launch-intro')).toBeHidden();
    const cards = page.locator('#app .poster-grid a.card');
    if (search) await page.getByRole('button', { name: 'Show more Movies' }).click();
    else {
      for (let i = 59; i < 1020; i += 60) await cards.nth(i).scrollIntoViewIfNeeded();
    }
    const card = cards.nth(search ? 81 : 1000);
    await card.evaluate(el => el.scrollIntoView({ block: 'center' }));
    await card.focus();
    const scroll = () => page.locator('#app main').evaluate(el => el.scrollTop);
    const top = await scroll();
    expect(top).toBeGreaterThan(0);
    const requests = count();
    await card.press('Enter');
    await expect(page.locator('#app .title-screen')).toBeVisible();
    await page.evaluate(() => {
      const now = Date.now;
      Date.now = () => now() + 600_000;
    });
    const positions = page.evaluate(() => new Promise<number[]>(resolve => {
      const seen: number[] = [];
      function frame() {
        const main = document.querySelector('#app main');
        if (main?.querySelector('.poster-grid a.card')) seen.push(main.scrollTop);
        if (seen.length === 12) resolve(seen);
        else requestAnimationFrame(frame);
      }
      requestAnimationFrame(frame);
    }));
    await page.goBack();
    await expect(card).toBeFocused();
    await expect.poll(scroll).toBe(top);
    await expect(page.locator('.snapshot')).toHaveCount(0);
    expect(await scroll()).toBe(top);
    expect([...new Set(await positions)]).toEqual([top]);
    expect(count()).toBe(requests);
  });
}

test('Sports keeps three-digit scores inside the panel and the team picker reachable', async ({ page }) => {
  const game = {
    id: 'g', state: 'live', league: 'Basketball', sport: 'basketball', scored: true,
    start: new Date(Date.now() - 3600000).toISOString(), stop: new Date(Date.now() + 3600000).toISOString(),
    teams: [{ name: 'Brewers', score: '123', abbr: 'BRW' }, { name: 'Stars', score: '110', abbr: 'STR', color: '#ffffff' }],
    channels: [],
  };
  await library(page, { sports: { games: [game] }, 'sports/teams': { teams: [] } });
  await page.goto('/sports');
  await expect(page.getByTestId('launch-intro')).toBeHidden();
  const picker = page.getByRole('button', { name: 'All teams…' });
  await picker.click();
  await expect(page.getByRole('button', { name: 'Close', exact: true })).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await expect(page.getByRole('searchbox', { name: 'Find a team' })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(picker).toBeFocused();
  for (const width of [768, 1024, 1440, 1920, 320, 360, 390, 414, 440]) {
    await page.setViewportSize({ width, height: 720 });
    if (width < 640) await page.getByRole('button', { name: /Brewers versus Stars/ }).click();
    const score = page.locator('.game-score:visible');
    await expect(score).toHaveText('123 – 110');
    expect(await score.evaluate(el => {
      const panel = el.closest('.game-panel')!;
      return el.scrollWidth <= el.clientWidth + 1 && panel.scrollWidth <= panel.clientWidth + 1;
    }), String(width)).toBe(true);
    if (width < 640) await page.keyboard.press('Escape');
  }
});

test('Home row labels and actions fit a small phone with large text', async ({ page }) => {
  await library(page);
  await page.setViewportSize({ width: 320, height: 568 });
  await page.goto('/settings/home');
  await page.evaluate(() => { document.documentElement.style.fontSize = '24px'; });
  const row = page.locator('ul[aria-label="Home rows"] li').first();
  await expect(row).toBeVisible();
  expect(await row.evaluate(el => el.scrollWidth <= el.clientWidth && el.getBoundingClientRect().right <= innerWidth &&
    el.firstElementChild!.getBoundingClientRect().width > 120)).toBe(true);
});

test('Search keyboard and mode focus use ink in every palette', async ({ page }) => {
  await library(page, { server: { capabilities: ['assistant'] } });
  await page.goto('/search');
  await expect(page.getByTestId('launch-intro')).toBeHidden();
  await page.keyboard.press('Tab');
  for (const theme of ['colorTiles', 'midCenturyModern', 'sunsetMatinee']) {
    await page.evaluate(t => { document.documentElement.dataset.theme = t; }, theme);
    for (const button of ['A', 'Search', 'Describe it']) {
      const control = page.getByRole('search').getByRole('button', { name: button, exact: true });
      await control.focus();
      await expect(control).toHaveCSS('outline-style', 'solid');
      await expect(control).toHaveCSS('outline-color', await control.evaluate(el => getComputedStyle(el.closest('form')!).color));
    }
  }
});

test('the phone dock follows the Home tiles and remembers them on other pages', async ({ page }) => {
  await library(page, { home: { rows: [] }, series: { items: [] }, channels: { items: [] } });
  await page.setViewportSize({ width: 390, height: 844 });
  const dock = page.locator('#app .dock a');
  for (const path of ['/search', '/']) {
    await page.goto(path);
    await expect(dock).toHaveText(['Home', 'Movies', 'Saved', 'Search']);
  }
  await expect(page.getByTestId('launch-intro')).toBeHidden();
  const caption = page.locator('[data-tile=search] .tile-count');
  await expect(caption).toBeVisible();
  await expect(caption).toHaveText('Movies, shows and channels');
  await page.locator('[data-tile=movies]').click();
  await expect(page.locator('#app .poster-grid a').first()).toBeVisible();
  await expect(dock).toHaveText(['Home', 'Movies', 'Saved', 'Search']);
  await expect(page.locator('#app .preview')).toHaveCount(0);
});

test('Saved finds a match past a full page of other titles and then stops', async ({ page }) => {
  const requests = await library(page, { favorites: { items: [{ kind: 'movie', ref: 'm750', title: 'Film 750' }] } });
  await page.goto('/movies?genre=Comedy&favorites=1&sort=added&unwatched=true');
  const results = page.locator('#app .poster-grid a.card');
  await expect(results).toHaveText(['Film 750']);
  await expect(page.getByTestId('launch-intro')).toBeHidden();
  expect(requests()).toBe(2);
  await page.locator('.filters summary').click();
  await expect(page.locator('.filters a', { hasText: 'Saved' })).toHaveAttribute('href', '/movies?genre=Comedy&sort=added&unwatched=true');
});

test('a long season asks only for episode details in view', async ({ page }) => {
  const episodes = Array.from({ length: 70 }, (_, i) => ({
    ref: 'ep' + i, title: 'Part ' + (i + 1), kind: 'episode', number: i + 1, released: '2023-12-31',
  }));
  await library(page, {
    'series/show/seasons': { items: [{ ref: 'first', title: 'Season 1', number: 1 }] },
    'series/show/seasons/first/episodes': { items: episodes },
    home: { rows: [] },
  });
  await page.route('**/api/v1/items/show', route => route.fulfill({ json: { ref: 'show', title: 'The Show', kind: 'series', source: { id: 'tv', name: 'Shows' } } }));
  const asked: string[] = [];
  await page.route('**/api/v1/items/ep*', route => {
    const ref = new URL(route.request().url()).pathname.split('/').at(-1)!;
    asked.push(ref);
    return route.fulfill({ json: { ref, runtime_seconds: 3600, resume_seconds: 1199 } });
  });
  await page.goto('/series/show');
  const cards = page.locator('#app .episodes a');
  await cards.first().scrollIntoViewIfNeeded();
  await expect(cards.first()).toContainText('Dec 31, 2023 · 1h');
  expect(asked).not.toContain('ep69');
  await cards.last().scrollIntoViewIfNeeded();
  await expect(cards.last()).toContainText('41m left');
  expect(asked.length).toBeLessThan(15);
});

test('a recording without any other source keeps Continue watching and Saved on direct visits and Home', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const recording = { ref: 'rec1', kind: 'recording', title: 'Matinee', position_ms: 3000, duration_ms: 10000 };
  const responses: Record<string, unknown> = {
    server: { capabilities: [] }, 'auth/refresh': { expires_in: 3600 },
    me: { id: 'viewer', username: 'Viewer', library: 'not_connected' },
    home: { rows: [{ id: 'continue_watching', items: [recording] }] },
    channels: { items: [] }, movies: { items: [] }, series: { items: [] },
    dvr: { enabled: true }, favorites: { items: [] },
  };
  await page.route('**/api/v1/**', route => route.fulfill({
    json: responses[new URL(route.request().url()).pathname.slice('/api/v1/'.length)] ?? {},
  }));
  const dock = page.locator('#app .dock a');
  for (const path of ['/search', '/']) {
    const home = page.waitForResponse('**/api/v1/home');
    await page.goto(path);
    await home;
    await expect(dock).toHaveText(['Home', 'Saved', 'Search']);
  }
  await expect(page.locator('[data-tile=suggestions]')).toHaveCount(0);
  await page.locator('[data-tile=continue]').click();
  await expect(page.locator('#app .shelf a.card')).toHaveAttribute('href', '/play/rec1?start=3000');
  await expect(dock).toHaveText(['Home', 'Saved', 'Search']);
});

test('Back from playback restores the selected season and its episode card', async ({ page }) => {
  const episodes = Array.from({ length: 30 }, (_, i) => ({
    ref: 'ep' + i, title: 'Part ' + i, kind: 'episode', number: i + 1, parent: 'second',
  }));
  await library(page, {
    'series/show/seasons': { items: [{ ref: 'first', title: 'Season 1', number: 1 }, { ref: 'second', title: 'Season 2', number: 2 }] },
    'series/show/seasons/first/episodes': { items: [] },
    'series/show/seasons/second/episodes': { items: episodes },
    home: { rows: [] },
    playback: { id: 'ep', method: 'direct', url: '/fx/movie/direct/film.mp4', duration_ms: 10000,
      start_offset_ms: 0, tracks: { audio: [], subtitles: [] }, reasons: [] },
  });
  await page.route('**/api/v1/items/show', route => route.fulfill({ json: { ref: 'show', title: 'The Show', kind: 'series', source: { id: 'tv', name: 'Shows' } } }));
  await page.route('**/api/v1/items/ep20', route => route.fulfill({ json: episodes[20] }));
  await page.goto('/series/show');
  const season = page.getByRole('button', { name: 'Season 2' });
  await season.click();
  const episode = page.locator('#app .episodes a[href="/play/ep20"]');
  await episode.evaluate(el => el.scrollIntoView({ block: 'center' }));
  await episode.press('Enter');
  await expect(page.locator('#app .watch-player')).toBeVisible();
  await page.goBack();
  await expect(season).toHaveAttribute('aria-pressed', 'true');
  await expect(episode).toBeFocused();
  await expect(episode).toBeInViewport();
});

async function layoutSize(page: Page, width: number, large: boolean) {
  // The playback fixture server disables Vite's public directory.
  await page.route('**/brand/bricolage.woff2', route => route.fulfill({ path: 'public/brand/bricolage.woff2', contentType: 'font/woff2' }));
  await page.setViewportSize({ width, height: width === 390 ? 844 : width === 768 ? 1024 : 1080 });
  if (large) await page.addInitScript(() => document.addEventListener('DOMContentLoaded', () => { document.documentElement.style.fontSize = '32px'; }));
}

async function guideGrid(page: Page, width: number, large: boolean, long = false, minutes = 0) {
  await layoutSize(page, width, large);
  const now = new Date();
  now.setMinutes(minutes, 0, 0);
  await page.clock.setFixedTime(now);
  const start = new Date(+now - (minutes ? 540000 : 1800000)).toISOString();
  const stop = new Date(+now + 1800000).toISOString();
  const channels = Array.from({ length: 25 }, (_, i) => ({
    channel: { ref: 'c' + i, number: i + 1, title: long && !i ? 'International regional news '.repeat(9) : 'News', kind: 'channel' },
    programmes: [{ title: 'Evening Report', description: 'News and weather', start, stop, start_over: true }],
    recordable: true,
  }));
  await library(page, { guide: { channels }, dvr: { enabled: true, can_record: true, series: true },
    categories: { categories: [{ id: 'news', name: 'News', source: { id: 'local' } }] } });
  await page.goto('/channels?grid=1');
  await expect(page.getByTestId('launch-intro')).toBeHidden();
  await expect(page.locator('[data-airing]').first()).toBeVisible();
  await page.evaluate(() => document.fonts.ready);
}

test('Guide filters clear Live TV tabs on a full phone grid', async ({ page }) => {
  await guideGrid(page, 390, false);
  const tabs = await page.locator('.live-head .words').boundingBox();
  const filters = await page.getByRole('group', { name: 'Filter channels' }).boundingBox();
  expect(filters!.y).toBeGreaterThanOrEqual(tabs!.y + tabs!.height);
  const search = await page.getByRole('link', { name: 'Search channels' }).boundingBox();
  expect(Math.min(search!.width, search!.height)).toBeGreaterThanOrEqual(44);
});

test('Guide time labels, marker, heading and program lines have separate space', async ({ page }) => {
  for (const [width, large] of [[1920, false], [390, true], [1920, true]] as const) {
    await guideGrid(page, width, large);
    const fits = await page.getByTestId('now-dot').evaluate(dot => {
      const marks = [...dot.parentElement!.children].filter(el => el.textContent);
      const times = marks.map(el => {
        const range = document.createRange();
        range.selectNodeContents(el);
        return range.getBoundingClientRect();
      });
      const label = document.querySelector('[data-airing] .program-label')!;
      const cell = label.closest('button')!.getBoundingClientRect();
      const count = document.querySelector('.live-head h1')!.nextElementSibling!.getBoundingClientRect();
      const close = document.querySelector('.close-place')!.getBoundingClientRect();
      return {
        marker: times.every(r => r.bottom <= dot.getBoundingClientRect().top),
        times: times.every((r, i) => !i || r.left >= times[i - 1]!.right),
        program: getComputedStyle(label.firstElementChild!).textOverflow !== 'ellipsis' &&
          label.getBoundingClientRect().top >= cell.top && label.getBoundingClientRect().bottom <= cell.bottom,
        heading: count.right <= close.left || count.top >= close.bottom,
      };
    });
    expect.soft(fits, String(width)).toEqual({ marker: true, times: true, program: true, heading: true });
  }
});

test('Long channel names leave the Guide details and actions inside the page', async ({ page }) => {
  await guideGrid(page, 768, false, true);
  const details = page.getByTestId('guide-details');
  await expect(details.getByRole('button', { name: 'Record all episodes' })).toBeVisible();
  expect(await details.evaluate(el => el.scrollWidth <= el.clientWidth + 1 &&
    [...el.querySelectorAll('button')].every(b => b.getBoundingClientRect().right <= innerWidth) &&
    [...el.querySelectorAll('p span')].some(s => s.textContent?.includes('left') && s.scrollWidth <= s.clientWidth + 1))).toBe(true);
});

async function recordingList(page: Page, width: number, large: boolean) {
  await layoutSize(page, width, large);
  const start = new Date().toISOString();
  const stop = new Date(Date.now() + 3600000).toISOString();
  const entry = { id: 'news', title: 'Evening Report', channel_name: 'News', can_delete: true };
  await library(page, {
    home: { rows: [] }, dvr: { enabled: true, can_record: true, series: true, stop: true },
    recordings: { recordings: [{ ...entry, state: 'recording', start, stop, programme_start: start, programme_stop: stop }] },
    'recording-series': { series: [{ ...entry, recordings: 2 }] },
  });
  await page.goto('/favorites?tab=recordings');
  await expect(page.getByTestId('launch-intro')).toBeHidden();
  await expect(page.getByRole('button', { name: 'Stop recording' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Cancel rule' })).toBeVisible();
}

test('Recording and rule titles keep room beside their actions at the card width', async ({ page }) => {
  for (const [width, large] of [[768, false], [390, true], [1920, true]] as const) {
    await recordingList(page, width, large);
    await page.evaluate(() => document.fonts.ready);
    // A Saved list can also share the screen with a side panel.
    await page.getByTestId('recording-row').locator('../..').evaluate(el => { el.style.maxWidth = '28rem'; });
    for (const id of ['recording-row', 'series-row']) {
      expect.soft(await page.getByTestId(id).evaluate(el => {
        const title = el.querySelector('.card-title')!;
        const probe = document.createElement('span');
        probe.style.width = '8ch';
        probe.style.display = 'block';
        title.append(probe);
        const wide = title.clientWidth >= probe.offsetWidth;
        probe.remove();
        return wide && el.scrollWidth <= el.clientWidth + 1 && el.getBoundingClientRect().right <= innerWidth;
      }), id + width).toBe(true);
    }
  }
});

test('All Saved kind choices fit on a phone with large text', async ({ page }) => {
  await library(page, { favorites: { items: [] }, home: { rows: [] } });
  await layoutSize(page, 390, true);
  await page.goto('/favorites');
  await expect(page.getByTestId('launch-intro')).toBeHidden();
  const kinds = page.getByRole('navigation', { name: 'Kind' });
  await expect(kinds.getByText('Shows')).toBeVisible();
  await page.evaluate(() => document.fonts.ready);
  expect(await kinds.evaluate(el => el.scrollWidth <= el.clientWidth && el.getBoundingClientRect().right <= innerWidth)).toBe(true);
});

async function sportsLayout(page: Page, width: number, large: boolean) {
  await layoutSize(page, width, large);
  const start = new Date(Date.now() - 3600000).toISOString();
  const stop = new Date(Date.now() + 3600000).toISOString();
  const team = { name: 'Brewers', abbr: 'BRW', sport: 'basketball', league: 'Basketball' };
  const games = Array.from({ length: 4 }, (_, i) => ({
    ...team, id: 'g' + i, state: 'live', start, stop, scored: true,
    teams: [{ ...team, score: '123' }, { name: 'Stars', score: '110', abbr: 'STR' }],
    channels: [{ channel: { ref: 'c', title: 'Sports' }, title: 'Game', start, stop, live: true }],
  }));
  await library(page, { sports: { games }, 'sports/teams': { teams: [team] } });
  await page.goto('/sports');
  await expect(page.getByTestId('launch-intro')).toBeHidden();
  await expect(page.locator('[data-return-key="live-game/g0"]')).toBeVisible();
  await page.evaluate(() => document.fonts.ready);
}

test('Sports keeps leagues whole and status lines within the game', async ({ page }) => {
  for (const width of [390, 1920]) {
    await sportsLayout(page, width, false);
    const card = page.locator('[data-return-key="live-game/g0"]');
    expect.soft(await card.evaluate(el => {
      const league = el.firstElementChild!.firstElementChild!;
      const status = league.nextElementSibling!;
      return league.clientHeight <= parseFloat(getComputedStyle(league).lineHeight) + 1 &&
        status.getBoundingClientRect().right <= el.getBoundingClientRect().right && el.scrollWidth <= el.clientWidth + 1;
    }), String(width)).toBe(true);
  }
});

test('Team badges and names fit the game and the team picker at large type', async ({ page }) => {
  for (const width of [390, 768]) {
    await sportsLayout(page, width, true);
    if (width === 390) await page.getByRole('button', { name: /Brewers versus Stars/ }).first().click();
    const title = page.locator('[data-return-key="game/g0"] .team-title').first();
    expect.soft(await title.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true);
    const matchup = page.locator('.matchup:visible');
    await expect(matchup).toBeVisible();
    expect.soft(await matchup.evaluate(el => {
      const first = el.firstElementChild!;
      const left = first.firstElementChild!.getBoundingClientRect();
      const right = el.lastElementChild!.firstElementChild!.getBoundingClientRect();
      const name = first.lastElementChild!;
      return (left.right <= right.left || left.bottom <= right.top) &&
        name.clientHeight <= parseFloat(getComputedStyle(name).lineHeight) + 1;
    }), String(width)).toBe(true);
    if (width === 390) await page.keyboard.press('Escape');
    await page.getByRole('button', { name: 'All teams…' }).click();
    const team = page.getByRole('dialog').getByText('Brewers', { exact: true });
    await expect(team).toBeVisible();
    expect.soft(await team.evaluate(el => el.clientHeight <= parseFloat(getComputedStyle(el).lineHeight) + 1 &&
      el.closest('button')!.scrollWidth <= el.closest('button')!.clientWidth + 1)).toBe(true);
  }
});

const poster = { ref: 'm0', kind: 'movie', title: 'Spring', source: { id: 'm', kind: 'jellyfin', name: 'Movies' } };
const ready = { id: 'ready_for_you', items: [{ ...poster, ready: { id: 'r', body: 'Your recording finished' } }] };
const lineup = {
  series: { items: [{ ...poster, kind: 'series', ref: 's', title: 'Matinees' }] },
  channels: { items: [{ ...poster, kind: 'channel', ref: 'tv', title: 'Channel one' }] },
  dvr: { enabled: true },
  home: { rows: [ready, { id: 'continue_watching', items: [{ ...poster, position_ms: 3000, duration_ms: 9000 }] }] },
};

async function view(page: Page, path: string, width: number, font = 32) {
  await page.setViewportSize({ width, height: width === 390 ? 844 : width === 768 ? 1024 : 1080 });
  await page.goto(path);
  await page.evaluate(px => { document.documentElement.style.fontSize = px + 'px'; }, font);
  await expect(page.getByTestId('launch-intro')).toBeHidden();
  await page.evaluate(() => document.fonts.ready.then(() => true));
}

test('Home geometry keeps ordinary tiles and makes space for large labels', async ({ page }) => {
  await library(page, lineup);
  const tiles = page.locator('#app .tile');
  for (const width of [1920, 390, 768]) {
    await view(page, '/', width, 16);
    await expect(tiles).toHaveCount(7);
    const boxes = await tiles.evaluateAll(els => els.map(el => {
      const { x, y, width, height } = el.getBoundingClientRect();
      return [x, y, width, height].map(Math.round);
    }));
    if (width === 1920) expect(boxes).toEqual([
      [72, 118, 968, 548], [1060, 118, 384, 548], [1464, 118, 384, 548],
      [72, 686, 560, 334], [652, 686, 430, 334], [1102, 686, 400, 334], [1522, 686, 326, 334],
    ]);
    if (width === 390) expect(await page.locator('#main').evaluate(el => el.scrollHeight - el.clientHeight)).toBeLessThanOrEqual(1);
    await page.evaluate(() => { document.documentElement.style.fontSize = '32px'; });
    expect.soft(await tiles.evaluateAll(els => els.filter(el => {
      const label = el.querySelector('.tile-name')!;
      const box = el.getBoundingClientRect();
      const text = (el.querySelector('.tile-count') || label).getBoundingClientRect();
      return label.scrollWidth > box.width || Array.from(el.querySelectorAll('.live-places,.resume-images,.lens,.fan')).some(item => {
        const r = item.getBoundingClientRect();
        return r.width && r.top < text.bottom && r.left < text.right;
      });
    }).map(el => el.className)), String(width)).toEqual([]);
  }
});

test('Home missing artwork keeps decorative fans blank and progress clear of the name', async ({ page }) => {
  await library(page, lineup);
  await view(page, '/', 390, 16);
  await expect(page.locator('.resume-images')).toContainText('Spring');
  expect.soft((await page.locator('.fan').allTextContents()).join('')).toBe('');
  expect(await page.locator('.resume-images').evaluate(el => {
    const name = document.createRange();
    name.selectNodeContents(el.querySelector('span span span')!);
    return name.getBoundingClientRect().bottom < el.querySelector('[role=progressbar]')!.getBoundingClientRect().top;
  })).toBe(true);
});

test('large Search modes stay clear of results and leave room for the query', async ({ page }) => {
  await library(page, { server: { capabilities: ['assistant'] } });
  await view(page, '/search?q=Spring', 768);
  const modes = page.getByRole('group', { name: 'Search by' });
  await expect(page.locator('.search-columns h2').first()).toBeVisible();
  expect.soft(await modes.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
  for (const width of [768, 390]) {
    await page.setViewportSize({ width, height: 844 });
    expect((await page.locator('#search-q').boundingBox())!.width).toBeGreaterThan(240);
  }
});

test('walls reserve space only for usable previews', async ({ page }) => {
  await library(page, { ...lineup, recordings: { recordings: [] }, favorites: { items: [] } });
  await view(page, '/movies', 1920, 16);
  const card = page.locator('.poster-grid a').first();
  await expect(card).toBeVisible();
  await expect(page.locator('#app .preview')).toBeVisible();
  expect(Math.round((await card.boundingBox())!.width)).toBe(186);
  await view(page, '/movies', 768);
  const artwork = page.locator('#app .preview .aspect-video');
  await expect(artwork).toBeVisible();
  const close = (await page.locator('#app .wall > .close-place').boundingBox())!;
  expect((await artwork.boundingBox())!.y).toBeGreaterThan(close.y + close.height);
  for (const path of ['/favorites?tab=channels', '/favorites?tab=recordings', '/movies?tab=collections']) {
    await view(page, path, 1920, 16);
    await expect(page.locator('.wall-head [aria-current]')).toHaveAttribute('href', path);
    expect.soft(await page.locator('.wall').evaluate(el => parseFloat(getComputedStyle(el).paddingRight)), path).toBeLessThan(130);
    expect.soft(await page.locator('#app .preview').isVisible(), path).toBe(false);
  }
});

test('wall touch targets include the short All tab and Dismiss', async ({ page }) => {
  const genres = ['Drama', 'Comedy', 'Action', 'Adventure', 'Documentary'].map(name => ({ name, count: 7 }));
  await library(page, { ...lineup, 'library/landing': { genres } });
  for (const [path, selector] of [['/movies', '.words a'], ['/suggestions', 'button[title=Dismiss]']] as const) {
    await view(page, path, 390, 16);
    const control = page.locator(selector).first();
    await expect(control).toBeVisible();
    const box = (await control.boundingBox())!;
    expect.soft(Math.min(box.width, box.height)).toBeGreaterThanOrEqual(44);
    if (path === '/suggestions') {
      await page.evaluate(() => { document.documentElement.style.fontSize = '32px'; });
      const caption = page.getByText('Your recording finished', { exact: true });
      await expect(caption).toBeVisible();
      expect(await caption.evaluate(el => {
        const word = document.createRange();
        const start = el.textContent!.indexOf('recording');
        word.setStart(el.firstChild!, start);
        word.setEnd(el.firstChild!, start + 'recording'.length);
        return word.getClientRects().length;
      })).toBe(1);
      const large = (await control.boundingBox())!;
      expect(large.width).toBe(large.height);
    }
    if (path === '/movies') {
      const tabs = page.locator('.words a');
      await expect(tabs).toHaveCount(genres.length + 2);
      expect(await tabs.evaluateAll(links => links.every(el => el.scrollWidth <= el.clientWidth + 1))).toBe(true);
    }
  }
});

test('library failures never claim loading or an empty collection', async ({ page }) => {
  await library(page);
  await page.route(/\/api\/v1\/(favorites|library\/landing)\b/, r => r.fulfill({ status: 503, json: { error: { message: 'Unavailable' } } }));
  for (const path of ['/favorites', '/movies?tab=collections']) {
    await view(page, path, 390, 16);
    await expect(page.locator('#main [role=alert]').first()).toBeVisible();
    expect.soft(await page.locator('#main').innerText()).not.toMatch(/Loading…|No collections yet/);
  }
});

test('missing library shelves return to All', async ({ page }) => {
  await library(page, { 'library/landing': { stream_now: [{ id: 'empty', items: [] }] } });
  for (const tab of ['soon', 'stream']) {
    await view(page, '/movies?tab=' + tab, 390, 16);
    await expect.soft(page.locator('.words [aria-current]')).toHaveText('All');
    await expect.soft(page.locator('.poster-grid a').first()).toBeVisible();
  }
});

test('large problem report controls fit inside the phone sheet', async ({ page }) => {
  await library(page);
  await page.route('**/api/v1/items/m0', r => r.fulfill({ json: { ...poster, report_issue: true } }));
  await view(page, '/movies/m0', 390);
  await page.locator('.more-actions summary').click();
  await page.getByRole('button', { name: 'Report a problem' }).click();
  const form = page.getByRole('form', { name: 'Report a problem' });
  await expect(form).toBeVisible();
  expect(await form.evaluate(el => [el, ...el.querySelectorAll('textarea,button')].every(node =>
    node.getBoundingClientRect().right <= innerWidth && node.scrollWidth <= node.clientWidth + 1))).toBe(true);
});

const admin = {
  me: { id: 'viewer', username: 'viewer', is_admin: true, library: 'connected' },
  'admin/sources': { sources: [{ id: 'tv', kind: 'hdhr', name: 'TV', enabled: true, config: {}, secrets_set: [], allow_hosts: [] }] },
  'admin/source-kinds': { kinds: ['hdhr'] }, 'admin/sources/tv/runs': { runs: [] },
  'admin/users': { users: [] }, 'admin/groups': { groups: [] },
  'admin/channels': { channels: [], counts: {}, total: 0 },
  'admin/guide/health': { counts: { shown: 1500, total: 1800, sources: 1 }, issues: [{ kind: 'review', title: 'Review', detail: 'New channels' }], guides: [] },
};

test('the kids PIN prompt stays inside the phone at large text sizes', async ({ page }) => {
  const profile = { id: 'kid', name: 'Kids', kind: 'kids' };
  await library(page, {
    server: { capabilities: ['profiles'] },
    me: { ...admin.me, is_admin: false, profile },
    profiles: { profiles: [profile], active_profile_id: profile.id },
  });
  await page.addInitScript(() => sessionStorage.setItem('reeltinee.profilePicked', 'kid'));
  await view(page, '/pair', 390);
  const button = page.getByRole('button', { name: "Enter a grown-up's PIN" });
  await expect(button).toBeVisible();
  expect(await button.evaluate(el => el.getBoundingClientRect().right <= el.parentElement!.getBoundingClientRect().right)).toBe(true);
});

test('large pairing and channel fields and health figures fit their columns', async ({ page }) => {
  await library(page, admin);
  for (const [path, selector] of [['/pair', '#pair-code'], ['/settings/channels', 'input[type=search]']] as const) {
    await view(page, path, 390);
    const input = page.locator(selector).first();
    await expect(input).toBeVisible();
    expect.soft(await input.evaluate(el => el.getBoundingClientRect().right <= el.closest('form, main')!.getBoundingClientRect().right), path).toBe(true);
    if (path === '/settings/channels') {
      const filters = page.getByRole('group', { name: 'Show channels' });
      expect(await filters.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
    }
  }
  await view(page, '/settings/channels?tab=health', 768);
  const cards = page.locator('.grid > .panel');
  await expect(cards).toHaveCount(5);
  expect(await cards.evaluateAll(els => els.every(el => el.scrollWidth <= el.clientWidth))).toBe(true);
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.locator('#main').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
});

test('large admin forms give each field and source status enough room', async ({ page }) => {
  await library(page, admin);
  for (const [tab, id] of [['users', 'new-user-pw'], ['groups', 'new-group-oidc']] as const) {
    await view(page, '/settings/' + tab, 390);
    await page.locator('summary', { hasText: /Add (user|group)/ }).click();
    const input = page.locator('#' + id);
    await expect(input).toBeVisible();
    expect.soft((await input.boundingBox())!.width).toBeGreaterThan(180);
  }
  await view(page, '/settings/sources', 390);
  const status = page.getByText('Enabled', { exact: true }).first();
  await expect(status).toBeVisible();
  expect(await status.evaluate(el => {
    const a = el.getBoundingClientRect();
    const b = el.closest('summary')!.lastElementChild!.getBoundingClientRect();
    return a.right <= el.closest('summary')!.getBoundingClientRect().right && (b.left >= a.right || b.top >= a.bottom);
  })).toBe(true);
});

test('current Live TV and Saved tabs stay in view at large text sizes', async ({ page }) => {
  await library(page, { ...lineup, recordings: { recordings: [] } });
  for (const path of ['/recordings', '/favorites?tab=recordings']) {
    await view(page, path, 390);
    const current = page.locator('#app .words a[aria-current]');
    await expect(current).toHaveText('Recordings');
    await expect.poll(() => current.evaluate(el => {
      const tab = el.getBoundingClientRect(), bar = el.parentElement!.getBoundingClientRect();
      return tab.left >= bar.left - 1 && tab.right <= bar.right + 1;
    }), { timeout: 1800 }).toBe(true);
    if (path === '/recordings') {
      await page.setViewportSize({ width: 768, height: 1024 });
      expect(await page.locator('.live-head h1').evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true);
    }
  }
});

test('large recording rows keep the logo and Play legible', async ({ page }) => {
  const time = new Date().toISOString();
  await library(page, { ...lineup, recordings: { recordings: [{
    id: 'one', title: 'News', item: 'recording', state: 'completed', can_delete: true, channel_image: '/logo.svg',
    programme_start: time, programme_stop: time, start: time, stop: time,
  }] } });
  await page.route('**/logo.svg', r => r.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="60" height="60"/>' }));
  await view(page, '/recordings', 390);
  const row = page.getByTestId('recording-row');
  await expect(row.locator('img')).toBeVisible();
  expect.soft(await row.locator('img').evaluate(img => img.clientHeight - 2 * parseFloat(getComputedStyle(img).paddingTop))).toBeGreaterThan(25);
  expect(await row.getByRole('link', { name: 'Play' }).evaluate(el => parseFloat(getComputedStyle(el).fontSize))).toBeGreaterThanOrEqual(28);
});

test('game status clears the focus ring of the Close button', async ({ page }) => {
  await sportsLayout(page, 390, false);
  await page.getByRole('button', { name: /Brewers versus Stars/ }).first().click();
  const sheet = page.getByRole('dialog', { name: 'The game' });
  await expect(sheet).toBeVisible();
  const button = (await sheet.getByRole('button', { name: 'Close' }).boundingBox())!;
  expect((await sheet.locator('.game-panel').boundingBox())!.y).toBeGreaterThanOrEqual(button.y + button.height + 8);
});

test('phone Guide keeps the program, progress and end time inside the row at large text', async ({ page }) => {
  await guideGrid(page, 390, true);
  await page.goto('/channels');
  const row = page.getByTestId('channel-row').first();
  await expect(row).toBeVisible();
  await page.evaluate(() => document.fonts.ready);
  expect(await page.locator('#main').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
  const progress = row.getByTestId('airtime').locator('..');
  expect.soft((await progress.boundingBox())!.width).toBeGreaterThan(18);
  expect.soft(await row.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true);
  await expect(row.locator('.card-title').first()).toBeVisible({ timeout: 1500 });
});

test('large Guide opens with the current time and a program in view', async ({ page }) => {
  for (const width of [390, 768]) {
    await guideGrid(page, width, true);
    const dot = page.getByTestId('now-dot');
    await expect(dot).toBeVisible();
    expect.soft(await dot.evaluate(el => {
      const grid = el.closest('[role=grid]')!.getBoundingClientRect();
      const marker = el.getBoundingClientRect();
      return marker.right <= grid.right && marker.left >= grid.left && marker.bottom < innerHeight - 44;
    }), String(width)).toBe(true);
  }
});

test('Collections stays selected in view after the genres load', async ({ page }) => {
  const genres = ['Drama', 'Comedy', 'Action', 'Adventure', 'Documentary'].map(name => ({ name, count: 5 }));
  await library(page, { 'library/landing': { genres } });
  await view(page, '/movies?tab=collections', 390);
  const tabs = page.locator('.words');
  await expect(tabs.locator('a')).toHaveCount(genres.length + 2);
  await expect(tabs.locator('[aria-current]')).toBeInViewport({ ratio: .98, timeout: 1800 });
});

test('recording lists use the available width on a wide wall', async ({ page }) => {
  await recordingList(page, 1920, false);
  for (const path of ['/favorites?tab=recordings', '/recordings']) {
    if (path === '/recordings') await page.goto(path);
    const row = page.getByTestId('recording-row');
    await expect(row).toBeVisible();
    const box = (await row.boundingBox())!;
    expect.soft(Math.round(1920 - box.x - box.width)).toBe(Math.round(box.x));
  }
});

test('large Guide opens between half hours with a whole time label on the phone', async ({ page }) => {
  await guideGrid(page, 390, true, false, 18);
  const marker = page.getByTestId('now-dot');
  await expect(marker).toBeVisible();
  expect(await marker.evaluate(dot => {
    const track = dot.parentElement!;
    const left = track.previousElementSibling!.getBoundingClientRect().right;
    const right = dot.closest('[role=grid]')!.getBoundingClientRect().right;
    return Array.from(track.children).some(el => {
      if (!el.textContent) return false;
      const text = document.createRange();
      text.selectNodeContents(el);
      const box = text.getBoundingClientRect();
      return box.left >= left && box.right <= right;
    });
  })).toBe(true);
});
