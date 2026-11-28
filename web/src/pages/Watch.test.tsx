import { describe, expect, it } from 'vitest';
import { pickHero } from './Watch';

const source = { id: 'src', name: 'Home source', kind: 'fake' };

const HOME = {
  rows: [
    {
      id: 'continue_watching',
      title: 'Continue watching',
      items: [{ ref: 'src:m1', kind: 'movie', title: 'Film One', source, position_ms: 6_300_000, duration_ms: 8_640_000 }],
    },
    { id: 'favorites', title: 'Favorites', items: [] },
    {
      id: 'recently_added',
      title: 'Recently added',
      items: [
        { ref: 'src:m2', kind: 'movie', title: 'Film Two', source, image: '/api/v1/images/m2' },
        { ref: 'src:s1', kind: 'series', title: 'Show One', source },
      ],
    },
    { id: 'top_rated', title: 'Top rated', items: [{ ref: 'src:m3', kind: 'movie', title: 'Film Three', source }] },
  ],
};

describe('pickHero', () => {
  it('takes what is being watched of the kind, else the newest', () => {
    expect(pickHero(HOME as never, 'all')?.item.ref).toBe('src:m1');
    expect(pickHero(HOME as never, 'series')).toEqual({ item: HOME.rows[2]!.items[1], resuming: false });
    expect(pickHero(undefined, 'all')).toBeUndefined();
  });
});
