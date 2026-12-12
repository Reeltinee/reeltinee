import { afterEach, describe, expect, it } from 'vitest';
import type { Home, HomeItem, Item, NowNext, Programme } from '../api/types';
import {
  airing,
  becauseRows,
  continueCards,
  favoriteChannels,
  favoriteTitles,
  LIVE_IN_ROW,
  liveCards,
  newTitles,
  progressOf,
  RECENT_MAX,
  recentChannels,
  refreshIn,
  rememberChannel,
  rowLiveRefs,
  startLine,
  startSeries,
  todaysPick,
  topRatedUnseen,
  unfinishedSeries,
  yourChannelRefs,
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

  it("keeps each person's apart, and drops the browser-wide list", () => {
    localStorage.setItem('reeltinee.recentChannels', JSON.stringify(['old']));
    rememberChannel('a', 'u1');
    rememberChannel('b', 'u2');
    expect(recentChannels('u1')).toEqual(['a']);
    expect(recentChannels('u2')).toEqual(['b']);
    expect(recentChannels()).toEqual([]);
  });

  it('reads nothing from a broken entry', () => {
    localStorage.setItem('reeltinee.recentChannels', '{nope');
    expect(recentChannels()).toEqual([]);
    localStorage.setItem('reeltinee.recentChannels', JSON.stringify(['a', 3, '', 'b']));
    expect(recentChannels()).toEqual(['a', 'b']);
  });
});

describe('channels', () => {
  const home: Home = {
    rows: [
      { id: 'favorites', title: 'Favorites', items: [chan('f1') as HomeItem, { ref: 'm1', kind: 'movie', title: 'Film', source }, chan('f2') as HomeItem] },
    ],
  };

  it('finds the favorite channels in the home rows', () => {
    expect(favoriteChannels(home).map((c) => c.ref)).toEqual(['f1', 'f2']);
    expect(favoriteChannels(undefined)).toEqual([]);
  });

  it('Your channels are the favorite channels, less the hidden', () => {
    expect(yourChannelRefs(home, [])).toEqual(['f1', 'f2']);
    expect(yourChannelRefs(home, ['f1'])).toEqual(['f2']);
    expect(yourChannelRefs(undefined, [])).toEqual([]);
  });

  it('Your channels go on with the channels watched most, then the most watched, once each', () => {
    const fuller: Home = {
      rows: [
        ...home.rows,
        { id: 'recent_channels', title: 'Recently watched', items: [chan('r1') as HomeItem, chan('f2') as HomeItem] },
        { id: 'on_now', title: 'On now', items: [chan('f1') as HomeItem, chan('p1') as HomeItem, chan('r1') as HomeItem] },
      ],
    };
    expect(yourChannelRefs(fuller, [])).toEqual(['f1', 'f2', 'r1', 'p1']);
    expect(yourChannelRefs(fuller, ['r1'])).toEqual(['f1', 'f2', 'p1']);
    // No favorites: still filled.
    expect(yourChannelRefs({ rows: fuller.rows.filter((r) => r.id !== 'favorites') }, [])).toEqual(['r1', 'f2', 'f1', 'p1']);
  });

  it("makes a live card of each channel with something on now, in order, at most max", () => {
    const nn = new Map([
      ['a', nowNext('a', prog('News', -30, 30), prog('Film', 30, 120))],
      ['c', nowNext('c', prog('Over', -90, -10))],
      ['d', nowNext('d', prog('Match', -5, 90))],
    ]);
    const cards = liveCards(['a', 'b', 'c', 'd'], nn, T);
    expect(cards.map((c) => [c.channel.ref, c.now?.title, c.next?.title])).toEqual([
      ['a', 'News', 'Film'],
      ['d', 'Match', undefined],
    ]);
    expect(liveCards(['a', 'd'], nn, T, 1)).toHaveLength(1);
  });

  it('with bare, keeps channels whose guide has nothing on now, with what comes next', () => {
    const nn = new Map([
      ['a', nowNext('a', prog('News', -30, 30))],
      ['c', nowNext('c', prog('Over', -90, -10), prog('Later', 20, 80))],
      ['e', { channel: { ref: 'e', kind: 'channel', title: 'e' }, now: null, next: null } as never],
    ]);
    const cards = liveCards(['a', 'b', 'c', 'e'], nn, T, 4, true);
    expect(cards.map((c) => [c.channel.ref, c.now?.title, c.next?.title])).toEqual([
      ['a', 'News', undefined],
      ['c', undefined, 'Later'],
      ['e', undefined, undefined],
    ]);
    expect(liveCards(['a', 'b', 'c', 'e'], nn, T, 2, true)).toHaveLength(2);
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

describe('Continue Watching', () => {
  const ep = (ref: string, series: string, title: string): HomeItem => ({ ref, kind: 'episode', title, source, series, series_title: series.toUpperCase(), season: 1 });
  const home = (): Home => ({
    rows: [
      { id: 'continue_watching', title: 'Continue watching', items: [{ ref: 'm1', kind: 'movie', title: 'Film One', source, position_ms: 60_000, duration_ms: 600_000 }, { ref: 'e9', kind: 'episode', title: 'Partway', source }] },
      { id: 'up_next', title: 'Up next', items: [ep('e2', 's1', 'Second'), ep('e9', 's2', 'Partway'), ep('e5', 's3', 'Fifth')] },
      { id: 'favorites', title: 'Favorites', items: [chan('f1') as HomeItem] },
      { id: 'on_now', title: 'On now', items: [chan('p1') as HomeItem, chan('f1') as HomeItem] },
      { id: 'recent_channels', title: 'Recently watched', items: [chan('s1') as HomeItem] },
    ],
  });

  it("asks about this browser's recent channels and the server's, else on_now, less the hidden", () => {
    expect(rowLiveRefs(home(), ['r1', 's1'], ['p1'])).toEqual(['r1', 's1']);
    expect(rowLiveRefs(home(), [], ['s1'])).toEqual(['p1', 'f1']);
    expect(rowLiveRefs(home(), [], ['s1', 'p1'])).toEqual(['f1']);
    expect(rowLiveRefs(undefined, ['r1'], [])).toEqual(['r1']);
    expect(rowLiveRefs({ rows: [] }, ['a', 'b', 'c', 'd', 'e', 'f', 'g', 'h'], [])).toHaveLength(LIVE_IN_ROW * 2);
  });

  it('resumes first in the server order, then the next episodes not already there, then up to three live channels', () => {
    const nn = new Map(['l1', 'l2', 'l3', 'l4'].map((r) => [r, nowNext(r, prog('On ' + r, -10, 50))] as const));
    const cards = continueCards(home(), ['l1', 'l2', 'l3', 'l4'], nn, T);
    expect(cards.map((c) => (c.kind === 'live' ? 'live:' + c.channel.ref : c.kind + ':' + c.item.ref))).toEqual([
      'resume:m1',
      'resume:e9',
      'next:e2',
      'next:e5',
      'live:l1',
      'live:l2',
      'live:l3',
    ]);
    expect(continueCards(undefined, [], new Map(), T)).toEqual([]);
  });

  it('makes Unfinished series from up_next, once per series', () => {
    const h = home();
    h.rows[1]!.items.push(ep('e3', 's1', 'Third'), { ref: 'x', kind: 'episode', title: 'No series', source });
    expect(unfinishedSeries(h).map((it) => [it.series, it.title])).toEqual([
      ['s1', 'Second'],
      ['s2', 'Partway'],
      ['s3', 'Fifth'],
    ]);
    expect(unfinishedSeries(undefined)).toEqual([]);
  });
});

describe('refreshIn', () => {
  it('asks again just after the first program ends, within bounds', () => {
    expect(refreshIn([nowNext('a', prog('x', -10, 20)), nowNext('b', prog('y', -10, 5))], T)).toBe(5 * 60_000 + 1000);
    expect(refreshIn([nowNext('a', null, prog('y', 2, 30))], T)).toBe(2 * 60_000 + 1000);
    expect(refreshIn([nowNext('a', prog('x', -10, 0))], T)).toBe(5000);
    expect(refreshIn([nowNext('a', null)], T)).toBe(10 * 60_000);
    expect(refreshIn([{ ...nowNext('a', prog('x', -10, 60)), incomplete: true }], T)).toBe(30_000);
  });
});

describe('Home rows', () => {
  const ep = { ref: 'e1', kind: 'episode', title: 'Ep', source, series: 's1', series_title: 'One' } as HomeItem;
  const show = (ref: string, rating?: number) => ({ ref, kind: 'series', title: ref, source, rating }) as HomeItem;
  const film = (ref: string) => ({ ref, kind: 'movie', title: ref, source }) as HomeItem;

  it('Start a series leaves out the series already unfinished', () => {
    const h: Home = { rows: [{ id: 'up_next', title: '', items: [ep] }, { id: 'start_series', title: '', items: [show('s1', 9), show('s2', 8.5)] }] };
    expect(startSeries(h).map((it) => it.ref)).toEqual(['s2']);
    expect(startSeries(undefined)).toEqual([]);
  });

  it('labels a Start a series card "Start S1 E1 · ★ x.x"', () => {
    expect(startLine(show('s', 8.5))).toBe('Start S1 E1 · ★ 8.5');
    expect(startLine(show('s', 9))).toBe('Start S1 E1 · ★ 9.0');
    expect(startLine(show('s'))).toBe('Start S1 E1');
  });

  it('New films and New episodes come from their rows, else recently_added split by kind', () => {
    const recent = { id: 'recently_added', title: '', items: [film('m1'), show('s1'), film('m2')] };
    expect(newTitles({ rows: [recent] })).toEqual({ films: [film('m1'), film('m2')], series: [show('s1')] });
    const rows = [recent, { id: 'new_films', title: '', items: [film('m9')] }, { id: 'new_series', title: '', items: [show('s9')] }];
    expect(newTitles({ rows })).toEqual({ films: [film('m9')], series: [show('s9')] });
  });

  it("Favorites are the favorites row's titles, its channels left to Your channels", () => {
    const h: Home = { rows: [{ id: 'favorites', title: '', items: [chan('c') as HomeItem, film('m1'), show('s1')] }] };
    expect(favoriteTitles(h).map((it) => it.ref)).toEqual(['m1', 's1']);
  });

  it("Top rated you haven't seen leaves out anything in Continue Watching", () => {
    const h: Home = { rows: [{ id: 'continue_watching', title: '', items: [film('m1')] }, { id: 'top_rated', title: '', items: [film('m1'), film('m2')] }] };
    expect(topRatedUnseen(h).map((it) => it.ref)).toEqual(['m2']);
  });
});

describe('becauseRows', () => {
  const m = (ref: string): HomeItem => ({ ref, kind: 'movie', title: ref, source });
  const row = (id: string, title: string, items: HomeItem[]) => ({ id, title, items });

  it('lists the Because you watched rows in the server order, with their titles', () => {
    const home: Home = {
      rows: [
        row('favorites', 'Favorites', [m('a')]),
        row('because_you_watched', 'Because you watched Alien', [m('b'), m('c')]),
        row('because_you_watched_2', 'Because you watched Heat', [m('d')]),
        row('because_you_watched_3', '', [m('e')]),
      ],
    };
    expect(becauseRows(home).map((r) => [r.id, r.title, r.items.map((i) => i.ref)])).toEqual([
      ['because_you_watched', 'Because you watched Alien', ['b', 'c']],
      ['because_you_watched_2', 'Because you watched Heat', ['d']],
      ['because_you_watched_3', 'Because you watched', ['e']],
    ]);
  });

  it('leaves out channels and rows with nothing left, and is empty when the server sends none', () => {
    const home: Home = { rows: [row('because_you_watched', 'x', [chan('c1')]), row('because_you_watched_2', 'y', [])] };
    expect(becauseRows(home)).toEqual([]);
    expect(becauseRows({ rows: [] })).toEqual([]);
    expect(becauseRows(undefined)).toEqual([]);
  });
});

describe('todaysPick', () => {
  it('is the first film or series of the todays_pick row, else nothing', () => {
    const m = (ref: string): HomeItem => ({ ref, kind: 'movie', title: ref, source });
    expect(todaysPick({ rows: [{ id: 'todays_pick', title: 'Sci-fi', items: [chan('c'), m('a'), m('b')] }] })?.ref).toBe('a');
    expect(todaysPick({ rows: [{ id: 'todays_pick', title: 'Sci-fi', items: [] }] })).toBeUndefined();
    expect(todaysPick({ rows: [] })).toBeUndefined();
    expect(todaysPick(undefined)).toBeUndefined();
  });
});
