import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { SportsGame, SportsView } from '../api/types';
import { forgetPrefs, prefs } from '../lib/prefs';
import { json, routedFetch } from '../test/fakes';
import { givePrefs } from '../test/prefs';
import { HOLD_MS, SportsPage } from './Sports';

const source = { id: 'src', name: 'Tuner', kind: 'm3u' };
const t = Date.now();
const iso = (ms: number) => new Date(t + ms).toISOString();
const ch = (n: number, title: string, live = true) => ({
  channel: { ref: `src:c${n}`, kind: 'channel' as const, title, number: n, source },
  title: 'NFL Football',
  start: iso(-3600e3),
  stop: iso(3600e3),
  live,
});

const live: SportsGame = {
  id: 'g1',
  sport: 'football',
  league: 'Pro Football',
  start: iso(-3600e3),
  stop: iso(3600e3),
  state: 'live',
  scored: true,
  event: 'nfl/77',
  detail: '4:12 - 3rd',
  home_known: true,
  teams: [
    { name: 'Harbor City Gulls', abbr: 'HCG', score: '24', followed: true },
    { name: 'Ridgeback Foxes', abbr: 'RBF', score: '17' },
  ],
  followed: true,
  channels: [ch(12, 'Sports One HD'), ch(48, 'Metro East')],
};
const guideOnly: SportsGame = {
  id: 'g2',
  sport: 'soccer',
  league: 'Soccer',
  start: iso(-1800e3),
  stop: iso(5400e3),
  state: 'live',
  teams: [
    { name: 'Northgate Owls', abbr: 'NO' },
    { name: 'Mesa Rattlers', abbr: 'MR' },
  ],
  channels: [ch(22, 'Pitchside 2')],
};
const later: SportsGame = {
  id: 'g3',
  sport: 'basketball',
  league: 'Pro Basketball',
  start: iso(3 * 3600e3),
  stop: iso(6 * 3600e3),
  state: 'pre',
  teams: [
    { name: 'Lakeshore Comets', abbr: 'LKC' },
    { name: 'Summit Elks', abbr: 'SME' },
  ],
  channels: [ch(31, 'Hoops Central', false)],
};

function setup(view: Partial<SportsView> = {}) {
  const patch = vi.fn();
  const f = routedFetch({
    'GET /api/v1/sports': () => json(200, { scores_source: 'espn', sports: ['football', 'basketball', 'soccer'], games: [live, guideOnly, later], ...view }),
    'GET /api/v1/sports/stats': () => json(200, { event: 'nfl/77', stats: [{ label: 'Total yards', away: '312', home: '268', away_share: 0.538 }] }),
    'GET /api/v1/sports/teams': () => json(200, { teams: [{ name: 'Harbor City Gulls', abbr: 'HCG', sport: 'football', followed: true }, { name: 'Summit Elks', abbr: 'SME', sport: 'basketball' }] }),
    'GET /api/v1/dvr': () => json(200, { enabled: false }),
    'PATCH /api/v1/me/preferences': (c) => {
      patch(c.body);
      return json(200, { ...prefs(), ...(c.body as object) });
    },
  });
  render(<SportsPage client={f.client} />);
  return { f, patch };
}

afterEach(() => {
  cleanup();
  forgetPrefs();
  localStorage.clear();
});

describe('Sports', () => {
  it('lists live games with scores, the channels showing them, and later games', async () => {
    await givePrefs();
    setup();
    expect(await screen.findByRole('heading', { name: 'Live now · 2 games on your channels' })).toBeTruthy();
    const card = screen.getByRole('button', { name: /^Harbor City Gulls at Ridgeback Foxes/ }).closest('li')!;
    expect(within(card).getByText('24')).toBeTruthy();
    expect(within(card).getByText('4:12 · 3rd')).toBeTruthy();
    expect(within(card).getByRole('button', { name: 'Watch on 12 Sports One HD' })).toBeTruthy();
    // A guide-only game shows no score, and says so with a source on.
    const owls = screen.getByRole('button', { name: /^Northgate Owls versus Mesa Rattlers/ }).closest('li')!;
    expect(within(owls).getByText(/from the guide/)).toBeTruthy();
    expect(within(owls).getByText(/No score: no data source covers this league/)).toBeTruthy();
    expect(screen.getByRole('heading', { name: 'Later today' })).toBeTruthy();
    // The first live game is in the panel, with its stats and channels.
    const panel = screen.getByRole('complementary', { name: 'The game' });
    await waitFor(() => expect(within(panel).getByText('Total yards')).toBeTruthy());
    expect(within(panel).getByRole('button', { name: /Sports One HD/ })).toBeTruthy();
  });

  it('filters by chip', async () => {
    await givePrefs();
    setup();
    await screen.findByRole('heading', { name: /^Live now/ });
    fireEvent.click(screen.getByRole('button', { name: '★ My teams' }));
    expect(screen.getByRole('heading', { name: 'Your teams' })).toBeTruthy();
    expect(screen.queryByRole('button', { name: /^Northgate Owls/ })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Basketball' }));
    expect(screen.getByRole('heading', { name: 'Coming up' })).toBeTruthy();
  });

  it('hides scores for the person, a held card revealing its own', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      await givePrefs({ sports_hide_scores: true });
      setup();
      const card = (await screen.findByRole('button', { name: /^Harbor City Gulls at/ })).closest('li')!;
      expect(within(card).queryByText('24')).toBeNull();
      const panel = screen.getByRole('complementary', { name: 'The game' });
      expect(within(panel).queryByText('Total yards')).toBeNull();
      fireEvent.pointerDown(card.firstElementChild!);
      await act(async () => {
        await vi.advanceTimersByTimeAsync(HOLD_MS + 10);
      });
      expect(within(card).getByText('24')).toBeTruthy();
    } finally {
      vi.useRealTimers();
    }
  });

  it('saves Hide scores and followed teams as preferences', async () => {
    await givePrefs();
    const { patch } = setup();
    await screen.findByRole('heading', { name: /^Live now/ });
    fireEvent.click(screen.getAllByRole('switch', { name: 'Hide scores' })[0]!);
    await waitFor(() => expect(patch).toHaveBeenCalledWith({ sports_hide_scores: true }));
    fireEvent.click(screen.getByRole('button', { name: 'All teams…' }));
    const elks = await screen.findByRole('button', { name: /Summit Elks/, pressed: false });
    fireEvent.click(elks);
    await waitFor(() => expect(patch).toHaveBeenLastCalledWith({ sports_teams: [{ name: 'Summit Elks', abbr: 'SME', sport: 'basketball' }] }));
  });

  it('keeps the teams sheet open while Backspace edits its search', async () => {
    await givePrefs();
    setup();
    await screen.findByRole('heading', { name: /^Live now/ });
    fireEvent.click(screen.getByRole('button', { name: 'All teams…' }));
    const find = (await screen.findByRole('searchbox', { name: 'Find a team' })) as HTMLInputElement;
    fireEvent.input(find, { target: { value: 'Elks' } });
    for (const key of ['Backspace', 'ArrowLeft', 'ArrowRight']) {
      expect(fireEvent.keyDown(find, { key })).toBe(true);
    }
    expect(screen.getByRole('heading', { name: 'Follow teams' })).toBeTruthy();
    fireEvent.keyDown(find, { key: 'Escape' });
    await waitFor(() => expect(screen.queryByRole('heading', { name: 'Follow teams' })).toBeNull());
  });

  it('shows games from the guide alone when scores are off', async () => {
    await givePrefs();
    setup({ scores_source: '', games: [{ ...guideOnly }] });
    const owls = (await screen.findByRole('button', { name: /^Northgate Owls/ })).closest('li')!;
    expect(within(owls).queryByText(/No score/)).toBeNull();
    expect(screen.getByText('Channels matched from your guide')).toBeTruthy();
  });
});
