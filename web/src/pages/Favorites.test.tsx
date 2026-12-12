import { act, cleanup, render, screen, within } from '@testing-library/preact';
import { afterEach, describe, expect, it } from 'vitest';
import { json, routedFetch } from '../test/fakes';
import { FavoritesPage, favoritesKind } from './Favorites';

afterEach(() => act(() => cleanup()));

const source = { id: 'src', name: 'Home source', kind: 'fake' };

describe('Favorites', () => {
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
    expect(screen.getByRole('heading', { level: 1, name: 'Favorites' })).toBeTruthy();
    expect(await screen.findByRole('link', { name: 'Fave Film' })).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Fave Show' })).toBeTruthy();
    expect(screen.queryByText('Fave Channel')).toBeNull();
    expect(f.calls[0]!.url).toBe('/api/v1/favorites?limit=60');
    const kinds = screen.getByRole('navigation', { name: 'Kind' });
    expect(within(kinds).getByRole('link', { name: 'All' }).getAttribute('aria-current')).toBe('true');
    expect(within(kinds).getByRole('link', { name: 'Films' }).getAttribute('href')).toBe('/favorites?kind=movie');
    expect(within(kinds).getByRole('link', { name: 'Shows' }).getAttribute('href')).toBe('/favorites?kind=series');
  });

  it('asks for one kind under its chip, and says so when there are none', async () => {
    const f = routedFetch({ 'GET /api/v1/favorites': () => json(200, { items: [] }) });
    render(<FavoritesPage query={new URLSearchParams('kind=series')} client={f.client} />);
    expect(await screen.findByText(/No favorites yet\. Favorite a show on its page/)).toBeTruthy();
    expect(f.calls[0]!.url).toBe('/api/v1/favorites?kind=series&limit=60');
    expect(within(screen.getByRole('navigation', { name: 'Kind' })).getByRole('link', { name: 'Shows' }).getAttribute('aria-current')).toBe('true');
  });

  it('reads only film and show kinds', () => {
    expect(favoritesKind(new URLSearchParams('kind=movie'))).toBe('movie');
    expect(favoritesKind(new URLSearchParams('kind=channel'))).toBeUndefined();
    expect(favoritesKind(new URLSearchParams())).toBeUndefined();
  });
});
