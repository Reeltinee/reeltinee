import { afterEach, describe, expect, it } from 'vitest';
import type { Home, HomeItem, Item, NowNext, Programme } from '../api/types';
import {
  airing,
  favoriteChannels,
  heroSlides,
  homeOnNowRefs,
  liveCandidates,
  MAX_SLIDES,
  onNowCards,
  onNowRefs,
  progressOf,
  RECENT_MAX,
  recentChannels,
  refreshIn,
  rememberChannel,
  slideLabel,
} from './home';

const source = { id: 'src', name: 'S', kind: 'fake' };
const T = Date.parse('2026-11-16T20:00:00Z');
const at = (min: number) => new Date(T + min * 60_000).toISOString();
const prog = (title: string, from: number, to: number): Programme => ({ title, start: at(from), stop: at(to) });
const chan = (ref: string, title = ref): Item => ({ ref, kind: 'channel', title, source });
const nowNext = (ref: string, now: Programme | null, next: Programme | null = null): NowNext => ({ channel: chan(ref), now, next });

afterEach(() => localStorage.clear());

describe('recent channels', () => {
  it('keeps the newest first, once each, at most RECENT_MAX', () => {
    expect(recentChannels()).toEqual([]);
    rememberChannel('a');
    rememberChannel('b');
    rememberChannel('a');
    expect(recentChannels()).toEqual(['a', 'b']);
    for (let i = 0; i < RECENT_MAX + 3; i++) rememberChannel('c' + i);
    expect(recentChannels()).toHaveLength(RECENT_MAX);
    expect(recentChannels()[0]).toBe('c' + (RECENT_MAX + 2));
  });

  it('reads nothing from a broken entry', () => {
    localStorage.setItem('reeltinee.recentChannels', '{nope');
    expect(recentChannels()).toEqual([]);
    localStorage.setItem('reeltinee.recentChannels', JSON.stringify(['a', 3, '', 'b']));
    expect(recentChannels()).toEqual(['a', 'b']);
  });
});

describe('on now', () => {
  const home: Home = {
    rows: [
      { id: 'favorites', title: 'Favorites', items: [chan('f1') as HomeItem, { ref: 'm1', kind: 'movie', title: 'Film', source }, chan('f2') as HomeItem] },
    ],
  };

  it('finds the favorite channels in the home rows', () => {
    expect(favoriteChannels(home).map((c) => c.ref)).toEqual(['f1', 'f2']);
    expect(favoriteChannels(undefined)).toEqual([]);
  });

  it('shows the favorite channels, else the recent ones, less the hidden', () => {
    expect(onNowRefs(favoriteChannels(home), ['r1'], [])).toEqual(['f1', 'f2']);
    expect(onNowRefs(favoriteChannels(home), ['r1'], ['f1'])).toEqual(['f2']);
    expect(onNowRefs([], ['r1', 'r2', 'r3'], ['r2'])).toEqual(['r1', 'r3']);
    // Every favorite hidden: the recent channels instead.
    expect(onNowRefs([chan('f1')], ['r1'], ['f1'])).toEqual(['r1']);
    expect(onNowRefs([], ['a', 'b', 'c'], [], 2)).toEqual(['a', 'b']);
  });

  it("makes a card of each channel that answered, with what's on now", () => {
    const nn = new Map([
      ['a', nowNext('a', prog('News', -30, 30))],
      ['c', nowNext('c', prog('Over', -90, -10))],
    ]);
    const cards = onNowCards(['a', 'b', 'c'], nn, T);
    expect(cards.map((c) => [c.channel.ref, c.now?.title])).toEqual([
      ['a', 'News'],
      ['c', undefined],
    ]);
  });

  it('measures progress and what is airing', () => {
    expect(progressOf(prog('x', -30, 30), T)).toBe(50);
    expect(progressOf(prog('x', 10, 30), T)).toBe(0);
    expect(progressOf(prog('x', -60, -30), T)).toBe(100);
    expect(airing(prog('x', -30, 30), T)?.title).toBe('x');
    expect(airing(prog('x', 0, 30), T)?.title).toBe('x');
    expect(airing(prog('x', -30, 0), T)).toBeUndefined();
    expect(airing({ title: 'x', start: 'soon', stop: 'later' }, T)).toBeUndefined();
    expect(airing(null, T)).toBeUndefined();
  });
});

describe('the server rows', () => {
  const rows = (onNow: string[], recent: string[] = []): Home => ({
    rows: [
      { id: 'favorites', title: 'Favorites', items: [chan('f1') as HomeItem] },
      { id: 'on_now', title: 'On now', items: onNow.map((r) => chan(r) as HomeItem) },
      { id: 'recent_channels', title: 'Recently watched', items: recent.map((r) => chan(r) as HomeItem) },
    ],
  });

  it("On now is the server's row when it has one, less hidden channels", () => {
    expect(homeOnNowRefs(rows(['p1', 'p2', 'p3']), ['r1'], ['p2'])).toEqual(['p1', 'p3']);
    // An empty or all-hidden row falls back to the favorites.
    expect(homeOnNowRefs(rows([]), ['r1'], [])).toEqual(['f1']);
    expect(homeOnNowRefs(rows(['p1']), ['r1'], ['p1'])).toEqual(['f1']);
    // An older server sends no such row.
    expect(homeOnNowRefs({ rows: [] }, ['r1'], [])).toEqual(['r1']);
  });

  it('live candidates are this browser\'s, then recent_channels, then on_now', () => {
    expect(liveCandidates(rows(['p1', 'a'], ['s1', 'a']), ['a', 'b'], ['b'])).toEqual(['a', 's1', 'p1']);
    expect(liveCandidates(undefined, ['a'], [])).toEqual(['a']);
  });
});

describe('the hero slides', () => {
  const film = (ref: string, title = ref): HomeItem => ({ ref, kind: 'movie', title, source });
  const home: Home = {
    rows: [
      { id: 'continue_watching', title: 'Continue watching', items: [film('m1'), film('m2'), film('m3')] },
      { id: 'recently_added', title: 'Recently added', items: [film('m1'), film('m4')] },
    ],
  };
  const pick = { item: film('m1'), resuming: true };

  it('leads with the first candidate on now, then the pick and two more titles', () => {
    const nn = new Map([
      ['a', nowNext('a', null, prog('Later', 30, 60))],
      ['b', nowNext('b', prog('Football', -45, 150))],
      ['c', nowNext('c', prog('News', -5, 25))],
    ]);
    const s = heroSlides(['a', 'b', 'c'], nn, T, home, pick);
    expect(s).toHaveLength(MAX_SLIDES);
    expect(s[0]).toMatchObject({ kind: 'live', channel: { ref: 'b' }, programme: { title: 'Football' } });
    expect(s.slice(1).map((x) => (x.kind === 'title' ? [x.item.ref, x.resuming] : x.kind))).toEqual([
      ['m1', true],
      ['m2', true],
      ['m3', true],
    ]);
    expect(slideLabel(s[0]!)).toBe('Live, b, Football');
    expect(slideLabel(s[1]!)).toBe('m1');
  });

  it('is titles only when nothing is on, without repeats', () => {
    const short: Home = { rows: [{ id: 'continue_watching', title: '', items: [film('m1')] }, { id: 'recently_added', title: '', items: [film('m1'), film('m4')] }] };
    const s = heroSlides(['a'], new Map([['a', nowNext('a', null)]]), T, short, pick);
    expect(s.map((x) => (x.kind === 'title' ? [x.item.ref, x.resuming] : x.kind))).toEqual([
      ['m1', true],
      ['m4', false],
    ]);
  });

  it('is the live slide alone with an empty library, and nothing with neither', () => {
    const nn = new Map([['a', nowNext('a', prog('News', -5, 25))]]);
    expect(heroSlides(['a'], nn, T, { rows: [] }, undefined).map((x) => x.kind)).toEqual(['live']);
    expect(heroSlides([], new Map(), T, { rows: [] }, undefined)).toEqual([]);
  });
});

describe('refreshIn', () => {
  it('asks again just after the first programme ends, within bounds', () => {
    expect(refreshIn([nowNext('a', prog('x', -10, 20)), nowNext('b', prog('y', -10, 5))], T)).toBe(5 * 60_000 + 1000);
    expect(refreshIn([nowNext('a', null, prog('y', 2, 30))], T)).toBe(2 * 60_000 + 1000);
    expect(refreshIn([nowNext('a', prog('x', -10, 0))], T)).toBe(5000);
    expect(refreshIn([nowNext('a', null)], T)).toBe(10 * 60_000);
    expect(refreshIn([{ ...nowNext('a', prog('x', -10, 60)), incomplete: true }], T)).toBe(30_000);
  });
});
