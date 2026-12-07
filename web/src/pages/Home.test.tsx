import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { json, routedFetch } from '../test/fakes';
import { givePrefs } from '../test/prefs';
import { forgetPrefs } from '../lib/prefs';
import { rememberChannel } from '../lib/home';
import { artMeasure, HomePage, liveLine, useLiveBackdrop } from './Home';
import type { LiveCard } from '../lib/home';
import { readFileSync } from 'node:fs';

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
        items: [
          { ref: 'src:m1', kind: 'movie', title: 'Film One', source, position_ms: 6_300_000, duration_ms: 8_640_000 },
          { ref: 'src:m4', kind: 'movie', title: 'Film Four', source, position_ms: 60_000, duration_ms: 600_000 },
        ],
      },
      {
        id: 'up_next',
        title: 'Up next',
        items: [{ ref: 'src:e5', kind: 'episode', title: 'The Return', source, series: 'src:s1', series_title: 'Show One', season: 2 }],
      },
      { id: 'favorites', title: 'Favorites', items: favorites },
      { id: 'recently_added', title: 'Recently added', items: [{ ref: 'src:m2', kind: 'movie', title: 'Film Two', source }] },
      { id: 'top_rated', title: 'Top rated', items: [] },
      { id: 'because_you_watched', title: 'Because you watched Film One', items: [{ ref: 'src:m3', kind: 'movie', title: 'Film Three', source }] },
      { id: 'shelf_aio_movie_tmdb_trending', title: 'Trending movies', items: [{ ref: 'aio:movie:tt1', kind: 'movie', title: 'Film Five', source }] },
      { id: 'coming_soon', title: 'Coming soon', items: [{ ref: 'src:m6', kind: 'movie', title: 'Film Six', source, released: '2099-01-01' }] },
      { id: 'todays_pick', title: 'Sci-fi thrillers', items: [{ ref: 'src:m7', kind: 'movie', title: 'Film Seven', source }] },
    ],
  };
}

const NOW: Record<string, { channel: unknown; now: unknown; next: unknown }> = {
  'src:c1': {
    channel: channel('src:c1', 'CBS', 11),
    now: { title: 'Football', start: minutes(-45), stop: minutes(135), backdrop: '/api/v1/image?u=football-wide' },
    next: { title: 'Late News', start: minutes(135), stop: minutes(165) },
  },
  'src:c2': { channel: channel('src:c2', 'ABC', 8), now: { title: 'World News', start: minutes(-10), stop: minutes(20) }, next: null },
  'src:c3': { channel: channel('src:c3', 'Quiet'), now: null, next: null },
};

function routes(h: unknown = home()) {
  return routedFetch({
    'GET /api/v1/home': () => json(200, h),
    'GET /api/v1/channels/*': (c) => {
      const ref = decodeURIComponent(c.url.split('/channels/')[1]!.split('/now')[0]!);
      return NOW[ref] ? json(200, NOW[ref]) : json(404, { error: 'not found' });
    },
    'GET /api/v1/items/*': (c) => {
      const ref = decodeURIComponent(c.url.split('/items/')[1]!);
      return json(200, { ref, kind: 'movie', title: ref, source, backdrop: ref === 'src:m4' ? '/api/v1/image?u=m4-wide' : undefined });
    },
  });
}

const titles = () => screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent);

describe('Home', () => {
  it('opens on Continue Watching: resume in the server order, the next episodes, then live channels, and never says Pick up', async () => {
    rememberChannel('src:c1');
    const f = routes();
    render(<HomePage client={f.client} />);

    const live = await screen.findByRole('link', { name: /^Live · 11 CBS Football/ });
    const row = live.closest('section')!;
    expect(within(row).getByRole('heading', { level: 2 }).textContent).toBe('Continue Watching');
    const names = within(row).getAllByRole('link').map((a) => a.textContent!.replace(/\s+/g, ' ').trim());
    expect(names[0]).toBe('Resume Film One 1h 45m of 2h 24m');
    expect(names[1]).toMatch(/^Resume Film Four /);
    expect(names[2]).toBe('Next episode Show One S2 · The Return');
    expect(names[3]).toBe(`Live · 11 CBS Football ${liveLine({ kind: 'live', channel: NOW['src:c1']!.channel as never, now: NOW['src:c1']!.now as never, next: NOW['src:c1']!.next as never })}`);
    expect(names[3]).toMatch(/Ends .* · next Late News$/);
    expect(live.getAttribute('href')).toBe('/play/src%3Ac1?start=0&from=guide');
    expect(within(row).getByRole('link', { name: /^Resume Film One/ }).getAttribute('href')).toBe('/play/src%3Am1?start=6300000');
    expect(within(live).getByRole('progressbar', { name: 'Program progress', hidden: true }).getAttribute('aria-valuenow')).toBe('25');
    expect(within(row).getAllByTestId('card-label').map((l) => l.textContent)).toEqual(['Resume', 'Resume', 'Next episode', 'Live · 11 CBS']);
    // Owner: "Pick up" never appears, on a card,
    // the stage above the row or in any label a screen reader hears.
    expect(document.body.innerHTML).not.toMatch(/pick\s*up/i);

    expect(titles()[0]).toBe('Continue Watching');
    expect(screen.getByRole('link', { name: 'Search' }).getAttribute('href')).toBe('/search');
  });

  it('keeps a channel live in Continue Watching under Your channels, and splits an older server\'s Recently added', async () => {
    rememberChannel('src:c1');
    const f = routes(home([channel('src:c1', 'CBS', 11), channel('src:c2', 'ABC', 8), channel('src:c3', 'Quiet')]));
    render(<HomePage client={f.client} />);

    const yours = (await screen.findByRole('link', { name: /^Live · 8 ABC World News/ })).closest('section')!;
    expect(within(yours).getByRole('heading', { level: 2 }).textContent).toBe('Your channels');
    // Owner: CBS stays though it's live in Continue Watching; Quiet has nothing on.
    expect(within(yours).getAllByRole('link', { name: /^Live/ }).map((a) => a.textContent)).toEqual([
      expect.stringMatching(/^Live · 11 CBS/),
      expect.stringMatching(/^Live · 8 ABC/),
    ]);
    expect(screen.getAllByRole('link', { name: /^Live · 11 CBS/ })).toHaveLength(2);
    // An older server sends no new_films: Recently added's films are New films.
    expect(titles()).toEqual(['Continue Watching', 'Unfinished series', 'Your channels', 'New films']);

    const series = screen.getByRole('heading', { level: 2, name: 'Unfinished series' }).closest('section')!;
    expect(within(series).getByRole('link', { name: 'Show One Next: S2 · The Return' }).getAttribute('href')).toBe('/series/src:s1');

    for (const gone of ['On now', 'Up next', 'Recently added', 'Because you watched Film One', 'Trending movies', 'Coming soon', 'Sci-fi thrillers', 'Recordings']) {
      expect(screen.queryByRole('heading', { name: gone })).toBeNull();
    }
  });

  it('shows the focused or hovered card above the row on a computer, with a 16:9 backdrop only', async () => {
    rememberChannel('src:c1');
    const f = routes();
    render(<HomePage client={f.client} />);

    const stage = await screen.findByTestId('row-backdrop');
    expect(stage.getAttribute('aria-hidden')).toBe('true');
    // The first card by default: Film One has no backdrop, so the stage has none (never its poster).
    expect(stage.textContent).toContain('Film One');
    expect(within(stage).queryByTestId('row-backdrop-art')).toBeNull();

    act(() => {
      fireEvent.focus(screen.getByRole('link', { name: /^Resume Film Four/ }));
    });
    expect(screen.getByTestId('row-backdrop').textContent).toContain('Film Four');
    expect((await within(screen.getByTestId('row-backdrop')).findByTestId('row-backdrop-art')).getAttribute('src')).toBe('/api/v1/image?u=m4-wide');

    const live = await screen.findByRole('link', { name: /^Live · 11 CBS/ });
    act(() => {
      fireEvent.mouseEnter(live);
    });
    const now = screen.getByTestId('row-backdrop');
    expect(now.textContent).toContain('Football');
    expect(within(now).getByTestId('row-backdrop-art').getAttribute('src')).toBe('/api/v1/image?u=football-wide');
  });

  it('leaves out the live cards and Your channels with no channels, and asks about none', async () => {
    const f = routes();
    render(<HomePage client={f.client} />);
    await screen.findByRole('heading', { name: 'Continue Watching' });
    expect(screen.queryByRole('heading', { name: 'Your channels' })).toBeNull();
    expect(f.calls.some((c) => c.url.includes('/channels/'))).toBe(false);
  });

  it('says there is nothing to watch only when every row is empty', async () => {
    const empty = { rows: [{ id: 'continue_watching', title: 'Continue watching', items: [] }, { id: 'recently_added', title: 'Recently added', items: [] }] };
    const f = routes(empty);
    render(<HomePage client={f.client} />);
    expect(await screen.findByText('Nothing to watch yet')).toBeTruthy();
    act(() => cleanup());

    // A live favorite alone is something to watch.
    const g = routes({ rows: [...empty.rows, { id: 'favorites', title: 'Favorites', items: [channel('src:c2', 'ABC', 8)] }] });
    render(<HomePage client={g.client} />);
    await screen.findByRole('heading', { name: 'Your channels' });
    expect(screen.queryByText('Nothing to watch yet')).toBeNull();
  });
});

describe('Home, a live card on the stage', () => {
  // Pictures' sizes, as the browser would measure them on load.
  const sizes: Record<string, [number, number]> = {
    '/img/frame-wide': [1280, 720],
    '/img/poster-tall': [400, 600],
    '/img/logo-wide': [600, 300],
    '/img/logo-square': [300, 300],
    '/img/poster-tall-2': [400, 600],
    '/img/poster-tall-3': [400, 600],
    '/img/card-frame': [1280, 720],
    '/img/card-poster': [400, 600],
    '/img/card-logo': [300, 300],
  };
  // The measurement answered from the sizes above, every answer counted, so
  // a test waits for exactly the measurements it expects, then for the render.
  let answers = 0;
  beforeEach(() => {
    answers = 0;
    vi.spyOn(artMeasure, 'landscape').mockImplementation(async (src: string) => {
      const s = sizes[src];
      answers++;
      return !!s && s[0] >= s[1] * 1.2;
    });
  });
  /** Waits for n measurements, then lets the hook's state and effects settle. */
  const measured = async (n: number) => {
    await waitFor(() => expect(answers).toBe(n));
    await act(async () => {});
  };
  const card = (now: { image?: string; backdrop?: string }, logo?: string): LiveCard =>
    ({
      kind: 'live',
      channel: { ...channel('src:c9', 'Matinee', 101), image: logo },
      now: { title: 'Shorts', start: minutes(-5), stop: minutes(25), ...now },
      next: null,
    }) as unknown as LiveCard;
  function Probe({ c }: { c: LiveCard }) {
    const art = useLiveBackdrop(c);
    return <p data-testid="art">{art ?? 'colour'}</p>;
  }
  /** The art chosen for a card, once its n measurements are in. */
  const artOf = async (c: LiveCard, n: number) => {
    answers = 0;
    const r = render(<Probe c={c} />);
    await measured(n);
    const got = screen.getByTestId('art').textContent;
    act(() => r.unmount());
    return got;
  };

  it("shows what's on's picture when it is a 16:9 frame", async () => {
    expect(await artOf(card({ image: '/img/frame-wide', backdrop: '/img/other-wide' }, '/img/logo-wide'), 1)).toBe('/img/frame-wide');
  });

  it("falls back to what's on's wide art, never its portrait poster", async () => {
    expect(await artOf(card({ image: '/img/poster-tall', backdrop: '/img/backdrop' }, '/img/logo-wide'), 1)).toBe('/img/backdrop');
  });

  it("then to the channel's picture only if it is landscape, then the plain color", async () => {
    expect(await artOf(card({ image: '/img/poster-tall-2' }, '/img/logo-wide'), 2)).toBe('/img/logo-wide');
    expect(await artOf(card({ image: '/img/poster-tall-3' }, '/img/logo-square'), 2)).toBe('colour');
    expect(await artOf(card({ image: '/img/missing' }), 1)).toBe('colour');
  });
  it('gives the small live cards the same art: a wide frame, never a portrait poster', async () => {
    rememberChannel('src:c8');
    rememberChannel('src:c9');
    const nowNext = (ref: string, title: string, image: string) => ({
      channel: { ...channel(ref, title, 100), image: '/img/card-logo' },
      now: { title: title + ' now', start: minutes(-5), stop: minutes(25), image },
      next: null,
    });
    const f = routedFetch({
      'GET /api/v1/home': () => json(200, { rows: [] }),
      'GET /api/v1/channels/*': (c) =>
        json(200, c.url.includes('c9') ? nowNext('src:c9', 'Matinee', '/img/card-frame') : nowNext('src:c8', 'Noir', '/img/card-poster')),
    });
    render(<HomePage client={f.client} />);
    const wide = await screen.findByRole('link', { name: /Matinee now/ });
    const tall = await screen.findByRole('link', { name: /Noir now/ });
    await waitFor(() => expect(wide.querySelector('[data-testid=live-art]')?.getAttribute('src')).toBe('/img/card-frame'));
    // Once Noir's poster and logo are measured: neither the portrait poster
    // nor the square logo is used as art; the logo shows whole, centered.
    await waitFor(() => expect(artMeasure.landscape).toHaveBeenCalledWith('/img/card-logo'));
    await act(async () => {});
    expect(artMeasure.landscape).toHaveBeenCalledWith('/img/card-poster');
    expect(tall.querySelector('[data-testid=live-art]')).toBeNull();
    expect(tall.querySelector('img')?.getAttribute('src')).toBe('/img/card-logo');
  });
});

describe('Home, one selected card at a time', () => {
  it('keeps the stage on the card the keyboard is on while the pointer rests on another', async () => {
    rememberChannel('src:c1');
    const f = routes();
    render(<HomePage client={f.client} />);
    const four = await screen.findByRole('link', { name: /^Resume Film Four/ });
    const live = await screen.findByRole('link', { name: /^Live · 11 CBS/ });
    // Keyboard focus on Film Four (jsdom has no keyboard modality: say it is).
    const matches = Element.prototype.matches;
    vi.spyOn(Element.prototype, 'matches').mockImplementation(function (this: Element, sel: string) {
      return sel === ':focus-visible' ? this === document.activeElement : matches.call(this, sel);
    });
    act(() => four.focus());
    expect(screen.getByTestId('row-backdrop').textContent).toContain('Film Four');
    act(() => {
      fireEvent.mouseEnter(live);
    });
    expect(screen.getByTestId('row-backdrop').textContent).toContain('Film Four');
    // With the keyboard gone from the row, the pointer picks again.
    act(() => four.blur());
    act(() => {
      fireEvent.mouseEnter(live);
    });
    expect(screen.getByTestId('row-backdrop').textContent).toContain('Football');
  });

  it("drops the hover ring while the keyboard is on a card", () => {
    const css = readFileSync('src/index.css', 'utf8') // vitest runs in web/;
    expect(css.replace(/\s+/g, ' ')).toContain(':root:has(.card:focus-visible) .card:hover:not(:focus-visible) { outline: none; }');
  });
});

// The display a Tailwind class list gives at a viewport width: the unprefixed
// display utility, then each breakpoint's (Tailwind's defaults; index.css's
// @theme sets none) from the smallest up, the last that applies winning.
const BREAKPOINTS: Record<string, number> = { sm: 640, md: 768, lg: 1024, xl: 1280, '2xl': 1536 };
const DISPLAYS = new Set(['hidden', 'block', 'flex', 'inline-flex', 'grid', 'inline-grid', 'inline', 'inline-block', 'contents']);
function shownAt(el: Element, width: number): boolean {
  for (let e: Element | null = el; e; e = e.parentElement) {
    let display = '';
    let at = -1;
    for (const token of Array.from(e.classList)) {
      const [prefix, utility] = token.includes(':') ? token.split(':') : ['', token];
      if (!DISPLAYS.has(utility!)) continue;
      const min = prefix ? BREAKPOINTS[prefix!] : 0;
      if (min === undefined) throw new Error(`unexpected variant ${token}`);
      if (min <= width && min >= at) {
        display = utility!;
        at = min;
      }
    }
    if (display === 'hidden' || e.hasAttribute('hidden')) return false;
  }
  return true;
}

describe('Home, owner decisions', () => {
  it('has no rotating hero or carousel: the first heading is Continue Watching', async () => {
    rememberChannel('src:c1');
    const f = routes(home([channel('src:c2', 'ABC', 8)]));
    const { container } = render(<HomePage client={f.client} />);
    await screen.findByRole('link', { name: /^Live · 8 ABC/ });

    // The page's only h1 is the screen-reader title; the first heading on
    // the page after it is Continue Watching's.
    const headings = screen.getAllByRole('heading').map((h) => h.textContent);
    expect(headings[0]).toBe('Home');
    expect(screen.getByRole('heading', { level: 1 }).classList.contains('sr-only')).toBe(true);
    expect(headings[1]).toBe('Continue Watching');

    // No carousel: no slides, no slide controls, no stacked inert panels.
    expect(container.querySelector('[aria-roledescription]')).toBeNull();
    expect(container.querySelector('[inert]')).toBeNull();
    expect(container.querySelector('[data-testid*="hero" i], [data-testid*="carousel" i], [data-testid*="slide" i]')).toBeNull();
    expect(container.querySelector('[class*="hero" i], [class*="carousel" i], [class*="slide" i]')).toBeNull();
    expect(screen.queryByRole('button', { name: /next|previous|pause|slide/i })).toBeNull();
    expect(screen.queryByRole('tablist')).toBeNull();
    // The one thing above the row is the stage, and it shows the first card,
    // not a featured pick of its own.
    expect(screen.getAllByTestId('row-backdrop')).toHaveLength(1);
    expect(screen.getByTestId('row-backdrop').textContent).toContain('Film One');
  });

  it('gives a phone (390 px) no backdrop above Continue Watching, and a computer one', async () => {
    rememberChannel('src:c1');
    const f = routes();
    const { container } = render(<HomePage client={f.client} />);
    await screen.findByRole('link', { name: /^Live · 11 CBS/ });
    const stage = screen.getByTestId('row-backdrop');
    const row = screen.getByRole('heading', { level: 2, name: 'Continue Watching' }).closest('section')!;
    expect(stage.compareDocumentPosition(row) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    // A phone: no backdrop shows above the row, neither the stage nor any
    // decorative picture (the header's wordmark, with its name, stays).
    expect(shownAt(stage, 390)).toBe(false);
    const above = Array.from(container.querySelectorAll('*')).filter(
      (el) => el.compareDocumentPosition(row) & Node.DOCUMENT_POSITION_FOLLOWING && !el.contains(row),
    );
    expect(above.filter((el) => ((el.tagName === 'IMG' && el.getAttribute('alt') === '') || /backdrop|stage/i.test(el.getAttribute('data-testid') ?? '')) && shownAt(el, 390))).toEqual([]);
    // A computer: the stage shows (so the check above can fail).
    expect(shownAt(stage, 1280)).toBe(true);
    // index.css keeps Tailwind's breakpoints, so sm: starts at 640 px.
    expect(readFileSync('src/index.css', 'utf8')).not.toContain('--breakpoint');
  });

  it('gives a phone no backdrop before the row has loaded either', async () => {
    const f = routes({ rows: [] });
    const { container } = render(<HomePage client={f.client} />);
    await screen.findByText('Nothing to watch yet');
    expect(screen.queryByTestId('row-backdrop')).toBeNull();
    // The computer's spacer in its place is hidden on a phone too.
    const spacer = container.querySelector('div.min-w-0 > div.sm\\:block');
    expect(spacer).not.toBeNull();
    expect(shownAt(spacer!, 390)).toBe(false);
  });
});

// The owner's Home ("A + favourites, top rated";
// labels in American English, 2026-12-01): Continue Watching, Unfinished series
// then Start a series, Your channels, Favorites, Top rated you haven't
// seen, New films, New episodes. Never "Because you watched" (2026-11-29).
function home4899(over: Record<string, unknown[]> = {}) {
  const base = home([channel('src:c3', 'Quiet')]);
  const rows: { id: string; title: string; items: unknown[] }[] = base.rows.filter((r) => r.id !== 'favorites' && r.id !== 'top_rated');
  const add = (id: string, items: unknown[]) => rows.push({ id, title: id, items: over[id] ?? items });
  add('favorites', [channel('src:c3', 'Quiet'), { ref: 'src:m8', kind: 'movie', title: 'Fave Film', source }, { ref: 'src:s8', kind: 'series', title: 'Fave Show', source }]);
  add('top_rated', [{ ref: 'src:m9', kind: 'movie', title: 'Best Unseen', source, rating: 8.7 }]);
  add('on_now', [channel('src:c1', 'CBS', 11), channel('src:c2', 'ABC', 8)]);
  add('recent_channels', [channel('src:c2', 'ABC', 8)]);
  add('start_series', [
    { ref: 'src:s2', kind: 'series', title: 'Bear Show', source, rating: 8.5 },
    { ref: 'src:s1', kind: 'series', title: 'Show One', source, rating: 9.1 },
    { ref: 'src:s3', kind: 'series', title: 'Unrated Show', source },
  ]);
  add('new_films', [{ ref: 'src:m10', kind: 'movie', title: 'New Film', source }]);
  add('new_series', [{ ref: 'src:s10', kind: 'series', title: 'New Show', source }]);
  return { rows };
}

describe('Home rows (owner)', () => {
  it('shows the seven rows in the picked order, and none of the others', async () => {
    const f = routes(home4899());
    render(<HomePage client={f.client} />);
    await screen.findByRole('heading', { level: 2, name: 'New episodes' });
    await screen.findByRole('heading', { level: 2, name: 'Your channels' });
    expect(titles()).toEqual(['Continue Watching', 'Unfinished series', 'Your channels', 'Favorites', "Top rated you haven't seen", 'New films', 'New episodes']);
    for (const gone of ['Recently added', 'Because you watched Film One', 'Trending movies', 'Coming soon', 'Sci-fi thrillers', 'On now', 'Recently watched']) {
      expect(screen.queryByRole('heading', { name: gone })).toBeNull();
    }
    // American English labels (owner, 2026-12-01).
    expect(document.body.textContent).not.toMatch(/favourite/i);
  });

  it('follows the unfinished series with Start a series cards, best rated first as the server sends them', async () => {
    const f = routes(home4899());
    render(<HomePage client={f.client} />);
    const row = (await screen.findByRole('heading', { level: 2, name: 'Unfinished series' })).closest('section')!;
    const names = within(row).getAllByRole('link').map((a) => a.textContent!.replace(/\s+/g, ' ').trim());
    // Show One is unfinished already, so it isn't offered to start.
    expect(names).toEqual(['Show One Next: S2 · The Return', 'Bear Show Start S1 E1 · ★ 8.5', 'Unrated Show Start S1 E1']);
    expect(within(row).getByRole('link', { name: /^Bear Show/ }).getAttribute('href')).toBe('/series/src:s2');
  });

  it('shows Unfinished series with Start a series alone when nothing is in progress', async () => {
    const h = home4899();
    h.rows = h.rows.map((r) => (r.id === 'up_next' ? { ...r, items: [] } : r));
    const f = routes(h);
    render(<HomePage client={f.client} />);
    const row = (await screen.findByRole('heading', { level: 2, name: 'Unfinished series' })).closest('section')!;
    expect(within(row).getAllByRole('link')).toHaveLength(3);
  });

  it('fills Your channels with favorites, then the channels watched most, then the most watched', async () => {
    const f = routes(home4899({ favorites: [channel('src:c1', 'CBS', 11)], recent_channels: [channel('src:c2', 'ABC', 8)], on_now: [channel('src:c1', 'CBS', 11), channel('src:c2', 'ABC', 8), channel('src:c3', 'Quiet')] }));
    render(<HomePage client={f.client} />);
    // The row shows once a channel has answered (a skeleton until then).
    const yourLinks = () => within(screen.getByRole('heading', { level: 2, name: 'Your channels' }).closest('section')!).getAllByRole('link', { name: /^Live/ });
    await waitFor(() => expect(yourLinks()).toHaveLength(2));
    expect(yourLinks().map((a) => a.textContent)).toEqual([expect.stringMatching(/^Live · 11 CBS/), expect.stringMatching(/^Live · 8 ABC/)]);

    cleanup();
    // No favorites: the row still fills, from what's watched.
    const g = routes(home4899({ favorites: [], recent_channels: [], on_now: [channel('src:c2', 'ABC', 8)] }));
    render(<HomePage client={g.client} />);
    await waitFor(() => expect(yourLinks().map((a) => a.textContent)).toEqual([expect.stringMatching(/^Live · 8 ABC/)]));
  });

  it("shows Favorites' films and shows, Top rated you haven't seen, New films and New episodes from their rows", async () => {
    const f = routes(home4899());
    render(<HomePage client={f.client} />);
    const shelf = async (name: string) => (await screen.findByRole('heading', { level: 2, name })).closest('section')!;
    const linkNames = (s: HTMLElement) => within(s).getAllByRole('link').map((a) => a.getAttribute('aria-label') ?? a.textContent);
    expect(linkNames(await shelf('Favorites')).join(' | ')).toMatch(/Fave Film.*Fave Show/);
    expect(linkNames(await shelf('Favorites')).join(' ')).not.toMatch(/Quiet/);
    expect(linkNames(await shelf("Top rated you haven't seen")).join(' ')).toMatch(/Best Unseen/);
    expect(linkNames(await shelf('New films')).join(' ')).toMatch(/New Film/);
    expect(linkNames(await shelf('New episodes')).join(' ')).toMatch(/New Show/);
  });
});

describe('Home rows, personal order', () => {
  afterEach(() => forgetPrefs());
  const row = (id: string, hidden = false) => ({ id, hidden });

  it('shows the rows in the account order and leaves out the hidden ones', async () => {
    await givePrefs({
      home_rows: [row('new_episodes'), row('favorites', true), row('continue_watching'), row('unfinished_series'), row('your_channels'), row('top_rated'), row('new_films')],
    });
    const f = routes(home4899());
    render(<HomePage client={f.client} />);
    await screen.findByRole('heading', { level: 2, name: 'New episodes' });
    await screen.findByRole('heading', { level: 2, name: 'Your channels' });
    expect(titles()).toEqual(['New episodes', 'Continue Watching', 'Unfinished series', 'Your channels', "Top rated you haven't seen", 'New films']);
  });

  it('asks about no channel for a hidden Continue Watching or Your channels', async () => {
    rememberChannel('src:c1');
    await givePrefs({
      home_rows: [row('continue_watching', true), row('your_channels', true), row('unfinished_series'), row('favorites'), row('top_rated'), row('new_films'), row('new_episodes')],
    });
    const f = routes(home([channel('src:c1', 'CBS', 11), channel('src:c2', 'ABC', 8)]));
    render(<HomePage client={f.client} />);
    await waitFor(() => expect(f.calls.some((c) => c.url === '/api/v1/home')).toBe(true));
    await screen.findByRole('heading', { level: 2, name: 'Unfinished series' });
    expect(f.calls.filter((c) => c.url.includes('/channels/'))).toHaveLength(0);
    expect(screen.queryByRole('heading', { name: 'Continue Watching' })).toBeNull();
    expect(screen.queryByRole('heading', { name: 'Your channels' })).toBeNull();
    expect(screen.queryByTestId('row-backdrop')).toBeNull();
  });

  it('says so, and where to change it, when every row is hidden', async () => {
    await givePrefs({ home_rows: [row('continue_watching', true)] });
    const f = routes();
    render(<HomePage client={f.client} />);
    await screen.findByText('Every Home row is hidden');
    expect(within(screen.getByText('Every Home row is hidden').parentElement!).getByRole('link', { name: 'Settings' }).getAttribute('href')).toBe('/settings/live');
    expect(screen.queryByText('Nothing to watch yet')).toBeNull();
  });
});
