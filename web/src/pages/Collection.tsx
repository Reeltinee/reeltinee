// A collection (a Jellyfin or Emby BoxSet), from the library's landing:
// its name, how many it has and how many the server holds, then its films
// and series in the source's order (GET /collections/{ref}). With wide
// artwork from the server (backdrop), the name, that line and the
// collection's description sit on a hero band over it.

import { pageTitle } from '../brand/theme';
import { useEffect, useState } from 'preact/hooks';
import { api, type Client } from '../api/client';
import type { CollectionDetail } from '../api/types';
import { BTN_SECONDARY, ErrorBox, NAV, PageTitle, POSTER_GRID, PosterCard } from '../components/ui';
import { useGet } from '../lib/hooks';
import { Link } from '../lib/router';
import { arrowNav } from '../lib/spatial';
import { collectionLine } from './Library';

export function CollectionPage({ ref_, client = api }: { ref_: string; client?: Client }) {
  const got = useGet<CollectionDetail>('/collections/' + encodeURIComponent(ref_), undefined, client);
  const c = got.data;

  useEffect(() => {
    document.title = pageTitle(c?.name ?? 'Collection');
  }, [c?.name]);

  const [failed, setFailed] = useState('');
  const wide = c?.backdrop && failed !== c.backdrop ? c.backdrop : undefined;
  const line = c ? [collectionLine(c), c.source?.name].filter(Boolean).join(' · ') : '';
  // Collections are a Home row (owner, 2026-12-11).
  const library = (
    <Link {...NAV} href="/" class={BTN_SECONDARY}>
      Home
    </Link>
  );

  return (
    <div class="min-w-0" onKeyDown={arrowNav}>
      {c && wide ? (
        <header class="relative mb-6 flex min-h-[220px] sm:min-h-[340px] items-end overflow-hidden rounded-xl bg-white/5" data-testid="collection-hero">
          <img src={wide} alt="" class="absolute inset-0 w-full h-full object-cover object-[50%_25%]" decoding="async" onError={() => setFailed(wide)} />
          <div class="detail-shade absolute inset-0" />
          <div class="relative flex flex-col gap-2 p-5 sm:p-8 max-w-2xl">
            <PageTitle>{c.name}</PageTitle>
            {line && <p class="text-sm text-gray-300">{line}</p>}
            {c.overview && <p class="text-sm sm:text-base leading-normal text-gray-200 line-clamp-3">{c.overview}</p>}
            <div class="mt-2">{library}</div>
          </div>
        </header>
      ) : (
        <div class="flex flex-wrap items-center justify-between gap-2 mb-4">
          <div>
            <PageTitle>{c?.name ?? 'Collection'}</PageTitle>
            {line && <p class="text-sm text-gray-400 mt-1">{line}</p>}
            {c?.overview && <p class="text-sm text-gray-300 mt-2 max-w-2xl line-clamp-3">{c.overview}</p>}
          </div>
          {library}
        </div>
      )}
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
