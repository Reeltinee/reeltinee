import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { json, routedFetch } from '../test/fakes';
import { givePrefs } from '../test/prefs';
import { AXE_TIMEOUT, expectAccessible } from '../test/axe';
import { forgetPrefs } from '../lib/prefs';
import { resetReady } from '../lib/ready';
import { rememberChannel } from '../lib/home';
import { artMeasure, FAVORITES_ON_HOME, findBackdrop, HomePage, liveLine, useLiveBackdrop } from './Home';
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

function routes(h: unknown = home(), sports: unknown = { scores_source: '', sports: [], games: [] }, extra: Parameters<typeof routedFetch>[0] = {}) {
  return routedFetch({
    'GET /api/v1/library/landing': () => json(200, { genres: [], decades: [], collections: [], favorites_count: 0 }),
    ...extra,
    'GET /api/v1/home': () => json(200, h),
    'GET /api/v1/sports': () => json(200, sports),
    'GET /api/v1/channels/now': (c) => {
      const refs = (new URL(c.url, 'http://x').searchParams.get('refs') ?? '').split(',');
      return json(200, { channels: Object.fromEntries(refs.filter((r) => NOW[r]).map((r) => [r, NOW[r]])) });
    },
    'GET /api/v1/items/*': (c) => {
      const ref = decodeURIComponent(c.url.split('/items/')[1]!);
      return json(200, { ref, kind: 'movie', title: ref, source, backdrop: ref === 'src:m4' ? '/api/v1/image?u=m4-wide' : undefined });
    },
  });
}

const titles = () => screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent);

describe('Home', () => {
  it('shows Games on now after Your channels when a game is live, a card playing its best channel', async () => {
    const t = Date.now();
    const game = {
      id: 'g1', sport: 'football', league: 'NFL', start: new Date(t - 3600e3).toISOString(), stop: new Date(t + 3600e3).toISOString(),
      state: 'live', scored: true, detail: '4:12 - 3rd', home_known: true,
      teams: [{ name: 'Harbor City Gulls', abbr: 'HCG', score: '24', followed: true }, { name: 'Ridgeback Foxes', abbr: 'RBF', score: '17' }],
      channels: [{ channel: { ref: 'src:c12', kind: 'channel', title: 'Sports One HD', number: 12, source }, title: 'NFL Football', start: new Date(t).toISOString(), stop: new Date(t).toISOString(), live: true }],
    };
    const f = routes(home(), { scores_source: 'espn', sports: ['football'], games: [game] });
    render(<HomePage client={f.client} />);
    const row = (await screen.findByRole('heading', { level: 2, name: 'Games on now' })).closest('section')!;
    expect(within(row).getByText('24')).toBeTruthy();
    expect(within(row).getByText('On 12 Sports One HD')).toBeTruthy();
    expect(f.calls.find((c) => c.url.includes('/sports'))!.url).toContain('live=1');
  });

  it('opens on Continue Watching: resume in the server order, the next episodes, then live channels, and never says Pick up', async () => {
    rememberChannel('src:c1');
    const f = routes();
    render(<HomePage client={f.client} />);

    // The file's first render: more time while the other files load the machine.
    const live = await screen.findByRole('link', { name: /^Live · 11 CBS Football/ }, { timeout: 3000 });
    const row = live.closest('section')!;
    expect(within(row).getByRole('heading', { level: 2 }).textContent).toBe('Continue watching');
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

    expect(titles()[0]).toBe('Continue watching');
    expect(screen.getByRole('link', { name: 'Search' }).getAttribute('href')).toBe('/search');
  });

  it('has no accessibility violations axe can find', async () => {
    rememberChannel('src:c1');
    const f = routes(home([{ ref: 'src:m9', kind: 'movie', title: 'Film Nine', source }]));
    render(<HomePage client={f.client} />);
    await screen.findByRole('link', { name: /^Live · 11 CBS Football/ }, { timeout: 3000 });
    await expectAccessible();
  }, AXE_TIMEOUT);

  it('keeps a channel live in Continue Watching under Your channels, and splits an older server\'s Recently added', async () => {
    rememberChannel('src:c1');
    const f = routes(home([channel('src:c1', 'CBS', 11), channel('src:c2', 'ABC', 8), channel('src:c3', 'Quiet')]));
    render(<HomePage client={f.client} />);

    const yours = (await screen.findByRole('link', { name: /^Live · 8 ABC World News/ })).closest('section')!;
    expect(within(yours).getByRole('heading', { level: 2 }).textContent).toBe('Your channels');
    // Owner: CBS stays though it's live in Continue Watching; Quiet has no guide data, so it is there by name.
    expect(within(yours).getAllByRole('link', { name: /^Live/ }).map((a) => a.textContent)).toEqual([
      expect.stringMatching(/^Live · 11 CBS/),
      expect.stringMatching(/^Live · 8 ABC/),
      'Live · Quiet  Quiet Watch live',
    ]);
    expect(within(yours).getByRole('link', { name: /^Live · Quiet/ }).getAttribute('href')).toContain('src%3Ac3');
    // Continue Watching's live cards stay those with something on.
    const cont = screen.getByRole('heading', { level: 2, name: 'Continue watching' }).closest('section')!;
    expect(within(cont).queryByRole('link', { name: /Quiet/ })).toBeNull();
    expect(screen.getAllByRole('link', { name: /^Live · 11 CBS/ })).toHaveLength(2);
    // An older server sends no new_films: Recently added's films are New films.
    expect(titles()).toEqual(['Continue watching', 'New films', 'Because you watched Film One', 'Unfinished series', 'Your channels']);

    const series = screen.getByRole('heading', { level: 2, name: 'Unfinished series' }).closest('section')!;
    expect(within(series).getByRole('link', { name: 'Show One Next: S2 · The Return' }).getAttribute('href')).toBe('/series/src:s1');

    for (const gone of ['On now', 'Up next', 'Recently added', 'Trending movies', 'Coming soon', 'Sci-fi thrillers', 'Recordings']) {
      expect(screen.queryByRole('heading', { name: gone })).toBeNull();
    }
  });

  it('asks about every channel in one request, and again in one', async () => {
    const f = routes(home([channel('src:c1', 'CBS', 11), channel('src:c2', 'ABC', 8), channel('src:c3', 'Quiet')]));
    render(<HomePage client={f.client} />);
    const yours = (await screen.findByRole('link', { name: /^Live · 8 ABC/ })).closest('section')!;
    expect(within(yours).getAllByRole('link', { name: /^Live/ }).map((a) => a.textContent)).toEqual([
      expect.stringMatching(/^Live · 11 CBS/),
      expect.stringMatching(/^Live · 8 ABC/),
      expect.stringMatching(/^Live · Quiet/),
    ]);
    const asks = f.calls.filter((c) => c.url.includes('/channels/'));
    expect(asks).toHaveLength(1);
    expect(new URL(asks[0]!.url, 'http://x').searchParams.get('refs')!.split(',').sort()).toEqual(['src:c1', 'src:c2', 'src:c3']);
  });

  it('shows nothing of a failed request, and the rest of Home', async () => {
    const base = routes(home([channel('src:c1', 'CBS', 11)]));
    const f = routedFetch({
      'GET /api/v1/channels/now': () => json(503, { error: { code: 'unavailable', message: 'busy' } }),
      'GET /api/v1/*': (c) => base.fetch(c.url, { method: c.method }),
    });
    render(<HomePage client={f.client} />);
    await screen.findByRole('heading', { level: 2, name: 'Continue watching' });
    await waitFor(() => expect(f.calls.some((c) => c.url.includes('/channels/now'))).toBe(true));
    await waitFor(() => expect(screen.queryByRole('heading', { level: 2, name: 'Your channels' })).toBeNull());
    expect(screen.getByRole('heading', { level: 2, name: 'Continue watching' })).toBeTruthy();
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
    await screen.findByRole('heading', { name: 'Continue watching' });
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
    act(() => cleanup());

    // A Live-only server whose channel has no guide data: the channel is something to watch.
    const q = routes({ rows: [...empty.rows, { id: 'favorites', title: 'Favorites', items: [channel('src:c3', 'Quiet')] }] });
    render(<HomePage client={q.client} />);
    const card = await screen.findByRole('link', { name: /^Live · Quiet\s+Quiet Watch live$/ });
    const yours = card.closest('section')!;
    expect(within(yours).getByRole('heading', { level: 2 }).textContent).toBe('Your channels');
    expect(within(yours).queryByRole('progressbar')).toBeNull();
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
      'GET /api/v1/channels/now': () =>
        json(200, { channels: { 'src:c9': nowNext('src:c9', 'Matinee', '/img/card-frame'), 'src:c8': nowNext('src:c8', 'Noir', '/img/card-poster') } }),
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
    expect(headings[1]).toBe('Continue watching');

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
    const row = screen.getByRole('heading', { level: 2, name: 'Continue watching' }).closest('section')!;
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
// seen, New films, New episodes, then Because you watched (the owner's
// 2026-12-08 pick; it was left off Home on 2026-11-29).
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
  it('shows the eight rows in the picked order, and none of the others', async () => {
    const f = routes(home4899());
    render(<HomePage client={f.client} />);
    await screen.findByRole('heading', { level: 2, name: 'New episodes' });
    await screen.findByRole('heading', { level: 2, name: 'Your channels' });
    expect(titles()).toEqual(['Continue watching', 'Favorites', 'New films', 'New episodes', 'Because you watched Film One', 'Unfinished series', 'Your channels', "Top rated you haven't seen"]);
    for (const gone of ['Recently added', 'Trending movies', 'Coming soon', 'Sci-fi thrillers', 'On now', 'Recently watched']) {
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
    await waitFor(() => expect(yourLinks()).toHaveLength(3));
    expect(yourLinks().map((a) => a.textContent)).toEqual([expect.stringMatching(/^Live · 11 CBS/), expect.stringMatching(/^Live · 8 ABC/), expect.stringMatching(/^Live · Quiet/)]);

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

describe('Home, Because you watched', () => {
  afterEach(() => forgetPrefs());
  const row = (id: string, hidden = false) => ({ id, hidden });
  const film = (n: number) => ({ ref: `src:b${n}`, kind: 'movie', title: `Similar ${n}`, source });
  const withBecause = () =>
    ({
      rows: [
        ...home4899().rows.filter((r) => r.id !== 'because_you_watched'),
        { id: 'because_you_watched', title: 'Because you watched Film One', items: [film(1), film(2), film(3), film(4)] },
        { id: 'because_you_watched_2', title: 'Because you watched Show Two', items: [film(5), film(6), film(7), film(8), channel('src:c9', 'Chan')] },
      ],
    });

  it('draws each server row after New episodes, in its order, with its own title and posters that open the title', async () => {
    const f = routes(withBecause());
    render(<HomePage client={f.client} />);
    await screen.findByRole('heading', { level: 2, name: 'Because you watched Show Two' });
    const shown = titles();
    const at = shown.indexOf('New episodes');
    expect(shown.slice(at, at + 3)).toEqual(['New episodes', 'Because you watched Film One', 'Because you watched Show Two']);
    const second = screen.getByRole('heading', { level: 2, name: 'Because you watched Show Two' }).closest('section')!;
    const links = within(second).getAllByRole('link');
    expect(links.map((a) => decodeURIComponent(a.getAttribute('href')!))).toContain('/movies/src:b5');
    expect(second.textContent).not.toMatch(/Chan/);
  });

  it('follows the account order and can be hidden', async () => {
    await givePrefs({ home_rows: [row('because_you_watched'), row('favorites'), row('continue_watching'), row('new_films', true)] });
    const f = routes(withBecause());
    render(<HomePage client={f.client} />);
    await screen.findByRole('heading', { level: 2, name: 'Because you watched Film One' });
    expect(titles().slice(0, 3)).toEqual(['Because you watched Film One', 'Because you watched Show Two', 'Favorites']);
    cleanup();
    forgetPrefs();
    await givePrefs({ home_rows: [row('because_you_watched', true), row('favorites')] });
    render(<HomePage client={routes(withBecause()).client} />);
    await screen.findByRole('heading', { level: 2, name: 'Favorites' });
    expect(screen.queryByRole('heading', { name: /^Because you watched/ })).toBeNull();
  });

  it('shows nothing when the server sends no such row', async () => {
    const h = withBecause();
    h.rows = h.rows.filter((r) => !r.id.startsWith('because_you_watched'));
    render(<HomePage client={routes(h).client} />);
    await screen.findByRole('heading', { level: 2, name: 'New episodes' });
    expect(screen.queryByRole('heading', { name: /^Because you watched/ })).toBeNull();
  });
});

describe("Home, Today's pick", () => {
  it('is a wide card with the backdrop, title, year, a line of the story and Play, without the old heading', async () => {
    const h = home();
    const pickRow = h.rows.find((r) => r.id === 'todays_pick')!;
    pickRow.items = [{ ref: 'src:m7', kind: 'movie', title: 'Film Seven', year: 1999, source }];
    const f = routedFetch({
      'GET /api/v1/home': () => json(200, h),
      'GET /api/v1/items/*': (c) => {
        const ref = decodeURIComponent(c.url.split('/items/')[1]!);
        return json(200, { ref, kind: 'movie', title: ref, source, backdrop: '/api/v1/image?u=m7-wide', overview: 'A crew finds a signal.' });
      },
      'GET /api/v1/channels/*': () => json(404, { error: 'not found' }),
    });
    render(<HomePage client={f.client} />);
    const card = await screen.findByRole('region', { name: "Today's pick" });
    expect(within(card).getByRole('link', { name: 'Film Seven' }).getAttribute('href')).toBe('/movies/src:m7');
    expect(within(card).getByText('1999')).toBeTruthy();
    await waitFor(() => expect(within(card).getByText('A crew finds a signal.')).toBeTruthy());
    const play = within(card).getByRole('link', { name: 'Play Film Seven' });
    expect(play.getAttribute('href')).toBe('/play/src%3Am7');
    expect(play.textContent).toBe('Play');
    // The backdrop is decoration: the title already names the card.
    await waitFor(() => expect(card.querySelector('img')?.getAttribute('src')).toBe('/api/v1/image?u=m7-wide'));
    expect(card.querySelector('img')!.getAttribute('alt')).toBe('');
    // No repeated small heading, and no heading of the theme either.
    expect(document.body.textContent).not.toMatch(/changes daily/i);
    expect(screen.queryByRole('heading', { name: /today.s pick|Sci-fi thrillers/i })).toBeNull();
  });

  it('is left out when the server sends no pick', async () => {
    const h = home();
    h.rows = h.rows.filter((r) => r.id !== 'todays_pick');
    render(<HomePage client={routes(h).client} />);
    await screen.findByRole('heading', { level: 2, name: 'New films' });
    expect(screen.queryByRole('region', { name: "Today's pick" })).toBeNull();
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
    expect(titles()).toEqual(['New episodes', 'Continue watching', 'Unfinished series', 'Your channels', "Top rated you haven't seen", 'New films', 'Because you watched Film One']);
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
    expect(screen.queryByRole('heading', { name: 'Continue watching' })).toBeNull();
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

describe('findBackdrop', () => {
  it('shares one search between cards, and asks again after a failure rather than remembering none', async () => {
    let fail = true;
    const f = routedFetch({
      'GET /api/v1/items/*': () => (fail ? json(500, { error: { code: 'internal', message: 'down' } }) : json(200, { ref: 'src:m1', kind: 'movie', title: 'M', source, backdrop: '/api/v1/image?u=wide' })),
    });
    const [a, b] = await Promise.all([findBackdrop('src:m1', f.client), findBackdrop('src:m1', f.client)]);
    expect([a, b]).toEqual([null, null]);
    expect(f.calls).toHaveLength(1);
    fail = false;
    expect(await findBackdrop('src:m1', f.client)).toBe('/api/v1/image?u=wide');
    expect(f.calls).toHaveLength(2);
  });
});

describe('Home, Ready for you', () => {
  beforeEach(() => resetReady());
  const ready = (ref: string, kind: string, title: string, id: string, body: string, extra: object = {}) => ({
    ref,
    kind,
    title,
    source,
    ready: { id, kind: kind === 'movie' ? 'requested' : kind, body },
    ...extra,
  });
  const withReady = () => {
    const h = home();
    h.rows.push({
      id: 'ready_for_you',
      title: 'Ready for you',
      items: [
        ready('src:m9', 'movie', 'Dune', 'n1', 'In the library now'),
        ready('src:e9', 'episode', 'The Return', 'n2', 'New episode: S2 E5 · The Return', { series_title: 'Show One' }),
      ] as never[],
    });
    return h;
  };

  it('shows what is ready after Continue Watching, with why, marks it seen, and dismisses an item', async () => {
    const f = routes(withReady(), undefined, {
      'POST /api/v1/me/notifications/seen': () => new Response(null, { status: 204 }),
      'DELETE /api/v1/me/notifications/*': () => new Response(null, { status: 204 }),
    });
    render(<HomePage client={f.client} />);
    const row = await screen.findByRole('region', { name: 'Ready for you' });
    await screen.findByRole('heading', { level: 2, name: 'Continue watching' });
    expect(titles().slice(0, 2)).toEqual(['Continue watching', 'Ready for you']);
    expect(row.textContent).toContain('In the library now');
    expect(row.textContent).toContain('Show One');
    expect(row.textContent).toContain('New episode: S2 E5 · The Return');
    await waitFor(() => expect(f.calls.some((c) => c.method === 'POST' && c.url === '/api/v1/me/notifications/seen')).toBe(true));
    fireEvent.click(within(row).getByRole('button', { name: 'Dismiss Dune' }));
    await waitFor(() => expect(f.calls.some((c) => c.method === 'DELETE' && c.url === '/api/v1/me/notifications/n1')).toBe(true));
    expect(within(screen.getByRole('region', { name: 'Ready for you' })).queryByText('Dune')).toBeNull();
  });

  it('leaves the row out when it is hidden or empty', async () => {
    await givePrefs({ home_rows: [{ id: 'ready_for_you', hidden: true }, { id: 'continue_watching', hidden: false }] });
    const f = routes(withReady());
    render(<HomePage client={f.client} />);
    await screen.findByRole('heading', { name: 'Continue watching' });
    expect(screen.queryByRole('region', { name: 'Ready for you' })).toBeNull();
    forgetPrefs();
  });
});

describe('Home, Favorites, featured lists and Collections (owner, 2026-12-11)', () => {
  afterEach(() => forgetPrefs());
  const row = (id: string, hidden = false) => ({ id, hidden });
  const film = (n: number) => ({ ref: `src:fv${n}`, kind: 'movie', title: `Fave ${n}`, source });
  const strm = (n: number) => ({ ref: `jf:d${n}`, kind: 'movie', title: `Listed ${n}`, source, owned: false, streams: true });
  const LANDING = {
    genres: [],
    decades: [],
    favorites_count: 12,
    collections: [{ ref: 'src:bs1', name: 'Alien Collection', count: 3, owned_count: 2, images: ['/api/v1/images/a1'], source }],
    stream_now: [
      { id: 'stream_top_rated', title: 'Top rated to stream', items: [strm(1)] },
      { id: 'stream_source_7', title: 'Staff picks', items: [strm(2), strm(3)] },
    ],
  };
  const withFavorites = () => ({ rows: [...home4899().rows.filter((r) => r.id !== 'favorites'), { id: 'favorites', title: 'Favorites', items: Array.from({ length: 12 }, (_, i) => film(i + 1)) }] });

  it('shows the first favorites and a See all tile that opens every one', async () => {
    const f = routes(withFavorites());
    render(<HomePage client={f.client} />);
    const shelf = (await screen.findByRole('heading', { level: 2, name: 'Favorites' })).closest('section')!;
    const posters = within(shelf).getAllByRole('link', { name: /^Fave \d+/ });
    expect(posters).toHaveLength(FAVORITES_ON_HOME);
    expect(FAVORITES_ON_HOME).toBe(8);
    expect(within(shelf).getByRole('link', { name: 'See all favorites' }).getAttribute('href')).toBe('/favorites');
    expect(within(shelf).getByRole('link', { name: 'See all: Favorites' }).getAttribute('href')).toBe('/favorites');
  });

  it("draws the library's featured lists and Collections from the landing, in the default order", async () => {
    const f = routes(withFavorites(), undefined, { 'GET /api/v1/library/landing': () => json(200, LANDING) });
    render(<HomePage client={f.client} />);
    const cols = (await screen.findByRole('heading', { level: 2, name: 'Collections' })).closest('section')!;
    expect(within(cols).getByRole('link', { name: 'Alien Collection, 3 films · 2 owned' }).getAttribute('href')).toBe('/collections/src%3Abs1');
    const lists = screen.getByRole('heading', { level: 2, name: 'Staff picks' }).closest('section')!;
    expect(within(lists).getAllByRole('link', { name: /^Listed/ })).toHaveLength(2);
    // Only the source's own lists: the landing's other Stream now shelves stay under Movies and Shows.
    expect(screen.queryByRole('heading', { name: 'Top rated to stream' })).toBeNull();
    const shown = titles();
    const at = (t: string) => shown.indexOf(t);
    expect(at('Because you watched Film One')).toBeLessThan(at('Staff picks'));
    expect(at('Staff picks')).toBeLessThan(at('Unfinished series'));
    expect(at('Favorites')).toBeLessThan(at('Collections'));
    expect(at('Collections')).toBeLessThan(at("Top rated you haven't seen"));
    // The landing of every kind.
    expect(f.calls.some((c) => c.url === '/api/v1/library/landing')).toBe(true);
  });

  it('follows the account order for both rows, and asks for no landing when both are hidden', async () => {
    await givePrefs({ home_rows: [row('collections'), row('featured_lists'), row('continue_watching')] });
    const f = routes(withFavorites(), undefined, { 'GET /api/v1/library/landing': () => json(200, LANDING) });
    render(<HomePage client={f.client} />);
    await screen.findByRole('heading', { level: 2, name: 'Collections' });
    expect(titles().slice(0, 2)).toEqual(['Collections', 'Staff picks']);
    cleanup();
    forgetPrefs();
    await givePrefs({ home_rows: [row('collections', true), row('featured_lists', true), row('favorites')] });
    const g = routes(withFavorites(), undefined, { 'GET /api/v1/library/landing': () => json(200, LANDING) });
    render(<HomePage client={g.client} />);
    await screen.findByRole('heading', { level: 2, name: 'Favorites' });
    expect(g.calls.some((c) => c.url.startsWith('/api/v1/library/landing'))).toBe(false);
  });
});

