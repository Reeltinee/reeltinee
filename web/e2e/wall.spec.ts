import { expect, test } from '@playwright/test';

// Chromium's pointer type 1 is "none", as on a remote-only TV.
test.use({
  viewport: { width: 1920, height: 1080 },
  launchOptions: {
    executablePath: process.env.CHROMIUM_PATH,
    args: ['--blink-settings=primaryPointerType=1,availablePointerTypes=1,primaryHoverType=1'],
  },
});

test('a TV wall names posters in the panel and keeps wide captions visible', async ({ page }) => {
  const source = { id: 'films', name: 'Films', kind: 'jellyfin' };
  const posters = ['Spring', 'Sintel', 'Night Ferry'].map((title, i) => ({
    image: [undefined, '/broken.png', '/poster.svg'][i], source, title, ref: 'm' + i, kind: 'movie', ready: { id: 'r' + i, body: 'In the library now' },
  }));
  const episode = { source, title: 'Pilot', ref: 'ep', kind: 'episode', series: 'show', series_title: 'Matinees' };
  const responses: Record<string, unknown> = {
    server: { capabilities: [] },
    'auth/refresh': { expires_in: 3600 },
    me: { id: 'viewer', username: 'Viewer', library: 'connected' },
    'items/m0': posters[0],
    'items/show': { ref: 'show', title: 'Matinees', kind: 'series', source },
    home: { rows: [{ id: 'ready_for_you', items: posters }, { id: 'up_next', items: [episode] }] },
  };
  await page.route('**/api/v1/**', route => {
    const key = new URL(route.request().url()).pathname.slice('/api/v1/'.length);
    if (key === 'items/m1') return route.fulfill({ status: 503, json: { error: 'busy' } });
    return route.fulfill({ json: responses[key] ?? {} });
  });
  await page.route('**/broken.png', r => r.fulfill({ status: 404 }));
  await page.route('**/poster.svg', r => r.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="20" height="30"/>' }));
  await page.goto('/suggestions');
  expect(await page.evaluate(() => matchMedia('(pointer: none)').matches)).toBe(true);
  await expect(page.getByTestId('launch-intro')).toBeHidden();
  const first = page.getByRole('link', { name: 'Spring', exact: true });
  const second = page.getByRole('link', { name: 'Sintel', exact: true });
  const panel = page.locator('.preview .display');
  await first.focus();
  await expect(panel).toHaveText('Spring');
  const illustrated = page.getByRole('link', { name: 'Night Ferry', exact: true });
  await expect(illustrated.locator('img')).toBeVisible();
  await expect(illustrated.locator('.card-title')).toHaveCSS('clip-path', 'inset(50%)');
  for (const card of [first, second]) {
    await expect(card.locator('.card-title')).toHaveCSS('clip-path', 'none');
    const picture = (await card.locator('.card-picture').boundingBox())!;
    const label = (await card.locator('.card-title').boundingBox())!;
    expect(label.width).toBeGreaterThan(100);
    expect(label.y + label.height).toBeLessThanOrEqual(picture.y + picture.height);
  }
  await second.focus();
  await expect(panel).toHaveText('Sintel');
  await expect(page.locator('.preview')).toContainText("Couldn't load details");
  await expect(panel).toHaveText('Sintel');
  const wide = page.locator('a.card[href="/series/show"]');
  await wide.focus();
  await expect(panel).toHaveText('Matinees');
  await expect(wide.locator('.card-title')).toHaveCSS('clip-path', 'none');
  await expect(wide.locator('.card-title')).toHaveText('Matinees');
});

test('TV Home opens the guide on the last channel and keeps Retry on the paw', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const now = Date.now();
  const channels = [1, 2, 3].map(n => ({
    ref: 'tv' + n, number: n, title: 'Station ' + n, kind: 'channel',
    source: { id: 'tv', name: 'TV', kind: 'hdhr' },
  }));
  const rows = channels.map(channel => ({
    channel, programmes: [{
      title: 'Program ' + channel.number, start: new Date(now - 600000).toISOString(), stop: new Date(now + 3600000).toISOString(),
    }],
  }));
  const responses: Record<string, unknown> = {
    server: { capabilities: [] }, 'auth/refresh': { expires_in: 3600 },
    me: { id: 'viewer', username: 'Viewer', library: 'connected' },
    'me/preferences': { first_run_done: true, guide_categories: [] },
    home: { rows: [{ id: 'recent_channels', items: [channels[1]] }] },
    channels: { items: channels }, 'channels/now': { channels: {} },
    'channels/tv2/now': { channel: channels[1] }, 'items/tv2': channels[1],
    favorites: { items: [] }, guide: { channels: rows }, categories: { categories: [] },
    recordings: { recordings: [] }, movies: { items: [] }, series: { items: [] },
  };
  let attempts = 0;
  await page.route('**/api/v1/**', route => {
    const key = new URL(route.request().url()).pathname.slice('/api/v1/'.length);
    if (key === 'playback') {
      attempts++;
      return route.fulfill({ status: 415, json: { error: { code: 'unplayable', message: 'no live stream' } } });
    }
    return route.fulfill({ json: responses[key] ?? {} });
  });
  await page.goto('/');
  await expect(page.getByTestId('launch-intro')).toBeHidden();
  const tile = page.locator('#app [data-tile=live]');
  await expect(tile).toContainText('Station 2');
  await tile.press('Enter');
  const cell = page.getByRole('gridcell', { name: /Program 2/ });
  await expect(cell).toBeFocused();
  const groups = page.getByRole('group', { name: 'Filter channels' });
  const grid = page.getByRole('grid');
  const box = (await grid.boundingBox())!;
  const left = (await groups.boundingBox())!;
  expect(left.x + left.width).toBeLessThanOrEqual(box.x);
  await groups.getByRole('button', { name: 'All channels' }).focus();
  await page.keyboard.press('ArrowRight');
  await expect(cell).toBeFocused();
  expect(await grid.boundingBox()).toEqual(box);
  await page.keyboard.press('Enter');
  const retry = page.getByRole('button', { name: 'Retry', exact: true });
  await expect(retry).toBeFocused();
  await expect(page.getByText('No live stream.')).toBeVisible();
  const cat = page.locator('.trouble-scene img');
  await expect(cat).toBeVisible();
  const art = (await cat.boundingBox())!;
  const button = (await retry.boundingBox())!;
  expect(art.x + art.width * .9).toBeGreaterThan(button.x);
  expect(art.x + art.width * .9).toBeLessThan(button.x + button.width);
  expect(Math.abs(art.y + art.height * .69 - button.y - button.height)).toBeLessThan(18);
  await page.keyboard.press('ArrowUp');
  const mini = page.getByRole('dialog', { name: 'Mini guide' });
  await expect(mini.locator('.mini-row')).toHaveCount(3);
  await expect(mini.locator('.mini-summary')).toContainText('Program 1');
  expect((await mini.boundingBox())!.height).toBeLessThan(380);
  await page.keyboard.press('Escape');
  await expect(retry).toBeFocused();
  expect(attempts).toBe(1);
  await page.evaluate(() => { document.documentElement.style.fontSize = '32px'; });
  await expect(cat).toHaveCount(0);
  await expect(retry).toBeVisible();
  await expect(page.getByText('No live stream.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Other channels' })).toBeVisible();
});
