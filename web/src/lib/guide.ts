// The guide grid's arithmetic, apart from any UI: the window, where a
// program's block goes, the half-hour marks, the "now" line, and which
// block the arrow keys move to. Times are epoch milliseconds.
//
// Also the order of the channels the guide shows, kept for the player's
// channel up/down.

import type { Programme } from '../api/types';
import { type ClockPref, timeOfDay } from './format';

export const MINUTE = 60_000;
export const HALF_HOUR = 30 * MINUTE;
export const HOUR = 60 * MINUTE;
/** The guide shows 7 hours at a time, as the server's default window. */
export const WINDOW_MS = 7 * HOUR;
/** Earlier and Later move the window by this much. */
export const SHIFT_MS = 3 * HOUR;
/** The server serves windows within 7 days of now. */
export const REACH_MS = 7 * 24 * HOUR;

/** The start of the half hour t is in. */
export function floorHalfHour(t: number): number {
  return Math.floor(t / HALF_HOUR) * HALF_HOUR;
}

/**
 * The window for now, moved by shift ms: from half an hour before the
 * current half hour, WINDOW_MS long. Clamped to what the server serves.
 */
export function guideWindow(now: number, shift = 0): { from: number; to: number } {
  let from = floorHalfHour(now) - HALF_HOUR + shift;
  from = Math.max(from, floorHalfHour(now - REACH_MS) + HALF_HOUR);
  from = Math.min(from, floorHalfHour(now + REACH_MS - WINDOW_MS) - HALF_HOUR);
  return { from, to: from + WINDOW_MS };
}

/** Whether a window may move by shift and stay within what the server serves. */
export function canShift(now: number, shift: number): boolean {
  const from = floorHalfHour(now) - HALF_HOUR + shift;
  const lo = guideWindow(now, -Infinity).from;
  const hi = guideWindow(now, Infinity).from;
  return from >= lo && from <= hi;
}

/** A program's block in a row: left and width in px, and whether it runs past either edge. */
export interface Block {
  /** Its index in the channel's programs. */
  index: number;
  start: number;
  stop: number;
  left: number;
  width: number;
  /** Began before the window. */
  clippedStart: boolean;
  /** Ends after the window. */
  clippedEnd: boolean;
}

/**
 * Where programs go in a row from..to that is pxPerMs wide per ms. A
 * program is clipped at the window's edges; one wholly outside it, or
 * with unreadable or empty times, has no block. Overlapping programs
 * (a guide's mistake) are cut so blocks don't cover each other.
 */
export function layoutRow(progs: Programme[], from: number, to: number, pxPerMs: number): Block[] {
  const out: Block[] = [];
  let edge = from;
  progs.forEach((p, index) => {
    const s = Date.parse(p.start);
    const e = Date.parse(p.stop);
    if (!Number.isFinite(s) || !Number.isFinite(e) || e <= s) return;
    const a = Math.max(s, from, edge);
    const b = Math.min(e, to);
    if (b <= a) return;
    edge = b;
    out.push({
      index,
      start: s,
      stop: e,
      left: (a - from) * pxPerMs,
      width: (b - a) * pxPerMs,
      clippedStart: s < from,
      clippedEnd: e > to,
    });
  });
  return out;
}

/** The half-hour marks of a window: time and left in px. */
export function halfHourMarks(from: number, to: number, pxPerMs: number): { t: number; left: number }[] {
  const out = [];
  for (let t = Math.ceil(from / HALF_HOUR) * HALF_HOUR; t < to; t += HALF_HOUR) {
    out.push({ t, left: (t - from) * pxPerMs });
  }
  return out;
}

/** The "now" line's left in px, or null when now is outside the window. */
export function nowLeft(now: number, from: number, to: number, pxPerMs: number): number | null {
  return now < from || now >= to ? null : (now - from) * pxPerMs;
}

export function isAiring(b: { start: number; stop: number }, now: number): boolean {
  return b.start <= now && now < b.stop;
}

/**
 * The block in a row to move to when going up or down from one that was
 * at time t: the one that covers t, else the nearest, else -1 (the
 * channel itself).
 */
export function blockAt(blocks: Block[], t: number): number {
  let best = -1;
  let dist = Infinity;
  blocks.forEach((b, i) => {
    const d = t < b.start ? b.start - t : t >= b.stop ? t - b.stop + 1 : 0;
    if (d < dist) {
      dist = d;
      best = i;
    }
  });
  return best;
}

/** The time a focused block stands for when moving up or down: its start, within the window. */
export function anchorOf(b: Block, from: number): number {
  return Math.max(b.start, from);
}

export { timeOfDay };

/** "7:30 PM – 9:00 PM", in the clock the viewer chose (lib/format.ts). */
export function timeRange(start: number, stop: number, clock?: ClockPref): string {
  return `${timeOfDay(start, clock)} – ${timeOfDay(stop, clock)}`;
}

/**
 * The guide's channels as a person wants them: those they hid left out,
 * and (with favorites) their favorite channels first, each group in the
 * guide's own order.
 */
export function arrangeChannels<T extends { channel: { ref: string } }>(
  channels: T[],
  hidden: string[],
  favorites: ReadonlySet<string> | null = null,
): T[] {
  const out = new Set(hidden);
  const shown = out.size ? channels.filter((c) => !out.has(c.channel.ref)) : channels;
  if (!favorites || favorites.size === 0 || !shown.some((c) => favorites.has(c.channel.ref))) return shown;
  return [...shown.filter((c) => favorites.has(c.channel.ref)), ...shown.filter((c) => !favorites.has(c.channel.ref))];
}

// The channel order, for the player's channel up and down. The guide
// sets it as it opens the player; sessionStorage keeps it over a reload.

const ORDER_KEY = 'reeltinee:guide-order';
let order: string[] | null = null;
let lastChannel: string | null = null;

export function setChannelOrder(refs: string[]): void {
  order = refs.slice();
  try {
    sessionStorage.setItem(ORDER_KEY, JSON.stringify(order));
  } catch {
    // Private mode or full: the order lasts as long as the page.
  }
}

export function channelOrder(): string[] {
  if (order) return order;
  try {
    const raw = sessionStorage.getItem(ORDER_KEY);
    const v: unknown = raw ? JSON.parse(raw) : null;
    if (Array.isArray(v) && v.every((x) => typeof x === 'string')) order = v as string[];
  } catch {
    // Unreadable: no order.
  }
  return order ?? [];
}

/** The channel dir steps from ref in the guide's order, wrapping round; null if ref isn't in it. */
export function stepChannel(ref: string, dir: 1 | -1, refs = channelOrder()): string | null {
  const i = refs.indexOf(ref);
  if (i < 0 || refs.length < 2) return null;
  return refs[(i + dir + refs.length) % refs.length]!;
}

/**
 * next_channels for a play of ref: the channels before and after it in the
 * guide's order, where Previous and Next channel go; none if ref isn't a
 * channel in it.
 */
export function besideChannel(ref: string, refs = channelOrder()): { next_channels?: string[] } {
  const next = [stepChannel(ref, -1, refs), stepChannel(ref, 1, refs)].filter((r): r is string => !!r && r !== ref);
  const unique = [...new Set(next)];
  return unique.length > 0 ? { next_channels: unique } : {};
}

/** The channel last played from the guide, so the guide can come back to it. */
export function setLastChannel(ref: string | null): void {
  lastChannel = ref;
}

export function lastPlayedChannel(): string | null {
  return lastChannel;
}

/** Whether a program whose block is b can be played from the channel's archive at now: the guide says so and it has ended. */
export function isCatchup(p: Programme, b: { stop: number }, now: number): boolean {
  return !!p.catchup && b.stop <= now;
}

/** Where the guide opens a past program: the player, from the program's start, with the archive's. */
export function catchupPlayHref(ref: string, p: Programme): string {
  const q = new URLSearchParams({ start: '0', catchup: p.start, stop: p.stop });
  return '/play/' + encodeURIComponent(ref) + '?' + q.toString();
}

/** How long a program has to have aired before Start over is offered (the server's archive lag and a minute). */
export const START_OVER_MIN_AIRED_MS = 150_000;

/** Whether p, on now, can start over: the guide says so, it has aired START_OVER_MIN_AIRED_MS and it hasn't ended. */
export function canStartOver(p: Programme | null | undefined, now: number): boolean {
  return !!p?.start_over && Date.parse(p.stop) > now && now >= Date.parse(p.start) + START_OVER_MIN_AIRED_MS;
}

/**
 * Where Start over opens the program on now: the player, from its start,
 * from the archive. fromGuide carries on to the channel it goes back to.
 */
export function startOverPlayHref(ref: string, p: Programme, fromGuide = false): string {
  const q = new URLSearchParams({ start: '0', catchup: p.start, stop: p.stop, start_over: '1' });
  if (fromGuide) q.set('from', 'guide');
  return '/play/' + encodeURIComponent(ref) + '?' + q.toString();
}

/**
 * Where a started-over program goes back to live: its channel, without
 * asking again whether to watch a recording from the start (live=1), and
 * with channel up and down if it came from the guide.
 */
export function livePlayHref(ref: string, fromGuide = false): string {
  return '/play/' + encodeURIComponent(ref) + '?start=0' + (fromGuide ? '&from=guide' : '') + '&live=1';
}

/** Where the guide opens a channel: the player, told it came from the guide (for channel up and down). */
export function guidePlayHref(ref: string): string {
  return '/play/' + encodeURIComponent(ref) + '?start=0&from=guide';
}
