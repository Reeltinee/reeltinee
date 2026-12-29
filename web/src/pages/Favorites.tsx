import { RecordingNotices } from '../components/Ready';
import { pageTitle } from '../brand/theme';
import { useEffect } from 'preact/hooks';
import { api, type Client } from '../api/client';
import type { Kind } from '../api/catalog';
import { Chip } from '../components/Shelf';
import { ChannelList } from '../components/ChannelList';
import type { DVRInfo } from '../api/types';
import { useGet } from '../lib/hooks';
import { ErrorBox, useCurrentTab } from '../components/ui';
import { Recordings } from './Recordings';
import { Link } from '../lib/router';
import { arrowNav } from '../lib/spatial';
import { FavoritesGrid } from './Library';

export const FAVORITES = '/favorites';

const CHIPS: { kind: Kind | undefined; label: string }[] = [
  { kind: undefined, label: 'All' },
  { kind: 'movie', label: 'Movies' },
  { kind: 'series', label: 'Shows' },
];

/** The ?kind= of the page: a film or show kind, or undefined for both. */
export function favoritesKind(query: URLSearchParams): Kind | undefined {
  const k = query.get('kind');
  return k === 'movie' || k === 'series' ? k : undefined;
}

export function FavoritesPage({ query, client = api }: { query: URLSearchParams; client?: Client }) {
  useEffect(() => {
    document.title = pageTitle('Saved');
  }, []);
  const kind = favoritesKind(query);
  const access = useGet<DVRInfo>('/dvr', undefined, client, { fresh: true });
  const recordings = access.data?.enabled;
  const requested = query.get('tab');
  const tab = requested === 'recordings' && recordings === false ? null : requested;
  const tabs = useCurrentTab(tab);
  return (
    <div class="min-w-0" onKeyDown={arrowNav}>
      <header class="wall-head">
        <h1 class="place-name">Saved</h1>
        <nav ref={tabs} class="words" aria-label="Saved">
          <Link href="/favorites" aria-current={!tab ? 'page' : undefined}>Movies and shows</Link>
          <Link href="/favorites?tab=channels" aria-current={tab === 'channels' ? 'page' : undefined}>Channels</Link>
          {(recordings || tab === 'recordings') && <Link href="/favorites?tab=recordings" aria-current={tab === 'recordings' ? 'page' : undefined}>Recordings</Link>}
        </nav>
      </header>
      <div class="wall-body">
      {recordings && <RecordingNotices client={client} />}
      {tab === 'channels' ? <ChannelList saved client={client} /> : tab === 'recordings' ? (
        access.loading ? <p role="status">Loading recordings…</p>
          : access.error ? <ErrorBox retry={access.reload}>{access.error}</ErrorBox>
          : <Recordings saved={access.data} client={client} />
      ) : <>
      <nav aria-label="Kind" class="mt-3 mb-5">
        <ul class="flex flex-wrap gap-2 sm:gap-2.5">
          {CHIPS.map((c) => (
            <li key={c.label}>
              <Chip href={FAVORITES + (c.kind ? '?kind=' + c.kind : '')} on={kind === c.kind}>
                {c.label}
              </Chip>
            </li>
          ))}
        </ul>
      </nav>
      <FavoritesGrid key={kind ?? 'all'} kind={kind} client={client} title={kind === 'movie' ? 'Movies' : kind === 'series' ? 'Shows' : 'Movies and shows'} />
      </>}
      </div>
    </div>
  );
}
