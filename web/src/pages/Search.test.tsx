import { act, cleanup, fireEvent, render, screen } from '@testing-library/preact';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Item } from '../api/types';
import { channelOrder, MINUTE } from '../lib/guide';
import { forgetPrefs } from '../lib/prefs';
import { json } from '../test/fakes';
import { givePrefs } from '../test/prefs';
import { PARTIAL_TEXT, Search, SEARCHING_TEXT } from './Search';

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
  it('waits 250 ms after the last physical or on-screen key and keeps a single history entry', () => {
    vi.useFakeTimers();
    try {
      const length = history.length;
      render(<Search query={new URLSearchParams()} />);
      fireEvent.input(screen.getByRole('searchbox'), { target: { value: 'ON' } });
      act(() => { vi.advanceTimersByTime(200); });
      fireEvent.click(screen.getByRole('button', { name: 'E' }));
      act(() => { vi.advanceTimersByTime(249); });
      expect(location.search).toBe('');
      act(() => { vi.advanceTimersByTime(1); });
      expect(location.search).toBe('?q=ONE');
      expect(history.length).toBe(length);
    } finally {
      vi.useRealTimers();
    }
  });

  it('removes the failed query and its retry when cleared', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => json(503, { error: { message: 'Busy' } })));
    const page = render(<Search query={new URLSearchParams('q=failed')} />);
    await screen.findByRole('alert');
    page.rerender(<Search query={new URLSearchParams()} />);
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('keeps the newer results when an earlier request finishes late', async () => {
    let finish!: (r: Response) => void;
    const first = new Promise<Response>((resolve) => { finish = resolve; });
    const movie = (title: string) => json(200, { items: [{ kind: 'movie', title, ref: title, source }] });
    vi.stubGlobal('fetch', vi.fn().mockReturnValueOnce(first).mockResolvedValueOnce(movie('Later')));
    const page = render(<Search query={new URLSearchParams('q=before')} />);
    await act(async () => { await Promise.resolve(); });
    page.rerender(<Search query={new URLSearchParams('q=after')} />);
    await screen.findByRole('link', { name: /Later/ });
    await act(async () => { finish(movie('Earlier')); await first; });
    expect(screen.getByRole('link', { name: /Later/ })).toBeTruthy();
    expect(screen.queryByRole('link', { name: /Earlier/ })).toBeNull();
  });

  it('says it is still searching while a source is slow, then shows what the source found', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const film: Item = { ref: 'aio:nightferry', kind: 'movie', title: 'Night Ferry', year: 2019, source };
      let call = 0;
      const fetch = vi.fn(async (_input: RequestInfo | URL) => {
        call++;
        return call === 1 ? json(200, { items: [], incomplete: true }) : json(200, { items: [film] });
      });
      vi.stubGlobal('fetch', fetch);
      render(<Search query={new URLSearchParams('q=night ferry')} />);
      // Not "No results" while a source is still searching.
      await screen.findByText(SEARCHING_TEXT);
      expect(screen.queryByText(/No results/)).toBeNull();
      await act(async () => {
        await vi.advanceTimersByTimeAsync(3500);
      });
      await screen.findByRole('link', { name: /Night Ferry/ });
      expect(fetch).toHaveBeenCalledTimes(2);
      expect(screen.queryByText(SEARCHING_TEXT)).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it('gives up asking after a few tries, says results may be missing, and offers to search again', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const fetch = vi.fn(async (_input: RequestInfo | URL) => json(200, { items: [], incomplete: true }));
      vi.stubGlobal('fetch', fetch);
      render(<Search query={new URLSearchParams('q=nothing')} />);
      await screen.findByText(SEARCHING_TEXT);
      expect(screen.queryByText(PARTIAL_TEXT)).toBeNull();
      for (let i = 0; i < 8; i++) {
        await act(async () => {
          await vi.advanceTimersByTimeAsync(3500);
        });
      }
      // The first answer and four more tries, each after the one before had answered.
      expect(fetch).toHaveBeenCalledTimes(5);
      await screen.findByText(/No results found/);
      // Not presented as all there is.
      expect(screen.getByText(PARTIAL_TEXT)).toBeTruthy();
      expect(screen.queryByText(SEARCHING_TEXT)).toBeNull();
      fireEvent.click(screen.getByRole('button', { name: 'Search again' }));
      await screen.findByText(SEARCHING_TEXT);
      expect(fetch).toHaveBeenCalledTimes(6);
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
    expect(Array.from(card.querySelectorAll('.card-title'), el => el.textContent)).toEqual(['101 Channel One', 'The Great Bake Off']);
    const bar = card.querySelector('[role="progressbar"]')!;
    expect(bar.getAttribute('aria-valuenow')).toBe('25');
    // A channel with nothing on now has no program or bar.
    const other = screen.getByRole('link', { name: '7 Bake TV, play live' });
    expect(other.querySelector('[role="progressbar"]')).toBeNull();
    expect(screen.getByText('Bake Off: The Film')).toBeTruthy();

    fireEvent.click(card);
    expect(window.location.pathname + window.location.search).toBe('/play/src%3Ac101?start=0&from=guide');
    expect(channelOrder()).toEqual(['src:c7', 'src:c101']);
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
        return json(200, url.searchParams.get('kinds') === 'movie' ? { items: films } : { items: first, more: ['movie', 'series'] });
      });
      vi.stubGlobal('fetch', fetch);
      render(<Search query={new URLSearchParams('q=film')} />);
      await screen.findByText('Film 29');
      expect(screen.getByRole('heading', { name: 'Movies (30+)' })).toBeTruthy();
      expect(screen.getByRole('heading', { name: 'Shows (20+)' })).toBeTruthy();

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
      expect(screen.getByRole('button', { name: 'Show more Shows' })).toBeTruthy();
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it('offers Show more only for the kinds the server says have more, not for a full page', async () => {
      // 50 in all, every film among them (searching "a" showed Movies (15+), and Show more found none).
      const first = [...Array.from({ length: 15 }, (_, i) => film(i)), ...Array.from({ length: 35 }, (_, i) => show(i))];
      vi.stubGlobal('fetch', vi.fn(async () => json(200, { items: first, more: ['series'] })));
      render(<Search query={new URLSearchParams('q=a')} />);
      await screen.findByText('Film 14');
      expect(screen.getByRole('heading', { name: 'Movies (15)' })).toBeTruthy();
      expect(screen.queryByRole('button', { name: 'Show more Movies' })).toBeNull();
      expect(screen.getByRole('heading', { name: 'Shows (35+)' })).toBeTruthy();
      expect(screen.getByRole('button', { name: 'Show more Shows' })).toBeTruthy();
    });

    it('keeps the "+" after Show more when the server says that kind has more still', async () => {
      const first = [film(0), ...Array.from({ length: 49 }, (_, i) => show(i))];
      const shows = Array.from({ length: 100 }, (_, i) => show(i));
      vi.stubGlobal(
        'fetch',
        vi.fn(async (input: RequestInfo | URL) => {
          const url = new URL(String(input), 'http://x');
          return json(200, url.searchParams.get('kinds') === 'series' ? { items: shows, more: ['series'] } : { items: first, more: ['series'] });
        }),
      );
      render(<Search query={new URLSearchParams('q=show')} />);
      await screen.findByText('Show 48');
      fireEvent.click(screen.getByRole('button', { name: 'Show more Shows' }));
      await screen.findByText('Show 99');
      expect(screen.getByRole('heading', { name: 'Shows (100+)' })).toBeTruthy();
      expect(screen.getByRole('heading', { name: 'Movies (1)' })).toBeTruthy();
    });
  });

  describe('a cold search (a source still searching)', () => {
    const film = (i: number): Item => ({ ref: `aio:m${i}`, kind: 'movie', title: `Man ${i}`, source });

    it('keeps the "+" and Show more on a short incomplete answer, and Show more asks again until complete', async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      try {
        // A cold "man": 7 films, the streaming catalog still searching; then 44 once warm.
        const short = Array.from({ length: 7 }, (_, i) => film(i));
        const full = Array.from({ length: 44 }, (_, i) => film(i));
        let movieCalls = 0;
        const fetch = vi.fn(async (input: RequestInfo | URL) => {
          const url = new URL(String(input), 'http://x');
          if (url.searchParams.get('kinds') === 'movie') {
            movieCalls++;
            return json(200, movieCalls === 1 ? { items: short, incomplete: true, more: ['movie'] } : { items: full });
          }
          return json(200, { items: short, incomplete: true, more: ['movie', 'series'] });
        });
        vi.stubGlobal('fetch', fetch);
        render(<Search query={new URLSearchParams('q=man')} />);
        await screen.findByText('Man 6');
        expect(screen.getByRole('heading', { name: 'Movies (7+)' })).toBeTruthy();
        expect(screen.getByText(SEARCHING_TEXT)).toBeTruthy();

        fireEvent.click(screen.getByRole('button', { name: 'Show more Movies' }));
        await screen.findByText('Loading more Movies…');
        // Its answer is incomplete too: it is asked again a few seconds later.
        for (let i = 0; i < 2; i++) {
          await act(async () => {
            await vi.advanceTimersByTimeAsync(3500);
          });
        }
        await screen.findByText('Man 43');
        expect(screen.getByRole('heading', { name: 'Movies (44)' })).toBeTruthy();
        expect(movieCalls).toBe(2);
      } finally {
        vi.useRealTimers();
      }
    });
  });

  describe('a cold search, Show more incomplete', () => {
    const film = (i: number): Item => ({ ref: `aio:m${i}`, kind: 'movie', title: `Man ${i}`, source });
    const show = (i: number): Item => ({ ref: `aio:s${i}`, kind: 'series', title: `Show ${i}`, source });

    it('keeps the first page\'s results when Show more answers incomplete with fewer', async () => {
      const first = Array.from({ length: 10 }, (_, i) => film(i));
      vi.stubGlobal(
        'fetch',
        vi.fn(async (input: RequestInfo | URL) => {
          const url = new URL(String(input), 'http://x');
          return json(
            200,
            url.searchParams.get('kinds') === 'movie'
              ? { items: [film(0), film(20)], incomplete: true, more: ['movie'] }
              : { items: first, more: ['movie'] },
          );
        }),
      );
      render(<Search query={new URLSearchParams('q=heist')} />);
      await screen.findByText('Man 9');
      fireEvent.click(screen.getByRole('button', { name: 'Show more Movies' }));
      await screen.findByText('Man 20');
      expect(screen.getByText('Man 9')).toBeTruthy();
      expect(screen.getByRole('heading', { name: 'Movies (11+)' })).toBeTruthy();
    });

    it('offers Show more for a kind with nothing found yet while a source is still searching', async () => {
      vi.stubGlobal('fetch', vi.fn(async () => json(200, { items: [show(1)], incomplete: true, more: ['movie', 'series'] })));
      render(<Search query={new URLSearchParams('q=vault')} />);
      await screen.findByText('Show 1');
      expect(screen.getByRole('heading', { name: 'Movies (0+)' })).toBeTruthy();
      expect(screen.getByRole('button', { name: 'Show more Movies' })).toBeTruthy();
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
