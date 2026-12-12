// Favorites (/favorites), where Home's Favorites row's See all leads (owner,
// 2026-12-11): every favorite film and show, from GET /favorites (paged),
// with All, Films and Shows chips (?kind=movie|series). Favorite channels
// stay in Live TV. Each kind's own favorites are also a filter of Movies
// and Shows (/movies?favorites=1).

import { pageTitle } from '../brand/theme';
import { useEffect } from 'preact/hooks';
import { api, type Client } from '../api/client';
import type { Kind } from '../api/catalog';
import { Chip } from '../components/Shelf';
import { PageTitle } from '../components/ui';
import { arrowNav } from '../lib/spatial';
import { FavoritesGrid } from './Library';

export const FAVORITES = '/favorites';

const CHIPS: { kind: Kind | undefined; label: string }[] = [
  { kind: undefined, label: 'All' },
  { kind: 'movie', label: 'Films' },
  { kind: 'series', label: 'Shows' },
];

/** The ?kind= of the page: a film or show kind, or undefined for both. */
export function favoritesKind(query: URLSearchParams): Kind | undefined {
  const k = query.get('kind');
  return k === 'movie' || k === 'series' ? k : undefined;
}

export function FavoritesPage({ query, client = api }: { query: URLSearchParams; client?: Client }) {
  useEffect(() => {
    document.title = pageTitle('Favorites');
  }, []);
  const kind = favoritesKind(query);
  return (
    <div class="min-w-0" onKeyDown={arrowNav}>
      <PageTitle>Favorites</PageTitle>
      <nav aria-label="Kind" class="mt-3 mb-5">
        <ul class="flex gap-2 sm:gap-2.5">
          {CHIPS.map((c) => (
            <li key={c.label}>
              <Chip href={FAVORITES + (c.kind ? '?kind=' + c.kind : '')} on={kind === c.kind}>
                {c.label}
              </Chip>
            </li>
          ))}
        </ul>
      </nav>
      <FavoritesGrid key={kind ?? 'all'} kind={kind} client={client} title={kind === 'movie' ? 'Films' : kind === 'series' ? 'Shows' : 'Films and shows'} />
    </div>
  );
}
