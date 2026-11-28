// The catalog's lists for the Watch page: films and series by sort and
// genre (GET /movies, /series), and the genres themselves (GET /genres).

import { api, type Client } from './client';
import type { Genre, Genres, Page, Sort } from './types';

export type Kind = 'movie' | 'series';

export const listPath = (kind: Kind) => (kind === 'movie' ? '/movies' : '/series');

export interface ListQuery {
  sort?: Sort;
  /** An exact genre name, as /genres gives it. */
  genre?: string;
  category?: string;
  /** A decade's first year, or 0 for everything before 1970. */
  decade?: string;
  /** 'true' leaves out what the caller has finished. */
  unwatched?: string;
  limit?: number;
  cursor?: string;
}

/** One page of films or series. */
export function listItems(kind: Kind, q: ListQuery, c: Client = api, signal?: AbortSignal): Promise<Page> {
  return c.get<Page>(listPath(kind), { query: { ...q }, signal });
}

/** The genres of one kind, most titles first. */
export async function getGenres(kind: Kind, c: Client = api, signal?: AbortSignal): Promise<Genre[]> {
  const r = await c.get<Genres>('/genres', { query: { kind }, signal });
  return r.genres ?? [];
}

/**
 * Films' and series' genres as one list, most titles first: a genre both
 * kinds have counts the titles of both.
 */
export function mergeGenres(...lists: Genre[][]): Genre[] {
  const by = new Map<string, number>();
  for (const l of lists) for (const g of l) by.set(g.name, (by.get(g.name) ?? 0) + g.items);
  return [...by].map(([name, items]) => ({ name, items })).sort((a, b) => b.items - a.items || a.name.localeCompare(b.name));
}
