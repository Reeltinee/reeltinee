import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '../api/client';
import { MovieDetail, SeriesDetail } from './Detail';

afterEach(() => {
  act(() => cleanup());
  vi.restoreAllMocks();
});

const source = { id: 'src', name: 'Home source', kind: 'fake' };

/** Answers api.get by path; anything else is an empty list. */
function answer(routes: Record<string, unknown>) {
  return vi.spyOn(api, 'get').mockImplementation(async (path: string) => {
    if (path in routes) return routes[path];
    return { items: [] };
  });
}

describe('MovieDetail', () => {
  it('shows review scores as text and opens the YouTube trailer in a dialog', async () => {
    answer({
      '/items/src%3Ah1': {
        ref: 'src:h1',
        kind: 'movie',
        title: 'Heat',
        source,
        rating: 8.1,
        ratings: { imdb: 8.3, rt_critic: 83 },
        trailer: 'https://www.youtube.com/watch?v=dQw4w9WgXcQ',
      },
    });
    render(<MovieDetail ref_="src:h1" />);

    const scores = await screen.findByRole('list', { name: 'Ratings' });
    expect(scores.textContent).toContain('IMDb 8.3');
    expect(scores.textContent).toContain('RT 83%');
    expect(screen.queryByText('Rating')).toBeNull(); // the source's star gives way
    expect(document.querySelector('iframe')).toBeNull(); // nothing loads until asked

    fireEvent.click(screen.getByRole('button', { name: 'Trailer' }));
    const dialog = screen.getByRole('dialog', { name: 'Heat trailer' });
    const frame = dialog.querySelector('iframe')!;
    expect(frame.getAttribute('src')).toBe('https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ?rel=0');
    expect(frame.getAttribute('src')).not.toContain('autoplay');
    expect(frame.getAttribute('referrerpolicy')).toBe('strict-origin-when-cross-origin');
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it("plays the source's trailer file in Reeltinee's player", async () => {
    answer({
      '/items/src%3Ah2': {
        ref: 'src:h2',
        kind: 'movie',
        title: 'Heat',
        source,
        trailer: 'https://www.youtube.com/watch?v=dQw4w9WgXcQ',
        local_trailers: [{ ref: 'src:t1', title: 'Trailer' }],
      },
    });
    render(<MovieDetail ref_="src:h2" />);

    const link = await screen.findByRole('link', { name: 'Trailer' });
    expect(link.getAttribute('href')).toBe('/play/src%3At1?start=0&trailer=1');
  });

  it('offers no trailer when there is none', async () => {
    answer({ '/items/src%3Ah3': { ref: 'src:h3', kind: 'movie', title: 'A Film', source, rating: 7.1 } });
    render(<MovieDetail ref_="src:h3" />);

    await screen.findByRole('button', { name: /Favorite/ });
    expect(screen.queryByRole('button', { name: 'Trailer' })).toBeNull();
    expect(screen.queryByRole('list', { name: 'Ratings' })).toBeNull();
    expect(screen.getByText('Rating')).toBeTruthy();
  });

  it('starts the favorite toggle from the response', async () => {
    answer({ '/items/src%3Am1': { ref: 'src:m1', kind: 'movie', title: 'A Film', source, favorite: true } });
    render(<MovieDetail ref_="src:m1" />);

    const fav = await screen.findByRole('button', { name: /Favorite/ });
    expect(fav.getAttribute('aria-pressed')).toBe('true');
    expect(screen.getByRole('button', { name: /Mark played/ }).getAttribute('aria-pressed')).toBe('false');
  });

  it('follows a newer answer than the remembered one on a revisit', async () => {
    answer({ '/items/src%3Am9': { ref: 'src:m9', kind: 'movie', title: 'A Film', source, favorite: false, played: false } });
    const first = render(<MovieDetail ref_="src:m9" />);
    await screen.findByRole('button', { name: /Favorite/ });
    first.unmount();
    // Favorited and watched elsewhere (another device, or this page before the remembered answer).
    answer({ '/items/src%3Am9': { ref: 'src:m9', kind: 'movie', title: 'A Film', source, favorite: true, played: true } });
    render(<MovieDetail ref_="src:m9" />);
    await waitFor(() => expect(screen.getByRole('button', { name: /Favorite/ }).getAttribute('aria-pressed')).toBe('true'));
    expect(screen.getByRole('button', { name: /played/i }).getAttribute('aria-pressed')).toBe('true');
  });

  it('resumes at the resume point, says how much is left, and plays from the start', async () => {
    answer({
      '/items/src%3Am1': {
        ref: 'src:m1',
        kind: 'movie',
        title: 'The Martian',
        source,
        resume_seconds: 6300,
        runtime_seconds: 8640,
        year: 2015,
        cast: ['Matt Damon'],
        directors: ['Ridley Scott'],
      },
    });
    render(<MovieDetail ref_="src:m1" />);

    const resume = await screen.findByRole('link', { name: 'Resume from 1h 45m' });
    expect(resume.getAttribute('href')).toBe('/play/src%3Am1?start=6300000');
    expect(screen.getByRole('link', { name: 'Play from the start' }).getAttribute('href')).toBe('/play/src%3Am1?start=0');
    expect(screen.getByText('39m left')).toBeTruthy();
    expect(screen.getByRole('progressbar').getAttribute('aria-valuenow')).toBe('73');
    expect(screen.getByRole('heading', { level: 1, name: 'The Martian' })).toBeTruthy();
    expect(screen.getByText('Ridley Scott', { exact: false })).toBeTruthy();
  });

  it('shows when a film yet to come out does, with Favorite as the big button and no Play', async () => {
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(new Date(2026, 10, 18, 12));
    try {
      answer({
        '/items/aio%3Amovie%3As1': {
          ref: 'aio:movie:s1',
          kind: 'movie',
          title: 'Soon Film',
          source,
          year: 2026,
          released: '2026-12-12',
          trailer: 'https://www.youtube.com/watch?v=dQw4w9WgXcQ',
        },
      });
      const put = vi.spyOn(api, 'put').mockResolvedValue(undefined as never);
      const del = vi.spyOn(api, 'delete').mockResolvedValue(undefined as never);
      render(<MovieDetail ref_="aio:movie:s1" />);

      expect(await screen.findByText('Coming Dec 12')).toBeTruthy();
      expect(screen.queryByRole('link', { name: /Play/ })).toBeNull();
      expect(screen.queryByRole('button', { name: /Mark played/ })).toBeNull();
      expect(screen.getByRole('button', { name: 'Trailer' })).toBeTruthy();
      // One Favorite, the primary action.
      const favs = screen.getAllByRole('button', { name: /Favorite/ });
      expect(favs).toHaveLength(1);
      const fav = favs[0]!;
      expect(fav.className).toContain('bg-action');
      expect(fav.getAttribute('aria-pressed')).toBe('false');

      fireEvent.click(fav);
      await waitFor(() => expect(fav.getAttribute('aria-pressed')).toBe('true'));
      expect(put).toHaveBeenCalledTimes(1);
      expect(put.mock.calls[0]![0]).toContain('/favorite');
      expect(put.mock.calls[0]![0]).toContain(encodeURIComponent('aio:movie:s1'));
      expect(screen.getByText('In your favorites, for when it comes out.')).toBeTruthy();

      fireEvent.click(fav);
      await waitFor(() => expect(fav.getAttribute('aria-pressed')).toBe('false'));
      expect(del).toHaveBeenCalledTimes(1);
    } finally {
      vi.useRealTimers();
    }
  });

  it('says why when a favorite of a title to come fails', async () => {
    answer({ '/items/aio%3Amovie%3As3': { ref: 'aio:movie:s3', kind: 'movie', title: 'Someday', source, year: new Date().getFullYear() + 2 } });
    vi.spyOn(api, 'put').mockRejectedValue(new Error('Server unreachable'));
    render(<MovieDetail ref_="aio:movie:s3" />);

    expect(await screen.findByText(`Coming ${new Date().getFullYear() + 2}`)).toBeTruthy();
    const fav = screen.getByRole('button', { name: /Favorite/ });
    fireEvent.click(fav);
    expect((await screen.findByRole('alert')).textContent).toContain('Server unreachable');
    expect(fav.getAttribute('aria-pressed')).toBe('false');
  });

  it('offers Play for a film out today', async () => {
    const d = new Date();
    const today = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
    answer({ '/items/aio%3Amovie%3As4': { ref: 'aio:movie:s4', kind: 'movie', title: 'Out Today', source, released: today } });
    render(<MovieDetail ref_="aio:movie:s4" />);

    expect((await screen.findByRole('link', { name: 'Play' })).getAttribute('href')).toBe('/play/aio%3Amovie%3As4?start=0');
    expect(screen.queryByText(/^Coming/)).toBeNull();
  });

  it('offers Play when nothing is in progress', async () => {
    answer({ '/items/src%3Am1': { ref: 'src:m1', kind: 'movie', title: 'A Film', source } });
    render(<MovieDetail ref_="src:m1" />);

    const play = await screen.findByRole('link', { name: 'Play' });
    expect(play.getAttribute('href')).toBe('/play/src%3Am1?start=0');
    expect(screen.queryByRole('link', { name: 'Play from the start' })).toBeNull();
  });

  it("shows the server's More like this", async () => {
    const get = answer({
      '/items/src%3Am1': { ref: 'src:m1', kind: 'movie', title: 'A Film', source, genres: ['Drama'] },
      '/items/src%3Am1/similar': { items: [{ ref: 'src:m2', kind: 'movie', title: 'Another Film', source, owned: true }, { ref: 'aio:m5', kind: 'movie', title: 'Streamed Film', source, owned: false }] },
    });
    render(<MovieDetail ref_="src:m1" />);

    const card = await screen.findByText('Another Film');
    const shelf = card.closest('section')!;
    expect(within(shelf).getByRole('heading', { level: 2 }).textContent).toBe('More like this');
    expect(shelf.textContent).toContain('Yours');
    expect(shelf.textContent).toContain('Stream');
    expect(get.mock.calls.some(([p]) => p === '/movies')).toBe(false);
  });

  it('falls back to the same genre when the server suggests nothing', async () => {
    answer({
      '/items/src%3Am4': { ref: 'src:m4', kind: 'movie', title: 'A Film', source, genres: ['Drama'] },
      '/movies': { items: [{ ref: 'src:m4', kind: 'movie', title: 'A Film', source }, { ref: 'src:m3', kind: 'movie', title: 'A Drama', source }], total: 2 },
    });
    render(<MovieDetail ref_="src:m4" />);

    const card = await screen.findByText('A Drama');
    const shelf = card.closest('section')!;
    expect(within(shelf).getByRole('heading', { level: 2 }).textContent).toBe('More like this');
    expect(shelf.textContent).not.toContain('A Film');
  });
});

describe('SeriesDetail', () => {
  it('shows when a series yet to come out does instead of Play', async () => {
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(new Date(2026, 10, 18, 12));
    try {
      answer({
        '/items/aio%3Aseries%3As2': { ref: 'aio:series:s2', kind: 'series', title: 'Soon Show', source, released: '2027-01-03', favorite: true },
        '/series/aio%3Aseries%3As2/seasons': { items: [{ ref: 'aio:season:s2/1', kind: 'season', title: 'Season 1', number: 1, source }] },
        '/series/aio%3Aseries%3As2/seasons/aio%3Aseason%3As2%2F1/episodes': {
          items: [{ ref: 'aio:episode:s2/e1', kind: 'episode', title: 'Pilot', number: 1, source }],
        },
        '/home': { rows: [] },
      });
      render(<SeriesDetail ref_="aio:series:s2" />);

      expect(await screen.findByText('Coming Jan 3, 2027')).toBeTruthy();
      await screen.findByText('1. Pilot');
      expect(screen.queryByRole('link', { name: /^Play/ })).toBeNull();
      const fav = screen.getByRole('button', { name: /Favorite/ });
      expect(fav.getAttribute('aria-pressed')).toBe('true');
    } finally {
      vi.useRealTimers();
    }
  });

  const routes = {
    '/items/src%3As1': { ref: 'src:s1', kind: 'series', title: 'New Girl', source },
    '/series/src%3As1/seasons': {
      items: [
        { ref: 'src:se1', kind: 'season', title: 'Season 1', number: 1, source },
        { ref: 'src:se2', kind: 'season', title: 'Season 2', number: 2, source },
      ],
    },
    '/series/src%3As1/seasons/src%3Ase1/episodes': {
      items: [{ ref: 'src:e11', kind: 'episode', title: 'Pilot', number: 1, source }],
    },
    '/series/src%3As1/seasons/src%3Ase2/episodes': {
      items: [
        { ref: 'src:e24', kind: 'episode', title: 'Four', number: 4, source },
        { ref: 'src:e25', kind: 'episode', title: 'Five', number: 5, source },
      ],
    },
    '/home': {
      rows: [
        {
          id: 'continue_watching',
          title: 'Continue watching',
          items: [
            { ref: 'src:e25', kind: 'episode', title: 'Five', number: 5, parent: 'src:se2', source, position_ms: 480000, duration_ms: 1320000 },
          ],
        },
      ],
    },
  };

  it('opens on the season being watched and resumes its episode', async () => {
    answer(routes);
    render(<SeriesDetail ref_="src:s1" />);

    const resume = await screen.findByRole('link', { name: 'Resume E5 from 8m' });
    expect(resume.getAttribute('href')).toBe('/play/src%3Ae25?start=480000');
    await screen.findByText('5. Five');
    expect(screen.getByRole('button', { name: 'Season 2' }).getAttribute('aria-pressed')).toBe('true');
    expect(screen.getAllByText('14m left')).toHaveLength(2);
    expect(screen.getByText('4. Four').closest('a')!.getAttribute('href')).toBe('/play/src%3Ae24');
  });

  it("offers the next episode Home does when nothing is partway, on that episode's season", async () => {
    answer({
      ...routes,
      '/home': {
        rows: [
          { id: 'continue_watching', title: 'Continue watching', items: [] },
          {
            id: 'up_next',
            title: 'Up next',
            items: [
              { ref: 'src:x1', kind: 'episode', title: 'Other show', number: 3, parent: 'src:other', series: 'src:other', season: 1, source },
              { ref: 'src:e24', kind: 'episode', title: 'Four', number: 4, parent: 'src:se2', series: 'src:s1', series_title: 'New Girl', season: 2, source },
            ],
          },
        ],
      },
    });
    render(<SeriesDetail ref_="src:s1" />);

    const next = await screen.findByRole('link', { name: 'Next episode: S2 E4' });
    expect(next.getAttribute('href')).toBe('/play/src%3Ae24');
    await screen.findByText('4. Four');
    expect(screen.getByRole('button', { name: 'Season 2' }).getAttribute('aria-pressed')).toBe('true');
    expect(screen.queryByRole('link', { name: /^Play .*episode/ })).toBeNull();
  });

  it('prefers the episode partway over the next one, as Home does', async () => {
    const home = routes['/home'] as { rows: object[] };
    answer({
      ...routes,
      '/home': {
        rows: [
          ...home.rows,
          { id: 'up_next', title: 'Up next', items: [{ ref: 'src:e11', kind: 'episode', title: 'Pilot', number: 1, parent: 'src:se1', series: 'src:s1', season: 1, source }] },
        ],
      },
    });
    render(<SeriesDetail ref_="src:s1" />);

    await screen.findByRole('link', { name: 'Resume E5 from 8m' });
    expect(screen.queryByRole('link', { name: /^Next episode/ })).toBeNull();
  });

  it('offers the first episode when nothing is started', async () => {
    answer({ ...routes, '/home': { rows: [] } });
    render(<SeriesDetail ref_="src:s1" />);

    const play = await screen.findByRole('link', { name: 'Play Season 1, episode 1' });
    expect(play.getAttribute('href')).toBe('/play/src%3Ae11?start=0');
  });

  it('switches seasons with the chips', async () => {
    answer(routes);
    render(<SeriesDetail ref_="src:s1" />);

    fireEvent.click(await screen.findByRole('button', { name: 'Season 1' }));
    await screen.findByText('1. Pilot');
    expect(screen.queryByText('4. Four')).toBeNull();
    await waitFor(() => expect(screen.getByRole('button', { name: 'Season 1' }).getAttribute('aria-pressed')).toBe('true'));
  });
});
