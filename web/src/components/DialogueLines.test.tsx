import { act, cleanup, render, screen, within } from '@testing-library/preact';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { DialogueHit, ServerInfo } from '../api/types';
import { SessionContext } from '../lib/session';
import { Search } from '../pages/Search';
import { json } from '../test/fakes';
import { dialogueQuery, highlight, hitTitle } from './DialogueLines';

const source = { id: 'jf', name: 'Library', kind: 'jellyfin' };
const film: DialogueHit = {
  item: { ref: 'jf:up', kind: 'movie', title: 'Up', image: '/api/v1/images/up', source },
  start_ms: 1056000,
  end_ms: 1058000,
  line: "That's what she said, in a way.",
  before: 'Adventure is out there!',
  phrase: true,
};
const episode: DialogueHit = {
  item: { ref: 'jf:ep3', kind: 'episode', title: 'Magic Xylophone', series_title: 'Bluey', season: 1, number: 3, source },
  start_ms: 2000,
  end_ms: 3500,
  line: 'Is that what she said?',
  phrase: false,
};

function server(caps: string[]): ServerInfo {
  return { name: 'Reeltinee', version: 'test', api_version: '1', sign_in: ['password'], capabilities: caps };
}

function renderSearch(q: string, caps: string[]) {
  return render(
    <SessionContext.Provider value={{ server: server(caps), me: null, setMe: () => {}, signOut: async () => {} }}>
      <Search query={new URLSearchParams({ q })} />
    </SessionContext.Provider>,
  );
}

function stub(hits: DialogueHit[]) {
  const fetch = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    return url.includes('/search/dialogue') ? json(200, { hits }) : json(200, { items: [] });
  });
  vi.stubGlobal('fetch', fetch);
  return fetch;
}

const asked = (fetch: ReturnType<typeof stub>) => fetch.mock.calls.map((c) => String(c[0])).filter((u) => u.includes('/search/dialogue'));

beforeEach(() => {
  window.history.replaceState(null, '', '/search');
  sessionStorage.clear();
});
afterEach(() => {
  act(() => cleanup());
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('DialogueLines', () => {
  it('lists lines under the titles with the time, the words marked, and Play from here 3 s before', async () => {
    const fetch = stub([film, episode]);
    renderSearch("that's what she said", ['dialogue_search']);
    const section = await screen.findByRole('region', { name: 'Lines' });
    expect(within(section).getByRole('heading', { name: 'Lines (2)' })).toBeTruthy();
    const items = within(section).getAllByRole('listitem');
    expect(items[0]!.textContent).toContain('Up');
    expect(items[0]!.textContent).toContain('Adventure is out there!');
    expect(items[0]!.textContent).toContain('at 17:36');
    const play = within(items[0]!).getByRole('link', { name: 'Play Up from 17:36' });
    expect(play.getAttribute('href')).toBe('/play/' + encodeURIComponent('jf:up') + '?start=1053000');
    const marked = [...items[0]!.querySelectorAll('mark')].map((m) => m.textContent);
    expect(marked).toEqual(['That', 's', 'what', 'she', 'said']);
    // An episode: its series, season and number; a line near the start plays from 0.
    expect(items[1]!.textContent).toContain('Bluey · S1 · E3');
    expect(items[1]!.textContent).toContain('Magic Xylophone');
    expect(within(items[1]!).getByRole('link', { name: 'Play Bluey · S1 · E3 from 0:02' }).getAttribute('href')).toBe(
      '/play/' + encodeURIComponent('jf:ep3') + '?start=0',
    );
    expect(screen.getByRole('link', { name: 'Lines (2)' }).getAttribute('href')).toBe('#lines-results');
    // Lines found mean results were found.
    expect(screen.queryByText(/No results/)).toBeNull();
    expect(asked(fetch)).toHaveLength(1);
    expect(asked(fetch)[0]).toContain('q=that%27s+what+she+said');
  });

  it('is not asked without the capability, or for a query too short', async () => {
    let fetch = stub([film]);
    renderSearch("that's what she said", []);
    await screen.findByText(/No results/);
    expect(asked(fetch)).toHaveLength(0);
    expect(screen.queryByRole('region', { name: 'Lines' })).toBeNull();
    act(() => cleanup());

    fetch = stub([film]);
    renderSearch('a1', ['dialogue_search']);
    await screen.findByText(/No results/);
    expect(asked(fetch)).toHaveLength(0);
  });

  it('shows nothing when the server refuses', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL) =>
        String(input).includes('/search/dialogue')
          ? json(404, { error: { code: 'dialogue_search_off', message: 'off' } })
          : json(200, { items: [] }),
      ),
    );
    renderSearch('squirrel', ['dialogue_search']);
    await screen.findByText(/No results/);
    expect(screen.queryByRole('region', { name: 'Lines' })).toBeNull();
  });
});

describe('dialogue helpers', () => {
  it('marks whole words in any case', () => {
    expect(highlight('Squirrel? SQUIRRELS! squirrel.', 'squirrel')).toEqual([
      { text: 'Squirrel', hit: true },
      { text: '? SQUIRRELS! ', hit: false },
      { text: 'squirrel', hit: true },
      { text: '.', hit: false },
    ]);
    expect(highlight('a+b (c)', 'a+b')).toEqual([
      { text: 'a', hit: true },
      { text: '+', hit: false },
      { text: 'b', hit: true },
      { text: ' (c)', hit: false },
    ]);
    expect(highlight('Nothing here', '...')).toEqual([{ text: 'Nothing here', hit: false }]);
  });

  it('asks only for 3 characters, 2 of them letters', () => {
    expect(dialogueQuery('hey')).toBe(true);
    expect(dialogueQuery('ok')).toBe(false);
    expect(dialogueQuery('a1 ')).toBe(false);
    expect(dialogueQuery('12345')).toBe(false);
    expect(dialogueQuery('Señor')).toBe(true);
  });

  it('names an episode by its series and place', () => {
    expect(hitTitle(film)).toBe('Up');
    expect(hitTitle(episode)).toBe('Bluey · S1 · E3');
  });
});
