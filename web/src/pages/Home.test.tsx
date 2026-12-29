import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { json, routedFetch } from '../test/fakes';
import { fixtures } from '../test/profiles';
import { givePrefs } from '../test/prefs';
import { AXE_TIMEOUT, expectAccessible } from '../test/axe';
import { forgetPrefs } from '../lib/prefs';
import { resetReady } from '../lib/ready';
import { SessionContext } from '../lib/session';
import { saveLiveStart } from '../lib/liveTV';
import { rememberChannel } from '../lib/home';
import { artMeasure, findBackdrop, HomePage, HomeRows, liveLine, useLiveBackdrop } from './Home';
import type { LiveCard } from '../lib/home';
import { readFileSync } from 'node:fs';

afterEach(() => {
  act(() => cleanup());
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  localStorage.clear();
  forgetPrefs();
  resetReady();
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
        items: [{ ref: 'src:e5', kind: 'episode', title: 'The Return', source, series: 'src:s1', series_title: 'Show One', season: 2, number: 5 }],
      },
      { id: 'favorites', title: 'Saved', items: favorites },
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
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    const row = (await screen.findByRole('heading', { level: 2, name: 'Games on now' })).closest('section')!;
    expect(within(row).getByText('24')).toBeTruthy();
    expect(within(row).getByText('On 12 Sports One HD')).toBeTruthy();
    expect(f.calls.find((c) => c.url.includes('/sports'))!.url).toContain('live=1');
  });

  it.each(['', 'The Return'])('names the episode once when the series title is "%s"', async series => {
    const h = home();
    const episode = h.rows.find(r => r.id === 'up_next')!.items[0]!;
    Object.assign(episode, { series_title: series || undefined });
    const f = routes(h);
    render(<HomeRows include={['continue', 'suggestions']} client={f.client} />);
    expect(await screen.findByRole('link', { name: 'Next episode The Return S2 E5' })).toBeTruthy();
    expect(screen.getByRole('link', { name: 'The Return Next: S2 E5' })).toBeTruthy();
  });

  it('opens on Continue Watching: resume in the server order, the next episodes, with live channels in their own row, and never says Pick up', async () => {
    rememberChannel('src:c1');
    const f = routes();
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);

    // The file's first render: more time while the other files load the machine.
    const live = await screen.findByRole('link', { name: /^Live · 11 CBS Football/ }, { timeout: 3000 });
    expect(live.closest('section')!.textContent).toContain('Recent channels');
    const row = screen.getByRole('heading', { name: 'Continue watching' }).closest('section')!;
    expect(within(row).getByRole('heading', { level: 2 }).textContent).toBe('Continue watching');
    const names = within(row).getAllByRole('link').map((a) => a.textContent!.replace(/\s+/g, ' ').trim());
    expect(names[0]).toBe('Resume Film One 1h 45m of 2h 24m');
    expect(names[1]).toMatch(/^Resume Film Four /);
    expect(names[2]).toBe('Next episode Show One S2 E5 · The Return');
    expect(names).toHaveLength(3);
    expect(live.textContent!.replace(/\s+/g, ' ')).toBe(`Live · 11 CBS Football ${liveLine({ kind: 'live', channel: NOW['src:c1']!.channel as never, now: NOW['src:c1']!.now as never, next: NOW['src:c1']!.next as never })}`);
    expect(live.textContent).toMatch(/Ends .* · next Late News$/);
    expect(live.getAttribute('href')).toBe('/play/src%3Ac1?start=0&from=guide');
    expect(within(row).getByRole('link', { name: /^Resume Film One/ }).getAttribute('href')).toBe('/play/src%3Am1?start=6300000');
    expect(within(live).getByRole('progressbar', { name: 'Program progress', hidden: true }).getAttribute('aria-valuenow')).toBe('25');
    expect(within(row).getAllByTestId('card-label').map((l) => l.textContent)).toEqual(['Resume', 'Resume', 'Next episode']);
    // "Pick up" never appears, on a card,
    // the stage above the row or in any label a screen reader hears.
    expect(document.body.innerHTML).not.toMatch(/pick\s*up/i);

    expect(titles()[0]).toBe('Continue watching');

  });

  it('has no accessibility violations axe can find', async () => {
    rememberChannel('src:c1');
    const f = routes(home([{ ref: 'src:m9', kind: 'movie', title: 'Film Nine', source }]));
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    await screen.findByRole('link', { name: /^Live · 11 CBS Football/ }, { timeout: 3000 });
    await expectAccessible();
  }, AXE_TIMEOUT);

  it('keeps recent channels under Your channels, and splits an older server\'s Recently added', async () => {
    rememberChannel('src:c1');
    const f = routes(home([channel('src:c1', 'CBS', 11), channel('src:c2', 'ABC', 8), channel('src:c3', 'Quiet')]));
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);

    await screen.findAllByRole('link', { name: /^Live · 8 ABC/ });
    const yours = (await screen.findByRole('heading', { name: 'Your channels' })).closest('section')!;
    expect(within(yours).getByRole('heading', { level: 2 }).textContent).toBe('Your channels');
    // CBS stays though it's live in Continue Watching; Quiet has no guide data, so it is there by name.
    expect(within(yours).getAllByRole('link', { name: /^Live/ }).map((a) => a.textContent)).toEqual([
      expect.stringMatching(/^Live · 11 CBS/),
      expect.stringMatching(/^Live · 8 ABC/),
      'Live · Quiet  Watch live',
    ]);
    expect(within(yours).getByRole('link', { name: /^Live · Quiet/ }).getAttribute('href')).toContain('src%3Ac3');
    // Continue watching has no live channels.
    const cont = screen.getByRole('heading', { level: 2, name: 'Continue watching' }).closest('section')!;
    expect(within(cont).queryByRole('link', { name: /Quiet/ })).toBeNull();
    expect(screen.getAllByRole('link', { name: /^Live · 11 CBS/ })).toHaveLength(3);
    // An older server sends no new_films: Recently added's films are New movies.
    expect(titles()).toEqual(['Continue watching', 'Recent channels', 'Saved channels', 'New movies', 'Because you watched Film One', 'Trending movies', 'Unfinished shows', 'Your channels']);

    const series = screen.getByRole('heading', { level: 2, name: 'Unfinished shows' }).closest('section')!;
    expect(within(series).getByRole('link', { name: 'Show One Next: S2 E5 · The Return' }).getAttribute('href')).toBe('/series/src:s1');

    for (const gone of ['On now', 'Up next', 'Recently added', 'Coming soon', 'Sci-fi thrillers', 'Recordings']) {
      expect(screen.queryByRole('heading', { name: gone })).toBeNull();
    }
  });

  it('asks about every channel in one request, and again in one', async () => {
    const f = routes(home([channel('src:c1', 'CBS', 11), channel('src:c2', 'ABC', 8), channel('src:c3', 'Quiet')]));
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    await screen.findAllByRole('link', { name: /^Live · 8 ABC/ });
    const yours = (await screen.findByRole('heading', { name: 'Your channels' })).closest('section')!;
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
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    await screen.findByRole('heading', { level: 2, name: 'Continue watching' });
    await waitFor(() => expect(f.calls.some((c) => c.url.includes('/channels/now'))).toBe(true));
    await waitFor(() => expect(screen.queryByRole('heading', { level: 2, name: 'Your channels' })).toBeNull());
    expect(screen.getByRole('heading', { level: 2, name: 'Continue watching' })).toBeTruthy();
  });

  it('shows the focused or hovered card above the row on a computer, with a 16:9 backdrop only', async () => {
    vi.stubGlobal('matchMedia', (q: string) => ({ matches: q === '(hover: hover)' }));
    rememberChannel('src:c1');
    const f = routes();
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);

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
    await waitFor(() => expect(now.textContent).toContain('Football'));
    expect((await within(now).findByTestId('row-backdrop-art')).getAttribute('src')).toBe('/api/v1/image?u=football-wide');
  });

  it('leaves out the live cards and Your channels with no channels, and asks about none', async () => {
    const f = routes();
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    await screen.findByRole('heading', { name: 'Continue watching' });
    expect(screen.queryByRole('heading', { name: 'Your channels' })).toBeNull();
    expect(f.calls.some((c) => c.url.includes('/channels/'))).toBe(false);
  });

  it('says there is nothing to watch only when every row is empty', async () => {
    const empty = { rows: [{ id: 'continue_watching', title: 'Continue watching', items: [] }, { id: 'recently_added', title: 'Recently added', items: [] }] };
    const f = routes(empty);
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    expect(await screen.findByText('Nothing to watch yet')).toBeTruthy();
    act(() => cleanup());

    // A live favorite alone is something to watch.
    const g = routes({ rows: [...empty.rows, { id: 'favorites', title: 'Saved', items: [channel('src:c2', 'ABC', 8)] }] });
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={g.client} />);
    await screen.findByRole('heading', { name: 'Your channels' });
    expect(screen.queryByText('Nothing to watch yet')).toBeNull();
    act(() => cleanup());

    // A Live-only server whose channel has no guide data: the channel is something to watch.
    const q = routes({ rows: [...empty.rows, { id: 'favorites', title: 'Saved', items: [channel('src:c3', 'Quiet')] }] });
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={q.client} />);
    const card = (await screen.findAllByRole('link', { name: /^Live · Quiet\s+Watch live$/ })).at(-1)!;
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
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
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
    vi.stubGlobal('matchMedia', (q: string) => ({ matches: q === '(hover: hover)' }));
    rememberChannel('src:c1');
    const f = routes();
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    const four = await screen.findByRole('link', { name: /^Resume Film Four/ });
    const live = await screen.findByRole('link', { name: /^Live · 11 CBS/ });
    // Keyboard focus on Film Four (jsdom has no keyboard modality: say it is).
    const matches = Element.prototype.matches;
    vi.spyOn(Element.prototype, 'matches').mockImplementation(function (this: Element, sel: string) {
      return sel === ':focus-visible' ? this === document.activeElement : matches.call(this, sel);
    });
    act(() => four.focus());
    await waitFor(() => expect(screen.getByTestId('row-backdrop').textContent).toContain('Film Four'));
    act(() => {
      fireEvent.mouseEnter(live);
    });
    await waitFor(() => expect(screen.getByTestId('row-backdrop').textContent).toContain('Film Four'));
    // With the keyboard gone from the row, the pointer picks again.
    act(() => four.blur());
    act(() => {
      fireEvent.mouseEnter(live);
    });
    await waitFor(() => expect(screen.getByTestId('row-backdrop').textContent).toContain('Football'));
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

describe('Home, its layout', () => {
  const empty = () => json(200, { items: [] });
  const sources = {
    'GET /api/v1/channels': empty,
    'GET /api/v1/movies': empty,
    'GET /api/v1/series': empty,
    'GET /api/v1/me/notifications': () => json(200, { unseen: 0 }),
  };
  it.each([
    [true, 'guide', '/channels?category=&channel=src%3Ac3'],
    [true, 'channels', '/live'],
    [true, 'last', '/play/src%3Ac3?start=0&from=guide'],
    [false, 'channels', '/play/src%3Ac3?start=0&from=guide'],
  ] as const)('opens Live TV on Home with TV layout %s and setting %s', async (tv, start, href) => {
    vi.stubGlobal('matchMedia', (q: string) => ({ matches: tv && q.includes('pointer: none') }));
    if (start !== 'guide') saveLiveStart(start);
    const f = routes(home4899({ recent_channels: [channel('src:c3', 'Quiet')] }), undefined, sources);
    render(<HomePage client={f.client} />);
    const tile = await screen.findByRole('link', { name: 'Live TV, Quiet' });
    expect(tile.getAttribute('href')).toBe(href);
    if (tv) {
      fireEvent.keyDown(tile, { key: 'MediaPlayPause' });
      expect(location.pathname + location.search).toBe('/play/src%3Ac3?start=0&from=guide');
      history.replaceState(null, '', '/');
    }
  });

  it.each(['recent', 'saved', 'first'])('plays the %s channel shown even without program data', async (choice) => {
    rememberChannel('src:c3');
    const first = channel('src:c1', 'First');
    const saved = channel('src:c2', 'Saved channel');
    const latest = channel('src:c3', 'Recent channel');
    const selected = choice === 'recent' ? latest : choice === 'saved' ? saved : first;
    const f = routedFetch({
      ...sources,
      'GET /api/v1/channels': () => json(200, { items: [first, saved, latest] }),
      'GET /api/v1/home': () => json(200, home4899({
        recent_channels: choice === 'recent' ? [latest] : [],
        favorites: choice === 'first' ? [] : [saved],
        on_now: [channel('other', 'Other')],
      })),
      'GET /api/v1/library/landing': () => json(200, {}),
      'GET /api/v1/channels/now': () => json(503, { error: 'busy' }),
    });
    render(<HomePage client={f.client} />);
    const tile = await screen.findByRole('link', { name: 'Live TV, ' + selected.title });
    expect(tile.getAttribute('href')).toBe('/play/' + encodeURIComponent(selected.ref) + '?start=0&from=guide');
  });

  it('keeps a recent channel without program listings', async () => {
    const f = routes(home4899({ recent_channels: [channel('src:c3', 'Quiet')] }));
    render(<HomeRows include={['channels']} client={f.client} />);
    const shelf = (await screen.findByRole('heading', { name: 'Recent channels' })).closest('section')!;
    expect(within(shelf).getByRole('link', { name: /Quiet/ }).getAttribute('href')).toContain('/play/src%3Ac3');
  });

  it('opens IPTV setup for an admin without sources and makes no claim about live TV', async () => {
    const f = routes({ rows: [] }, undefined, sources);
    const me = { id: '1', username: 'Lee', display_name: 'Lee', email: '', is_admin: true, library: 'not_connected' as const };
    const { container } = render(<SessionContext.Provider value={{ me, server: null, setMe: () => {}, signOut: async () => {} }}>
      <HomePage client={f.client} />
    </SessionContext.Provider>);
    expect((await screen.findByRole('link', { name: /Add IPTV/ })).getAttribute('href')).toBe('/settings/sources#add-source');
    expect(container.querySelector('[data-tile=saved]')).toBeNull();
    expect(screen.queryByText(/Live TV works now/)).toBeNull();
  });

  it('retries both failed Suggestions requests with a single press', async () => {
    let homes = 0, landings = 0;
    const busy = () => json(503, { error: 'busy' });
    const f = routedFetch({
      ...sources,
      'GET /api/v1/movies': () => json(200, { items: [{ ref: 'm', kind: 'movie', title: 'One', source }] }),
      'GET /api/v1/home': () => ++homes === 1 ? busy() : json(200, home4899()),
      'GET /api/v1/library/landing': ({ url }) => url.includes('?') || ++landings > 1 ? json(200, {}) : busy(),
    });
    render(<HomePage client={f.client} />);
    const tile = await screen.findByRole('link', { name: /Suggestions, Couldn't load/ });
    fireEvent.click(tile);
    await waitFor(() => expect([homes, landings]).toEqual([2, 2]));
    await waitFor(() => expect(screen.queryByText("Couldn't load")).toBeNull());
    expect(screen.getByRole('link', { name: /^Suggestions,/ })).toBeTruthy();
  });

  it.each(['tile', 'rows'])('drops an earlier landing error from the %s when preferences hide both rows', async (view) => {
    const f = routes(view === 'tile' ? home4899() : { rows: [] }, undefined, {
      ...sources,
      'GET /api/v1/movies': () => json(200, { items: [{ ref: 'm', kind: 'movie', title: 'One', source }] }),
      'GET /api/v1/library/landing': ({ url }) => url.includes('?') ? json(200, {}) : json(503, { error: 'busy' }),
    });
    if (view === 'tile') {
      render(<HomePage client={f.client} />);
      await screen.findByRole('link', { name: /Suggestions, Couldn't load/ });
    } else {
      render(<HomeRows include={['suggestions']} client={f.client} />);
      await screen.findByRole('alert');
    }
    await act(async () => givePrefs({ home_rows: [
      { id: 'collections', hidden: true }, { id: 'featured_lists', hidden: true }, { id: 'new_films', hidden: false },
    ] }));
    if (view === 'tile') {
      await waitFor(() => expect(screen.queryByText("Couldn't load")).toBeNull());
      expect(screen.getByRole('link', { name: /^Suggestions,/ })).toBeTruthy();
    } else {
      await screen.findByText('Nothing to watch yet');
      expect(screen.queryByRole('alert')).toBeNull();
    }
    expect(f.calls.filter((c) => c.url === '/api/v1/library/landing')).toHaveLength(1);
  });

  it('retries a failed landing from the tile even when other suggestions are ready', async () => {
    let attempts = 0;
    const f = routes(home4899(), undefined, {
      ...sources,
      'GET /api/v1/movies': () => json(200, { items: [{ ref: 'm', kind: 'movie', title: 'One', source }] }),
      'GET /api/v1/library/landing': ({ url }) => url.includes('?') || ++attempts > 1
        ? json(200, {}) : json(503, { error: 'busy' }),
    });
    render(<HomePage client={f.client} />);
    await screen.findByRole('link', { name: 'Movies, One, 1 movie' });
    const retry = await screen.findByRole('link', { name: /Suggestions, Couldn't load/ });
    const before = location.href;
    fireEvent.click(retry);
    await waitFor(() => expect(attempts).toBe(2));
    expect(location.href).toBe(before);
    await waitFor(() => expect(screen.queryByText("Couldn't load")).toBeNull());
  });

  it('waits for the landing page and retries it before declaring Suggestions empty', async () => {
    let finish!: (response: Response) => void;
    let attempts = 0;
    const f = routes({ rows: [] }, undefined, {
      'GET /api/v1/library/landing': () => ++attempts === 1 ? new Promise((resolve) => { finish = resolve; }) : json(200, {}),
    });
    render(<HomeRows include={['suggestions']} client={f.client} />);
    await screen.findByText('Loading suggestions…');
    expect(screen.queryByText('Nothing to watch yet')).toBeNull();
    finish(json(503, { error: 'busy' }));
    const retry = await screen.findByRole('button', { name: 'Try again' });
    expect(screen.queryByText('Nothing to watch yet')).toBeNull();
    fireEvent.click(retry);
    await screen.findByText('Nothing to watch yet');
    expect(attempts).toBe(2);
  });

  it('omits hidden channels, empty rows and a missing kind, and retries the failed tile in place', async () => {
    await givePrefs({ hidden_channels: ['src:c1'] });
    let attempts = 0;
    const f = routes({ rows: [] }, undefined, {
      'GET /api/v1/channels': () => json(200, { items: [channel('src:c1', 'CBS')] }),
      'GET /api/v1/series': () => json(200, { items: [] }),
      'GET /api/v1/movies': () => ++attempts === 1 ? json(503, { error: 'busy' })
        : json(200, { items: [{ ref: 'movie', kind: 'movie', title: 'A movie', source }] }),
      'GET /api/v1/me/notifications': () => json(200, { unseen: 0 }),
    });
    const { container } = render(<HomePage client={f.client} />);
    const failed = await screen.findByRole('link', { name: /Movies, Couldn't load/ });
    await waitFor(() => expect([...container.querySelectorAll('[data-tile]')].map((el) => el.getAttribute('data-tile')))
      .toEqual(['movies', 'saved', 'search']));
    const before = location.href;
    fireEvent.click(failed);
    await screen.findByRole('link', { name: /Movies, A movie/ });
    expect(location.href).toBe(before);
    expect(attempts).toBe(2);
  });

  it('keeps focus when a neighboring tile goes away and omits unknown totals', async () => {
    let finish!: (r: Response) => void;
    const f = routes({ rows: [] }, undefined, {
      ...sources,
      'GET /api/v1/series': () => new Promise((resolve) => { finish = resolve; }),
      'GET /api/v1/movies': () => json(200, { items: [{ ref: 'one', kind: 'movie', title: 'One', source }], next: 'more' }),
      'GET /api/v1/library/landing': () => json(200, { decades: [{ decade: 2000, count: 42 }] }),
    });
    render(<HomePage client={f.client} />);
    const movies = await screen.findByRole('link', { name: 'Movies, One' });
    movies.focus();
    finish(json(200, { items: [] }));
    await waitFor(() => expect(screen.queryByRole('link', { name: 'Shows' })).toBeNull());
    expect(document.activeElement).toBe(movies);
  });

  it('opens with named tiles and no rotating hero, and plays the newest channel', async () => {
    rememberChannel('src:c1');
    const f = routes(home(), undefined, {
      'GET /api/v1/channels': () => json(200, { items: [channel('src:c1', 'CBS')] }),
      'GET /api/v1/movies': () => json(200, { items: home().rows[0]!.items }),
      'GET /api/v1/series': () => json(200, { items: [{ ref: 's', title: 'Demo' }] }),
      'GET /api/v1/me/notifications': () => json(200, { unseen: 3 }),
    });
    const { container } = render(<HomePage client={f.client} />);
    expect((await screen.findByRole('link', { name: /Live TV, 11 CBS, Football/ })).getAttribute('href')).toContain('/play/src%3Ac1');
    expect(screen.getByRole('link', { name: /Continue watching, Film One/ }).getAttribute('href')).toBe('/continue');
    expect(screen.getByRole('link', { name: /^Suggestions,/ }).getAttribute('href')).toBe('/suggestions');
    expect(screen.queryByText('3')).toBeNull();
    expect(screen.getByRole('link', { name: 'Search, Movies, shows and channels' }).getAttribute('href')).toBe('/search');
    expect(screen.getByRole('link', { name: 'Shows, Demo, 1 show' })).toBeTruthy();
    expect(container.querySelectorAll('[data-tile]')).toHaveLength(7);
    expect(container.querySelector('[aria-roledescription],[inert],[data-testid*=hero]')).toBeNull();
    expect(f.calls.some((c) => c.url.endsWith('/seen'))).toBe(false);
    await expectAccessible();
  }, AXE_TIMEOUT);

  it('gives a phone (390 px) no backdrop above Continue Watching, and a computer one', async () => {
    rememberChannel('src:c1');
    const f = routes();
    const { container } = render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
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
    const { container } = render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    await screen.findByText('Nothing to watch yet');
    expect(screen.queryByTestId('row-backdrop')).toBeNull();
    // The computer's spacer in its place is hidden on a phone too.
    const spacer = container.querySelector('div.min-w-0 > div.sm\\:block');
    expect(spacer).not.toBeNull();
    expect(shownAt(spacer!, 390)).toBe(false);
  });
});

// Home with items in most of its rows, to check their default order
// (lib/homeRows.ts) and labels (American English).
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

describe('Home rows', () => {
  it('shows the eight rows in the picked order, and none of the others', async () => {
    const f = routes(home4899());
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    await screen.findByRole('heading', { level: 2, name: 'New episodes' });
    await screen.findAllByRole('link', { name: /^Live · Quiet/ });
    expect(titles()).toEqual(['Continue watching', 'Recent channels', 'Saved channels', 'New movies', 'New episodes', 'Because you watched Film One', 'Trending movies', 'Unfinished shows', 'Your channels', "Top rated you haven't seen"]);
    for (const gone of ['Recently added', 'Coming soon', 'Sci-fi thrillers', 'On now', 'Recently watched']) {
      expect(screen.queryByRole('heading', { name: gone })).toBeNull();
    }
    // American English labels.
    expect(document.body.textContent).not.toMatch(/favourite/i);
  });

  it('follows the unfinished series with Start a series cards, best rated first as the server sends them', async () => {
    const f = routes(home4899());
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    const row = (await screen.findByRole('heading', { level: 2, name: 'Unfinished shows' })).closest('section')!;
    const names = within(row).getAllByRole('link').map((a) => a.textContent!.replace(/\s+/g, ' ').trim());
    // Show One is unfinished already, so it isn't offered to start.
    expect(names).toEqual(['Show One Next: S2 E5 · The Return', 'Bear Show Start S1 E1 · ★ 8.5', 'Unrated Show Start S1 E1']);
    expect(within(row).getByRole('link', { name: /^Bear Show/ }).getAttribute('href')).toBe('/series/src:s2');
  });

  it('shows Unfinished shows with Start a series alone when nothing is in progress', async () => {
    const h = home4899();
    h.rows = h.rows.map((r) => (r.id === 'up_next' ? { ...r, items: [] } : r));
    const f = routes(h);
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    const row = (await screen.findByRole('heading', { level: 2, name: 'Unfinished shows' })).closest('section')!;
    expect(within(row).getAllByRole('link')).toHaveLength(3);
  });

  it('fills Your channels with favorites, then the channels watched most, then the most watched', async () => {
    const f = routes(home4899({ favorites: [channel('src:c1', 'CBS', 11)], recent_channels: [channel('src:c2', 'ABC', 8)], on_now: [channel('src:c1', 'CBS', 11), channel('src:c2', 'ABC', 8), channel('src:c3', 'Quiet')] }));
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    // The row shows once a channel has answered (a skeleton until then).
    const yourLinks = () => within(screen.getByRole('heading', { level: 2, name: 'Your channels' }).closest('section')!).getAllByRole('link', { name: /^Live/ });
    await waitFor(() => expect(yourLinks()).toHaveLength(3));
    expect(yourLinks().map((a) => a.textContent)).toEqual([expect.stringMatching(/^Live · 11 CBS/), expect.stringMatching(/^Live · 8 ABC/), expect.stringMatching(/^Live · Quiet/)]);

    cleanup();
    // No favorites: the row still fills, from what's watched.
    const g = routes(home4899({ favorites: [], recent_channels: [], on_now: [channel('src:c2', 'ABC', 8)] }));
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={g.client} />);
    await waitFor(() => expect(yourLinks().map((a) => a.textContent)).toEqual([expect.stringMatching(/^Live · 8 ABC/)]));
  });

  it("shows Top rated you haven't seen, New movies and New episodes from their rows", async () => {
    const f = routes(home4899());
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    const shelf = async (name: string) => (await screen.findByRole('heading', { level: 2, name })).closest('section')!;
    const linkNames = (s: HTMLElement) => within(s).getAllByRole('link').map((a) => a.getAttribute('aria-label') ?? a.textContent);
    expect(linkNames(await shelf("Top rated you haven't seen")).join(' ')).toMatch(/Best Unseen/);
    expect(linkNames(await shelf('New movies')).join(' ')).toMatch(/New Film/);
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
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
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
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    await screen.findByRole('heading', { level: 2, name: 'Because you watched Film One' });
    expect(titles().slice(0, 3)).toEqual(['Because you watched Film One', 'Because you watched Show Two', 'Continue watching']);
    cleanup();
    forgetPrefs();
    await givePrefs({ home_rows: [row('because_you_watched', true), row('continue_watching')] });
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={routes(withBecause()).client} />);
    await screen.findByRole('heading', { level: 2, name: 'Continue watching' });
    expect(screen.queryByRole('heading', { name: /^Because you watched/ })).toBeNull();
  });

  it('shows nothing when the server sends no such row', async () => {
    const h = withBecause();
    h.rows = h.rows.filter((r) => !r.id.startsWith('because_you_watched'));
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={routes(h).client} />);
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
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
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
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={routes(h).client} />);
    await screen.findByRole('heading', { level: 2, name: 'New movies' });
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
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    await screen.findByRole('heading', { level: 2, name: 'New episodes' });
    await screen.findAllByRole('link', { name: /^Live · Quiet/ });
    expect(titles()).toEqual(['New episodes', 'Continue watching', 'Unfinished shows', 'Your channels', "Top rated you haven't seen", 'New movies', 'Because you watched Film One']);
  });

  it('asks about no channel for a hidden Continue Watching or Your channels', async () => {
    rememberChannel('src:c1');
    await givePrefs({
      home_rows: [row('continue_watching', true), row('your_channels', true), row('unfinished_series'), row('favorites'), row('top_rated'), row('new_films'), row('new_episodes')],
    });
    const f = routes(home([channel('src:c1', 'CBS', 11), channel('src:c2', 'ABC', 8)]));
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    await waitFor(() => expect(f.calls.some((c) => c.url === '/api/v1/home')).toBe(true));
    await screen.findByRole('heading', { level: 2, name: 'Unfinished shows' });
    expect(f.calls.filter((c) => c.url.includes('/channels/'))).toHaveLength(0);
    expect(screen.queryByRole('heading', { name: 'Continue watching' })).toBeNull();
    expect(screen.queryByRole('heading', { name: 'Your channels' })).toBeNull();
    expect(screen.queryByTestId('row-backdrop')).toBeNull();
  });

  it('says so, and where to change it, when every row is hidden', async () => {
    await givePrefs({ home_rows: [row('continue_watching', true)] });
    const f = routes();
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    await screen.findByText('Every Home row is hidden');
    expect(within(screen.getByText('Every Home row is hidden').parentElement!).getByRole('link', { name: 'Settings' }).getAttribute('href')).toBe('/settings/home');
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

  it.each(['Saved', 'Recordings'])('offers TV-only resume and dismissible notices in %s', async (place) => {
    const item = ready('tv:done', 'recording', 'Morning show', 'n3', 'Your recording finished');
    const f = routes({ rows: [
      { id: 'continue_watching', items: [{ ...item, position_ms: 42000, duration_ms: 600000 }] },
      { id: 'ready_for_you', items: [item] },
    ] }, undefined, {
      'GET /api/v1/dvr': () => json(200, { enabled: true }),
      'GET /api/v1/movies': () => json(200, { items: [] }),
      'GET /api/v1/series': () => json(200, { items: [] }),
      'GET /api/v1/channels': () => json(200, { items: [channel('src:c1', 'First')] }),
      'GET /api/v1/me/notifications': () => json(200, { unseen: 2, items: [{ id: 'n3', seen: false }, { id: 'other', seen: false }] }),
      'POST /api/v1/me/notifications/seen': () => new Response(null, { status: 204 }),
      'DELETE /api/v1/me/notifications/n3': () => new Response(null, { status: 204 }),
    });
    const { unmount } = render(<HomePage client={f.client} />);
    await screen.findByRole('link', { name: /Continue watching, Morning show/ });
    await screen.findByRole('link', { name: /Saved, 1 new/ });
    expect(screen.queryByRole('link', { name: /^Suggestions/ })).toBeNull();
    unmount();
    const { FavoritesPage } = await import('./Favorites');
    const { Recordings } = await import('./Recordings');
    render(place === 'Saved' ? <FavoritesPage query={new URLSearchParams()} client={f.client} /> : <Recordings client={f.client} />);
    fireEvent.click(await screen.findByRole('button', { name: 'Dismiss Morning show' }));
    expect(screen.queryByText('Your recording finished')).toBeNull();
    await waitFor(() => expect(f.calls.some((c) => c.method === 'DELETE' && c.url.endsWith('/n3'))).toBe(true));
  });

  it.each([fixtures.meKids(), fixtures.meWithoutRecord()])('keeps recordings playable in Continue watching and Suggestions for $profile.name', async (me) => {
    const item = ready('tv:done', 'recording', 'Morning show', 'n3', 'Your recording finished');
    const f = routes({ rows: [
      { id: 'continue_watching', items: [{ ...item, position_ms: 42000, duration_ms: 600000 }] },
      { id: 'ready_for_you', items: [item] },
    ] }, undefined, { 'POST /api/v1/me/notifications/seen': () => new Response(null, { status: 204 }) });
    render(<SessionContext.Provider value={{ me, server: null, setMe: () => {}, signOut: async () => {} }}>
      <HomeRows include={['continue', 'suggestions']} client={f.client} />
    </SessionContext.Provider>);
    const resume = await screen.findByRole('link', { name: /^Resume Morning show/ });
    const readyRow = await screen.findByRole('region', { name: 'Ready for you' });
    expect(resume.getAttribute('href')).toBe('/play/tv%3Adone?start=42000');
    expect(within(readyRow).getByRole('link').getAttribute('href')).toBe('/play/tv%3Adone?start=0');
  });

  it('shows what is ready after Continue Watching, with why, marks it seen, and dismisses an item', async () => {
    const f = routes(withReady(), undefined, {
      'POST /api/v1/me/notifications/seen': () => new Response(null, { status: 204 }),
      'DELETE /api/v1/me/notifications/*': () => new Response(null, { status: 204 }),
    });
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    const row = await screen.findByRole('region', { name: 'Ready for you' });
    await screen.findByRole('heading', { level: 2, name: 'Continue watching' });
    expect(titles().slice(0, 2)).toEqual(['Continue watching', 'Ready for you']);
    expect(row.textContent).toContain('In the library now');
    expect(row.textContent).toContain('Show One');
    expect(row.textContent).toContain('New episode: S2 E5');
    expect(row.textContent!.match(/The Return/g)).toHaveLength(1);
    await waitFor(() => expect(f.calls.some((c) => c.method === 'POST' && c.url === '/api/v1/me/notifications/seen')).toBe(true));
    fireEvent.click(within(row).getByRole('button', { name: 'Dismiss Dune' }));
    await waitFor(() => expect(f.calls.some((c) => c.method === 'DELETE' && c.url === '/api/v1/me/notifications/n1')).toBe(true));
    expect(within(screen.getByRole('region', { name: 'Ready for you' })).queryByText('Dune')).toBeNull();
  });

  it('does not badge or mark a hidden Ready for you row seen', async () => {
    await givePrefs({ home_rows: [{ id: 'ready_for_you', hidden: true }, { id: 'new_films', hidden: false }] });
    const f = routes(withReady(), undefined, {
      'GET /api/v1/movies': () => json(200, { items: [{ ref: 'm', kind: 'movie', title: 'One', source }] }),
      'GET /api/v1/me/notifications': () => json(200, { items: [{ id: 'n1', seen: false }], unseen: 1 }),
    });
    render(<HomePage client={f.client} />);
    await screen.findByRole('link', { name: /^Suggestions,/ });
    expect(f.calls.some(c => c.url.includes('notifications'))).toBe(false);
    cleanup();
    render(<HomeRows include={['suggestions']} client={f.client} />);
    await screen.findByRole('heading', { name: 'New movies' });
    expect(f.calls.some(c => c.url.endsWith('/seen'))).toBe(false);
    forgetPrefs();
  });

  it('leaves the row out when it is hidden or empty', async () => {
    await givePrefs({ home_rows: [{ id: 'ready_for_you', hidden: true }, { id: 'continue_watching', hidden: false }] });
    const f = routes(withReady());
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    await screen.findByRole('heading', { name: 'Continue watching' });
    expect(screen.queryByRole('region', { name: 'Ready for you' })).toBeNull();
    forgetPrefs();
  });
});

describe('Home, Favorites, featured lists and Collections', () => {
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
  const withFavorites = () => ({ rows: [...home4899().rows.filter((r) => r.id !== 'favorites'), { id: 'favorites', title: 'Saved', items: Array.from({ length: 12 }, (_, i) => film(i + 1)) }] });

  it('leaves the Saved shelf out of Suggestions', async () => {
    const f = routes(withFavorites());
    render(<HomeRows include={['suggestions']} client={f.client} />);
    await screen.findByRole('heading', { level: 2, name: 'New movies' });
    expect(screen.queryByRole('heading', { name: 'Saved' })).toBeNull();
    expect(screen.queryByText('Fave 1')).toBeNull();
  });

  it("draws the library's featured lists and Collections from the landing, in the default order", async () => {
    const f = routes(withFavorites(), undefined, { 'GET /api/v1/library/landing': () => json(200, LANDING) });
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    const cols = (await screen.findByRole('heading', { level: 2, name: 'Collections' })).closest('section')!;
    expect(within(cols).getByRole('link', { name: 'Alien Collection, 3 movies · 2 owned' }).getAttribute('href')).toBe('/collections/src%3Abs1');
    const lists = screen.getByRole('heading', { level: 2, name: 'Staff picks' }).closest('section')!;
    expect(within(lists).getAllByRole('link', { name: /^Listed/ })).toHaveLength(2);
    // Only the source's own lists: the landing's other Stream now shelves stay under Movies and Shows.
    expect(screen.queryByRole('heading', { name: 'Top rated to stream' })).toBeNull();
    const shown = titles();
    const at = (t: string) => shown.indexOf(t);
    expect(at('Because you watched Film One')).toBeLessThan(at('Staff picks'));
    expect(at('Staff picks')).toBeLessThan(at('Unfinished shows'));
    expect(at('Saved')).toBe(-1);
    expect(at('Collections')).toBeLessThan(at("Top rated you haven't seen"));
    // The landing of every kind.
    expect(f.calls.some((c) => c.url === '/api/v1/library/landing')).toBe(true);
  });

  it('follows the account order for both rows, and asks for no landing when both are hidden', async () => {
    await givePrefs({ home_rows: [row('collections'), row('featured_lists'), row('continue_watching')] });
    const f = routes(withFavorites(), undefined, { 'GET /api/v1/library/landing': () => json(200, LANDING) });
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={f.client} />);
    await screen.findByRole('heading', { level: 2, name: 'Collections' });
    expect(titles().slice(0, 2)).toEqual(['Collections', 'Staff picks']);
    cleanup();
    forgetPrefs();
    await givePrefs({ home_rows: [row('collections', true), row('featured_lists', true), row('new_films')] });
    const g = routes(withFavorites(), undefined, { 'GET /api/v1/library/landing': () => json(200, LANDING) });
    render(<HomeRows include={['continue', 'channels', 'sports', 'suggestions']} client={g.client} />);
    await screen.findByRole('heading', { level: 2, name: 'New movies' });
    expect(g.calls.some((c) => c.url.startsWith('/api/v1/library/landing'))).toBe(false);
  });
});

