// The Home page's choices, apart from any UI: the
// channels a person has played lately (kept in this browser), the
// Continue Watching row's cards (what they were watching, the next
// episodes, then their channels live now), Unfinished series with Start a
// series, Your channels, and New films and New episodes. Times are epoch
// milliseconds.
//
// This browser's recent channels are in localStorage, under each person's
// own key: the next person signing in here doesn't see them. A newer server also
// sends its own lists in GET /home, after the four rows every server has:
// recent_channels (the channels this person played, on any device, last
// first) and on_now (favorites, then their usual channels, then everyone's,
// never empty while there are channels). Both are optional.

import type { Home, HomeItem, Item, NowNext, Programme } from '../api/types';

const RECENT_KEY = 'reeltinee.recentChannels';
/** How many recent channels are kept. */
export const RECENT_MAX = 12;
/** How many live cards Continue Watching ends with at most. */
export const LIVE_IN_ROW = 3;
/** How many channels Your channels asks about at most. */
export const YOUR_CHANNELS_MAX = 12;

/** Where user's recent channels are kept (the browser-wide key, from before they were each person's, without one). */
const recentKey = (user?: string) => (user ? `${RECENT_KEY}.${user}` : RECENT_KEY);

/** The channels user played lately in this browser, newest first. */
export function recentChannels(user?: string): string[] {
  try {
    const v: unknown = JSON.parse(localStorage.getItem(recentKey(user)) ?? '[]');
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string' && x !== '').slice(0, RECENT_MAX) : [];
  } catch {
    return [];
  }
}

/** Notes that user played ref live: it goes to the front of their recent channels. */
export function rememberChannel(ref: string, user?: string): void {
  if (!ref) return;
  const next = [ref, ...recentChannels(user).filter((r) => r !== ref)].slice(0, RECENT_MAX);
  try {
    // The browser-wide list could be anyone's: it goes once a person has their own.
    if (user) localStorage.removeItem(RECENT_KEY);
    localStorage.setItem(recentKey(user), JSON.stringify(next));
  } catch {
    // Private mode or full: Home makes do without.
  }
}

/** The channels in home's row id, if the server sent that row. */
function channelRow(home: Home | undefined, id: string): HomeItem[] | undefined {
  return home?.rows.find((r) => r.id === id)?.items.filter((it) => it.kind === 'channel');
}

/** A person's favorite channels, as the home page's favorites row has them. */
export function favoriteChannels(home: Home | undefined): HomeItem[] {
  return (home?.rows.find((r) => r.id === 'favorites')?.items ?? []).filter((it) => it.kind === 'channel');
}

/** refs without the hidden ones and repeats, at most max. */
function keep(refs: string[], hidden: string[], max: number): string[] {
  const out = new Set(hidden);
  return [...new Set(refs.filter((r) => r && !out.has(r)))].slice(0, max);
}

/**
 * The channels Continue Watching's live cards may come from: the ones the
 * person was watching, this browser's recent channels then the server's
 * recent_channels; with none, the server's on_now row (favorites, then
 * their usual channels). Less those hidden from the guide. Twice
 * LIVE_IN_ROW are asked about, as some will have nothing on.
 */
export function rowLiveRefs(home: Home | undefined, recent: string[], hidden: string[]): string[] {
  const row = (id: string) => (channelRow(home, id) ?? []).map((c) => c.ref);
  const watched = keep([...recent, ...row('recent_channels')], hidden, LIVE_IN_ROW * 2);
  return watched.length ? watched : keep(row('on_now'), hidden, LIVE_IN_ROW * 2);
}

/**
 * Your channels (owner): the favorite channels, then the
 * ones the person watches most (the server's recent_channels), then the
 * most watched (on_now's order), so the row stays filled; less the hidden
 * ones. A channel live in Continue Watching stays here too.
 */
export function yourChannelRefs(home: Home | undefined, hidden: string[]): string[] {
  const row = (id: string) => (channelRow(home, id) ?? []).map((c) => c.ref);
  return keep([...favoriteChannels(home).map((c) => c.ref), ...row('recent_channels'), ...row('on_now')], hidden, YOUR_CHANNELS_MAX);
}

/** A row's films and series (no channels), or undefined when the server didn't send it. */
function titleRow(home: Home | undefined, id: string): HomeItem[] | undefined {
  return home?.rows.find((r) => r.id === id)?.items.filter((it) => it.kind !== 'channel');
}

/**
 * Start a series: the server's start_series row, series
 * from the libraries not started yet, best rated first, less any already in
 * Unfinished series. Shown after the unfinished ones, in the same row.
 */
export function startSeries(home: Home | undefined): HomeItem[] {
  const begun = new Set(unfinishedSeries(home).map((it) => it.series));
  return (titleRow(home, 'start_series') ?? []).filter((it) => !begun.has(it.ref));
}

/** A Start a series card's line: "Start S1 E1 · ★ 8.5", the rating left out when unknown. */
export function startLine(it: HomeItem): string {
  return it.rating ? `Start S1 E1 · ★ ${it.rating.toFixed(1)}` : 'Start S1 E1';
}

/**
 * New films and New episodes: the server's new_films and new_series rows;
 * from an older server without them, recently_added split by kind.
 */
export function newTitles(home: Home | undefined): { films: HomeItem[]; series: HomeItem[] } {
  const films = titleRow(home, 'new_films');
  const series = titleRow(home, 'new_series');
  const recent = titleRow(home, 'recently_added') ?? [];
  return {
    films: films ?? recent.filter((it) => it.kind === 'movie'),
    series: series ?? recent.filter((it) => it.kind === 'series'),
  };
}

/**
 * Top rated you haven't seen: the server's top_rated row, which leaves out
 * what the person started or finished, less anything Continue Watching has.
 */
export function topRatedUnseen(home: Home | undefined): HomeItem[] {
  const cont = new Set((titleRow(home, 'continue_watching') ?? []).map((it) => it.ref));
  return (titleRow(home, 'top_rated') ?? []).filter((it) => !cont.has(it.ref));
}

/** Ready for you: what became ready for the person (a title they asked for, a recording, a new episode). */
export function readyItems(home: Home | undefined): HomeItem[] {
  return home?.rows.find((r) => r.id === 'ready_for_you')?.items.filter((it) => it.ready) ?? [];
}

/** Favorites: the films and series in the server's favorites row (its channels are under Your channels). */
export function favoriteTitles(home: Home | undefined): HomeItem[] {
  return titleRow(home, 'favorites') ?? [];
}

/**
 * Because you watched: the server's because_you_watched, because_you_watched_2
 * and on rows, in its order, each with its own title. Rows without films or
 * series are left out (the server already left out what was played).
 */
export function becauseRows(home: Home | undefined): { id: string; title: string; items: HomeItem[] }[] {
  const out: { id: string; title: string; items: HomeItem[] }[] = [];
  for (const r of home?.rows ?? []) {
    if (r.id !== 'because_you_watched' && !r.id.startsWith('because_you_watched_')) continue;
    const items = r.items.filter((it) => it.kind !== 'channel');
    if (items.length) out.push({ id: r.id, title: r.title || 'Because you watched', items });
  }
  return out;
}

/** Today's pick: the first film or series in the server's todays_pick row, when it sends one. */
export function todaysPick(home: Home | undefined): HomeItem | undefined {
  return (titleRow(home, 'todays_pick') ?? [])[0];
}

/** The program p, if it is on at now. */
export function airing(p: Programme | null | undefined, now: number): Programme | undefined {
  if (!p) return undefined;
  const s = Date.parse(p.start);
  const e = Date.parse(p.stop);
  return Number.isFinite(s) && Number.isFinite(e) && s <= now && now < e ? p : undefined;
}

/** How far through p is at now, 0 to 100. */
export function progressOf(p: Programme, now: number): number {
  const s = Date.parse(p.start);
  const e = Date.parse(p.stop);
  if (!Number.isFinite(s) || !Number.isFinite(e) || e <= s) return 0;
  return Math.max(0, Math.min(100, ((now - s) / (e - s)) * 100));
}

/** A channel live now: its channel, what's on and what's next; no program when its guide has none on now. */
export interface LiveCard {
  kind: 'live';
  channel: Item;
  now?: Programme;
  next?: Programme;
}

/** A card in Continue Watching: a title to resume, the next episode of a series, or a channel live now. */
export type ContinueCard = { kind: 'resume'; item: HomeItem } | { kind: 'next'; item: HomeItem } | LiveCard;

/**
 * The channels of refs with something on now, in refs' order, at most max;
 * with bare, also those whose guide has nothing on now (a channel without
 * guide data still plays). Those that haven't answered are left out.
 */
export function liveCards(refs: string[], nn: ReadonlyMap<string, NowNext>, now: number, max = refs.length, bare = false): LiveCard[] {
  const out: LiveCard[] = [];
  for (const ref of refs) {
    const d = nn.get(ref);
    const on = airing(d?.now, now);
    if (!d || (!on && !bare) || out.length >= max) continue;
    const next = d.next && Date.parse(d.next.stop) > now ? d.next : undefined;
    out.push(on ? { kind: 'live', channel: d.channel, now: on, next: d.next ?? undefined } : { kind: 'live', channel: d.channel, next });
  }
  return out;
}

/**
 * Continue Watching's cards: the server's continue_watching row in its
 * order (what was played last first), then its up_next episodes not
 * already there, then up to LIVE_IN_ROW channels live now from liveRefs.
 */
export function continueCards(home: Home | undefined, liveRefs: string[], nn: ReadonlyMap<string, NowNext>, now: number): ContinueCard[] {
  const row = (id: string) => (home?.rows.find((r) => r.id === id)?.items ?? []).filter((it) => it.kind !== 'channel');
  const cont = row('continue_watching');
  const out: ContinueCard[] = cont.map((item) => ({ kind: 'resume', item }));
  const seen = new Set(cont.map((it) => it.ref));
  for (const item of row('up_next')) if (!seen.has(item.ref)) out.push({ kind: 'next', item });
  return [...out, ...liveCards(liveRefs, nn, now, LIVE_IN_ROW)];
}

/**
 * Unfinished series. The server has no such row, so it is made from up_next:
 * the next episode of each series the person has started and not finished,
 * which the server already sends once per series. Each card is the series
 * (series_title, opening its page) with that next episode under it. A
 * continue_watching episode names only its parent (a season or the series),
 * not the series' title, so it isn't grouped here: it is in Continue
 * Watching already.
 */
export function unfinishedSeries(home: Home | undefined): HomeItem[] {
  const seen = new Set<string>();
  const out: HomeItem[] = [];
  for (const it of home?.rows.find((r) => r.id === 'up_next')?.items ?? []) {
    if (!it.series || seen.has(it.series)) continue;
    seen.add(it.series);
    out.push(it);
  }
  return out;
}

/**
 * When to ask again for a set of now-and-nexts: just after the first
 * program on now ends (or the next begins), within 5 seconds and 10
 * minutes; sooner while a guide is still loading.
 */
export function refreshIn(nn: Iterable<NowNext>, now: number): number {
  let wait = 10 * 60_000;
  for (const d of nn) {
    const ends = d.now ? Date.parse(d.now.stop) : d.next ? Date.parse(d.next.start) : NaN;
    if (Number.isFinite(ends)) wait = Math.min(wait, ends - now + 1000);
    if (d.incomplete) wait = Math.min(wait, 30_000);
  }
  return Math.max(wait, 5000);
}
