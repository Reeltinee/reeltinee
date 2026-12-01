// rowOf, the items of one of GET /home's rows, as Home (pages/Home.tsx) and
// the Library (pages/Library.tsx) show them.

import type { Home, HomeItem } from '../api/types';

// A favorite channel belongs to the guide (Settings, Live TV & Home), not among the posters.
export const rowOf = (home: Home | undefined, id: string): HomeItem[] =>
  (home?.rows.find((r) => r.id === id)?.items ?? []).filter((it) => id !== 'favorites' || it.kind !== 'channel');
