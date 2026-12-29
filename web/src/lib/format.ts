import type { Preferences, Ratings } from '../api/types';
import { prefs } from './prefs';

/** "1h 52m", "47m", or "" for nothing. */
export function runtime(seconds: number | undefined): string {
  if (!seconds || seconds <= 0) return '';
  const m = Math.round(seconds / 60);
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  const rest = m % 60;
  return rest ? `${h}h ${rest}m` : `${h}h`;
}

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

/** A YYYY-MM-DD day as [year, month (1-12), day], or undefined. */
function dayOf(s: string | undefined): [number, number, number] | undefined {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(s ?? '');
  return m ? [Number(m[1]), Number(m[2]), Number(m[3])] : undefined;
}

export function airDate(released?: string): string {
  const day = dayOf(released);
  return day && MONTHS[day[1] - 1] && day[2] > 0 && day[2] <= 31
    ? `${MONTHS[day[1] - 1]} ${day[2]}, ${day[0]}` : '';
}

/**
 * When a title yet to come out comes out, as the server's released (a
 * YYYY-MM-DD day) has it: "Dec 12", with the year when it isn't this one
 * ("Jan 3, 2028"); with no day, a year after this one ("2027"). Empty for
 * a title that is out (released today or before), or not known to be
 * coming. Days are compared in the viewer's own calendar.
 */
export function comingLabel(it: { released?: string; year?: number }, now = new Date()): string {
  const d = dayOf(it.released);
  const y = now.getFullYear();
  if (d) {
    const today = y * 10000 + (now.getMonth() + 1) * 100 + now.getDate();
    if (d[0] * 10000 + d[1] * 100 + d[2] <= today) return '';
    return `${MONTHS[d[1] - 1]} ${d[2]}` + (d[0] !== y ? `, ${d[0]}` : '');
  }
  return it.year && it.year > y ? String(it.year) : '';
}

/** A rating as the Python UI showed it: one decimal, no trailing ".0". */
export function rating(r: number | undefined): string {
  if (!r) return '';
  return (Math.round(r * 10) / 10).toString();
}

/** Text labels for an item's review scores, e.g. "IMDb 7.8", "RT 92%". */
export function ratingLabels(r: Ratings | undefined): { label: string; name: string }[] {
  if (!r) return [];
  const out: { label: string; name: string }[] = [];
  if (r.imdb) out.push({ label: `IMDb ${r.imdb.toFixed(1)}`, name: `IMDb rating ${r.imdb.toFixed(1)} out of 10` });
  if (r.rt_critic) out.push({ label: `RT ${r.rt_critic}%`, name: `Rotten Tomatoes critics ${r.rt_critic}%` });
  if (r.rt_audience) out.push({ label: `Audience ${r.rt_audience}%`, name: `Rotten Tomatoes audience ${r.rt_audience}%` });
  if (r.tmdb) out.push({ label: `TMDb ${r.tmdb.toFixed(1)}`, name: `TMDb rating ${r.tmdb.toFixed(1)} out of 10` });
  return out;
}

/** The video ID of a YouTube watch URL, as the server gives trailers, or ''. */
export function youtubeID(url: string | undefined): string {
  if (!url) return '';
  try {
    const u = new URL(url);
    const id = u.searchParams.get('v') ?? '';
    return u.protocol === 'https:' && /(^|\.)youtube\.com$/.test(u.hostname) && /^[A-Za-z0-9_-]{11}$/.test(id) ? id : '';
  } catch {
    return '';
  }
}

/** Card labels can arrive with only a season or an episode number. */
export function episodeNumbers(season?: number, episode?: number) {
  return [season != null ? 'S' + season : '', episode != null ? 'E' + episode : ''].filter(Boolean).join(' ');
}

/** "S01E02" */
export function episodeCode(season: number | undefined, episode: number | undefined): string {
  const two = (n: number) => String(n).padStart(2, '0');
  if (season === undefined || episode === undefined) return '';
  return `S${two(season)}E${two(episode)}`;
}

/** How a person wants times of day written: "" as their device does, or a 12- or 24-hour clock. */
export type ClockPref = Preferences['clock'];

/** The one place the clock preference turns into formatting options. */
function hours(clock: ClockPref): { hourCycle?: 'h12' | 'h23' } {
  return clock === '12' ? { hourCycle: 'h12' } : clock === '24' ? { hourCycle: 'h23' } : {};
}

/** "7:30 PM" (or "19:30") in the viewer's own clock: the one way a time of day is written. */
export function timeOfDay(t: number, clock: ClockPref = prefs().clock): string {
  return new Date(t).toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit', ...hours(clock) });
}

/** A local date and time, short. */
export function when(iso: string | undefined, clock: ClockPref = prefs().clock): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime()) || d.getFullYear() < 2000) return '';
  return d.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short', ...hours(clock) });
}

/** The day of a time, without the time ("Nov 25, 2026"), for beside a time range. */
export function day(iso: string | undefined): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime()) || d.getFullYear() < 2000) return '';
  return d.toLocaleDateString(undefined, { dateStyle: 'medium' });
}

/** How long ago a time was, roughly: "just now", "5 minutes ago", "3 days ago". */
export function ago(t: number, now = Date.now()): string {
  const s = Math.max(0, Math.round((now - t) / 1000));
  if (s < 60) return 'just now';
  const n = (v: number, unit: string) => `${v} ${unit}${v === 1 ? '' : 's'} ago`;
  if (s < 3600) return n(Math.floor(s / 60), 'minute');
  if (s < 86_400) return n(Math.floor(s / 3600), 'hour');
  return n(Math.floor(s / 86_400), 'day');
}

/** A size as a person reads it: "512 MB", "1.5 GB". */
export function bytes(n: number): string {
  const units = ['bytes', 'KB', 'MB', 'GB', 'TB'];
  let v = Math.max(0, n);
  let u = 0;
  while (v >= 1024 && u < units.length - 1) {
    v /= 1024;
    u++;
  }
  return `${u === 0 || v >= 100 ? Math.round(v) : Math.round(v * 10) / 10} ${units[u]}`;
}

/** Seconds between two times, as "12s" or "3m 4s". */
export function took(start: string, end: string): string {
  const s = Math.round((new Date(end).getTime() - new Date(start).getTime()) / 1000);
  if (!(s >= 0)) return '';
  if (s < 60) return `${s}s`;
  return `${Math.floor(s / 60)}m ${s % 60}s`;
}

/** A position as a player shows it: "4:05", "1:02:03". */
export function clock(ms: number): string {
  const s = Math.max(0, Math.floor((Number.isFinite(ms) ? ms : 0) / 1000));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = String(s % 60).padStart(2, '0');
  return h ? `${h}:${String(m).padStart(2, '0')}:${sec}` : `${m}:${sec}`;
}

/**
 * A length of time as the app writes it everywhere outside the player's
 * clock, in runtime()'s style: "1h 45m", "20m", "2h". Minutes round down
 * (a resume point), or up with `up` (time left, never "0m"); under a
 * minute, rounding down, it is seconds: "45s".
 */
export function span(ms: number, up = false): string {
  const s = Math.max(0, Math.floor((Number.isFinite(ms) ? ms : 0) / 1000));
  const m = up ? Math.max(1, Math.ceil((Number.isFinite(ms) ? ms : 0) / 60_000)) : Math.floor(s / 60);
  if (!m) return `${s}s`;
  const h = Math.floor(m / 60);
  if (!h) return `${m}m`;
  return m % 60 ? `${h}h ${m % 60}m` : `${h}h`;
}

export function timeLeft(stop: string, now: number) {
  const minutes = Math.max(0, Math.ceil((Date.parse(stop) - now) / 60_000));
  const hours = Math.floor(minutes / 60);
  return [hours && hours + ' h', (!hours || minutes % 60) && minutes % 60 + ' min'].filter(Boolean).join(' ') + ' left';
}
