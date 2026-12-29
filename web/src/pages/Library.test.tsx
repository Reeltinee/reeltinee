import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '../api/client';
import { json, routedFetch } from '../test/fakes';
import { CollectionPage } from './Collection';
import { decadeParam, favoritesHref, featuredLists, gridHref, KindPage, Library } from './Library';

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
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('Movies');
    expect(screen.getByRole('link', { name: 'Comedy' }).getAttribute('aria-current')).toBe('page');
    fireEvent.click(screen.getByText('Filter'));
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
    expect(document.title).toContain('1990s · Shows');
    fireEvent.click(screen.getByText('Filter'));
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
    expect(gridHref('series', {})).toBe('/series');
    expect(favoritesHref('series')).toBe('/series?favorites=1');
  });
});

describe('Movies and Shows landings', () => {
  it('shows the kind\'s genres and decades, each opening its grid, with no collections and no recommendations', async () => {
    const f = routes();
    render(<KindPage kind="movie" query={new URLSearchParams()} client={f.client} />);

    expect(screen.getByRole('heading', { level: 1, name: 'Movies' })).toBeTruthy();
    const genres = screen.getByRole('navigation', { name: 'Genres' });
    await screen.findByRole('link', { name: /Comedy,/ });
    fireEvent.click(screen.getByText('Filter'));
    expect(within(genres).getByRole('link', { name: 'Comedy, 12 movies' }).getAttribute('href')).toBe('/movies?genre=Comedy');
    expect(within(genres).getByRole('link', { name: 'Sci-Fi & Fantasy, 3 movies' })).toBeTruthy();

    const decades = screen.getByRole('navigation', { name: 'Decades' });
    expect(within(decades).getByRole('link', { name: '1990s, 7 movies' }).getAttribute('href')).toBe('/movies?decade=1990');
    expect(within(decades).getByRole('link', { name: 'Older, 2 movies' }).getAttribute('href')).toBe('/movies?decade=0');

    expect(screen.getByRole('link', { name: 'Collections' }).getAttribute('href')).toBe('/movies?tab=collections');
    expect(screen.queryByRole('heading', { name: 'Collections' })).toBeNull();
    expect(screen.queryByText(/Because you watched/)).toBeNull();
    expect(screen.getByRole('link', { name: 'All' }).getAttribute('href')).toBe('/movies');
    const filters = screen.getByRole('group', { name: 'Filters' });
    expect(within(filters).getByRole('link', { name: 'Unwatched' }).getAttribute('href')).toBe('/movies?unwatched=true');
    expect(within(filters).getByRole('link', { name: 'Saved' }).getAttribute('href')).toBe('/movies?favorites=1');
    expect(f.calls.map((c) => c.url)).toContain('/api/v1/library/landing?kind=movie');
    expect(screen.getByRole('link', { name: 'Funny Film' })).toBeTruthy();
  });

  it('asks Shows for series, and names them shows', async () => {
    const f = routes();
    render(<KindPage kind="series" query={new URLSearchParams()} client={f.client} />);
    expect(screen.getByRole('heading', { level: 1, name: 'Shows' })).toBeTruthy();
    expect(await screen.findByRole('link', { name: 'Comedy, 12 shows' })).toBeTruthy();
    expect(screen.getByRole('link', { name: 'All' }).getAttribute('href')).toBe('/series');
    expect(f.calls.map((c) => c.url)).toContain('/api/v1/library/landing?kind=series');
  });

  it('intersects all saved pages with the sorted, filtered catalog, including alternate copies', async () => {
    const film = (n: number) => ({ ref: `src:f${n}`, kind: 'movie', title: `Fav Film ${n}`, source });
    let page = 0;
    const f = routes({
      'GET /api/v1/favorites': () => json(200, page++ ? { items: [film(501)] } : { items: [film(1), film(2)], next: '500' }),
      'GET /api/v1/movies': () => json(200, { items: [film(501), film(3), { ...film(4), also_in: [film(1)] }] }),
    });
    const filters = 'genre=Comedy&unwatched=true&decade=1990&sort=added';
    render(<KindPage kind="movie" query={new URLSearchParams(filters + '&favorites=1')} client={f.client} />);
    await screen.findByRole('link', { name: 'Fav Film 501' });
    expect(screen.getAllByRole('link', { name: /Fav Film/ }).map(a => a.textContent)).toEqual(['Fav Film 501', 'Fav Film 4']);
    expect(f.calls.find(c => c.url.startsWith('/api/v1/movies'))?.url).toContain('genre=Comedy&decade=1990&unwatched=true&sort=added');
    fireEvent.click(screen.getByText('Filter'));
    expect(screen.getByRole('link', { name: 'Saved' }).getAttribute('href')).toBe('/movies?' + filters);
    expect(screen.getByRole('link', { name: 'Unwatched' }).getAttribute('href')).toContain('favorites=1');
    expect(screen.getByRole('option', { name: 'Recently added' })).toBeTruthy();
    fireEvent.change(screen.getByLabelText('Sort'), { target: { value: 'rating' } });
    expect(location.search).toContain('sort=rating&favorites=1');
  });

  it('opens the grid for a filter, with a Favorites chip', async () => {
    const f = routedFetch({
      'GET /api/v1/categories': () => json(200, { categories: [] }),
      'GET /api/v1/genres': () => json(200, { genres: [] }),
      'GET /api/v1/movies': () => json(200, { items: [{ ref: 'src:m9', kind: 'movie', title: 'Funny Film', source }] }),
    });
    render(<KindPage kind="movie" query={new URLSearchParams('genre=Comedy')} client={f.client} />);
    await screen.findByRole('link', { name: 'Funny Film' });
    fireEvent.click(screen.getByText('Filter'));
    expect(screen.getByRole('link', { name: 'Saved' }).getAttribute('href')).toBe('/movies?genre=Comedy&favorites=1');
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
      render(<KindPage kind="movie" query={new URLSearchParams('tab=soon')} client={f.client} />);

      const soon = (await screen.findByRole('heading', { name: 'Coming soon' })).closest('section')!;
      const film = within(soon).getByRole('link', { name: /Soon Film/ });
      expect(film.getAttribute('href')).toBe('/movies/aio:movie:s1');
      expect(within(film).getByText('Dec 12')).toBeTruthy();
      expect(within(soon).queryByText('Stream')).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it('keeps the Stream now shelves and leaves the featured lists to Home', async () => {
    const strm = (n: number) => ({ ref: `jf:d${n}`, kind: 'movie', title: `Streamed ${n}`, source, owned: false, streams: true });
    const landing = {
      ...LANDING,
      stream_now: [
        { id: 'stream_top_rated', title: 'Top rated to stream', items: [strm(1), strm(2)] },
        { id: 'stream_source_7', title: 'Staff picks', items: [strm(4)] },
        { id: 'stream_genre_1', title: 'Science Fiction to stream', items: [strm(3)] },
      ],
    };
    const f = routes({ 'GET /api/v1/library/landing': () => json(200, landing) });
    render(<KindPage kind="movie" query={new URLSearchParams('tab=stream')} client={f.client} />);

    const top = (await screen.findByRole('heading', { name: 'Top rated to stream' })).closest('section')!;
    const film = within(top).getByRole('link', { name: /Streamed 1/ });
    expect(film.getAttribute('href')).toBe('/movies/jf:d1');
    expect(within(film).getByText('Stream')).toBeTruthy();
    expect(screen.getByRole('heading', { name: 'Science Fiction to stream' })).toBeTruthy();
    expect(screen.queryByRole('heading', { name: 'Staff picks' })).toBeNull();
    expect(featuredLists(landing as never).map((r) => r.title)).toEqual(['Staff picks']);
  });

  it('has no Coming soon when the landing sends none', async () => {
    render(<KindPage kind="movie" query={new URLSearchParams()} client={routes().client} />);
    await screen.findByRole('link', { name: /Comedy,/ });
    expect(screen.queryByRole('heading', { name: 'Coming soon' })).toBeNull();
  });

  it('searches its own kind', () => {
    const f = routes();
    render(<KindPage kind="series" query={new URLSearchParams()} client={f.client} />);
    fireEvent.click(screen.getByText('Filter'));
    const box = screen.getByRole('searchbox', { name: 'Search shows' });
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
    expect(screen.getByText('3 movies · 2 owned · Home source')).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Aliens' }).getAttribute('href')).toBe('/movies/src:m2');
    expect(f.calls[0]!.url).toBe('/api/v1/collections/src%3Abs1');
  });

  it('keeps the summary with the collection artwork and falls back to text', async () => {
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

    const hero = await screen.findByTestId('collection-art');
    expect(within(hero).getByRole('heading', { level: 1, name: 'Alien Collection' })).toBeTruthy();
    expect(within(hero).getByText('3 movies · 2 owned · Home source')).toBeTruthy();
    expect(within(hero).getByText('The crew of the Nostromo and what came after.')).toBeTruthy();
    expect(within(hero).getByRole('link', { name: 'Home' }).getAttribute('href')).toBe('/');
    expect(hero.querySelector('img')!.getAttribute('src')).toBe('/api/v1/images/wide');
    // Artwork that fails to load leaves the plain header.
    fireEvent.error(hero.querySelector('img')!);
    expect(screen.queryByTestId('collection-art')).toBeNull();
    expect(screen.getByRole('heading', { level: 1, name: 'Alien Collection' })).toBeTruthy();
    expect(screen.getByText('The crew of the Nostromo and what came after.')).toBeTruthy();
  });

  it('keeps the plain header without artwork', async () => {
    const f = routedFetch({
      'GET /api/v1/collections/*': () => json(200, { ...LANDING.collections[0], items: [] }),
    });
    render(<CollectionPage ref_="src:bs1" client={f.client} />);
    expect(await screen.findByRole('heading', { level: 1, name: 'Alien Collection' })).toBeTruthy();
    expect(screen.queryByTestId('collection-art')).toBeNull();
  });

  it('says so when the collection is gone', async () => {
    const f = routedFetch({ 'GET /api/v1/collections/*': () => json(404, { error: { code: 'not_found', message: 'no such collection' } }) });
    render(<CollectionPage ref_="src:gone" client={f.client} />);
    expect((await screen.findByRole('alert')).textContent).toContain('no such collection');
  });
});
