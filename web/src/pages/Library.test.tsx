import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '../api/client';
import { json, routedFetch } from '../test/fakes';
import { CollectionPage } from './Collection';
import { decadeParam, gridHref, Library, LibraryLanding, libraryHref } from './Library';

afterEach(() => {
  act(() => cleanup());
  vi.restoreAllMocks();
  window.history.replaceState(null, '', '/');
});

const source = { id: 'src', name: 'Home source', kind: 'fake' };

const LANDING = {
  genres: [
    { name: 'Comedy', count: 12, image: '/api/v1/images/c' },
    { name: 'Sci-Fi & Fantasy', count: 3 },
  ],
  decades: [
    { decade: 1990, label: '1990s', count: 7 },
    { decade: 0, label: 'Older', count: 2 },
  ],
  collections: [
    { ref: 'src:bs1', name: 'Alien Collection', count: 3, owned_count: 2, images: ['/api/v1/images/a1', '/api/v1/images/a2'], source },
  ],
  favorites_count: 4,
};

function routes(over: Record<string, () => Response> = {}) {
  return routedFetch({
    'GET /api/v1/library/landing': () => json(200, LANDING),
    'GET /api/v1/movies': () => json(200, { items: [{ ref: 'src:m9', kind: 'movie', title: 'Funny Film', source }] }),
    'GET /api/v1/series': () => json(200, { items: [{ ref: 'src:s9', kind: 'series', title: 'Funny Show', source }] }),
    ...over,
  });
}

describe('Library grid', () => {
  it('lists a genre by the sort asked for, and changes genre in the URL', async () => {
    const get = vi.spyOn(api, 'get').mockImplementation(async (path: string) => {
      if (path === '/categories') return { categories: [] };
      if (path === '/genres') return { genres: [{ name: 'Comedy', items: 1 }, { name: 'Drama', items: 1 }] };
      return { items: [{ ref: 'src:m1', kind: 'movie', title: 'Funny Film', source }] };
    });
    render(<Library kind="movie" query={new URLSearchParams('genre=Comedy&sort=rating')} />);

    expect(await screen.findByRole('link', { name: 'Funny Film' })).toBeTruthy();
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('Comedy · Movies');
    expect(get).toHaveBeenCalledWith('/movies', expect.objectContaining({ query: expect.objectContaining({ genre: 'Comedy', sort: 'rating' }) }));

    const select = (await screen.findByLabelText('Genre')) as HTMLSelectElement;
    fireEvent.change(select, { target: { value: 'Drama' } });
    expect(window.location.pathname + window.location.search).toBe('/movies?genre=Drama&sort=rating');
  });

  it('sends decade and unwatched from the URL with the list request, and toggles them', async () => {
    const f = routedFetch({
      'GET /api/v1/categories': () => json(200, { categories: [] }),
      'GET /api/v1/genres': () => json(200, { genres: [] }),
      'GET /api/v1/series': () => json(200, { items: [{ ref: 'src:s9', kind: 'series', title: 'Old Show', source }] }),
    });
    render(<Library kind="series" query={new URLSearchParams('decade=1990&unwatched=true')} client={f.client} />);

    await screen.findByRole('link', { name: 'Old Show' });
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('1990s · Series');
    const list = f.calls.find((c) => c.url.startsWith('/api/v1/series?'))!;
    expect(list.url).toContain('decade=1990');
    expect(list.url).toContain('unwatched=true');

    const chip = screen.getByRole('link', { name: 'Unwatched' });
    expect(chip.getAttribute('aria-current')).toBe('true');
    expect(chip.getAttribute('href')).toBe('/series?decade=1990');

    fireEvent.change(screen.getByLabelText('Decade'), { target: { value: '0' } });
    expect(window.location.pathname + window.location.search).toBe('/series?decade=0&unwatched=true');
  });

  it('reads decades as the server takes them', () => {
    expect(decadeParam(new URLSearchParams('decade=1980'))).toBe('1980');
    expect(decadeParam(new URLSearchParams('decade=older'))).toBe('0');
    expect(decadeParam(new URLSearchParams('decade=nope'))).toBe('');
    expect(gridHref('movie', { genre: 'Sci-Fi & Fantasy', decade: '0', unwatched: true })).toBe('/movies?genre=Sci-Fi+%26+Fantasy&decade=0&unwatched=true');
    expect(gridHref('all', { genre: 'Comedy' })).toBe('/library?genre=Comedy');
    expect(libraryHref('series', true)).toBe('/library?show=series&favorites=1');
  });
});

describe('Library landing', () => {
  it('shows genres, collections, decades and favorites from the landing, and no recommendations', async () => {
    const f = routes();
    render(<LibraryLanding query={new URLSearchParams()} client={f.client} />);

    expect(screen.getByRole('heading', { level: 1, name: 'Library' })).toBeTruthy();
    const genres = (await screen.findByRole('heading', { name: 'Genres' })).closest('section')!;
    expect(within(genres).getByRole('link', { name: 'Comedy, 12 titles' }).getAttribute('href')).toBe('/library?genre=Comedy');
    expect(within(genres).getByRole('link', { name: 'Sci-Fi & Fantasy, 3 titles' })).toBeTruthy();

    const cols = screen.getByRole('heading', { name: 'Collections' }).closest('section')!;
    const col = within(cols).getByRole('link', { name: 'Alien Collection, 3 films · 2 owned' });
    expect(col.getAttribute('href')).toBe('/collections/src%3Abs1');
    expect(within(col).getByText('3 films · 2 owned')).toBeTruthy();

    const decades = screen.getByRole('heading', { name: 'Decades' }).closest('section')!;
    expect(within(decades).getByRole('link', { name: '1990s, 7 titles' }).getAttribute('href')).toBe('/library?decade=1990');
    expect(within(decades).getByRole('link', { name: 'Older, 2 titles' }).getAttribute('href')).toBe('/library?decade=0');

    const favs = screen.getByRole('heading', { name: 'Favorites' }).closest('section')!;
    expect(within(favs).getByRole('link').getAttribute('href')).toBe('/library?favorites=1');

    expect(screen.queryByText(/Because you watched/)).toBeNull();
    expect(f.calls.map((c) => c.url)).toEqual(['/api/v1/library/landing']);
  });

  it("lists every favorite from GET /favorites, page after page, not Home's row of twenty", async () => {
    const film = (n: number) => ({ ref: `src:f${n}`, kind: 'movie', title: `Fav Film ${n}`, source });
    const f = routes({
      'GET /api/v1/favorites': () => json(200, { items: Array.from({ length: 25 }, (_, i) => film(i + 1)), next: '25' }),
    });
    render(<LibraryLanding query={new URLSearchParams('show=movies&favorites=1')} client={f.client} />);
    await screen.findByRole('link', { name: 'Fav Film 25' });
    expect(f.calls.find((c) => c.url.startsWith('/api/v1/favorites'))!.url).toBe('/api/v1/favorites?kind=movie&limit=60');
    expect(f.calls.some((c) => c.url.startsWith('/api/v1/home'))).toBe(false);
  });

  it('shows what is coming soon, each poster with its date', async () => {
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(new Date(2026, 10, 18, 12));
    try {
      const f = routes({
        'GET /api/v1/library/landing': () =>
          json(200, {
            ...LANDING,
            coming_soon: {
              id: 'coming_soon',
              title: 'Coming soon',
              items: [{ ref: 'aio:movie:s1', kind: 'movie', title: 'Soon Film', source, owned: false, released: '2026-12-12' }],
            },
          }),
      });
      render(<LibraryLanding query={new URLSearchParams()} client={f.client} />);

      const soon = (await screen.findByRole('heading', { name: 'Coming soon' })).closest('section')!;
      const film = within(soon).getByRole('link', { name: /Soon Film/ });
      expect(film.getAttribute('href')).toBe('/movies/aio:movie:s1');
      expect(within(film).getByText('Dec 12')).toBeTruthy();
      expect(within(soon).queryByText('Stream')).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it('shows Stream now shelves for what the libraries stream, each poster marked Stream', async () => {
    const strm = (n: number) => ({ ref: `jf:d${n}`, kind: 'movie', title: `Streamed ${n}`, source, owned: false, streams: true });
    const f = routes({
      'GET /api/v1/library/landing': () =>
        json(200, {
          ...LANDING,
          stream_now: [
            { id: 'stream_top_rated', title: 'Top rated to stream', items: [strm(1), strm(2)] },
            { id: 'stream_genre_1', title: 'Science Fiction to stream', items: [strm(3)] },
          ],
        }),
    });
    render(<LibraryLanding query={new URLSearchParams()} client={f.client} />);

    const top = (await screen.findByRole('heading', { name: 'Top rated to stream' })).closest('section')!;
    const film = within(top).getByRole('link', { name: /Streamed 1/ });
    expect(film.getAttribute('href')).toBe('/movies/jf:d1');
    expect(within(film).getByText('Stream')).toBeTruthy();
    expect(screen.getByRole('heading', { name: 'Science Fiction to stream' })).toBeTruthy();
  });

  it('has no Coming soon when the landing sends none', async () => {
    render(<LibraryLanding query={new URLSearchParams()} client={routes().client} />);
    await screen.findByRole('heading', { name: 'Genres' });
    expect(screen.queryByRole('heading', { name: 'Coming soon' })).toBeNull();
  });

  it('asks for one kind, and its tiles open that kind’s filtered grid', async () => {
    const f = routes();
    render(<LibraryLanding query={new URLSearchParams('show=movies')} client={f.client} />);

    const tile = await screen.findByRole('link', { name: 'Comedy, 12 films' });
    expect(tile.getAttribute('href')).toBe('/movies?genre=Comedy');
    expect(screen.getByRole('link', { name: '1990s, 7 films' }).getAttribute('href')).toBe('/movies?decade=1990');
    expect(f.calls[0]!.url).toBe('/api/v1/library/landing?kind=movie');

    const kinds = screen.getByRole('navigation', { name: 'Kind' });
    expect(within(kinds).getByRole('link', { name: 'Movies' }).getAttribute('aria-current')).toBe('true');
    expect(within(kinds).getByRole('link', { name: 'Shows' }).getAttribute('href')).toBe('/library?show=series');
    expect(screen.getByRole('link', { name: 'Unwatched' }).getAttribute('href')).toBe('/movies?unwatched=true');
  });

  it('under All, shows both kinds for a filter with decade and unwatched in the requests', async () => {
    const f = routes();
    render(<LibraryLanding query={new URLSearchParams('genre=Comedy&decade=1990&unwatched=true')} client={f.client} />);

    await screen.findByRole('link', { name: 'Funny Film' });
    await screen.findByRole('link', { name: 'Funny Show' });
    for (const p of ['/api/v1/movies?', '/api/v1/series?']) {
      const c = f.calls.find((x) => x.url.startsWith(p))!;
      expect(c.url).toContain('genre=Comedy');
      expect(c.url).toContain('decade=1990');
      expect(c.url).toContain('unwatched=true');
    }
    expect(screen.getByRole('link', { name: 'See all movies' }).getAttribute('href')).toBe('/movies?genre=Comedy&decade=1990&unwatched=true');
  });

  it('sends an older kind-and-genre address to the grid', async () => {
    const f = routes();
    render(<LibraryLanding query={new URLSearchParams('show=series&genre=Comedy')} client={f.client} />);
    await waitFor(() => expect(window.location.pathname + window.location.search).toBe('/series?genre=Comedy'));
  });

  it('searches the library kinds', () => {
    const f = routes();
    render(<LibraryLanding query={new URLSearchParams('show=series')} client={f.client} />);
    const box = screen.getByRole('searchbox', { name: 'Search the library' });
    fireEvent.input(box, { target: { value: 'alien' } });
    fireEvent.submit(box.closest('form')!);
    expect(window.location.pathname + window.location.search).toBe('/search?q=alien&kinds=series');
  });
});

describe('Collection', () => {
  it('lists a collection’s titles with how many are owned', async () => {
    const f = routedFetch({
      'GET /api/v1/collections/*': () =>
        json(200, {
          ...LANDING.collections[0],
          items: [
            { ref: 'src:m1', kind: 'movie', title: 'Alien', source },
            { ref: 'src:m2', kind: 'movie', title: 'Aliens', source },
          ],
        }),
    });
    render(<CollectionPage ref_="src:bs1" client={f.client} />);

    expect(await screen.findByRole('heading', { level: 1, name: 'Alien Collection' })).toBeTruthy();
    expect(screen.getByText('3 films · 2 owned · Home source')).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Aliens' }).getAttribute('href')).toBe('/movies/src:m2');
    expect(f.calls[0]!.url).toBe('/api/v1/collections/src%3Abs1');
  });

  it('opens on a hero band when the server sends artwork', async () => {
    const f = routedFetch({
      'GET /api/v1/collections/*': () =>
        json(200, {
          ...LANDING.collections[0],
          backdrop: '/api/v1/images/wide',
          overview: 'The crew of the Nostromo and what came after.',
          items: [{ ref: 'src:m1', kind: 'movie', title: 'Alien', source }],
        }),
    });
    render(<CollectionPage ref_="src:bs1" client={f.client} />);

    const hero = await screen.findByTestId('collection-hero');
    expect(within(hero).getByRole('heading', { level: 1, name: 'Alien Collection' })).toBeTruthy();
    expect(within(hero).getByText('3 films · 2 owned · Home source')).toBeTruthy();
    expect(within(hero).getByText('The crew of the Nostromo and what came after.')).toBeTruthy();
    expect(within(hero).getByRole('link', { name: 'Library' })).toBeTruthy();
    expect(hero.querySelector('img')!.getAttribute('src')).toBe('/api/v1/images/wide');
    // Artwork that fails to load leaves the plain header.
    fireEvent.error(hero.querySelector('img')!);
    expect(screen.queryByTestId('collection-hero')).toBeNull();
    expect(screen.getByRole('heading', { level: 1, name: 'Alien Collection' })).toBeTruthy();
    expect(screen.getByText('The crew of the Nostromo and what came after.')).toBeTruthy();
  });

  it('keeps the plain header without artwork', async () => {
    const f = routedFetch({
      'GET /api/v1/collections/*': () => json(200, { ...LANDING.collections[0], items: [] }),
    });
    render(<CollectionPage ref_="src:bs1" client={f.client} />);
    expect(await screen.findByRole('heading', { level: 1, name: 'Alien Collection' })).toBeTruthy();
    expect(screen.queryByTestId('collection-hero')).toBeNull();
  });

  it('says so when the collection is gone', async () => {
    const f = routedFetch({ 'GET /api/v1/collections/*': () => json(404, { error: { code: 'not_found', message: 'no such collection' } }) });
    render(<CollectionPage ref_="src:gone" client={f.client} />);
    expect((await screen.findByRole('alert')).textContent).toContain('no such collection');
  });
});
