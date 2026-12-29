// A collection's description and optional wide artwork sit beside each other
// above the poster wall, in the source's own order.
import { pageTitle } from '../brand/theme';
import { useEffect, useState } from 'preact/hooks';
import { api, type Client } from '../api/client';
import type { CollectionDetail } from '../api/types';
import { BTN_SECONDARY, ErrorBox, NAV, PageTitle, POSTER_GRID, PosterCard } from '../components/ui';
import { useGet } from '../lib/hooks';
import { COLLECTION_SIZES, imageSizes } from '../lib/images';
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
  const library = (
    <Link {...NAV} href="/" class={BTN_SECONDARY}>
      Home
    </Link>
  );

  return (
    <div class="min-w-0" onKeyDown={arrowNav}>
      <header class="collection-head" data-testid={wide ? 'collection-art' : undefined}>
        <div>
          <PageTitle class="place-name">{c?.name ?? 'Collection'}</PageTitle>
          {line && <p>{line}</p>}
          {c?.overview && <p>{c.overview}</p>}
          <div class="mt-3">{library}</div>
        </div>
        {wide && <img {...imageSizes(wide, COLLECTION_SIZES)} src={wide} alt="" decoding="async" onError={() => setFailed(wide)} />}
      </header>
      <ErrorBox class="mb-4" retry={got.reload}>{got.error}</ErrorBox>
      {got.loading ? (
        <div class={POSTER_GRID} role="status" aria-label="Loading the collection">
          {Array.from({ length: 6 }, (_, i) => (
            <div key={i} class="aspect-[2/3] rounded-lg skeleton" />
          ))}
        </div>
      ) : c?.items?.length ? (
        <ul class={POSTER_GRID}>
          {c.items.map((it) => (
            <li key={it.ref}>
              <PosterCard client={client} item={it} />
            </li>
          ))}
        </ul>
      ) : (
        c && <p class="text-gray-400 py-8">Nothing in this collection that you can see.</p>
      )}
    </div>
  );
}
