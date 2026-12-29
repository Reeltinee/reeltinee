import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/preact';
import { afterEach, describe, expect, it } from 'vitest';
import { json, routedFetch } from '../test/fakes';
import { forgetPrefs } from '../lib/prefs';
import { givePrefs } from '../test/prefs';
import { FavoritesPage, favoritesKind } from './Favorites';

afterEach(() => act(() => cleanup()));

const source = { id: 'src', name: 'Home source', kind: 'fake' };

describe('Favorites', () => {
  it('keeps a hidden channel out of Saved even when it is still a favorite', async () => {
    await givePrefs({ hidden_channels: ['hidden'] });
    const f = routedFetch({
      'GET /api/v1/favorites': () => json(200, { items: [
        { ref: 'hidden', kind: 'channel', title: 'Hidden', source },
        { ref: 'shown', kind: 'channel', title: 'Shown', source },
      ] }),
    });
    try {
      render(<FavoritesPage query={new URLSearchParams('tab=channels')} client={f.client} />);
      await screen.findByRole('link', { name: /Shown/ });
      expect(screen.queryByRole('link', { name: /Hidden/ })).toBeNull();
    } finally {
      forgetPrefs();
    }
  });

  it('keeps the requested recordings tab through loading and retry and shares its DVR answer', async () => {
    let calls = 0;
    const f = routedFetch({
      'GET /api/v1/dvr': () => ++calls === 1 ? json(503, {}) : json(200, { enabled: true }),
      'GET /api/v1/recordings': () => json(200, { recordings: [] }),
      'GET /api/v1/home': () => json(200, { rows: [] }),
    });
    render(<FavoritesPage query={new URLSearchParams('tab=recordings')} client={f.client} />);
    expect(screen.getByRole('status').textContent).toContain('Loading recordings');
    const retry = await screen.findByRole('button', { name: 'Try again' });
    expect(screen.getByRole('link', { name: 'Recordings' }).getAttribute('aria-current')).toBe('page');
    fireEvent.click(retry);
    await screen.findByText('Nothing recorded yet.');
    expect(calls).toBe(2);
    expect(f.calls.some(c => c.url.includes('/favorites'))).toBe(false);
  });

  it('leaves Recordings out of Saved when the DVR is off, even by address', async () => {
    const f = routedFetch({
      'GET /api/v1/dvr': () => json(200, { enabled: false, can_record: true }),
      'GET /api/v1/favorites': () => json(200, { items: [] }),
    });
    render(<FavoritesPage query={new URLSearchParams('tab=recordings')} client={f.client} />);
    await screen.findByText(/Nothing saved yet/);
    expect(screen.queryByRole('link', { name: 'Recordings' })).toBeNull();
    expect(f.calls.some((c) => c.url === '/api/v1/recordings')).toBe(false);
  });

  it('lists every favorite film and show, page by page, and leaves channels to Live TV', async () => {
    const f = routedFetch({
      'GET /api/v1/favorites': () =>
        json(200, {
          items: [
            { ref: 'src:m1', kind: 'movie', title: 'Fave Film', source },
            { ref: 'src:s1', kind: 'series', title: 'Fave Show', source },
            { ref: 'src:c1', kind: 'channel', title: 'Fave Channel', source },
          ],
        }),
    });
    render(<FavoritesPage query={new URLSearchParams()} client={f.client} />);
    expect(screen.getByRole('heading', { level: 1, name: 'Saved' })).toBeTruthy();
    expect(await screen.findByRole('link', { name: 'Fave Film' })).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Fave Show' })).toBeTruthy();
    expect(screen.queryByText('Fave Channel')).toBeNull();
    expect(f.calls.find((c) => c.url.includes('/favorites'))!.url).toBe('/api/v1/favorites?limit=60');
    const kinds = screen.getByRole('navigation', { name: 'Kind' });
    expect(within(kinds).getByRole('link', { name: 'All' }).getAttribute('aria-current')).toBe('true');
    expect(within(kinds).getByRole('link', { name: 'Movies' }).getAttribute('href')).toBe('/favorites?kind=movie');
    expect(within(kinds).getByRole('link', { name: 'Shows' }).getAttribute('href')).toBe('/favorites?kind=series');
  });

  it('asks for one kind under its chip, and says so when there are none', async () => {
    const f = routedFetch({ 'GET /api/v1/favorites': () => json(200, { items: [] }) });
    render(<FavoritesPage query={new URLSearchParams('kind=series')} client={f.client} />);
    expect(await screen.findByText(/Nothing saved yet\. Save a show on its page/)).toBeTruthy();
    expect(f.calls.find((c) => c.url.includes('/favorites'))!.url).toBe('/api/v1/favorites?kind=series&limit=60');
    expect(within(screen.getByRole('navigation', { name: 'Kind' })).getByRole('link', { name: 'Shows' }).getAttribute('aria-current')).toBe('true');
  });

  it('reads only film and show kinds', () => {
    expect(favoritesKind(new URLSearchParams('kind=movie'))).toBe('movie');
    expect(favoritesKind(new URLSearchParams('kind=channel'))).toBeUndefined();
    expect(favoritesKind(new URLSearchParams())).toBeUndefined();
  });
});
