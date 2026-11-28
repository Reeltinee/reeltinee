import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { json, routedFetch } from '../test/fakes';
import { rememberChannel } from '../lib/home';
import { HomePage } from './Home';

afterEach(() => {
  act(() => cleanup());
  vi.restoreAllMocks();
  localStorage.clear();
});

const source = { id: 'src', name: 'Home source', kind: 'fake' };
const minutes = (n: number) => new Date(Date.now() + n * 60_000).toISOString();
const channel = (ref: string, title: string, number?: number) => ({ ref, kind: 'channel', title, number, source });

function home(favorites: unknown[] = []) {
  return {
    rows: [
      {
        id: 'continue_watching',
        title: 'Continue watching',
        items: [{ ref: 'src:m1', kind: 'movie', title: 'Film One', source, position_ms: 6_300_000, duration_ms: 8_640_000 }],
      },
      { id: 'favorites', title: 'Favorites', items: favorites },
      { id: 'recently_added', title: 'Recently added', items: [{ ref: 'src:m2', kind: 'movie', title: 'Film Two', source }] },
      { id: 'top_rated', title: 'Top rated', items: [] },
    ],
  };
}

const NOW: Record<string, { channel: unknown; now: unknown; next: null }> = {
  'src:c1': {
    channel: channel('src:c1', 'CBS', 11),
    now: { title: 'Football', subtitle: 'Cowboys at Eagles', start: minutes(-45), stop: minutes(135) },
    next: null,
  },
  'src:c2': { channel: channel('src:c2', 'ABC', 8), now: { title: 'World News', start: minutes(-10), stop: minutes(20) }, next: null },
  'src:c3': { channel: channel('src:c3', 'Quiet'), now: null, next: null },
};

function routes(favorites: unknown[] = []) {
  return routedFetch({
    'GET /api/v1/home': () => json(200, home(favorites)),
    'GET /api/v1/channels/*': (c) => {
      const ref = decodeURIComponent(c.url.split('/channels/')[1]!.split('/now')[0]!);
      return NOW[ref] ? json(200, NOW[ref]) : json(404, { error: 'not found' });
    },
    'GET /api/v1/items/*': () => json(200, { ref: 'src:m1', kind: 'movie', title: 'Film One', source, year: 2015 }),
  });
}

describe('Home', () => {
  it('heroes the last channel live and shows the favorite channels on now', async () => {
    rememberChannel('src:c1');
    const f = routes([channel('src:c2', 'ABC', 8), channel('src:c3', 'Quiet')]);
    render(<HomePage client={f.client} />);

    const hero = await screen.findByRole('heading', { level: 1, name: 'Football' });
    const section = hero.closest('section')!;
    expect(within(section).getByText(/Live now · 11 CBS/)).toBeTruthy();
    expect(within(section).getByText(/^Cowboys at Eagles · /)).toBeTruthy();
    expect(within(section).getByRole('link', { name: 'Watch live' }).getAttribute('href')).toBe('/play/src%3Ac1?start=0&from=guide');
    expect(within(section).getByRole('link', { name: 'Guide' }).getAttribute('href')).toBe('/channels');
    expect(Number(within(section).getByRole('progressbar').getAttribute('aria-valuenow'))).toBe(25);

    const guide = await screen.findByRole('link', { name: 'Guide: On now' });
    expect(guide.getAttribute('href')).toBe('/channels');
    const row = guide.closest('section')!;
    const cards = within(row).getAllByRole('link', { name: /play live/ });
    expect(cards.map((a) => a.getAttribute('aria-label'))).toEqual(['8 ABC, World News, on now, play live', 'Quiet, no guide information, play live']);

    expect(screen.getByRole('heading', { name: 'Continue watching' })).toBeTruthy();
    expect(screen.getByRole('heading', { name: 'Recently added' })).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Search' }).getAttribute('href')).toBe('/search');
  });

  it("uses the programme's art on the live slide and On now cards, and the logo without it", async () => {
    const saved = { c1: NOW['src:c1']!.now, c2: NOW['src:c2']!.now };
    NOW['src:c1']!.now = { ...(saved.c1 as object), backdrop: '/api/v1/image?u=football-wide' };
    NOW['src:c2']!.now = { ...(saved.c2 as object), image: '/api/v1/image?u=news' };
    try {
      rememberChannel('src:c1');
      const logo = '/api/v1/image?u=quiet-logo';
      const f = routes([{ ...channel('src:c2', 'ABC', 8), image: '/api/v1/image?u=abc-logo' }, { ...channel('src:c3', 'Quiet'), image: logo }]);
      // The cards' channels come from now/next.
      NOW['src:c2']!.channel = { ...channel('src:c2', 'ABC', 8), image: '/api/v1/image?u=abc-logo' };
      NOW['src:c3']!.channel = { ...channel('src:c3', 'Quiet'), image: logo };
      render(<HomePage client={f.client} />);

      const hero = await screen.findByRole('heading', { level: 1, name: 'Football' });
      expect(within(hero.closest('section')!).getByTestId('live-backdrop').getAttribute('src')).toBe('/api/v1/image?u=football-wide');

      const row = (await screen.findByRole('link', { name: 'Guide: On now' })).closest('section')!;
      const abc = await within(row).findByRole('link', { name: /^8 ABC, World News/ });
      const abcImgs = [...abc.querySelectorAll('img')].map((i) => i.getAttribute('src'));
      expect(abcImgs).toEqual(['/api/v1/image?u=news', '/api/v1/image?u=abc-logo']);
      const quiet = within(row).getByRole('link', { name: 'Quiet, no guide information, play live' });
      expect(within(quiet).queryByTestId('on-now-art')).toBeNull();
      expect([...quiet.querySelectorAll('img')].map((i) => i.getAttribute('src'))).toEqual([logo]);

      // Art that fails to load leaves the logo-only card.
      fireEvent.error(within(abc).getByTestId('on-now-art'));
      expect(within(abc).queryByTestId('on-now-art')).toBeNull();
      expect([...abc.querySelectorAll('img')].map((i) => i.getAttribute('src'))).toEqual(['/api/v1/image?u=abc-logo']);
    } finally {
      NOW['src:c1']!.now = saved.c1;
      NOW['src:c2']!.now = saved.c2;
      NOW['src:c2']!.channel = channel('src:c2', 'ABC', 8);
      NOW['src:c3']!.channel = channel('src:c3', 'Quiet');
    }
  });

  it('keeps the logo look on the live slide without a backdrop', async () => {
    rememberChannel('src:c1');
    const f = routes();
    render(<HomePage client={f.client} />);
    const hero = await screen.findByRole('heading', { level: 1, name: 'Football' });
    expect(within(hero.closest('section')!).queryByTestId('live-backdrop')).toBeNull();
  });

  it('takes the first recent channel with something on for the live slide, then the library', async () => {
    rememberChannel('src:c2');
    rememberChannel('src:c3');
    const f = routes();
    render(<HomePage client={f.client} />);

    // c3 (newest) has nothing on, so c2 leads; the library's pick is the next slide.
    const hero = await screen.findByRole('heading', { level: 1, name: 'World News' });
    expect(hero.closest('[aria-roledescription="slide"]')!.getAttribute('aria-label')).toBe('1 of 3: Live, 8 ABC, World News');
    const film = document.querySelector<HTMLElement>('[aria-label="2 of 3: Film One"]')!;
    expect(film.getAttribute('aria-hidden')).toBe('true');
    expect(film.textContent).toContain('Resume from 1h 45m');
    const row = (await screen.findByRole('heading', { name: 'On now' })).closest('section')!;
    await within(row).findByRole('link', { name: '8 ABC, World News, on now, play live' });
    expect(within(row).getAllByRole('link', { name: /play live/ })).toHaveLength(2);
  });

  it("uses the server's on_now row for On now and the live slide, and changes slides", async () => {
    const f = routedFetch({
      'GET /api/v1/home': () => {
        const h = home();
        h.rows.push({ id: 'on_now', title: 'On now', items: [channel('src:c3', 'Quiet'), channel('src:c1', 'CBS', 11)] as never });
        return json(200, h);
      },
      'GET /api/v1/channels/*': (c) => {
        const ref = decodeURIComponent(c.url.split('/channels/')[1]!.split('/now')[0]!);
        return NOW[ref] ? json(200, NOW[ref]) : json(404, { error: 'not found' });
      },
      'GET /api/v1/items/*': () => json(200, { ref: 'src:m1', kind: 'movie', title: 'Film One', source, year: 2015 }),
    });
    render(<HomePage client={f.client} />);

    await screen.findByRole('heading', { level: 1, name: 'Football' });
    const row = (await screen.findByRole('heading', { name: 'On now' })).closest('section')!;
    expect(within(row).getAllByRole('link', { name: /play live/ }).map((a) => a.getAttribute('aria-label'))).toEqual([
      'Quiet, no guide information, play live',
      '11 CBS, Football, on now, play live',
    ]);

    const carousel = screen.getByRole('region', { name: 'Featured' });
    act(() => within(carousel).getByRole('button', { name: /^Show slide 2 of 3/ }).click());
    expect(screen.getByRole('group', { name: '2 of 3: Film One' }).getAttribute('aria-hidden')).toBeNull();
    expect(within(carousel).getByText('Slide 2 of 3: Film One')).toBeTruthy();

    // Right on the slide's last button goes on to the next slide.
    const more = within(screen.getByRole('group', { name: '2 of 3: Film One' })).getAllByRole('link').at(-1)!;
    act(() => {
      more.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
    });
    expect(screen.getByRole('group', { name: /^3 of 3/ }).getAttribute('aria-hidden')).toBeNull();
  });

  it('leaves out On now with no channels to show', async () => {
    const f = routes();
    render(<HomePage client={f.client} />);
    await screen.findByRole('heading', { level: 1, name: 'Film One' });
    expect(screen.queryByRole('heading', { name: 'On now' })).toBeNull();
    expect(f.calls.some((c) => c.url.includes('/channels/'))).toBe(false);
  });

  it('shows the Because you watched rows after Continue watching, and leaves out an empty one', async () => {
    const h = home();
    h.rows.splice(2, 0,
      { id: 'because_you_watched', title: 'Because you watched Film One', items: [{ ref: 'src:m3', kind: 'movie', title: 'Film Three', source }] },
      { id: 'because_you_watched_2', title: 'Because you watched Nothing', items: [] },
    );
    const f = routedFetch({
      'GET /api/v1/home': () => json(200, h),
      'GET /api/v1/items/*': () => json(200, { ref: 'src:m1', kind: 'movie', title: 'Film One', source, year: 2015 }),
    });
    render(<HomePage client={f.client} />);

    const row = await screen.findByRole('heading', { level: 2, name: 'Because you watched Film One' });
    expect(within(row.closest('section')!).getByText('Film Three')).toBeTruthy();
    expect(screen.queryByRole('heading', { name: 'Because you watched Nothing' })).toBeNull();
    const titles = screen.getAllByRole('heading', { level: 2 }).map((e) => e.textContent);
    expect(titles.indexOf('Because you watched Film One')).toBeGreaterThan(titles.indexOf('Continue watching'));
    expect(titles.indexOf('Because you watched Film One')).toBeLessThan(titles.indexOf('Recently added'));
  });

  it("shows a source's shelf rows after the Because you watched rows, and leaves out an empty one", async () => {
    const h = home();
    h.rows.splice(2, 0,
      { id: 'because_you_watched', title: 'Because you watched Film One', items: [{ ref: 'src:m3', kind: 'movie', title: 'Film Three', source }] },
      { id: 'shelf_aio_movie_tmdb_trending', title: 'Trending movies', items: [{ ref: 'aio:movie:tt1', kind: 'movie', title: 'Film Four', source }] },
      { id: 'shelf_aio_series_empty', title: 'Nothing trending', items: [] },
    );
    const f = routedFetch({
      'GET /api/v1/home': () => json(200, h),
      'GET /api/v1/items/*': () => json(200, { ref: 'src:m1', kind: 'movie', title: 'Film One', source, year: 2015 }),
    });
    render(<HomePage client={f.client} />);

    const row = await screen.findByRole('heading', { level: 2, name: 'Trending movies' });
    expect(within(row.closest('section')!).getByText('Film Four')).toBeTruthy();
    expect(screen.queryByRole('heading', { name: 'Nothing trending' })).toBeNull();
    const titles = screen.getAllByRole('heading', { level: 2 }).map((e) => e.textContent);
    expect(titles.indexOf('Trending movies')).toBeGreaterThan(titles.indexOf('Because you watched Film One'));
    expect(titles.indexOf('Trending movies')).toBeLessThan(titles.indexOf('Recently added'));
  });

  it('shows Up next after Continue watching, with the series and "S{season} · {title}"', async () => {
    const h = home();
    h.rows.splice(1, 0, {
      id: 'up_next',
      title: 'Up next',
      items: [
        { ref: 'src:e5', kind: 'episode', title: 'The Return', source, series: 'src:s1', series_title: 'Show One', season: 2 } as never,
        { ref: 'src:e9', kind: 'episode', title: 'Pilot', source, series: 'src:s2', series_title: 'Show Two' } as never,
      ],
    });
    const f = routedFetch({
      'GET /api/v1/home': () => json(200, h),
      'GET /api/v1/items/*': () => json(200, { ref: 'src:m1', kind: 'movie', title: 'Film One', source, year: 2015 }),
    });
    render(<HomePage client={f.client} />);

    const row = (await screen.findByRole('heading', { level: 2, name: 'Up next' })).closest('section')!;
    const card = within(row).getByRole('link', { name: 'Show One, S2 · The Return' });
    expect(card.getAttribute('href')).toBe('/play/src%3Ae5');
    expect(within(card).getByText('Show One')).toBeTruthy();
    expect(within(card).getByText('S2 · The Return')).toBeTruthy();
    expect(within(row).getByRole('link', { name: 'Show Two, Pilot' })).toBeTruthy();
    const titles = screen.getAllByRole('heading', { level: 2 }).map((e) => e.textContent);
    expect(titles.indexOf('Up next')).toBe(titles.indexOf('Continue watching') + 1);
  });

  it("sets Today's pick apart after the shelves, before Recently added, and marks shelf and pick posters YOURS or STREAM", async () => {
    const h = home();
    h.rows.splice(2, 0,
      { id: 'up_next', title: 'Up next', items: [] },
      {
        id: 'shelf_aio_movie_tmdb_trending',
        title: 'Trending movies',
        items: [
          { ref: 'src:m7', kind: 'movie', title: 'Owned Film', source, owned: true } as never,
          { ref: 'aio:movie:tt1', kind: 'movie', title: 'Streamed Film', source, owned: false } as never,
        ],
      },
      { id: 'todays_pick', title: 'Sci-fi thrillers', items: [{ ref: 'src:m8', kind: 'movie', title: 'Picked Film', source, owned: true } as never] },
    );
    h.rows.find((r) => r.id === 'recently_added')!.items = [{ ref: 'src:m2', kind: 'movie', title: 'Film Two', source, owned: true } as never];
    const f = routedFetch({
      'GET /api/v1/home': () => json(200, h),
      'GET /api/v1/items/*': () => json(200, { ref: 'src:m1', kind: 'movie', title: 'Film One', source, year: 2015 }),
    });
    render(<HomePage client={f.client} />);

    const pick = (await screen.findByRole('heading', { level: 2, name: 'Sci-fi thrillers' })).closest('section')!;
    expect(within(pick).getByText("Today's pick · changes daily")).toBeTruthy();
    expect(within(pick).getByRole('link', { name: 'Picked Film' }).getAttribute('href')).toBe('/movies/src:m8');
    // Owned and streamed titles mix in Today's pick, so its posters are marked too.
    expect(within(pick).getByText('Yours')).toBeTruthy();

    const titles = screen.getAllByRole('heading', { level: 2 }).map((e) => e.textContent);
    expect(titles.indexOf('Sci-fi thrillers')).toBeGreaterThan(titles.indexOf('Trending movies'));
    expect(titles.indexOf('Sci-fi thrillers')).toBeLessThan(titles.indexOf('Recently added'));
    expect(titles).not.toContain('Up next');

    const shelf = screen.getByRole('heading', { level: 2, name: 'Trending movies' }).closest('section')!;
    const owned = within(shelf).getByRole('link', { name: 'Owned Film' }).closest('li')!;
    const streamed = within(shelf).getByRole('link', { name: 'Streamed Film' }).closest('li')!;
    expect(within(owned).getByText('Yours')).toBeTruthy();
    expect(within(streamed).getByText('Stream')).toBeTruthy();
    // Only the shelves carry the badge.
    const added = screen.getByRole('heading', { level: 2, name: 'Recently added' }).closest('section')!;
    expect(within(added).queryByText('Yours')).toBeNull();
  });

  it('shows Coming soon after the shelves, each poster badged with its date instead of STREAM', async () => {
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(new Date(2026, 10, 18, 12));
    try {
      const h = home();
      h.rows.splice(2, 0,
        {
          id: 'shelf_aio_movie_tmdb_trending',
          title: 'Trending movies',
          items: [{ ref: 'aio:movie:tt1', kind: 'movie', title: 'Streamed Film', source, owned: false, released: '2026-10-01' } as never],
        },
        {
          id: 'coming_soon',
          title: 'Coming soon',
          items: [
            { ref: 'aio:movie:s1', kind: 'movie', title: 'Soon Film', source, owned: false, released: '2026-12-12' } as never,
            { ref: 'aio:series:s2', kind: 'series', title: 'Soon Show', source, owned: false, released: '2027-01-03' } as never,
            { ref: 'aio:movie:s3', kind: 'movie', title: 'Someday', source, owned: false, year: 2028 } as never,
          ],
        },
        { id: 'todays_pick', title: 'Sci-fi thrillers', items: [{ ref: 'src:m8', kind: 'movie', title: 'Picked Film', source, owned: true } as never] },
      );
      const f = routedFetch({
        'GET /api/v1/home': () => json(200, h),
        'GET /api/v1/items/*': () => json(200, { ref: 'src:m1', kind: 'movie', title: 'Film One', source, year: 2015 }),
      });
      render(<HomePage client={f.client} />);

      const soon = (await screen.findByRole('heading', { level: 2, name: 'Coming soon' })).closest('section')!;
      const titles = screen.getAllByRole('heading', { level: 2 }).map((e) => e.textContent);
      expect(titles.indexOf('Coming soon')).toBe(titles.indexOf('Trending movies') + 1);
      expect(titles.indexOf('Sci-fi thrillers')).toBe(titles.indexOf('Coming soon') + 1);

      const film = within(soon).getByRole('link', { name: /Soon Film/ });
      expect(film.getAttribute('href')).toBe('/movies/aio:movie:s1');
      expect(within(film).getByText('Dec 12')).toBeTruthy();
      expect(film.getAttribute('title')).toContain('Coming Dec 12');
      expect(within(soon).getByRole('link', { name: /Soon Show/ }).getAttribute('href')).toBe('/series/aio:series:s2');
      expect(within(soon).getByText('Jan 3, 2027')).toBeTruthy();
      expect(within(soon).getByText('2028')).toBeTruthy();
      expect(within(soon).queryByText('Stream')).toBeNull();
      // A title already out keeps its STREAM badge, and no date.
      const shelf = screen.getByRole('heading', { level: 2, name: 'Trending movies' }).closest('section')!;
      expect(within(shelf).getByText('Stream')).toBeTruthy();
      expect(within(shelf).queryByText(/Oct 1/)).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it('leaves Coming soon out when it has nothing', async () => {
    const h = home();
    h.rows.splice(2, 0, { id: 'coming_soon', title: 'Coming soon', items: [] });
    const f = routedFetch({
      'GET /api/v1/home': () => json(200, h),
      'GET /api/v1/items/*': () => json(200, { ref: 'src:m1', kind: 'movie', title: 'Film One', source, year: 2015 }),
    });
    render(<HomePage client={f.client} />);
    await screen.findByRole('heading', { level: 2, name: 'Recently added' });
    expect(screen.queryByRole('heading', { level: 2, name: 'Coming soon' })).toBeNull();
  });
});
