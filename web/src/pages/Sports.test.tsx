import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { SportsGame, SportsView } from '../api/types';
import * as passage from '../lib/passage';
import { channelOrder, setChannelOrder } from '../lib/guide';
import { forgetPrefs, prefs } from '../lib/prefs';
import { forgetLogos } from '../lib/sportsLogos';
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

const final: SportsGame = {
  id: 'g9',
  sport: 'hockey',
  league: 'Pro Hockey',
  start: iso(-5 * 3600e3),
  stop: iso(-2 * 3600e3),
  state: 'post',
  scored: true,
  detail: 'Final/OT',
  home_known: true,
  teams: [
    { name: 'Glacier Bay Wolves', abbr: 'GBW', score: '3', winner: true, logo: '/api/v1/sports/logos/nhl/gbw.png' },
    { name: 'Pine Ridge Lynx', abbr: 'PRL', score: '2', logo: '/api/v1/sports/logos/nhl/prl.png' },
  ],
  channels: [{ ...ch(40, 'Ice Network', false), title: 'NHL Hockey', start: iso(-5 * 3600e3), stop: iso(-2 * 3600e3), catchup: true }],
};

const PNG = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
const logos = vi.fn((c: { url: string }) =>
  c.url.includes('/gbw.png')
    ? new Response(PNG, { status: 200, headers: { 'Content-Type': 'image/png' } })
    : new Response(PNG, { status: 404, headers: { 'Content-Type': 'image/png', 'X-Reeltinee-Placeholder': '1' } }),
);

function setup(view: Partial<SportsView> = {}) {
  const patch = vi.fn();
  const f = routedFetch({
    'GET /api/v1/sports/logos/*': logos,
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
  forgetLogos();
  logos.mockClear();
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
    expect(card.querySelector('.card .card-title')?.textContent).toContain('Harbor City Gulls');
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

  it('removes hidden channels from the game card and its panel', async () => {
    await givePrefs({ hidden_channels: ['src:c12'] });
    setup();
    await screen.findByRole('button', { name: 'Watch on 48 Metro East' });
    expect(screen.queryByText(/Sports One HD/)).toBeNull();
    expect(screen.queryByRole('button', { name: /Sports One HD/ })).toBeNull();
  });

  it('does not reuse an unrelated lineup for a game', async () => {
    await givePrefs();
    setChannelOrder(['src:c12', 'unrelated']);
    setup();
    fireEvent.click(await screen.findByRole('button', { name: 'Watch on 12 Sports One HD' }));
    expect(channelOrder()).toEqual(['src:c12']);
    setChannelOrder([]);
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

  it('restores the selected final and its replay panel alongside live games', async () => {
    await givePrefs();
    const origin = vi.spyOn(passage, 'returnOrigin').mockReturnValue({
      parent: '/sports', href: '', returnKey: 'game/' + final.id, scope: 'live', scroll: 0, index: 0, pictures: [],
    });
    try {
      setup({ finals: [final] });
      const card = await screen.findByRole('button', { name: /^Glacier Bay Wolves/ });
      expect(card.getAttribute('aria-pressed')).toBe('true');
      const panel = screen.getByRole('complementary', { name: 'The game' });
      expect(within(panel).getByRole('button', { name: /Ice Network/ })).toBeTruthy();
    } finally { origin.mockRestore(); }
  });

  it('asks for the finals and lists them, most recent first, under Finals', async () => {
    await givePrefs();
    const { f } = setup({ finals: [final] });
    const row = await screen.findByRole('list', { name: 'Finals' });
    expect(screen.getByRole('heading', { name: 'Finals' })).toBeTruthy();
    expect(f.calls.some((c) => c.url.startsWith('/api/v1/sports?') && c.url.includes('finals=1'))).toBe(true);
    const card = within(row).getByRole('button', { name: /^Glacier Bay Wolves at Pine Ridge Lynx, Final\/OT/ });
    expect(within(card).getByText('3')).toBeTruthy();
    expect(within(card).getByText('Watch from the start on Ice Network')).toBeTruthy();
    // Chosen, the panel plays it from the start, from the channel's archive.
    fireEvent.click(card);
    const panel = screen.getByRole('complementary', { name: 'The game' });
    expect(within(panel).getByRole('heading', { name: 'Watch from the start' })).toBeTruthy();
    fireEvent.click(within(panel).getByRole('button', { name: /Ice Network/ }));
    const u = new URL(window.location.href);
    expect(u.pathname).toBe('/play/src%3Ac40');
    expect(u.searchParams.get('catchup')).toBe(final.start);
    expect(u.searchParams.get('stop')).toBe(final.stop);
    // A filter that leaves the sport out leaves its finals out too.
    fireEvent.click(screen.getByRole('button', { name: 'Basketball' }));
    expect(screen.queryByRole('heading', { name: 'Finals' })).toBeNull();
  });

  it('keeps the finals spoiler-free while scores are hidden', async () => {
    await givePrefs({ sports_hide_scores: true });
    setup({ finals: [final] });
    const row = await screen.findByRole('list', { name: 'Finals' });
    const card = within(row).getByRole('button', { name: /^Glacier Bay Wolves at Pine Ridge Lynx, Ended,/ });
    expect(within(card).queryByText('3')).toBeNull();
    expect(within(card).queryByText(/Final/)).toBeNull();
  });

  it('draws a team logo the server has, and the initials where it sends its placeholder', async () => {
    const created = vi.fn(() => 'blob:logo-gbw');
    const was = URL.createObjectURL;
    URL.createObjectURL = created as unknown as typeof URL.createObjectURL;
    try {
      await givePrefs();
      setup({ games: [], finals: [final] });
      const row = await screen.findByRole('list', { name: 'Finals' });
      const card = within(row).getByRole('button', { name: /^Glacier Bay Wolves/ });
      await waitFor(() => expect(card.querySelector('img[src="blob:logo-gbw"]')).toBeTruthy());
      // The placeholder's team keeps its letters.
      expect(within(card).getByText('PRL')).toBeTruthy();
      expect(within(card).queryByText('GBW')).toBeNull();
      // Each address is fetched once, at a size the server scales to.
      const asked = logos.mock.calls.map(([c]) => c.url);
      expect(asked.every((u) => /\?size=(64|128|256)$/.test(u))).toBe(true);
      expect(new Set(asked).size).toBe(asked.length);
    } finally {
      URL.createObjectURL = was;
    }
  });
});
