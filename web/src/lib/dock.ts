import { createContext } from 'preact';
import { useContext, useLayoutEffect } from 'preact/hooks';
import type { Client } from '../api/client';
import type { Page, Landing, Home } from '../api/types';
import { useGet, type Loaded } from './hooks';
import type { Place } from './tiles';
import type { HomeRowId } from './homeRows';

// A hidden Home row doesn't remove the recording from Saved.
export function hasRecordings(home: Loaded<Home>) {
  return !!home.data?.rows?.some(row => row.items.some(item => item.kind === 'recording'));
}

export function hasResume(order: HomeRowId[], home: Loaded<Home>) {
  return order.includes('continue_watching') && (home.loading || !!home.error || !!home.data?.rows?.some(row =>
    (row.id === 'continue_watching' || row.id === 'up_next') && row.items.some(item => item.kind !== 'channel')));
}

// The shell is keyed by profile and survives page changes. Reuse Home's
// decisions without loading Home or its artwork on every destination.
export const DockPlaces = createContext<((places: Place[]) => void) | undefined>(undefined);

export function useDockPlaces(rows: Place[][]) {
  const publish = useContext(DockPlaces);
  const keys = rows.flat();
  useLayoutEffect(() => { publish?.(keys); }, [publish, keys.join()]);
}

export function usePreview(kind: 'movie' | 'series', client: Client, dockOnly = false) {
  const page = useGet<Page>(kind === 'movie' ? '/movies' : '/series', { limit: 4, sort: 'title' }, client);
  const items = page.data?.items ?? [];
  const checkLanding = !dockOnly || (!page.loading && !page.error && !items.length);
  const landing = useGet<Landing>(checkLanding ? '/library/landing' : null, { kind }, client);
  return {
    error: page.error || (!items.length && landing.error),
    retry: page.error ? page.reload : landing.reload,
    items: items.slice(0, kind === 'movie' ? 4 : 3),
    // Decades exclude undated titles. Only a complete page gives an exact total.
    count: page.data?.next ? undefined : items.length,
    available: page.loading || !!page.error || !!items.length || landing.loading || !!landing.error || !!landing.data?.coming_soon?.items.length || !!landing.data?.stream_now?.length,
  };
}
