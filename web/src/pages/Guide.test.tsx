import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { GuideChannel } from '../api/types';
import { channelOrder, completeLineup, floorHalfHour, HALF_HOUR, MINUTE, setLastChannel } from '../lib/guide';
import * as passage from '../lib/passage';
import { useLocation } from '../lib/router';
import { SessionContext } from '../lib/session';
import { fixtures } from '../test/profiles';
import { forgetPrefs } from '../lib/prefs';
import { json, noContent, routedFetch } from '../test/fakes';
import { givePrefs } from '../test/prefs';
import { AXE_TIMEOUT, expectAccessible } from '../test/axe';
import { Guide, PHONE_ROW_H, useGuidePages, type GuidePages } from './Guide';

const source = { id: 'src', name: 'Tuner', kind: 'hdhr' };
const iso = (t: number) => new Date(t).toISOString();

/** A channel with three programs: one that started 20 minutes ago, and two after. */
function chan(n: number, now = Date.now()): GuideChannel {
  const s = now - 20 * MINUTE;
  return {
    channel: { ref: `src:c${n}`, kind: 'channel', title: `Channel ${n}`, number: n, source },
    programmes: [
      { start: iso(s), stop: iso(s + 60 * MINUTE), title: `Show ${n}a`, description: `About ${n}a` },
      { start: iso(s + 60 * MINUTE), stop: iso(s + 90 * MINUTE), title: `Show ${n}b` },
      { start: iso(s + 90 * MINUTE), stop: iso(s + 150 * MINUTE), title: `Show ${n}c` },
    ],
  };
}

function setup(pages: { channels: GuideChannel[]; next?: string; incomplete?: boolean }[], query = '', embedded = false) {
  const f = routedFetch({
    'GET /api/v1/favorites': () => json(200, { items: [] }),
    'PUT /api/v1/items/*': () => noContent(),
    'GET /api/v1/categories': () =>
      json(200, { categories: [{ id: 'src:news', kind: 'channel', name: 'News', items: 2, source }] }),
    'GET /api/v1/guide': (c) => {
      const cursor = new URL(c.url, 'http://x').searchParams.get('cursor');
      const p = pages[cursor ? Number(cursor) : 0]!;
      return json(200, { from: iso(Date.now()), to: iso(Date.now()), ...p });
    },
  });
  const r = render(<Guide query={new URLSearchParams(query)} client={f.client} embedded={embedded} />);
  return { f, ...r };
}

const cell = (c: Element, row: number, col: number) => c.querySelector<HTMLElement>(`[data-row="${row}"][data-col="${col}"]`);
const details = () => screen.getByTestId('guide-details').textContent ?? '';

// 10:10 UTC: Now's window is 09:30 to 16:30, and each channel's first
// program runs 09:50 to 10:50, then 10:50 to 11:20.
const T0 = Date.UTC(2026, 10, 6, 10, 10);

beforeEach(() => {
  // A fixed clock, so that no test crosses a half hour (or a minute) while
  // it runs; only Date is faked, timeouts and intervals stay real.
  vi.useFakeTimers({ toFake: ['Date'] });
  vi.setSystemTime(T0);
  window.history.replaceState(null, '', '/channels');
  sessionStorage.clear();
  setLastChannel(null);
});
afterEach(() => {
  act(() => cleanup());
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('Guide', () => {
  it('opens the TV guide on the channel from Home, even on a later page', async () => {
    vi.stubGlobal('matchMedia', (q: string) => ({ matches: q.includes('pointer: none') }));
    const { container } = setup([{ channels: [chan(1)], next: '1' }, { channels: [chan(2)] }], 'category=&channel=src%3Ac2');
    await screen.findByText('Channel 2');
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 1, 0)));
    expect(details()).toContain('Show 2a');
  });

  it('shows channels as rows and programs as blocks, with a now line', async () => {
    const { container } = setup([{ channels: [chan(1), chan(2)] }]);
    await screen.findByText('Channel 1');
    expect(screen.getByText('Channel 2')).toBeTruthy();
    expect(cell(container, 0, 0)!.textContent).toContain('Show 1a');
    expect(screen.getByTestId('now-line')).toBeTruthy();
    expect(screen.getByRole('rowheader', { name: /^1 Channel 1/ })).toBeTruthy();
    // The airing block is marked and starts at the window's left edge or after.
    const on = cell(container, 0, 0)!;
    expect(on.hasAttribute('data-airing')).toBe(true);
    expect(parseFloat(on.style.left)).toBeGreaterThanOrEqual(0);
    expect(cell(container, 0, 1)!.hasAttribute('data-airing')).toBe(false);
    // Its chips: All, Favorites and the categories.
    await screen.findByRole('button', { name: 'News' });
  });

  it('has no accessibility violations axe can find', async () => {
    setup([{ channels: [chan(1), chan(2)] }]);
    await screen.findByText('Channel 1');
    await screen.findByRole('button', { name: 'News' });
    await expectAccessible();
  }, AXE_TIMEOUT);

  it('uses a singular count for one channel', async () => {
    setup([{ channels: [chan(1)] }]);
    expect(await screen.findByText('1 channel')).toBeTruthy();
  });

  it('moves with the arrow keys and shows the focused program', async () => {
    const { container } = setup([{ channels: [chan(1), chan(2), chan(3)] }]);
    await screen.findByText('Channel 1');

    // An arrow with nothing focused starts on the program on now.
    fireEvent.keyDown(document.body, { key: 'ArrowDown' });
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 0, 0)));
    expect(details()).toContain('Show 1a');
    expect(details()).toContain('About 1a');
    expect(details()).toContain('Live');

    fireEvent.keyDown(document.activeElement!, { key: 'ArrowRight' });
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 0, 1)));
    expect(details()).toContain('Show 1b');

    // Down keeps the time.
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowDown' });
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 1, 1)));
    expect(details()).toContain('Show 2b');

    fireEvent.keyDown(document.activeElement!, { key: 'ArrowLeft' });
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowLeft' });
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 1, -1)));
    expect(details()).toContain('Channel 2');

    // On the channel, down stays on channels; End goes to the last.
    fireEvent.keyDown(document.activeElement!, { key: 'End' });
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 2, -1)));
    // Right from a channel goes to what's on now.
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowRight' });
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 2, 0)));
    // Only the focused cell is in the tab order.
    expect(container.querySelectorAll('[role="grid"] [tabindex="0"]')).toHaveLength(1);
  });

  it('moves between stars and play buttons with one grid tab stop', async () => {
    const { container } = setup([{ channels: [chan(1), chan(2)] }]);
    const first = await screen.findByRole('button', { name: '1 Channel 1: save' });
    const play = cell(container, 0, -1)!;
    act(() => play.focus());
    const move = async (key: string, target: Element) => {
      fireEvent.keyDown(document.activeElement!, { key });
      await waitFor(() => expect(document.activeElement).toBe(target));
      expect([...container.querySelectorAll('[role="grid"] [tabindex="0"]')]).toEqual([target]);
    };
    await move('ArrowLeft', first);
    await move('ArrowDown', cell(container, 1, -2)!);
    expect(details()).toContain('Show 2a');
    await move('ArrowUp', first);
    fireEvent.click(first);
    expect(document.activeElement).toBe(first);
    expect(first.getAttribute('aria-pressed')).toBe('true');
    await move('ArrowRight', play);
    await move('ArrowLeft', first);
    const all = screen.getByRole('button', { name: 'All' });
    Object.defineProperty(all, 'offsetParent', { value: document.body });
    fireEvent.keyDown(first, { key: 'ArrowLeft' });
    expect(document.activeElement).toBe(all);
  });

  it("shows the focused program's art in the details, and none without", async () => {
    const c = chan(1);
    c.programmes[0]!.image = '/api/v1/image?u=poster';
    c.programmes[1]!.backdrop = '/api/v1/image?u=wide';
    const { container } = setup([{ channels: [c] }]);
    await screen.findByText('Channel 1');
    const art = () => screen.getByTestId('guide-details').querySelector('img')?.getAttribute('src');

    fireEvent.keyDown(document.body, { key: 'ArrowDown' });
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 0, 0)));
    expect(art()).toBe('/api/v1/image?u=poster');

    fireEvent.keyDown(document.activeElement!, { key: 'ArrowRight' });
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 0, 1)));
    expect(art()).toBe('/api/v1/image?u=wide');

    fireEvent.keyDown(document.activeElement!, { key: 'ArrowRight' });
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 0, 2)));
    expect(details()).toContain('Show 1c');
    expect(art()).toBeUndefined();
  });

  it('plays a channel, or the program on now, keeping the order for channel up and down', async () => {
    const { container } = setup([{ channels: [chan(1), chan(2)] }]);
    await screen.findByText('Channel 1');

    // A later program only shows its details.
    fireEvent.click(cell(container, 1, 2)!);
    expect(window.location.pathname).toBe('/channels');
    expect(details()).toContain('Show 2c');

    fireEvent.click(cell(container, 1, 0)!);
    expect(window.location.pathname + window.location.search).toBe('/play/src%3Ac2?start=0&from=guide');
    expect(channelOrder()).toEqual(['src:c1', 'src:c2']);

    window.history.replaceState(null, '', '/channels');
    fireEvent.click(screen.getByRole('button', { name: '1 Channel 1, play' }));
    expect(window.location.pathname).toBe('/play/src%3Ac1');
  });

  it('plays a past program in the archive from its start, marked catch-up; others stay unplayable', async () => {
    const now = Date.now();
    const gc = chan(1, now);
    // The grid starts half an hour before the current half hour, 30-60
    // minutes ago (40 at T0), and chan's first show 20 minutes ago: both
    // programs fit the 10 minutes from the grid's start, so they show,
    // have ended and don't overlap it.
    const from = floorHalfHour(now) - HALF_HOUR;
    const s = from + 10 * MINUTE;
    gc.channel.catchup = { days: 3 };
    gc.programmes.unshift(
      { start: iso(from), stop: iso(from + 5 * MINUTE), title: 'Old news' },
      { start: iso(from + 5 * MINUTE), stop: iso(s), title: 'Quiz', catchup: true },
    );
    const { container } = setup([{ channels: [gc] }]);
    await screen.findByText('Channel 1');
    const old = cell(container, 0, 0)!;
    const quiz = cell(container, 0, 1)!;
    expect(old.hasAttribute('data-catchup')).toBe(false);
    expect(quiz.hasAttribute('data-catchup')).toBe(true);
    expect(quiz.getAttribute('aria-label')).toMatch(/^Quiz, .*catch-up, play from the start$/);
    expect(quiz.textContent).toContain('↺');
    expect(old.textContent).not.toContain('↺');

    // One outside the archive only shows its details.
    fireEvent.click(old);
    expect(window.location.pathname).toBe('/channels');
    expect(details()).not.toContain('Catch-up');

    fireEvent.focus(quiz);
    await waitFor(() => expect(details()).toContain('Catch-up'));
    fireEvent.click(quiz);
    const u = new URL(window.location.href);
    expect(u.pathname).toBe('/play/src%3Ac1');
    expect(u.searchParams.get('start')).toBe('0');
    expect(u.searchParams.get('catchup')).toBe(iso(from + 5 * MINUTE));
    expect(u.searchParams.get('stop')).toBe(iso(s));
    expect(u.searchParams.get('from')).toBeNull();
  });

  it('pages through channels with next, and filters by category', async () => {
    const { f } = setup(
      [{ channels: [chan(1), chan(2)], next: '1', incomplete: true }, { channels: [chan(3)] }],
      'category=src%3Anews',
    );
    await screen.findByText('Channel 3');
    const guides = f.calls.filter((c) => c.url.startsWith('/api/v1/guide'));
    expect(guides).toHaveLength(2);
    const q0 = new URL(guides[0]!.url, 'http://x').searchParams;
    expect(q0.get('category')).toBe('src:news');
    expect(q0.get('limit')).toBe('100');
    expect(q0.get('from')).toMatch(/^\d{4}-\d\d-\d\dT\d\d:[03]0:00Z$/);
    expect(new URL(guides[1]!.url, 'http://x').searchParams.get('cursor')).toBe('1');
    expect(screen.getByText(/still loading/)).toBeTruthy();
    await screen.findByRole('heading', { name: 'News' });

    fireEvent.click(screen.getByRole('button', { name: 'All' }));
    expect(window.location.search).toBe('');
  });

  it("opens the hero on what's on now on the first channel, and follows the selection", async () => {
    const c1 = chan(1);
    c1.programmes[0]!.subtitle = 'Pilot';
    const { container } = setup([{ channels: [c1, chan(2)] }]);
    await screen.findByText('Channel 1');
    const hero = screen.getByTestId('guide-details');
    // 10:10, Show 1a runs 09:50 to 10:50: 40 minutes left.
    expect(within(hero).getByRole('heading', { level: 2 }).textContent).toBe('Show 1a');
    expect(details()).toContain('Live');
    expect(details()).toMatch(/1 · Channel 1 · .* · 40m left/);
    expect(details()).toContain('Pilot · About 1a');
    expect(cell(container, 0, 0)!.hasAttribute('data-selected')).toBe(true);
    expect(container.querySelectorAll('[data-selected]')).toHaveLength(1);
    // Nothing is focused yet: the first channel stays the one in the tab order.
    expect(cell(container, 0, -1)!.tabIndex).toBe(0);

    // A later program chosen: the hero shows it, not live.
    fireEvent.click(cell(container, 1, 2)!);
    await waitFor(() => expect(within(hero).getByRole('heading', { level: 2 }).textContent).toBe('Show 2c'));
    expect(details()).not.toContain('Live');
    expect(details()).toMatch(/2 · Channel 2 · .* · in 1h 10m/);
    expect(cell(container, 1, 2)!.hasAttribute('data-selected')).toBe(true);
    expect(cell(container, 0, 0)!.hasAttribute('data-selected')).toBe(false);

    // Watch live plays the selected program's channel.
    fireEvent.click(within(hero).getByRole('button', { name: 'Watch live: Channel 2' }));
    expect(window.location.pathname).toBe('/play/src%3Ac2');
  });

  it('draws the now line with its dot, and shades what has been watched of what is on now', async () => {
    const { container } = setup([{ channels: [chan(1), chan(2)] }]);
    await screen.findByText('Channel 1');
    // The window starts 09:30; 10:10 is 240 px in, after the 224 px channel column.
    expect(screen.getByTestId('now-line').style.left).toBe('463px');
    expect(screen.getByTestId('now-dot').style.left).toBe('235px');
    // Show 1a starts 09:50 (120 px, its cell 2 px in): 118 px watched.
    const on = cell(container, 0, 0)!;
    expect(on.querySelector<HTMLElement>('[data-testid="watched"]')!.style.width).toBe('118px');
    expect(cell(container, 0, 1)!.querySelector('[data-testid="watched"]')).toBeNull();
  });

  it('renders only the rows on screen', async () => {
    const now = Date.now();
    const many = Array.from({ length: 500 }, (_, i) => chan(i + 1, now));
    const { container } = setup([{ channels: many }]);
    await screen.findByText('Channel 1');
    const rows = container.querySelectorAll('[role="row"]').length;
    expect(rows).toBeGreaterThan(5);
    expect(rows).toBeLessThan(60);
    expect(screen.getByRole('grid').getAttribute('aria-rowcount')).toBe('500');

    // Moving far down renders (and focuses) that row.
    fireEvent.keyDown(document.body, { key: 'ArrowDown' });
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 0, 0)));
    fireEvent.keyDown(document.activeElement!, { key: 'End' });
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 499, 0)));
  });

  it('watches the grid for size changes even when it comes after a failed first page', async () => {
    const watched: Element[] = [];
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe(el: Element) {
          watched.push(el);
        }
        disconnect() {}
      },
    );
    let fail = true;
    const f = routedFetch({
      'GET /api/v1/categories': () => json(200, { categories: [] }),
      'GET /api/v1/favorites': () => json(200, { items: [] }),
      'GET /api/v1/guide': () => (fail ? json(500, { error: { code: 'internal', message: 'down' } }) : json(200, { from: iso(Date.now()), to: iso(Date.now()), channels: [chan(1)] })),
    });
    render(<Guide query={new URLSearchParams()} client={f.client} />);
    const again = await screen.findByRole('button', { name: 'Try again' });
    expect(screen.queryByRole('grid')).toBeNull();
    fail = false;
    fireEvent.click(again);
    const grid = await screen.findByRole('grid');
    expect(watched).toContain(grid);
    vi.unstubAllGlobals();
  });

  it('leaves the grid alone if the viewer moves while the target is loading', async () => {
    setLastChannel('src:c2');
    let finish!: (r: Response) => void;
    const f = routedFetch({
      'GET /api/v1/guide': () => new Promise(resolve => { finish = resolve; }),
      'GET /api/v1/*': () => json(200, { items: [] }),
    });
    const { container } = render(<Guide query={new URLSearchParams()} client={f.client} />);
    fireEvent.wheel(document.body);
    finish(json(200, { channels: [chan(1), chan(2)] }));
    await screen.findByText('Channel 2');
    await act(async () => {});
    expect(document.activeElement).not.toBe(cell(container, 1, 0));
    expect(details()).toContain('Show 1a');
  });

  it('comes back to the channel last played', async () => {
    setLastChannel('src:c2');
    const { container } = setup([{ channels: [chan(1), chan(2)] }]);
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 1, 0)));
  });

  it('comes back to a channel on a later page, asking for the pages it needs', async () => {
    // Pages of 40, more than the rows on screen ask for as they near the end.
    const page = (i: number, last = false) => ({ channels: Array.from({ length: 40 }, (_, j) => chan(i * 40 + j + 1)), next: last ? undefined : String(i + 1) });
    setLastChannel('src:c85');
    const { container, f } = setup([page(0), page(1), page(2), page(3, true)]);
    // Three pages of rows take more than waitFor's 1 s on a busy CI runner.
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 84, 0)), { timeout: 5000 });
    expect(f.calls.filter((c) => c.url.startsWith('/api/v1/guide')).length).toBe(3);
  });

  it('returns to a deep archive block without walking the cursors again', async () => {
    const pages = Array.from({ length: 12 }, (_, i) => ({
      channels: Array.from({ length: 100 }, (_, j): GuideChannel => ({ ...chan(i * 100 + j + 1), programmes: [] })),
      next: i < 11 ? String(i + 1) : undefined,
    }));
    const target = chan(1101);
    target.channel.catchup = { days: 3 };
    target.programmes.unshift({ start: iso(T0 - 35 * MINUTE), stop: iso(T0 - 20 * MINUTE), title: 'Quiz', catchup: true });
    pages[11]!.channels[0] = target;
    setLastChannel('src:c1100');
    const { container, f, unmount } = setup(pages);
    await waitFor(() => expect(cell(container, 1100, 0)?.textContent).toContain('Quiz'), { timeout: 8000 });
    fireEvent.click(cell(container, 1100, 0)!);
    const origin = passage.currentOrigin();
    expect(origin?.playPath).toBe('/play/src%3Ac1101');
    unmount();
    const calls = f.calls.length;
    vi.setSystemTime(T0 + HALF_HOUR);
    setLastChannel('src:c1');
    window.history.replaceState(null, '', '/channels');
    vi.spyOn(passage, 'returnOrigin').mockReturnValue(origin);
    const back = render(<Guide query={new URLSearchParams()} client={f.client} />);
    await waitFor(() => expect(document.activeElement).toBe(cell(back.container, 1100, 0)));
    expect(document.activeElement?.textContent).toContain('Quiz');
    const requests = () => f.calls.slice(calls).filter(c => c.url.startsWith('/api/v1/guide'));
    await waitFor(() => expect(requests().some(c => c.url.includes('cursor=11'))).toBe(true));
    expect(requests().length).toBeLessThanOrEqual(2);
  }, 12000);

  it('scales embedded guide geometry with enlarged text', async () => {
    const root = document.documentElement;
    const original = root.style.fontSize;
    root.style.fontSize = '32px';
    try {
      const { container } = setup([{ channels: [chan(1), chan(2)] }], 'grid=1&channel=src:c1', true);
      await screen.findByText('Show 1a');
      expect(cell(container, 1, 0)?.closest<HTMLElement>('[role=row]')?.style.top).toBe('144px');
      expect(cell(container, 0, -1)?.parentElement?.style.width).toBe('152px');
    } finally {
      root.style.fontSize = original;
    }
  });

  it('opens the inline list at the playing channel and switches views without navigating', async () => {
    const url = location.href;
    const { container } = setup([
      { channels: Array.from({ length: 60 }, (_, n) => chan(n + 1)), next: '1' },
      { channels: [chan(61)] },
    ], 'channel=src:c61', true);
    await screen.findByText('Show 61a');
    expect(screen.getByTestId('phone-list').scrollTop).toBe(PHONE_ROW_H * 60);
    expect(screen.getByText(/Next .*Show 61b/)).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Grid' }));
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 60, 0)));
    fireEvent.click(screen.getByRole('button', { name: 'Now and next' }));
    await screen.findByText('Show 61a');
    expect(location.href).toBe(url);
  });

  it('uses the playing channel beyond ten cursors in the inline guide, ahead of the last channel', async () => {
    setLastChannel('src:c1');
    const pages = Array.from({ length: 13 }, (_, i) => ({
      channels: Array.from({ length: 100 }, (_, j) => ({ ...chan(i * 100 + j + 1), programmes: [] })),
      next: String(i + 1),
    }));
    const { container, f } = setup(pages, 'grid=1&channel=src:c1123', true);
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 1122, -1)), { timeout: 8000 });
    expect(f.calls.filter((c) => c.url.startsWith('/api/v1/guide'))).toHaveLength(12);
  }, 10000);

  it('does not page through the inline guide looking for a hidden channel or restore another one', async () => {
    await givePrefs({ hidden_channels: ['src:c2'] });
    try {
      setLastChannel('src:c800');
      const { f } = setup([{ channels: [chan(1), chan(2)], next: '1' }], 'grid=1&channel=src:c2', true);
      await screen.findByText('Show 1a');
      expect(f.calls.filter((c) => c.url.startsWith('/api/v1/guide'))).toHaveLength(1);
    } finally {
      forgetPrefs();
      localStorage.clear();
    }
  });

  it('gives up looking for a channel to come back to after a few pages', async () => {
    setLastChannel('src:gone');
    // No programs: only the pages count here, and drawing eleven pages of them outlasts the test's 5 s on a busy CI runner.
    const pages = Array.from({ length: 30 }, (_, i) => ({ channels: Array.from({ length: 40 }, (_, j) => ({ ...chan(i * 40 + j + 1), programmes: [] })), next: String(i + 1) }));
    const { f } = setup(pages);
    const asked = () => f.calls.filter((c) => c.url.startsWith('/api/v1/guide')).length;
    await waitFor(() => expect(asked()).toBe(11), { timeout: 8000 });
    await new Promise((r) => setTimeout(r, 200));
    expect(asked()).toBe(11);
  });

  describe('following the clock', () => {
    let visibility: DocumentVisibilityState = 'visible';

    beforeEach(() => {
      vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] });
      vi.setSystemTime(T0);
      visibility = 'visible';
      Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => visibility });
    });
    afterEach(() => {
      delete (document as { visibilityState?: unknown }).visibilityState;
    });

    /** Lets fetches answer and the guide render them (timeouts stay real). */
    const settle = () =>
      act(async () => {
        for (let i = 0; i < 10; i++) await new Promise((r) => setTimeout(r, 0));
      });
    const advance = async (ms: number) => {
      act(() => {
        vi.advanceTimersByTime(ms);
      });
      await settle();
    };
    const setVisibility = async (v: DocumentVisibilityState) => {
      visibility = v;
      act(() => {
        document.dispatchEvent(new Event('visibilitychange'));
      });
      await settle();
    };
    const line = () => parseFloat(screen.getByTestId('now-line').style.left);
    const guideFroms = (f: { calls: { url: string }[] }) =>
      f.calls
        .filter((c) => c.url.startsWith('/api/v1/guide'))
        .map((c) => new URL(c.url, 'http://x').searchParams.get('from'));

    it('moves the now line, follows what is on now and slides the window on', async () => {
      const { f, container } = setup([{ channels: [chan(1, T0), chan(2, T0)] }]);
      await settle();
      expect(screen.getByText('Channel 1')).toBeTruthy();
      expect(guideFroms(f)).toEqual(['2026-11-06T09:30:00Z']);

      // The now line moves with the clock, 6 px a minute.
      const x0 = line();
      await advance(MINUTE);
      expect(line()).toBe(x0 + 6);

      fireEvent.keyDown(document.body, { key: 'ArrowDown' });
      await settle();
      expect(document.activeElement).toBe(cell(container, 0, 0));
      expect(details()).toContain('Show 1a');
      expect(details()).toContain('Live');

      // 10:51: past 10:30 the window slides on (once), and Show 1a has
      // ended, so the focus and the details move on to Show 1b.
      await advance(40 * MINUTE);
      expect(guideFroms(f)).toEqual(['2026-11-06T09:30:00Z', '2026-11-06T10:00:00Z']);
      expect(screen.getByText('Channel 1')).toBeTruthy();
      const on = container.querySelector<HTMLElement>('[data-row="0"][data-airing]')!;
      expect(on.textContent).toContain('Show 1b');
      expect(document.activeElement).toBe(on);
      expect(details()).toContain('Show 1b');
      expect(details()).toContain('Live');
      expect(screen.getByTestId('now-line')).toBeTruthy();

      // Ticks don't refetch: only the next half hour does.
      await advance(8 * MINUTE);
      expect(guideFroms(f)).toHaveLength(2);
      await advance(2 * MINUTE);
      expect(guideFroms(f)).toEqual(['2026-11-06T09:30:00Z', '2026-11-06T10:00:00Z', '2026-11-06T10:30:00Z']);
    });

    it('continues the lineup in the new time window even while visible rows are refreshing', async () => {
      const channels = Array.from({ length: 60 }, (_, i) => chan(i + 1, T0));
      const f = routedFetch({
        'GET /api/v1/favorites': () => json(200, { items: [] }),
        'GET /api/v1/guide': c => {
          const q = new URL(c.url, location.href).searchParams;
          if (q.get('cursor')) return json(200, { channels: [chan(61)] });
          if (q.get('from') === '2026-11-06T10:00:00Z') return new Promise<Response>(() => {});
          return json(200, { channels, next: 'later' });
        },
      });
      const { container } = render(<Guide query={new URLSearchParams('category=news')} client={f.client} />);
      await screen.findByTestId('guide-details');
      await advance(30 * MINUTE);
      fireEvent.click(cell(container, 0, -1)!);
      await completeLineup('src:c1', f.client, new AbortController().signal, () => {});
      const request = f.calls.find(c => c.url.includes('cursor=later'))!;
      const params = new URL(request.url, location.href).searchParams;
      expect(Object.fromEntries(params)).toMatchObject({
        category: 'news', limit: '100', from: '2026-11-06T10:00:00Z', to: '2026-11-06T17:00:00Z',
      });
      expect(channelOrder().at(-1)).toBe('src:c61');
    });

    it('refreshes the visible cursor past 500 channels without shrinking the phone list', async () => {
      const page = (start: number) => Array.from({ length: 500 }, (_, i) => chan(start + i));
      const { f } = setup([{ channels: page(1), next: '1' }, { channels: page(501) }], 'channel=src:c651', true);
      await screen.findByText('Show 651a', {}, { timeout: 5000 });
      const list = screen.getByTestId('phone-list');
      expect(list.scrollTop).toBe(650 * PHONE_ROW_H);
      expect(screen.getByText('Show 651a')).toBeTruthy();
      await advance(30 * MINUTE);
      expect(guideFroms(f)).toHaveLength(3);
      expect(f.calls.filter(c => c.url.includes('/guide?')).at(-1)?.url).toContain('cursor=1');
      expect(list.scrollTop).toBe(650 * PHONE_ROW_H);
      expect(screen.getByText('Show 651a')).toBeTruthy();
      list.scrollTop = 0;
      fireEvent.scroll(list);
      await settle();
      expect(guideFroms(f)).toHaveLength(4);
      expect(screen.getByText('Show 1a')).toBeTruthy();
    });

    it('stays where Earlier or Later put it, until Now', async () => {
      const { f } = setup([{ channels: [chan(1, T0)] }]);
      await settle();
      fireEvent.click(screen.getByRole('button', { name: /Later/ }));
      await settle();
      expect(guideFroms(f).at(-1)).toBe('2026-11-06T12:30:00Z');
      expect(screen.queryByTestId('now-line')).toBeNull();

      // An hour on, the window hasn't moved; Later again moves on from it.
      await advance(60 * MINUTE);
      expect(guideFroms(f)).toHaveLength(2);
      fireEvent.click(screen.getByRole('button', { name: /Later/ }));
      await settle();
      expect(guideFroms(f).at(-1)).toBe('2026-11-06T15:30:00Z');

      // Now (11:10) comes back, and follows again.
      fireEvent.click(screen.getByRole('button', { name: 'Now' }));
      await settle();
      expect(guideFroms(f).at(-1)).toBe('2026-11-06T10:30:00Z');
      expect(screen.getByTestId('now-line')).toBeTruthy();
      await advance(20 * MINUTE);
      expect(guideFroms(f).at(-1)).toBe('2026-11-06T11:00:00Z');
      expect(guideFroms(f)).toHaveLength(5);
    });

    it('stops while the tab is hidden and catches up when it shows', async () => {
      const { f } = setup([{ channels: [chan(1, T0)] }]);
      await settle();
      const x0 = line();

      await setVisibility('hidden');
      await advance(15 * MINUTE);
      expect(line()).toBe(x0);

      // Back at 10:25: the line jumps to the time at once.
      await setVisibility('visible');
      expect(line()).toBe(x0 + 15 * 6);
      expect(guideFroms(f)).toHaveLength(1);

      // Hidden past a half hour: nothing is fetched until the tab shows,
      // then the window slides on once.
      await setVisibility('hidden');
      await advance(2 * 60 * MINUTE);
      expect(guideFroms(f)).toHaveLength(1);
      await setVisibility('visible');
      expect(guideFroms(f)).toEqual(['2026-11-06T09:30:00Z', '2026-11-06T11:30:00Z']);
      expect(screen.getByTestId('now-line')).toBeTruthy();
    });
  });
});

describe('Guide, preferences', () => {
  function setupWith(channels: GuideChannel[], favorites: string[] = [], query = '') {
    const f = routedFetch({
      'GET /api/v1/categories': () =>
        json(200, { categories: [{ id: 'src:news', kind: 'channel', name: 'News', items: 2, source }] }),
      'GET /api/v1/guide': () => json(200, { from: iso(Date.now()), to: iso(Date.now()), channels }),
      'GET /api/v1/favorites': () => json(200, { items: channels.map((c) => c.channel).filter((c) => favorites.includes(c.ref)) }),
      'PUT /api/v1/items/*': () => noContent(),
      'DELETE /api/v1/items/*': () => noContent(),
    });
    const r = render(<Guide query={new URLSearchParams(query)} client={f.client} />);
    return { f, ...r };
  }
  const rows = () => screen.getAllByRole('rowheader').map((h) => h.textContent!.match(/Channel \d/)![0]);

  beforeEach(() => {
    localStorage.clear();
    forgetPrefs();
  });
  afterEach(() => {
    forgetPrefs();
    localStorage.clear();
  });

  it('keeps TV groups beside the rows and filters only after focus rests', async () => {
    vi.stubGlobal('matchMedia', (q: string) => ({ matches: q.includes('pointer: none') }));
    await givePrefs({ guide_categories: [], hidden_channels: ['src:c2'] });
    const f = routedFetch({
      'GET /api/v1/categories': () => json(200, { categories: [{ id: 'news', name: 'News', source }] }),
      'GET /api/v1/home': () => json(200, { rows: [{ id: 'recent_channels', items: [chan(3).channel, chan(2).channel] }] }),
      'GET /api/v1/guide': c => json(200, { channels: c.url.includes('category=news') ? [chan(1)] : [chan(1), chan(2), chan(3)] }),
      'GET /api/v1/favorites': () => json(200, { items: [chan(1).channel] }),
      'GET /api/v1/dvr': () => json(200, { enabled: true }),
    });
    function Page() { return <Guide query={useLocation().query} client={f.client} />; }
    const { container } = render(<Page />);
    const column = screen.getByRole('group', { name: 'Filter channels' });
    const recent = within(column).getByRole('button', { name: 'Recently watched' });
    const news = await within(column).findByRole('button', { name: 'News' });
    await within(column).findByRole('link', { name: 'Recordings' });
    expect(Array.from(column.children, child => child.textContent)).toEqual([
      'Recently watched', 'Saved', 'All channels', 'Sports', 'Recordings', 'Edit categories', 'News',
    ]);
    news.focus();
    recent.focus();
    expect(rows()).toEqual(['Channel 1', 'Channel 3']);
    await waitFor(() => expect(rows()).toEqual(['Channel 3']));
    expect(f.calls.some(c => c.url.includes('category=news'))).toBe(false);
    expect(document.activeElement).toBe(recent);
    fireEvent.keyDown(recent, { key: 'ArrowRight' });
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 0, 0)));
    for (let i = 0; i < 3; i++) fireEvent.keyDown(document.activeElement!, { key: 'ArrowLeft' });
    expect(document.activeElement).toBe(recent);
    fireEvent.keyDown(recent, { key: 'ArrowDown' });
    expect(document.activeElement?.textContent).toBe('Saved');
    fireEvent.keyDown(document.activeElement!, { key: 'Enter' });
    await waitFor(() => expect(rows()).toEqual(['Channel 1']));
    expect(column.isConnected).toBe(true);
  });

  it('leaves out hidden channels', async () => {
    await givePrefs({ hidden_channels: ['src:c2'] });
    setupWith([chan(1), chan(2), chan(3)]);
    await screen.findByText('Channel 3');
    expect(rows()).toEqual(['Channel 1', 'Channel 3']);
  });

  it('keeps rows in place until the filter changes, even after removing the last favorite', async () => {
    await givePrefs();
    const { f, rerender } = setupWith([chan(1), chan(2), chan(3)], ['src:c3']);
    await waitFor(() => expect(rows()).toEqual(['Channel 3', 'Channel 1', 'Channel 2']));
    const third = screen.getByRole('button', { name: '3 Channel 3: save', pressed: true });
    fireEvent.click(third);
    expect(third.getAttribute('aria-pressed')).toBe('false');
    fireEvent.click(screen.getByRole('button', { name: '2 Channel 2: save', pressed: false }));
    await waitFor(() => expect(f.calls.filter((c) => c.method !== 'GET').map((c) => [c.method, c.url])).toEqual([
      ['DELETE', '/api/v1/items/src%3Ac3/favorite'],
      ['PUT', '/api/v1/items/src%3Ac2/favorite'],
    ]));
    expect(rows()).toEqual(['Channel 3', 'Channel 1', 'Channel 2']);
    expect(window.location.pathname).toBe('/channels');

    const filter = (query: string) => rerender(<Guide query={new URLSearchParams(query)} client={f.client} />);
    filter('favorites=1');
    expect(rows()).toEqual(['Channel 2']);
    const second = screen.getByRole('button', { name: '2 Channel 2: save', pressed: true });
    fireEvent.click(second);
    expect(second.getAttribute('aria-pressed')).toBe('false');
    expect(rows()).toEqual(['Channel 2']);
    filter('');
    expect(rows()).toEqual(['Channel 1', 'Channel 2', 'Channel 3']);
    filter('favorites=1');
    expect(screen.getByText('No saved channels')).toBeTruthy();
  });

  it("asks for every favorite channel, not Home's row of twenty favorites of any kind", async () => {
    await givePrefs();
    const { f } = setupWith([chan(1), chan(2), chan(3)], ['src:c3']);
    await waitFor(() => expect(rows()[0]).toBe('Channel 3'));
    expect(f.calls.find((c) => c.url.startsWith('/api/v1/favorites'))!.url).toBe('/api/v1/favorites?kind=channel&limit=500');
    expect(f.calls.some((c) => c.url.startsWith('/api/v1/home'))).toBe(false);
  });

  it('shows and changes stars even when favorite channels do not come first', async () => {
    await givePrefs({ favorites_first: false });
    setupWith([chan(1), chan(2), chan(3)], ['src:c3']);
    const star = await screen.findByRole('button', { name: '3 Channel 3: save', pressed: true });
    expect(rows()).toEqual(['Channel 1', 'Channel 2', 'Channel 3']);
    fireEvent.click(star);
    expect(star.getAttribute('aria-pressed')).toBe('false');
  });

  it('restores the star and announces the channel when a save fails', async () => {
    const f = routedFetch({
      'GET /api/v1/categories': () => json(200, { categories: [] }),
      'GET /api/v1/guide': () => json(200, { channels: [chan(1)] }),
      'GET /api/v1/favorites': () => json(200, { items: [chan(1).channel] }),
      'DELETE /api/v1/items/*': () => json(500, { error: { code: 'internal', message: 'down' } }),
    });
    render(<Guide query={new URLSearchParams('favorites=1')} client={f.client} />);
    const star = await screen.findByRole('button', { name: '1 Channel 1: save', pressed: true });
    fireEvent.click(star);
    expect(star.getAttribute('aria-pressed')).toBe('false');
    expect((await screen.findByRole('alert')).textContent).toContain('The star for Channel 1 was not saved.');
    expect(star.getAttribute('aria-pressed')).toBe('true');
  });

  it('offers retry instead of empty Favorites when the read fails', async () => {
    let fail = true;
    const f = routedFetch({
      'GET /api/v1/categories': () => json(200, { categories: [] }),
      'GET /api/v1/guide': () => json(200, { channels: [chan(1)] }),
      'GET /api/v1/favorites': () => fail ? json(500, { error: { code: 'internal', message: 'down' } }) : json(200, { items: [chan(1).channel] }),
    });
    const { rerender, container } = render(<Guide query={new URLSearchParams()} client={f.client} />);
    await screen.findByText('Channel 1');
    await screen.findByRole('alert');
    expect(cell(container, 0, -2)!.hasAttribute('disabled')).toBe(true);
    rerender(<Guide query={new URLSearchParams('favorites=1')} client={f.client} />);
    expect(screen.queryByText('No saved channels')).toBeNull();
    fail = false;
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    await screen.findByRole('button', { name: '1 Channel 1: save', pressed: true });
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('does not claim Favorites is empty when a second visit fails to refresh a remembered empty list', async () => {
    let down = false;
    const f = routedFetch({
      'GET /api/v1/categories': () => json(200, { categories: [] }),
      'GET /api/v1/guide': () => json(200, { channels: [chan(1)] }),
      'GET /api/v1/favorites': () => down ? json(500, { error: { code: 'internal', message: 'down' } }) : json(200, { items: [] }),
    });
    const visit = () => render(<Guide query={new URLSearchParams('favorites=1')} client={f.client} />);
    const first = visit();
    await screen.findByText('No saved channels');
    act(() => first.unmount());
    down = true;
    visit();
    const alert = await screen.findByRole('alert');
    expect(alert.textContent).toContain('Your saved channels could not be loaded.');
    expect(screen.queryByText('No saved channels')).toBeNull();
    expect(screen.queryByText('0 channels')).toBeNull();
    down = false;
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }));
    await screen.findByText('No saved channels');
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('opens All channels when the preferred category is hidden or gone', async () => {
    await givePrefs({ guide_category: 'src:sports', guide_categories: [{ id: 'src:sports', hidden: true }] });
    const { f } = setupWith([chan(1)]);
    await screen.findByText('Channel 1');
    await waitFor(() => {
      const last = f.calls.filter((c) => c.url.startsWith('/api/v1/guide')).at(-1)!;
      expect(new URL(last.url, 'http://x').searchParams.get('category')).toBeNull();
    });
    expect(screen.getByRole('button', { name: 'All' }).getAttribute('aria-pressed')).toBe('true');
  });

  it('keeps the server\'s category order once the person chose one, and links to the editor', async () => {
    await givePrefs({ guide_categories: [{ id: 'src:zoo', hidden: false }] });
    const f = routedFetch({
      'GET /api/v1/categories': () =>
        json(200, {
          categories: [
            { id: 'src:zoo', kind: 'channel', name: 'Zoo', items: 1, source },
            { id: 'src:news', kind: 'channel', name: 'News', items: 2, source },
          ],
        }),
      'GET /api/v1/guide': () => json(200, { from: iso(Date.now()), to: iso(Date.now()), channels: [chan(1)] }),
      'GET /api/v1/favorites': () => json(200, { items: [] }),
    });
    render(<Guide query={new URLSearchParams()} client={f.client} />);
    await screen.findByRole('button', { name: 'Zoo' });
    const chips = within(screen.getByRole('group', { name: 'Filter channels' })).getAllByRole('button').map((b) => b.textContent);
    expect(chips).toEqual(['All', 'Saved', 'Zoo', 'News']);
    fireEvent.click(screen.getByRole('link', { name: 'Edit categories' }));
    expect(window.location.pathname + window.location.hash).toBe('/settings/live#guide-categories');
  });

  it('sorts categories by name and has no editor link on a server without the preference', async () => {
    await givePrefs();
    setupWith([chan(1)]);
    await screen.findByRole('button', { name: 'News' });
    expect(screen.queryByRole('link', { name: 'Edit categories' })).toBeNull();
  });

  it('opens on the preferred category, which the address overrides', async () => {
    await givePrefs({ guide_category: 'src:news' });
    const { f, unmount } = setupWith([chan(1)]);
    await screen.findByText('Channel 1');
    const asked = (g: typeof f) => new URL(g.calls.find((c) => c.url.startsWith('/api/v1/guide'))!.url, 'http://x').searchParams.get('category');
    expect(asked(f)).toBe('src:news');
    // All Channels is then said in the address.
    fireEvent.click(await screen.findByRole('button', { name: 'All' }));
    expect(window.location.search).toBe('?category=');
    act(() => unmount());
    const all = setupWith([chan(1)], [], 'category=');
    await screen.findByText('Channel 1');
    expect(asked(all.f)).toBeNull();
  });

  it('has chips for All, Favorites and the categories; Favorites shows only the favorite channels', async () => {
    await givePrefs({ favorites_first: false });
    const { unmount } = setupWith([chan(1), chan(2), chan(3)], ['src:c3']);
    await screen.findByText('Channel 3');
    const group = screen.getByRole('group', { name: 'Filter channels' });
    const chips = within(group).getAllByRole('button');
    expect(chips.map((b) => b.textContent)).toEqual(['All', 'Saved', 'News']);
    expect(chips.map((b) => b.getAttribute('aria-pressed'))).toEqual(['true', 'false', 'false']);
    fireEvent.click(chips[1]!);
    expect(window.location.search).toBe('?favorites=1');
    fireEvent.click(chips[2]!);
    expect(window.location.search).toBe('?category=src%3Anews');
    act(() => unmount());

    const fav = setupWith([chan(1), chan(2), chan(3)], ['src:c3'], 'favorites=1');
    await waitFor(() => expect(rows()).toEqual(['Channel 3']));
    expect(within(screen.getByRole('group', { name: 'Filter channels' })).getByRole('button', { name: 'Saved' }).getAttribute('aria-pressed')).toBe('true');
    // Favorites is all channels, filtered here: no category asked for.
    const g = fav.f.calls.find((c) => c.url.startsWith('/api/v1/guide'))!;
    expect(new URL(g.url, 'http://x').searchParams.get('category')).toBeNull();
    expect(details()).toContain('Show 3a');
  });

  it('explains empty Favorites and returns focus to All, overriding the preferred category', async () => {
    await givePrefs({ guide_category: 'src:news' });
    setupWith([chan(1), chan(2)], [], 'favorites=1');
    await screen.findByText('No saved channels');
    expect(screen.getByText('Select the star beside a channel to add it here.')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Show all channels' }));
    expect(window.location.search).toBe('?category=');
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'All' }));
  });

  it('writes times in the clock preferred', async () => {
    await givePrefs({ clock: '24' });
    const { container } = setupWith([chan(1)]);
    await screen.findByText('Channel 1');
    expect(container.textContent).not.toMatch(/\d (AM|PM)/);
  });
});

describe('Guide, DVR', () => {
  const DVR = {
    enabled: true,
    can_record: true,
    series: true,
    visibility: 'shared',
    choose_visibility: false,
    padding_before_min: 0,
    padding_after_min: 0,
    retention_days: 14,
    quota_recordings: 0,
    scheduled: 0,
  };

  it('marks what will record, and records the focused program from the details panel or with R', async () => {
    const c1 = { ...chan(1), recordable: true };
    c1.programmes[2] = { ...c1.programmes[2]!, recording: { id: 'r0', state: 'scheduled' } };
    const posts: unknown[] = [];
    const f = routedFetch({
      'GET /api/v1/categories': () => json(200, { categories: [] }),
      'GET /api/v1/favorites': () => json(200, { items: [] }),
      'GET /api/v1/dvr': () => json(200, DVR),
      'GET /api/v1/recordings': () => json(200, { recordings: [{ id: 'r1', state: 'scheduled', can_delete: true }] }),
      'GET /api/v1/guide': () => json(200, { from: iso(Date.now()), to: iso(Date.now()), channels: [c1, chan(2)] }),
      'POST /api/v1/recordings': (c) => {
        posts.push(c.body);
        return json(201, { recording: { id: 'r1', state: 'scheduled' }, warnings: [] });
      },
    });
    const { container } = render(<Guide query={new URLSearchParams()} client={f.client} />);
    await screen.findByText('Channel 1');
    expect(screen.getByRole('link', { name: 'Recordings' }).getAttribute('href')).toBe('/recordings');
    expect(cell(container, 0, 2)!.hasAttribute('data-recording')).toBe(true);
    expect(cell(container, 0, 2)!.getAttribute('aria-label')).toContain('will record');
    expect(cell(container, 0, 1)!.hasAttribute('data-recording')).toBe(false);

    // Focus Show 1b and press R.
    fireEvent.keyDown(document.body, { key: 'ArrowDown' });
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 0, 0)));
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowRight' });
    await waitFor(() => expect(details()).toContain('Show 1b'));
    expect(screen.getByRole('button', { name: 'Record all episodes' })).toBeTruthy();
    fireEvent.keyDown(document.activeElement!, { key: 'r' });
    await waitFor(() => expect(cell(container, 0, 1)!.hasAttribute('data-recording')).toBe(true));
    expect(posts).toEqual([{ channel: 'src:c1', start: c1.programmes[1]!.start }]);
    expect(await screen.findByRole('button', { name: 'Cancel recording' })).toBeTruthy();

    // A channel that can't record has no buttons.
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowDown' });
    await waitFor(() => expect(details()).toContain('Show 2b'));
    expect(screen.queryByRole('button', { name: 'Record' })).toBeNull();
  });
});

describe('Guide, the Guide | Recordings segment', () => {
  const dvr = (enabled: boolean) => ({
    enabled,
    can_record: enabled,
    series: true,
    visibility: 'shared',
    choose_visibility: false,
    padding_before_min: 0,
    padding_after_min: 0,
    retention_days: 14,
    quota_recordings: 0,
    scheduled: 0,
  });
  const page = (enabled: boolean) =>
    routedFetch({
      'GET /api/v1/categories': () => json(200, { categories: [] }),
      'GET /api/v1/favorites': () => json(200, { items: [] }),
      'GET /api/v1/dvr': () => json(200, dvr(enabled)),
      'GET /api/v1/guide': () => json(200, { from: iso(Date.now()), to: iso(Date.now()), channels: [chan(1)] }),
    });

  it('puts Recordings in a Guide | Recordings segment beside the Live TV title, Guide selected', async () => {
    const f = page(true);
    render(<Guide query={new URLSearchParams()} client={f.client} />);
    await screen.findByText('Channel 1');
    const segment = await screen.findByRole('navigation', { name: 'Live TV' });
    const parts = within(segment).getAllByRole('link');
    expect(parts.map((a) => [a.textContent, a.getAttribute('href'), a.getAttribute('aria-current')])).toEqual([
      ['Channels', '/live', null],
      ['Guide', '/channels', 'page'],
      ['Sports', '/sports', null],
      ['Recordings', '/recordings', null],
    ]);
    // The segment sits in the title's line, not in the app's navigation.
    expect(segment.parentElement!.contains(screen.getByRole('heading', { level: 1 }))).toBe(true);
    // Recordings is only here: no other link to it on the page.
    expect(screen.getAllByRole('link', { name: 'Recordings' })).toEqual([parts[3]]);
  });

  it('leaves Recordings out of the segment while the DVR is off', async () => {
    const f = page(false);
    render(<Guide query={new URLSearchParams()} client={f.client} />);
    await screen.findByText('Channel 1');
    await waitFor(() => expect(f.calls.some((c) => c.url.includes('/dvr'))).toBe(true));
    // Let the DVR's answer land: the segment is also absent before it does.
    await act(() => new Promise((r) => setTimeout(r, 50)));
    // Sports is part of Live TV on every screen size: the segment stays, with Guide and Sports.
    const segment = screen.getByRole('navigation', { name: 'Live TV' });
    expect(segment.className).not.toContain('hidden');
    expect(within(segment).getAllByRole('link').map((a) => a.textContent)).toEqual(['Channels', 'Guide', 'Sports']);
    expect(screen.queryByRole('link', { name: 'Recordings' })).toBeNull();
  });
});

describe('Guide, on a phone', () => {
  const width = window.innerWidth;
  beforeEach(() => Object.defineProperty(window, 'innerWidth', { value: 390, configurable: true }));
  afterEach(() => Object.defineProperty(window, 'innerWidth', { value: width, configurable: true }));

  it('lists each channel with what is on, when it ends and what is next, with no hero, grid or time buttons', async () => {
    setup([{ channels: [chan(1), chan(2)] }]);
    const rows = await screen.findAllByTestId('channel-row');
    expect(rows).toHaveLength(2);
    expect(rows[0]!.textContent).toContain('1 Channel 1');
    expect(rows[0]!.textContent).toContain('Show 1a');
    expect(rows[0]!.textContent).toMatch(/ends \S+/);
    expect(rows[0]!.textContent).toMatch(/Next \S+.* · Show 1b/);
    // 20 of its 60 minutes gone.
    expect((rows[0]!.querySelector('[data-testid=airtime]') as HTMLElement).style.width).toMatch(/^33\.3/);
    expect(screen.queryByRole('grid')).toBeNull();
    expect(screen.queryByTestId('guide-details')).toBeNull();
    expect(screen.queryByRole('button', { name: /Earlier/ })).toBeNull();
    expect(screen.queryByRole('toolbar', { name: 'Guide time' })).toBeNull();
    // One chip row: All, Favorites and the categories.
    const chips = () => within(screen.getByRole('group', { name: 'Filter channels' })).getAllByRole('button').map((b) => b.textContent);
    await waitFor(() => expect(chips()).toEqual(['All', 'Saved', 'News']));
  });

  it('draws only the rows on screen, and the ones scrolled to', async () => {
    setup([{ channels: Array.from({ length: 300 }, (_, i) => chan(i + 1)) }]);
    await screen.findByText('1 Channel 1');
    const drawn = () => screen.getAllByTestId('channel-row').length;
    expect(drawn()).toBeLessThan(40);
    const list = screen.getByTestId('phone-list');
    list.scrollTop = PHONE_ROW_H * 200;
    fireEvent.scroll(list);
    await screen.findByText('201 Channel 201');
    expect(screen.queryByText('1 Channel 1')).toBeNull();
    expect(drawn()).toBeLessThan(40);
    // The list keeps its full height, so the scroll bar stays true.
    const px = (id: string) => parseFloat(screen.getByTestId(id).style.height);
    expect(px('rows-above') + drawn() * PHONE_ROW_H + px('rows-below')).toBe(300 * PHONE_ROW_H);
  });

  function phoneDVR(query = '', kids = false) {
    const channel = { ...chan(1), recordable: true };
    if (kids) channel.programmes[0]!.recording = { id: 'live', state: 'recording' };
    channel.programmes.unshift({
      title: 'Morning Show', start: iso(T0 - 40 * MINUTE), stop: iso(T0 - 20 * MINUTE),
      recording: { id: 'saved', state: 'completed' },
    });
    const f = routedFetch({
      'GET /api/v1/categories': () => json(200, { categories: [] }),
      'GET /api/v1/favorites': () => json(200, { items: [] }),
      'GET /api/v1/dvr': () => json(200, { enabled: true, can_record: true, series: true, choose_visibility: true }),
      'GET /api/v1/guide': () => json(200, { channels: [channel] }),
      'GET /api/v1/recordings': () => json(200, { recordings: [
        { id: 'saved', state: 'completed', item: 'rec1', position_ms: 2000, can_delete: kids },
        { id: 'r1', state: 'scheduled', mine: true, can_delete: true },
      ] }),
      'GET /api/v1/recording-series': () => json(200, { series: [{ id: 's1', mine: true, can_delete: true }] }),
      'POST /api/v1/recordings': (c) => json(201, (c.body as { series?: string }).series
        ? { series: { id: 's1' } }
        : { recording: { id: 'r1', state: 'scheduled' } }),
    });
    render(
      <SessionContext.Provider value={{ server: null, me: kids ? fixtures.meKids() : null, setMe: () => {}, signOut: async () => {} }}>
        <Guide query={new URLSearchParams(query)} client={f.client} />
      </SessionContext.Provider>,
    );
    return { channel, f };
  }

  it('moves between sheet actions with arrows, activates Select and recognizes every remote Back', async () => {
    phoneDVR();
    await screen.findByRole('link', { name: 'Recordings' });
    const next = await screen.findByRole('button', { name: /Show 1b/ });
    const key = (key: string, keyCode = 0) => fireEvent.keyDown(document.activeElement!, { key, keyCode });
    next.focus();
    fireEvent.click(next);
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Record' }));
    key('ArrowDown');
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Record all episodes' }));
    key('ArrowLeft');
    key('ArrowUp');
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Close' }));
    key('ArrowRight');
    key('ArrowLeft');
    key('Select');
    expect(document.activeElement).toBe(next);
    for (const back of ['Escape', 'Backspace', 'BrowserBack', 'GoBack', 'XF86Back', 461, 10009]) {
      fireEvent.click(next);
      expect(screen.getByRole('dialog')).toBeTruthy();
      if (typeof back === 'string') key(back);
      else key('Unidentified', back);
      expect(screen.queryByRole('dialog')).toBeNull();
      expect(document.activeElement).toBe(next);
    }
  });

  it('opens current and next programs, schedules the chosen airing and restores focus', async () => {
    const { channel, f } = phoneDVR();
    await screen.findByRole('link', { name: 'Recordings' });
    fireEvent.click(await screen.findByRole('button', { name: /Show 1a/ }));
    const live = screen.getByRole('dialog', { name: 'Show 1a' });
    expect(live.textContent).toContain('About 1a');
    expect(within(live).getByRole('button', { name: 'Watch now' })).toBeTruthy();
    fireEvent.click(within(live).getByRole('button', { name: 'Close' }));
    const next = screen.getByRole('button', { name: /Show 1b/ });
    next.focus();
    fireEvent.click(next);
    const later = screen.getByRole('dialog', { name: 'Show 1b' });
    expect(within(later).queryByRole('button', { name: 'Watch now' })).toBeNull();
    await expectAccessible(later);
    fireEvent.click(within(later).getByRole('checkbox', { name: 'Shared' }));
    fireEvent.click(within(later).getByRole('button', { name: 'Record' }));
    await within(later).findByText('Recording scheduled');
    expect(f.calls.find((c) => c.method === 'POST')?.body).toEqual({ channel: 'src:c1', start: channel.programmes[2]!.start, shared: false });
    fireEvent.click(await within(later).findByRole('button', { name: 'Cancel recording' }));
    fireEvent.keyDown(screen.getByRole('dialog', { name: 'Cancel this recording?' }), { key: 'Escape' });
    expect(f.calls.some((c) => c.method === 'DELETE')).toBe(false);
    fireEvent.keyDown(later, { key: 'Escape' });
    expect(document.activeElement).toBe(next);
    expect(within(next).getByTestId('record-dot')).toBeTruthy();
  }, AXE_TIMEOUT);

  it.each([['Record all episodes', 'all'], ['Record new episodes', 'new']])('offers %s in the phone grid', async (action, series) => {
    const { f, channel } = phoneDVR('grid=1');
    fireEvent.click(await screen.findByRole('gridcell', { name: /Show 1c/ }));
    fireEvent.click(await screen.findByRole('button', { name: action }));
    await screen.findByRole('button', { name: 'Cancel rule' });
    expect(f.calls.find((c) => c.method === 'POST')?.body).toEqual({ channel: 'src:c1', start: channel.programmes[3]!.start, shared: true, series });
  });

  it.each([false, true])('plays a saved program without unauthorized actions (Kids %s)', async (kids) => {
    phoneDVR('grid=1', kids);
    fireEvent.click(await screen.findByRole('gridcell', { name: /Morning Show/ }));
    const sheet = within(screen.getByRole('dialog', { name: 'Morning Show' }));
    expect((await sheet.findByRole('link', { name: 'Play' })).getAttribute('href')).toBe('/play/rec1?start=2000');
    expect(sheet.getByText('Recorded')).toBeTruthy();
    expect(sheet.getAllByRole('button').map((b) => b.textContent)).toEqual(['Close']);
  });

  it('hides recording actions for Kids even when the channel and DVR permit them', async () => {
    phoneDVR('', true);
    await screen.findByRole("button", { name: /Show 1b/ });
    expect((await screen.findByRole('link', { name: 'Recordings' })).getAttribute('href')).toBe('/recordings');
    fireEvent.click(await screen.findByRole('button', { name: /Show 1b/ }));
    expect(within(screen.getByRole('dialog')).getAllByRole('button').map((b) => b.textContent)).toEqual(['Close']);
    fireEvent.click(screen.getByRole('button', { name: 'Close' }));
    fireEvent.click(screen.getByRole('button', { name: /Show 1a/ }));
    expect(window.location.pathname).toBe('/play/src%3Ac1');
  });

  it('stars outside the long-press area without opening playback, details or the day guide', async () => {
    const { f } = setup([{ channels: [chan(1)] }]);
    const star = await screen.findByRole('button', { name: '1 Channel 1: save' });
    expect(screen.getByTestId('channel-row').contains(star)).toBe(false);
    fireEvent.click(star);
    expect(star.getAttribute('aria-pressed')).toBe('true');
    await waitFor(() => expect(f.calls).toContainEqual(expect.objectContaining({ method: 'PUT', url: '/api/v1/items/src%3Ac1/favorite' })));
    expect(window.location.pathname + window.location.search).toBe('/channels');
    expect(screen.queryByRole('dialog')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: /Show 1b/ }));
    expect(screen.getByRole('dialog', { name: 'Show 1b' })).toBeTruthy();
  });

  it("plays a channel from its row, and opens the day's grid at it from its chevron", async () => {
    setup([{ channels: [chan(1), chan(2)] }]);
    const rows = await screen.findAllByTestId('channel-row');
    fireEvent.click(within(rows[1]!).getByRole('button', { name: 'Watch now: 2 Channel 2' }));
    expect(window.location.pathname + window.location.search).toBe('/play/src%3Ac2?start=0&from=guide');
    expect(channelOrder()).toEqual(['src:c1', 'src:c2']);
    const day = screen.getByRole('link', { name: "2 Channel 2: Channel schedule" });
    expect(day.getAttribute('href')).toBe('/channels?grid=1&channel=src%3Ac2');
  });

  it("opens the day's grid on a long press, without playing", async () => {
    setup([{ channels: [chan(1), chan(2)] }]);
    const rows = await screen.findAllByTestId('channel-row');
    fireEvent.pointerDown(rows[1]!);
    await new Promise((r) => setTimeout(r, 600));
    expect(window.location.pathname + window.location.search).toBe('/channels?grid=1&channel=src%3Ac2');
    fireEvent.pointerUp(rows[1]!);
    fireEvent.click(within(rows[1]!).getByRole('button', { name: /Show 2a/ }));
    expect(window.location.pathname).toBe('/channels');
  });

  it("shows the day's grid at the channel asked for, still with no hero", async () => {
    const { container } = setup([{ channels: [chan(1), chan(2), chan(3)] }], 'grid=1&channel=src:c3');
    await screen.findByRole('grid');
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 2, 0)));
    expect(screen.queryByTestId('guide-details')).toBeNull();
    expect(screen.queryByTestId('phone-list')).toBeNull();
    expect(cell(container, 2, -2)).toBeNull();
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowLeft' });
    await waitFor(() => expect(document.activeElement).toBe(cell(container, 2, -1)));
    expect(container.querySelectorAll('[role="grid"] [tabindex="0"]')).toHaveLength(1);
  });

  it('moves on to the next program when one ends, not on the next tick', async () => {
    // Channel 1's program ends a second from now.
    const c = chan(1);
    c.programmes[0]!.stop = iso(T0 + 1000);
    c.programmes[1]!.start = iso(T0 + 1000);
    setup([{ channels: [c] }]);
    const row = await screen.findByTestId('channel-row');
    expect(row.textContent).toContain('Show 1a');
    vi.setSystemTime(T0 + 1100);
    await waitFor(() => expect(screen.getByTestId('channel-row').textContent).toContain('Show 1b'), { timeout: 3000 });
    expect(screen.getByTestId('channel-row').textContent).toContain('Next');
  });
});

describe('useGuidePages', () => {
  it('asks again for a later page that failed when told to try again', async () => {
    let failPage1 = true;
    const f = routedFetch({
      'GET /api/v1/guide': (c) => {
        const cursor = new URL(c.url, 'http://x').searchParams.get('cursor');
        if (cursor === '1' && failPage1) return json(502, { error: { code: 'source_unavailable', message: 'the tuner did not answer' } });
        return json(200, { from: iso(Date.now()), to: iso(Date.now()), channels: cursor ? [chan(2)] : [chan(1)], next: cursor ? undefined : '1' });
      },
    });
    let pages: GuidePages | undefined;
    function Probe() {
      pages = useGuidePages(T0, T0 + 3 * 3600_000, '', f.client);
      return null;
    }
    render(<Probe />);
    await waitFor(() => expect(pages!.channels).toHaveLength(1));
    act(() => pages!.loadMore());
    await waitFor(() => expect(pages!.error).not.toBe(''));
    failPage1 = false;
    act(() => pages!.retry());
    await waitFor(() => expect(pages!.channels.map((c) => c.channel.ref)).toEqual(['src:c1', 'src:c2']));
    expect(pages!.error).toBe('');
  });
});
