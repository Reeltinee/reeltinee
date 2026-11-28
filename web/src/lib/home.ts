// The Home page's choices, apart from any UI: the channels a person has
// played lately (kept in this browser), which channels the "On now" row
// shows, and the hero's slides: a channel live now, then titles from the
// library. Times are epoch milliseconds.
//
// This browser's recent channels are in localStorage. A newer server also
// sends its own lists in GET /home, after the four rows every server has:
// recent_channels (the channels this person played, on any device, last
// first) and on_now (favorites, then their usual channels, then everyone's,
// never empty while there are channels). Both are optional.

import type { Home, HomeItem, Item, NowNext, Programme } from '../api/types';

const RECENT_KEY = 'reeltinee.recentChannels';
/** How many recent channels are kept. */
export const RECENT_MAX = 12;
/** How many cards the "On now" row shows at most. */
export const ON_NOW_MAX = 12;

/** The channels played lately, newest first. */
export function recentChannels(): string[] {
  try {
    const v: unknown = JSON.parse(localStorage.getItem(RECENT_KEY) ?? '[]');
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string' && x !== '').slice(0, RECENT_MAX) : [];
  } catch {
    return [];
  }
}

/** Notes that ref was played live: it goes to the front of the recent channels. */
export function rememberChannel(ref: string): void {
  if (!ref) return;
  const next = [ref, ...recentChannels().filter((r) => r !== ref)].slice(0, RECENT_MAX);
  try {
    localStorage.setItem(RECENT_KEY, JSON.stringify(next));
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

/**
 * The channels the "On now" row shows, less those hidden from the guide:
 * the server's on_now row when it sends one, else the favorite channels,
 * or the recent ones when there are none.
 */
export function onNowRefs(favorites: Item[], recent: string[], hidden: string[], max = ON_NOW_MAX, server?: Item[]): string[] {
  const out = new Set(hidden);
  const keep = (refs: string[]) => refs.filter((r) => !out.has(r));
  const fromServer = server ? keep(server.map((c) => c.ref)) : [];
  const favs = keep(favorites.map((f) => f.ref));
  const refs = fromServer.length ? fromServer : favs.length ? favs : keep(recent);
  return [...new Set(refs)].slice(0, max);
}

/** The On now row's channels for home (see onNowRefs). */
export function homeOnNowRefs(home: Home | undefined, recent: string[], hidden: string[]): string[] {
  return onNowRefs(favoriteChannels(home), recent, hidden, ON_NOW_MAX, channelRow(home, 'on_now'));
}

/** How many channels are asked about for the live slide, beyond the On now row's. */
export const LIVE_ASK = 4;

/**
 * The channels that may give the hero its live slide, likeliest first:
 * this browser's recent channels, the server's recent_channels, then its
 * on_now row; less those hidden from the guide.
 */
export function liveCandidates(home: Home | undefined, recent: string[], hidden: string[]): string[] {
  const out = new Set(hidden);
  const refs = [...recent, ...(channelRow(home, 'recent_channels') ?? []).map((c) => c.ref), ...(channelRow(home, 'on_now') ?? []).map((c) => c.ref)];
  return [...new Set(refs.filter((r) => !out.has(r)))];
}

/** The programme p, if it is on at now. */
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

/** A card in the "On now" row: a channel and what's on it now, if the guide knows. */
export interface OnNowCard {
  channel: Item;
  now?: Programme;
}

/**
 * The "On now" row's cards, in refs' order: each channel whose now-and-next
 * has come back. One that failed or hasn't answered is left out.
 */
export function onNowCards(refs: string[], nn: ReadonlyMap<string, NowNext>, now: number): OnNowCard[] {
  const out: OnNowCard[] = [];
  for (const ref of refs) {
    const d = nn.get(ref);
    if (d) out.push({ channel: d.channel, now: airing(d.now, now) });
  }
  return out;
}

export type HomeHero =
  | { kind: 'live'; channel: Item; programme: Programme }
  | { kind: 'title'; item: HomeItem; resuming: boolean };

/** The most slides the hero carousel shows. */
export const MAX_SLIDES = 4;
/** The most library slides after the first. */
const MORE_TITLES = 2;

/**
 * The hero carousel's slides: the first of candidates with something on
 * now (as far as nn knows), then the library's pick (title, Watch's
 * pickHero) and up to two more from Continue watching and Recently added.
 * No title twice, MAX_SLIDES at most.
 */
export function heroSlides(
  candidates: string[],
  nn: ReadonlyMap<string, NowNext>,
  now: number,
  home: Home | undefined,
  title: { item: HomeItem; resuming: boolean } | undefined,
): HomeHero[] {
  const out: HomeHero[] = [];
  for (const ref of candidates) {
    const d = nn.get(ref);
    const on = airing(d?.now, now);
    if (d && on) {
      out.push({ kind: 'live', channel: d.channel, programme: on });
      break;
    }
  }
  const seen = new Set<string>();
  if (title) {
    out.push({ kind: 'title', ...title });
    seen.add(title.item.ref);
  }
  const row = (id: string) => home?.rows.find((r) => r.id === id)?.items ?? [];
  const more: HomeHero[] = [];
  for (const [id, resuming] of [['continue_watching', true], ['recently_added', false]] as const) {
    for (const item of row(id)) {
      if (more.length >= MORE_TITLES || seen.has(item.ref) || item.kind === 'channel') continue;
      seen.add(item.ref);
      more.push({ kind: 'title', item, resuming });
    }
  }
  return [...out, ...more].slice(0, MAX_SLIDES);
}

/** A slide's spoken name: "Live, 11 CBS, Football" or the title. */
export function slideLabel(s: HomeHero): string {
  if (s.kind === 'live') return `Live, ${s.channel.number ? s.channel.number + ' ' : ''}${s.channel.title}, ${s.programme.title}`;
  return s.item.title;
}

/**
 * When to ask again for a set of now-and-nexts: just after the first
 * programme on now ends (or the next begins), within 5 seconds and 10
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
