// The Home rows a person can order and hide, as the account keeps them
// (home_rows in GET /me/preferences). The server holds the canonical set and
// resolves each person's saved list against it, so a list from it names every
// row once. These are the same ids, with the names Settings shows; the
// default order is the one Home had before it could be changed.

import type { HomeRowPref } from '../api/types';

export type HomeRowId = 'continue_watching' | 'unfinished_series' | 'your_channels' | 'favorites' | 'top_rated' | 'new_films' | 'new_episodes';

/** Every row, in the default order, with its name in Settings. */
export const HOME_ROWS: readonly { id: HomeRowId; label: string }[] = [
  { id: 'continue_watching', label: 'Continue watching' },
  { id: 'unfinished_series', label: 'Unfinished series' },
  { id: 'your_channels', label: 'Your channels' },
  { id: 'favorites', label: 'Favorites' },
  { id: 'top_rated', label: "Top rated you haven't seen" },
  { id: 'new_films', label: 'New films' },
  { id: 'new_episodes', label: 'New episodes' },
];

/** The default list: every row, in order, none hidden. */
export const DEFAULT_HOME_ROWS: HomeRowPref[] = HOME_ROWS.map((r) => ({ id: r.id, hidden: false }));

const known = new Set<string>(HOME_ROWS.map((r) => r.id));

/**
 * A server's (or the cache's) home_rows as a list this app can draw: rows it
 * doesn't know and repeats are left out; anything unreadable, which is what an
 * older server sends, is the default list.
 */
export function readHomeRows(v: unknown): HomeRowPref[] {
  if (!Array.isArray(v)) return DEFAULT_HOME_ROWS;
  const seen = new Set<string>();
  const out: HomeRowPref[] = [];
  for (const r of v as unknown[]) {
    const o = (r && typeof r === 'object' ? r : {}) as { id?: unknown; hidden?: unknown };
    if (typeof o.id !== 'string' || !known.has(o.id) || seen.has(o.id)) continue;
    seen.add(o.id);
    out.push({ id: o.id, hidden: o.hidden === true });
  }
  return out;
}

/** The rows Home shows, in order: the list less the hidden ones. */
export function homeRowIds(rows: readonly HomeRowPref[]): HomeRowId[] {
  return rows.filter((r) => !r.hidden && known.has(r.id)).map((r) => r.id as HomeRowId);
}

/** The label Settings shows for a row. */
export function homeRowLabel(id: string): string {
  return HOME_ROWS.find((r) => r.id === id)?.label ?? id;
}

/** rows with row i moved by step (-1 up, 1 down); the same list when it can't move. */
export function moveHomeRow(rows: readonly HomeRowPref[], i: number, step: -1 | 1): HomeRowPref[] {
  const j = i + step;
  if (i < 0 || i >= rows.length || j < 0 || j >= rows.length) return [...rows];
  const out = [...rows];
  [out[i], out[j]] = [out[j]!, out[i]!];
  return out;
}
