// The library's hero and resume rows, which Home (pages/Home.tsx) shows:
// one title large (what was being watched, else the newest), Continue
// watching and Recordings. The library itself is pages/Library.tsx.

import { useEffect, useState } from 'preact/hooks';
import type { Client } from '../api/client';
import type { Detail, Home, HomeItem } from '../api/types';
import { PlayIcon } from '../components/Icons';
import { ResumeCard, Shelf } from '../components/Shelf';
import { PhoneHeader } from '../components/Shell';
import { NAV, playHref, tint } from '../components/ui';
import { rating, runtime, span } from '../lib/format';
import { Link } from '../lib/router';

export type Show = 'all' | 'movies' | 'series' | 'favorites';

/** Whether a home row item belongs under a chip: an episode counts as series. */
function fits(it: HomeItem, show: Show): boolean {
  if (show === 'movies') return it.kind === 'movie';
  if (show === 'series') return it.kind === 'series' || it.kind === 'episode';
  return it.kind !== 'channel';
}

// A favorite channel belongs to the guide (Settings, Live TV & Home), not among the posters.
export const rowOf = (home: Home | undefined, id: string): HomeItem[] =>
  (home?.rows.find((r) => r.id === id)?.items ?? []).filter((it) => id !== 'favorites' || it.kind !== 'channel');

/** The title the hero shows: the newest one being watched, else the newest added. */
export function pickHero(home: Home | undefined, show: Show): { item: HomeItem; resuming: boolean } | undefined {
  const cont = rowOf(home, 'continue_watching').find((it) => fits(it, show));
  if (cont) return { item: cont, resuming: true };
  const recent = rowOf(home, 'recently_added').find((it) => fits(it, show));
  return recent ? { item: recent, resuming: false } : undefined;
}

const itemPath = (ref: string) => '/items/' + encodeURIComponent(ref);

interface Art {
  /** The title's own details. */
  self?: Detail;
  /** An episode's series. */
  show?: Detail;
  backdrop?: string;
}

// The heroes' details found so far, shown at once when Watch is opened again.
const arts = new WeakMap<Client, Map<string, Art>>();

/**
 * The hero's details: the title's own, and for an episode its series',
 * walking up through parents (an episode's may be its season) for a
 * backdrop when the title has none.
 */
function useArt(item: HomeItem | undefined, client: Client): Art {
  const ref = item?.ref;
  const seen = () => (ref ? arts.get(client)?.get(ref) : undefined) ?? {};
  const [art, setArt] = useState<Art>(seen);
  useEffect(() => {
    setArt(seen());
    if (!item) return;
    const ac = new AbortController();
    void (async () => {
      const chain: Detail[] = [];
      let next: string | undefined = item.ref;
      try {
        while (next && chain.length < 3) {
          const d: Detail = await client.get<Detail>(itemPath(next), { signal: ac.signal });
          chain.push(d);
          const found = chain.some((c) => c.backdrop) && (item.kind !== 'episode' || chain.some((c) => c.kind === 'series'));
          next = found ? undefined : d.parent || (chain.length === 1 ? item.parent : undefined);
        }
      } catch {
        // The hero makes do with what it has: the home row's item at least.
      }
      if (ac.signal.aborted) return;
      const found = { self: chain[0], show: chain.find((c) => c.kind === 'series'), backdrop: chain.find((c) => c.backdrop)?.backdrop };
      if (chain.length) {
        let m = arts.get(client);
        if (!m) arts.set(client, (m = new Map()));
        if (m.size >= 50) m.clear();
        m.set(item.ref, found);
      }
      setArt(found);
    })();
    return () => ac.abort();
    // ref stands for the item.
  }, [ref, client]);
  return art;
}

/** The hero's height, and its skeleton's. */
export const HERO_H = 'h-[clamp(430px,66svh,520px)] sm:h-[clamp(440px,70svh,640px)]';

/**
 * A title's hero. `priority` (the default) fetches its art first; a
 * carousel's slides after the first pass false, so the art of slides yet
 * to show waits behind the page's.
 */
export function Hero({
  item,
  resuming,
  client,
  titleId = 'hero-title',
  priority = true,
}: {
  item: HomeItem;
  resuming: boolean;
  client: Client;
  titleId?: string;
  priority?: boolean;
}) {
  const { self, show, backdrop } = useArt(item, client);
  const [failed, setFailed] = useState('');
  const episode = item.kind === 'episode';
  const title = episode ? (show?.title ?? item.title) : (self?.title ?? item.title);
  const d = self ?? item;
  const r = rating(d.rating);
  const meta = episode
    ? [show && item.number ? `Episode ${item.number}` : '', show ? item.title : '', runtime(self?.runtime_seconds)]
    : [d.year ? String(d.year) : '', runtime(self?.runtime_seconds), r ? `★ ${r}` : '', (d.genres ?? []).slice(0, 2).join(', ')];
  const overview = self?.overview || show?.overview;
  const poster = self?.image || item.image || show?.image;
  const resumeMs = resuming ? (item.position_ms ?? 0) : (self?.resume_seconds ?? 0) * 1000;
  const wide = backdrop && failed !== backdrop ? backdrop : undefined;
  const load = priority ? ({ fetchpriority: 'high' } as const) : ({ fetchpriority: 'low', loading: 'lazy' } as const);
  const info = item.kind === 'movie' ? '/movies/' + item.ref : item.kind === 'series' ? '/series/' + item.ref : show ? '/series/' + show.ref : '';

  return (
    <section aria-labelledby={titleId} class={'relative overflow-hidden ' + HERO_H} style={{ backgroundColor: tint(title, 20) }}>
      {wide ? (
        <img src={wide} alt="" class="absolute inset-0 w-full h-full object-cover object-[50%_20%]" decoding="async" {...load} onError={() => setFailed(wide)} />
      ) : (
        poster && (
          <>
            {/* No backdrop: the poster's own colours, blurred, and on a wide screen the poster itself. */}
            <img src={poster} alt="" class="absolute inset-0 w-full h-full object-cover scale-125 blur-2xl opacity-50" decoding="async" {...load} />
            <img
              src={poster}
              alt=""
              class="hidden md:block absolute right-12 bottom-14 h-[62%] aspect-[2/3] object-cover rounded-lg shadow-2xl shadow-black/60"
              decoding="async"
              {...load}
            />
          </>
        )
      )}
      <div class="hero-shade absolute inset-0" />
      <PhoneHeader class="sm:hidden absolute top-0 inset-x-0 px-4 pt-[calc(0.875rem+env(safe-area-inset-top))]" />
      <div class="absolute inset-x-4 bottom-[22px] sm:left-12 sm:right-auto sm:bottom-14 sm:w-[600px] sm:max-w-[calc(100%-6rem)] flex flex-col gap-2.5 sm:gap-3.5">
        <p class="eyebrow text-xs sm:text-[14px]">
          {resuming ? 'Continue watching' : 'Recently added'}
        </p>
        {/* Sized to the screen's height, and smaller for a long title, so it stays clear of the top bar on a short screen. */}
        <h1
          id={titleId}
          class={`text-[38px] ${title.length > 24 ? 'sm:text-[clamp(30px,5.4svh,44px)]' : 'sm:text-[clamp(34px,6.8svh,60px)]'} font-bold leading-[1.02] line-clamp-3 sm:line-clamp-2 break-words`}
        >
          {title}
        </h1>
        <p class="text-[13px] sm:text-[15px] text-gray-300">{meta.filter(Boolean).join(' · ')}</p>
        {overview && <p class="hidden sm:block sm:line-clamp-3 text-[15px] leading-normal text-gray-300">{overview}</p>}
        <div class="flex gap-2.5 sm:gap-3 mt-1 sm:mt-1.5">
          {item.kind === 'series' ? (
            <Link {...NAV} href={info} class="hero-btn bg-action text-action-text hover:brightness-110">
              <PlayIcon />
              Episodes
            </Link>
          ) : (
            <Link {...NAV} href={playHref(item.ref, resumeMs)} class="hero-btn bg-action text-action-text hover:brightness-110">
              <PlayIcon />
              {resumeMs > 0 ? `Resume from ${span(resumeMs)}` : 'Play'}
            </Link>
          )}
          {info && item.kind !== 'series' && (
            <Link {...NAV} href={info} class="hero-btn btn-outline backdrop-blur-sm">
              More info
            </Link>
          )}
        </div>
      </div>
    </section>
  );
}

export function ContinueShelf({ items }: { items: HomeItem[] }) {
  if (!items.length) return null;
  return (
    <Shelf id="continue_watching" title="Continue watching">
      {items.map((it) => (
        <ResumeCard key={it.ref} item={it} />
      ))}
    </Shelf>
  );
}

/** The DVR's finished recordings the caller sees, newest first; the server sends the row only while the DVR is on. */
export function RecordingsShelf({ home }: { home: Home | undefined }) {
  const items = rowOf(home, 'recordings');
  if (!items.length) return null;
  const title = home?.rows.find((r) => r.id === 'recordings')?.title ?? 'Recordings';
  return (
    <Shelf id="recordings" title={title} more="/recordings">
      {items.map((it) => (
        <ResumeCard key={it.ref} item={it} />
      ))}
    </Shelf>
  );
}
