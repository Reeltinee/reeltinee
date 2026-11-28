// A collection (a Jellyfin or Emby BoxSet), from the library's landing:
// its name, how many it has and how many the server holds, then its films
// and series in the source's order (GET /collections/{ref}).

import { pageTitle } from '../brand/theme';
import { useEffect } from 'preact/hooks';
import { api, type Client } from '../api/client';
import type { CollectionDetail } from '../api/types';
import { BTN_SECONDARY, ErrorBox, NAV, PageTitle, POSTER_GRID, PosterCard } from '../components/ui';
import { useGet } from '../lib/hooks';
import { Link } from '../lib/router';
import { arrowNav } from '../lib/spatial';
import { collectionLine, LIBRARY } from './Library';

export function CollectionPage({ ref_, client = api }: { ref_: string; client?: Client }) {
  const got = useGet<CollectionDetail>('/collections/' + encodeURIComponent(ref_), undefined, client);
  const c = got.data;

  useEffect(() => {
    document.title = pageTitle(c?.name ?? 'Collection');
  }, [c?.name]);

  return (
    <div class="min-w-0" onKeyDown={arrowNav}>
      <div class="flex flex-wrap items-center justify-between gap-2 mb-4">
        <div>
          <PageTitle>{c?.name ?? 'Collection'}</PageTitle>
          {c && <p class="text-sm text-gray-400 mt-1">{[collectionLine(c), c.source?.name].filter(Boolean).join(' · ')}</p>}
        </div>
        <Link {...NAV} href={LIBRARY} class={BTN_SECONDARY}>
          Library
        </Link>
      </div>
      <ErrorBox class="mb-4" retry={got.reload}>{got.error}</ErrorBox>
      {got.loading ? (
        <div class={POSTER_GRID} role="status" aria-label="Loading the collection">
          {Array.from({ length: 6 }, (_, i) => (
            <div key={i} class="aspect-[2/3] rounded-lg bg-white/5 animate-pulse" />
          ))}
        </div>
      ) : c?.items?.length ? (
        <ul class={POSTER_GRID}>
          {c.items.map((it) => (
            <li key={it.ref}>
              <PosterCard item={it} />
            </li>
          ))}
        </ul>
      ) : (
        c && <p class="text-gray-400 py-8">Nothing in this collection that you can see.</p>
      )}
    </div>
  );
}
