import { describe, expect, it } from 'vitest';
import { json, routedFetch } from '../test/fakes';
import { getGenres, listItems, mergeGenres } from './catalog';

describe('catalog', () => {
  it('lists by kind, genre and sort', async () => {
    const f = routedFetch({ 'GET /api/v1/series': () => json(200, { items: [] }) });
    await listItems('series', { genre: 'Sci-Fi & Fantasy', sort: 'rating', limit: 20 }, f.client);
    expect(f.calls[0]!.url).toBe('/api/v1/series?genre=Sci-Fi+%26+Fantasy&sort=rating&limit=20');
  });

  it('gets the genres of a kind', async () => {
    const f = routedFetch({ 'GET /api/v1/genres': () => json(200, { genres: [{ name: 'Comedy', items: 3 }] }) });
    expect(await getGenres('movie', f.client)).toEqual([{ name: 'Comedy', items: 3 }]);
    expect(f.calls[0]!.url).toBe('/api/v1/genres?kind=movie');
  });

  it('merges genres, adding the counts of both kinds', () => {
    expect(
      mergeGenres(
        [
          { name: 'Drama', items: 5 },
          { name: 'Comedy', items: 2 },
        ],
        [
          { name: 'Comedy', items: 4 },
          { name: 'Animation', items: 1 },
        ],
      ),
    ).toEqual([
      { name: 'Comedy', items: 6 },
      { name: 'Drama', items: 5 },
      { name: 'Animation', items: 1 },
    ]);
  });
});
