import { describe, expect, it } from 'vitest';
import type { SportsGame } from '../api/types';
import { badgeColor, channelsLine, endedLabel, filterGames, finalsFor, replayable, isFollowed, readFollowedTeams, showsScore, splitGames, startLabel, statusLabel, toggleFollow } from './sports';

const source = { id: 'src', name: 'Tuner', kind: 'm3u' };
function game(over: Partial<SportsGame> = {}): SportsGame {
  return {
    id: 'g1',
    sport: 'football',
    league: 'NFL',
    start: '2026-12-13T18:00:00Z',
    stop: '2026-12-13T21:00:00Z',
    state: 'live',
    teams: [
      { name: 'Harbor City Gulls', abbr: 'HCG' },
      { name: 'Ridgeback Foxes', abbr: 'RBF' },
    ],
    channels: [
      { channel: { ref: 'src:12', kind: 'channel', title: 'Sports One HD', number: 12, source }, title: 'NFL', start: '', stop: '' },
      { channel: { ref: 'src:48', kind: 'channel', title: 'Metro East', number: 48, source }, title: 'NFL', start: '', stop: '' },
      { channel: { ref: 'src:49', kind: 'channel', title: 'Metro West', number: 49, source }, title: 'NFL', start: '', stop: '' },
    ],
    ...over,
  };
}

describe('sports', () => {
  it('reads followed teams, leaving out what is unreadable', () => {
    expect(readFollowedTeams([{ name: 'Gulls', color: '#1F6F8B', sport: 'football' }, { name: '' }, 3, { name: 'Elks', sport: 'curling', color: 'red' }])).toEqual([
      { name: 'Gulls', color: '#1f6f8b', sport: 'football' },
      { name: 'Elks' },
    ]);
    expect(readFollowedTeams(undefined)).toEqual([]);
  });

  it('follows and unfollows by folded name', () => {
    const one = toggleFollow([], { name: 'Atlético Madrid', abbr: 'ATM' });
    expect(isFollowed(one, 'atletico  madrid')).toBe(true);
    expect(toggleFollow(one, { name: 'ATLETICO MADRID' })).toEqual([]);
  });

  it('colors a badge steadily from the name without a team color', () => {
    expect(badgeColor({ name: 'Gulls', color: '#123456' })).toBe('#123456');
    expect(badgeColor({ name: 'Gulls' })).toBe(badgeColor({ name: 'gulls' }));
    expect(badgeColor({ name: 'Gulls' })).toMatch(/^hsl\(/);
  });

  it('filters and splits games', () => {
    const gs = [game(), game({ id: 'g2', state: 'pre', sport: 'basketball', followed: true })];
    expect(filterGames(gs, 'live').map((g) => g.id)).toEqual(['g1']);
    expect(filterGames(gs, 'mine').map((g) => g.id)).toEqual(['g2']);
    expect(filterGames(gs, 'basketball').map((g) => g.id)).toEqual(['g2']);
    expect(splitGames(gs)).toEqual({ live: [gs[0]], later: [gs[1]] });
  });

  it('labels start times today, tomorrow and later', () => {
    const now = new Date(2026, 11, 13, 9, 0).getTime();
    expect(startLabel(new Date(2026, 11, 13, 21, 0).toISOString(), now)).toMatch(/^(21:00|9:00\s?PM)$/);
    expect(startLabel(new Date(2026, 11, 14, 13, 0).toISOString(), now)).toMatch(/^Tomorrow /);
    expect(startLabel(new Date(2026, 11, 16, 13, 0).toISOString(), now)).toMatch(/^Wed /);
  });

  it('hides what gives the result away', () => {
    expect(statusLabel(game({ state: 'post', detail: 'Final/OT', scored: true }), true)).toBe('Ended');
    expect(statusLabel(game({ state: 'post', detail: 'Final/OT', scored: true }), false)).toBe('Final/OT');
    expect(statusLabel(game({ scored: true, detail: '4:12 - 3rd' }), true)).toBe('4:12 · 3rd');
    expect(statusLabel(game(), false)).toMatch(/^Started .* · from the guide$/);
    const g = game({ scored: true });
    expect(showsScore(g, true, new Set())).toBe(false);
    expect(showsScore(g, true, new Set(['g1']))).toBe(true);
    expect(showsScore(game(), false, new Set())).toBe(false);
  });

  it('names the first channels', () => {
    expect(channelsLine(game())).toBe('On 12 Sports One HD · 48 Metro East · 1 more');
    expect(channelsLine(game({ channels: [] }))).toBe('Not on your channels');
  });

  it('says when a game that is over started', () => {
    const now = new Date(2026, 11, 11, 20, 0).getTime();
    expect(endedLabel(new Date(2026, 11, 11, 13, 0).toISOString(), now)).toMatch(/^1:00\sPM$|^13:00$/);
    expect(endedLabel(new Date(2026, 11, 10, 19, 30).toISOString(), now)).toMatch(/^Yesterday /);
    expect(endedLabel(new Date(2026, 11, 8, 19, 30).toISOString(), now)).toMatch(/^Tue /);
  });

  it('keeps the finals a filter keeps, all of them under Live now', () => {
    const a = { id: 'a', sport: 'hockey', followed: true, channels: [] } as unknown as SportsGame;
    const b = { id: 'b', sport: 'football', channels: [] } as unknown as SportsGame;
    expect(finalsFor(undefined, 'live')).toEqual([]);
    expect(finalsFor([a, b], 'live').map((g) => g.id)).toEqual(['a', 'b']);
    expect(finalsFor([a, b], 'mine').map((g) => g.id)).toEqual(['a']);
    expect(finalsFor([a, b], 'football').map((g) => g.id)).toEqual(['b']);
  });

  it('replays a game that is over only on channels whose archive has it', () => {
    const g = { channels: [{ catchup: true, channel: { ref: 'x' } }, { channel: { ref: 'y' } }] } as unknown as SportsGame;
    expect(replayable(g).map((c) => c.channel.ref)).toEqual(['x']);
  });
});
