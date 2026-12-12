// The Home rows a person can order and hide, as the account keeps them
// (home_rows in GET /me/preferences). The server holds the canonical set and
// resolves each person's saved list against it, so a list from it names every
// row once. These are the same ids, with the names Settings shows; the
// default order is the one Home had before it could be changed.

import type { HomeRowPref } from '../api/types';

export type HomeRowId =
  | 'continue_watching'
  | 'ready_for_you'
  | 'unfinished_series'
  | 'your_channels'
  | 'sports_now'
  | 'favorites'
  | 'top_rated'
  | 'new_films'
  | 'new_episodes'
  | 'because_you_watched'
  | 'featured_lists'
  | 'collections'
  | 'todays_pick';

/** Every row, in the default order, with its name in Settings. */
export const HOME_ROWS: readonly { id: HomeRowId; label: string }[] = [
  { id: 'continue_watching', label: 'Continue watching' },
  { id: 'ready_for_you', label: 'Ready for you' },
  { id: 'unfinished_series', label: 'Unfinished series' },
  { id: 'your_channels', label: 'Your channels' },
  { id: 'sports_now', label: 'Games on now' },
  { id: 'favorites', label: 'Favorites' },
  { id: 'top_rated', label: "Top rated you haven't seen" },
  { id: 'new_films', label: 'New films' },
  { id: 'new_episodes', label: 'New episodes' },
  { id: 'because_you_watched', label: 'Because you watched' },
  { id: 'featured_lists', label: 'Featured lists' },
  { id: 'collections', label: 'Collections' },
  { id: 'todays_pick', label: "Today's pick" },
];

/**
 * Rows the Apple TV and iPhone apps draw and this app doesn't yet. Settings
 * lists them, so a person can order and hide them here too, and saving keeps
 * what was chosen for them on those devices.
 */
export const APP_ONLY_ROWS: readonly { id: string; label: string }[] = [
  { id: 'recent_channels', label: 'Recent channels' },
  { id: 'favorite_channels', label: 'Favorite channels' },
  { id: 'trending_movies', label: 'Trending movies' },
  { id: 'trending_shows', label: 'Trending shows' },
];

/** The default list, the server's canonical order (server home_rows.go): every row, none hidden. */
export const DEFAULT_HOME_ROWS: HomeRowPref[] = [
  'continue_watching',
  'favorites',
  'ready_for_you',
  'sports_now',
  'recent_channels',
  'favorite_channels',
  'new_films',
  'new_episodes',
  'because_you_watched',
  'featured_lists',
  'trending_movies',
  'trending_shows',
  'unfinished_series',
  'your_channels',
  'collections',
  'top_rated',
  'todays_pick',
].map((id) => ({ id, hidden: false }));

const known = new Set<string>(HOME_ROWS.map((r) => r.id));
const appOnly = new Set<string>(APP_ONLY_ROWS.map((r) => r.id));

/** Whether Settings lists the row: one this app draws, or one only the apps draw. */
export function homeRowListed(id: string): boolean {
  return known.has(id) || appOnly.has(id);
}

/** Whether only the Apple TV and iPhone apps draw the row. */
export function homeRowAppOnly(id: string): boolean {
  return appOnly.has(id);
}

/**
 * A server's (or the cache's) home_rows, repeats and unreadable entries left
 * out; anything unreadable, which is what an older server sends, is the
 * default list. Rows this app doesn't know stay in, in place: the list is
 * saved whole, and dropping them would lose what another device chose.
 */
export function readHomeRows(v: unknown): HomeRowPref[] {
  if (!Array.isArray(v)) return DEFAULT_HOME_ROWS;
  const seen = new Set<string>();
  const out: HomeRowPref[] = [];
  for (const r of v as unknown[]) {
    const o = (r && typeof r === 'object' ? r : {}) as { id?: unknown; hidden?: unknown };
    if (typeof o.id !== 'string' || !o.id || seen.has(o.id)) continue;
    seen.add(o.id);
    out.push({ id: o.id, hidden: o.hidden === true });
  }
  return out;
}

/** The rows Home shows, in order: the list less the hidden ones. */
export function homeRowIds(rows: readonly HomeRowPref[]): HomeRowId[] {
  return rows.filter((r) => !r.hidden && known.has(r.id)).map((r) => r.id as HomeRowId);
}

/** Rows added after the server first kept home_rows, last by default. */
const LATE: readonly HomeRowId[] = ['because_you_watched', 'todays_pick'];

/**
 * The rows Home shows, in order. An older server never lists the LATE rows;
 * each it doesn't list is shown then, last, as it is by default, unless the
 * person hid every row the list names.
 */
export function homeRowOrder(rows: readonly HomeRowPref[]): HomeRowId[] {
  const ids = homeRowIds(rows);
  if (ids.length === 0) return ids;
  return [...ids, ...LATE.filter((id) => !rows.some((r) => r.id === id))];
}

/** The label Settings shows for a row. */
export function homeRowLabel(id: string): string {
  return (HOME_ROWS.find((r) => r.id === id) ?? APP_ONLY_ROWS.find((r) => r.id === id))?.label ?? id;
}

/**
 * rows with row i moved by step (-1 up, 1 down) past the next row Settings
 * lists, rows it doesn't list staying where they are; the same list when it
 * can't move.
 */
export function moveHomeRow(rows: readonly HomeRowPref[], i: number, step: -1 | 1): HomeRowPref[] {
  let j = i + step;
  while (j >= 0 && j < rows.length && !homeRowListed(rows[j]!.id)) j += step;
  if (i < 0 || i >= rows.length || j < 0 || j >= rows.length) return [...rows];
  const out = [...rows];
  [out[i], out[j]] = [out[j]!, out[i]!];
  return out;
}
