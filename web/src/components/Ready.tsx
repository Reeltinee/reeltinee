import { useEffect, useState } from 'preact/hooks';
import type { Client } from '../api/client';
import type { Home, HomeItem } from '../api/types';
import { usePreview } from '../lib/dock';
import { readyItems } from '../lib/home';
import { homeRowOrder } from '../lib/homeRows';
import { forgetGets, useGet } from '../lib/hooks';
import { usePrefs } from '../lib/prefs';
import { dismissReady, markReadySeen } from '../lib/ready';
import { useSession } from '../lib/session';
import { CloseIcon } from './Icons';
import { cardHref, POSTER_W, Shelf } from './Shelf';
import { PosterCard } from './ui';

/**
 * A Ready for you card: the poster, why it's here (the server's body: "In the
 * library now", "Your recording finished", "New episode: S2 E5"), and a button
 * that takes it off the row.
 */
export function ReadyCard({ item, onDismiss, client }: { item: HomeItem; client: Client; onDismiss: () => void }) {
  const body = item.ready?.body ?? '';
  // The notification can repeat the episode title already in the link.
  const suffix = ' · ' + item.title;
  const why = item.kind === 'episode' && body.endsWith(suffix) ? body.slice(0, -suffix.length) : body;
  const name = item.kind === 'episode' && item.series_title ? item.series_title : item.title;
  return (
    <li class={'relative group ' + POSTER_W}>
      <PosterCard client={client} item={item} href={cardHref(item)} />
      <button
        type="button"
        onClick={onDismiss}
        aria-label={`Dismiss ${name}`}
        title="Dismiss"
        class="absolute top-1.5 right-1.5 flex items-center justify-center size-[44px] rounded-full bg-black/70 text-gray-100 sm:[@media(hover:hover)]:opacity-0 group-hover:opacity-100 focus-visible:opacity-100 hover:bg-black/90"
      >
        <CloseIcon class="w-4 h-4" />
      </button>
      {why && <span class="block text-[11px] sm:text-xs text-accent wrap-anywhere">{why}</span>}
    </li>
  );
}

// Reuse Home's library checks only when there is a notice to place.
export function RecordingNotices({ client }: { client: Client }) {
  const home = useGet<Home>('/home', undefined, client);
  if (!homeRowOrder(usePrefs().home_rows).includes('ready_for_you')) return null;
  const items = readyItems(home.data).filter((it) => it.kind === 'recording');
  return items.length ? <RecordingShelf items={items} client={client} /> : null;
}

function RecordingShelf({ items, client }: { items: HomeItem[]; client: Client }) {
  const movies = usePreview('movie', client), shows = usePreview('series', client);
  const inSuggestions = useSession().me?.library !== 'not_connected' && (movies.available || shows.available);
  const [dismissed, setDismissed] = useState<ReadonlySet<string>>(new Set());
  useEffect(() => {
    if (!inSuggestions) markReadySeen(client);
  }, [inSuggestions, client]);
  const visible = items.filter((it) => !dismissed.has(it.ready!.id));
  if (inSuggestions || !visible.length) return null;
  async function dismiss(id: string) {
    setDismissed((prev) => new Set(prev).add(id));
    try {
      await dismissReady(id, client);
      forgetGets(client, '/home');
    } catch {
      setDismissed((prev) => { const next = new Set(prev); next.delete(id); return next; });
    }
  }
  return <Shelf id="ready_for_you" title="Ready for you">
    {visible.map((it) => <ReadyCard client={client} key={it.ready!.id} item={it} onDismiss={() => void dismiss(it.ready!.id)} />)}
  </Shelf>;
}
