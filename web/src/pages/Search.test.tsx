import { act, cleanup, fireEvent, render, screen } from '@testing-library/preact';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Item } from '../api/types';
import { channelOrder, MINUTE } from '../lib/guide';
import { forgetPrefs } from '../lib/prefs';
import { json } from '../test/fakes';
import { givePrefs } from '../test/prefs';
import { Search } from './Search';

const source = { id: 'src', name: 'Tuner', kind: 'hdhr' };
const iso = (t: number) => new Date(t).toISOString();

function stubSearch(items: Item[]) {
  const fetch = vi.fn(async (_input: RequestInfo | URL) => json(200, { items }));
  vi.stubGlobal('fetch', fetch);
  return fetch;
}

/** A search whose answer changes on each call, the last one repeating. */
function stubSearchSeq(...pages: Item[][]) {
  let i = 0;
  const fetch = vi.fn(async (_input: RequestInfo | URL) => {
    const items = pages[Math.min(i, pages.length - 1)]!;
    i++;
    return json(200, { items });
  });
  vi.stubGlobal('fetch', fetch);
  return fetch;
}

beforeEach(() => {
  window.history.replaceState(null, '', '/search');
  sessionStorage.clear();
});
afterEach(() => {
  act(() => cleanup());
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('Search', () => {
  it('says it is still searching while a source is slow, then shows what the source found', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const film: Item = { ref: 'aio:bladerunner', kind: 'movie', title: 'Blade Runner', year: 1982, source };
      let call = 0;
      const fetch = vi.fn(async (_input: RequestInfo | URL) => {
        call++;
        return call === 1 ? json(200, { items: [], incomplete: true }) : json(200, { items: [film] });
      });
      vi.stubGlobal('fetch', fetch);
      render(<Search query={new URLSearchParams('q=blade runner')} />);
      // Not "No results" while a source is still searching.
      await screen.findByText('Still searching…');
      expect(screen.queryByText(/No results/)).toBeNull();
      await act(async () => {
        await vi.advanceTimersByTimeAsync(3500);
      });
      await screen.findByRole('link', { name: /Blade Runner/ });
      expect(fetch).toHaveBeenCalledTimes(2);
      expect(screen.queryByText('Still searching…')).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it('gives up asking after a few tries and says nothing was found', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const fetch = vi.fn(async (_input: RequestInfo | URL) => json(200, { items: [], incomplete: true }));
      vi.stubGlobal('fetch', fetch);
      render(<Search query={new URLSearchParams('q=nothing')} />);
      await screen.findByText('Still searching…');
      for (let i = 0; i < 4; i++) {
        await act(async () => {
          await vi.advanceTimersByTimeAsync(3500);
        });
      }
      expect(fetch).toHaveBeenCalledTimes(4);
      await screen.findByText(/No results found/);
    } finally {
      vi.useRealTimers();
    }
  });

  it('leaves out channels the person has hidden', async () => {
    await givePrefs({ hidden_channels: ['src:c7'] });
    try {
      stubSearch([
        { ref: 'src:c101', kind: 'channel', title: 'Channel One', number: 101, source },
        { ref: 'src:c7', kind: 'channel', title: 'Bake TV', number: 7, source },
      ]);
      render(<Search query={new URLSearchParams('q=bake')} />);
      await screen.findByRole('link', { name: /^101 Channel One/ });
      expect(screen.queryByRole('link', { name: /Bake TV/ })).toBeNull();
      expect(screen.getByRole('heading', { name: /Live TV \(1\)/ })).toBeTruthy();
    } finally {
      forgetPrefs();
      localStorage.clear();
    }
  });

  it('shows live channels as cards with what is on now, playing them as the guide does', async () => {
    const now = Date.now();
    const fetch = stubSearch([
      {
        ref: 'src:c101',
        kind: 'channel',
        title: 'Channel One',
        number: 101,
        source,
        now: { start: iso(now - 15 * MINUTE), stop: iso(now + 45 * MINUTE), title: 'The Great Bake Off' },
      },
      { ref: 'src:c7', kind: 'channel', title: 'Bake TV', number: 7, source },
      { ref: 'src:m1', kind: 'movie', title: 'Bake Off: The Film', source },
    ]);
    render(<Search query={new URLSearchParams('q=bake')} />);

    const card = await screen.findByRole('link', { name: /^101 Channel One, The Great Bake Off, on now, play live/ });
    expect(String(fetch.mock.calls[0]![0])).toContain('/api/v1/search?q=bake');
    expect(screen.getByRole('heading', { name: /Live TV \(2\)/ })).toBeTruthy();
    expect(card.textContent).toContain('The Great Bake Off');
    const bar = card.querySelector('[role="progressbar"]')!;
    expect(bar.getAttribute('aria-valuenow')).toBe('25');
    // A channel with nothing on now has no program or bar.
    const other = screen.getByRole('link', { name: '7 Bake TV, play live' });
    expect(other.querySelector('[role="progressbar"]')).toBeNull();
    expect(screen.getByText('Bake Off: The Film')).toBeTruthy();

    fireEvent.click(card);
    expect(window.location.pathname + window.location.search).toBe('/play/src%3Ac101?start=0&from=guide');
    expect(channelOrder()).toEqual(['src:c101', 'src:c7']);
  });

  it('leaves out a program that has ended', async () => {
    const now = Date.now();
    stubSearch([
      {
        ref: 'src:c1',
        kind: 'channel',
        title: 'Channel One',
        number: 1,
        source,
        now: { start: iso(now - 60 * MINUTE), stop: iso(now - MINUTE), title: 'Over' },
      },
    ]);
    render(<Search query={new URLSearchParams('q=1&kinds=channel')} />);
    const card = await screen.findByRole('link', { name: '1 Channel One, play live' });
    expect(card.textContent).not.toContain('Over');
  });

  describe('Show more', () => {
    const film = (i: number): Item => ({ ref: `src:m${i}`, kind: 'movie', title: `Film ${i}`, source });
    const show = (i: number): Item => ({ ref: `src:s${i}`, kind: 'series', title: `Show ${i}`, source });

    it('has no Limit picker and always asks for 50', async () => {
      const fetch = stubSearch([film(1)]);
      render(<Search query={new URLSearchParams('q=film&limit=100')} />);
      await screen.findByText('Film 1');
      expect(screen.queryByText('Limit:')).toBeNull();
      expect(screen.queryByRole('combobox')).toBeNull();
      const url = new URL(String(fetch.mock.calls[0]![0]), 'http://x');
      expect(url.searchParams.get('limit')).toBe('50');
      // Fewer than 50 came back: nothing more to show.
      expect(screen.queryByRole('button', { name: /Show more/ })).toBeNull();
      expect(screen.getByRole('heading', { name: 'Movies (1)' })).toBeTruthy();
    });

    it('asks for one kind alone, up to 100, and shows those in its place', async () => {
      const first = [...Array.from({ length: 30 }, (_, i) => film(i)), ...Array.from({ length: 20 }, (_, i) => show(i))];
      const films = Array.from({ length: 70 }, (_, i) => film(i));
      const fetch = vi.fn(async (input: RequestInfo | URL) => {
        const url = new URL(String(input), 'http://x');
        return json(200, { items: url.searchParams.get('kinds') === 'movie' ? films : first });
      });
      vi.stubGlobal('fetch', fetch);
      render(<Search query={new URLSearchParams('q=film')} />);
      await screen.findByText('Film 29');
      expect(screen.getByRole('heading', { name: 'Movies (30+)' })).toBeTruthy();
      expect(screen.getByRole('heading', { name: 'Series (20+)' })).toBeTruthy();

      fireEvent.click(screen.getByRole('button', { name: 'Show more Movies' }));
      await screen.findByText('Film 69');
      const url = new URL(String(fetch.mock.calls[1]![0]), 'http://x');
      expect(url.searchParams.get('kinds')).toBe('movie');
      expect(url.searchParams.get('limit')).toBe('100');
      // All of them now, and fewer than 100: no "+" and no button for Movies.
      expect(screen.getByRole('heading', { name: 'Movies (70)' })).toBeTruthy();
      expect(screen.queryByRole('button', { name: 'Show more Movies' })).toBeNull();
      // Series keep their first results and their own button.
      expect(screen.getByText('Show 19')).toBeTruthy();
      expect(screen.getByRole('button', { name: 'Show more Series' })).toBeTruthy();
      expect(fetch).toHaveBeenCalledTimes(2);
    });
  });

  describe('following the clock', () => {
    const T0 = Date.UTC(2026, 10, 6, 10, 0);
    let visibility: DocumentVisibilityState = 'visible';

    beforeEach(() => {
      vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] });
      vi.setSystemTime(T0);
      visibility = 'visible';
      Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => visibility });
    });
    afterEach(() => {
      vi.useRealTimers();
      delete (document as { visibilityState?: unknown }).visibilityState;
    });

    /** Lets fetches answer and the page render them (timeouts stay real). */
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

    const channel = (title: string, start: number, stop: number): Item => ({
      ref: 'src:c1',
      kind: 'channel',
      title: 'Channel One',
      number: 1,
      source,
      now: { start: iso(start), stop: iso(stop), title },
    });

    it('refetches after the program on now ends and shows the next one', async () => {
      const fetch = stubSearchSeq(
        [channel('Old Show', T0 - 15 * MINUTE, T0 + MINUTE)],
        [channel('New Show', T0 + MINUTE, T0 + 60 * MINUTE)],
      );
      render(<Search query={new URLSearchParams('q=bake')} />);
      await settle();
      expect(screen.getByText('Old Show')).toBeTruthy();
      expect(fetch).toHaveBeenCalledTimes(1);

      await advance(MINUTE);
      expect(fetch).toHaveBeenCalledTimes(2);
      expect(screen.getByText('New Show')).toBeTruthy();
      expect(screen.queryByText('Old Show')).toBeNull();
    });

    it('does not refetch again while the server keeps returning the same ended program', async () => {
      const fetch = stubSearchSeq([channel('Ended', T0 - 15 * MINUTE, T0 + MINUTE)]);
      render(<Search query={new URLSearchParams('q=bake')} />);
      await settle();
      expect(fetch).toHaveBeenCalledTimes(1);

      await advance(MINUTE);
      expect(fetch).toHaveBeenCalledTimes(2);

      await advance(10 * MINUTE);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it('does not refetch when there is no live program', async () => {
      const fetch = stubSearch([{ ref: 'src:m1', kind: 'movie', title: 'A Movie', source }]);
      render(<Search query={new URLSearchParams('q=bake&kinds=movie')} />);
      await settle();
      expect(screen.getByText('A Movie')).toBeTruthy();
      expect(fetch).toHaveBeenCalledTimes(1);

      await advance(120 * MINUTE);
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it('waits until the tab is visible to refetch a stop that passed while hidden', async () => {
      const fetch = stubSearchSeq(
        [channel('Old Show', T0 - 15 * MINUTE, T0 + MINUTE)],
        [channel('New Show', T0 + MINUTE, T0 + 60 * MINUTE)],
      );
      render(<Search query={new URLSearchParams('q=bake')} />);
      await settle();
      expect(fetch).toHaveBeenCalledTimes(1);

      await setVisibility('hidden');
      act(() => {
        vi.advanceTimersByTime(10 * MINUTE);
      });
      await settle();
      expect(fetch).toHaveBeenCalledTimes(1);

      await setVisibility('visible');
      expect(fetch).toHaveBeenCalledTimes(2);
      expect(screen.getByText('New Show')).toBeTruthy();
    });
  });
});
