// The pieces of Home and the library (title pages use some too): a titled
// row of cards that scrolls sideways, the landscape "Continue watching"
// card, the filter chips, and rows filled from home rows or the catalog.

import { CardTitle } from './CardTitle';
import type { ComponentChildren } from 'preact';
import { useRef } from 'preact/hooks';
import type { Client } from '../api/client';
import { type Kind, listPath } from '../api/catalog';
import type { HomeItem, Items, Page, Sort } from '../api/types';
import { comingLabel, episodeNumbers, span } from '../lib/format';
import { guidePlayHref } from '../lib/guide';
import { useGet } from '../lib/hooks';
import { Link } from '../lib/router';
import { BackIcon } from './Icons';
import { Artwork, chip, GUTTER, NAV, playHref, POSTER_BADGE, PosterCard, Progress, WIDE_SIZES } from './ui';

export { GUTTER };

/** A poster's width in a row. */
export const POSTER_W = 'w-28 sm:w-40 flex-shrink-0';

/**
 * A heading, an optional "See all" link (or moreLabel's), and the cards in
 * a row that scrolls sideways by touch, trackpad or arrow keys; with a
 * mouse, the arrows at its ends page through it.
 */
export function Shelf({
  id,
  title,
  more,
  moreLabel = 'See all',
  eyebrow,
  children,
}: {
  id: string;
  title: string;
  more?: string;
  moreLabel?: string;
  /** A small label over the title. */
  eyebrow?: string;
  children: ComponentChildren;
}) {
  const scroller = useRef<HTMLUListElement>(null);
  const page = (dir: 1 | -1) => {
    const el = scroller.current;
    if (el) el.scrollBy({ left: dir * el.clientWidth * 0.8, behavior: 'smooth' });
  };
  return (
    <section aria-labelledby={'shelf-' + id} class="group/shelf relative">
      <div class={'flex items-baseline justify-between gap-4 mb-1 ' + GUTTER}>
        <div>
          {eyebrow && <p class="eyebrow text-[11px] sm:text-xs">{eyebrow}</p>}
          <h2 id={'shelf-' + id} class="text-[22px] sm:text-[26px] font-semibold leading-tight text-gray-100">
            {title}
          </h2>
        </div>
        {more && (
          <Link
            href={more}
            class="text-[13px] sm:text-sm font-semibold text-gray-400 hover:text-white py-2 -my-2"
            aria-label={`${moreLabel}: ${title}`}
          >
            {moreLabel} <span aria-hidden="true">›</span>
          </Link>
        )}
      </div>
      <ul ref={scroller} class={'shelf flex gap-2.5 sm:gap-3.5 overflow-x-auto py-2 ' + GUTTER}>
        {children}
      </ul>
      {/* Mouse-only: keyboards and remotes move card to card. */}
      {(['left', 'right'] as const).map((side) => (
        <button
          key={side}
          type="button"
          tabIndex={-1}
          aria-hidden="true"
          onClick={() => page(side === 'left' ? -1 : 1)}
          class={
            'hidden sm:[@media(hover:hover)]:flex absolute bottom-2 top-9 w-10 items-center justify-center text-white bg-ink/70 opacity-0 group-hover/shelf:opacity-100 hover:bg-ink/90 transition-opacity ' +
            (side === 'left' ? 'left-0' : 'right-0')
          }
        >
          <BackIcon class={'w-7 h-7' + (side === 'right' ? ' rotate-180' : '')} />
        </button>
      ))}
    </section>
  );
}

/** How far through a continue-watching item is, 0 to 100. */
export function percent(it: HomeItem): number {
  if (!it.duration_ms) return 0;
  return ((it.position_ms ?? 0) / it.duration_ms) * 100;
}

/** The line under a continue-watching card: "1h 45m of 2h 24m", or an episode's "E5 · 14m left". */
export function resumeLine(it: HomeItem): string {
  const pos = it.position_ms ?? 0;
  if (it.kind === 'episode') {
    const left = it.duration_ms ? `${span(it.duration_ms - pos, true)} left` : '';
    return [episodeNumbers(it.season, it.number), left].filter(Boolean).join(' · ');
  }
  return it.duration_ms ? `${span(pos)} of ${span(it.duration_ms, true)}` : span(pos);
}

/** A landscape card that resumes the item where it was left. */
export function ResumeCard({ item }: { item: HomeItem }) {
  const sub = resumeLine(item);
  return (
    <li class="w-56 sm:w-[300px] flex-shrink-0">
      <Link {...NAV} href={playHref(item.ref, item.position_ms ?? 0)} class="card group block rounded-lg">
        <span class="relative block aspect-video rounded-lg overflow-hidden bg-white/5">
          <Artwork src={item.image} title={item.title} named={false} class="object-cover object-[50%_25%]" sizes={WIDE_SIZES} />
          <Progress pct={percent(item)} />
        </span>
        <CardTitle>{item.title}</CardTitle>
        {sub && <span class="block text-[11px] sm:text-xs text-gray-400">{sub}</span>}
      </Link>
    </li>
  );
}

/** A filter chip: a link that keeps the page's place in the URL. */
export function Chip({ href, on, children }: { href: string; on: boolean; children: ComponentChildren }) {
  return (
    <Link
      {...NAV}
      href={href}
      aria-current={on ? 'true' : undefined}
      class={chip(on)}
    >
      {children}
    </Link>
  );
}

/**
 * Where a home card goes: a channel or an episode plays (neither has a
 * page of its own), the rest open their page.
 */
export function cardHref(it: HomeItem): string | undefined {
  if (it.kind === 'channel') return guidePlayHref(it.ref);
  if (it.kind === 'episode') return playHref(it.ref);
  if (it.kind === 'recording') return playHref(it.ref, it.position_ms ?? 0);
  return undefined;
}

/**
 * A row while it loads: the heading at once, and cards laid out as the
 * row's will be (a wide card's two lines under it too), so nothing moves
 * when it fills; the cards themselves show only after 180 ms (.skeleton).
 */
export function SkeletonShelf({ id, title, wide }: { id: string; title: string; wide?: boolean }) {
  return (
    <Shelf id={id} title={title}>
      {Array.from({ length: 8 }, (_, i) => (
        <li key={i} class={wide ? 'w-56 sm:w-[300px] flex-shrink-0' : POSTER_W} aria-hidden="true">
          <span class={'skeleton block ' + (wide ? 'rounded-xl aspect-video' : 'rounded-lg aspect-[2/3]')} />
          {wide && (
            <>
              <span class="block mt-1.5 text-[13px] sm:text-sm">&nbsp;</span>
              <span class="block text-[11px] sm:text-xs">&nbsp;</span>
            </>
          )}
        </li>
      ))}
    </Shelf>
  );
}

/** A poster's corner mark in a source's shelf: YOURS for a media library the server holds, STREAM for a stream. */
export function OwnedBadge({ owned }: { owned: boolean }) {
  return (
    <span class={POSTER_BADGE + (owned ? 'bg-owned text-owned-text' : 'bg-black/70 text-gray-100')}>
      {owned ? 'Yours' : 'Stream'}
    </span>
  );
}

/**
 * A row of posters; with badges, each that says whether it is owned
 * carries OwnedBadge, unless it is yet to come out: then the poster's own
 * release date (ReleaseBadge) is its badge instead.
 */
export function PosterShelf({
  client,
  id,
  title,
  items,
  more,
  badges,
  eyebrow,
}: {
  id: string;
  title: string;
  items: HomeItem[];
  client?: Client;
  more?: string;
  badges?: boolean;
  eyebrow?: string;
}) {
  if (!items.length) return null;
  return (
    <Shelf id={id} title={title} more={more} eyebrow={eyebrow}>
      {items.map((it) => (
        <li key={it.ref} class={'relative ' + POSTER_W}>
          <PosterCard client={client} item={it} href={cardHref(it)} />
          {badges && it.owned !== undefined && !comingLabel(it) && !it.streams && <OwnedBadge owned={it.owned} />}
        </li>
      ))}
    </Shelf>
  );
}

/** A row from GET /movies or /series; it leaves itself out when empty or failing. */
export function ListShelf({
  id,
  title,
  kind,
  sort,
  genre,
  more,
  exclude,
  client,
}: {
  id: string;
  title: string;
  kind: Kind;
  sort: Sort;
  genre?: string;
  more?: string;
  /** A ref to leave out: the title page the row is on. */
  exclude?: string;
  client?: Client;
}) {
  const page = useGet<Page>(listPath(kind), { sort, genre, limit: 20 }, client);
  if (page.loading) return <SkeletonShelf id={id} title={title} />;
  return <PosterShelf client={client} id={id} title={title} items={(page.data?.items ?? []).filter((it) => it.ref !== exclude)} more={more} />;
}


/**
 * "More like this" for a film or series, from GET /items/{ref}/similar.
 * When the server suggests nothing (recommendations off, say) or fails,
 * it falls back to the best rated of the same genre, if there is one.
 */
export function SimilarShelf({ id, title, kind, itemRef, genre, client }: { id: string; title: string; kind: Kind; itemRef: string; genre?: string; client?: Client }) {
  const similar = useGet<Items>('/items/' + encodeURIComponent(itemRef) + '/similar', { limit: 20 }, client);
  if (similar.loading) return <SkeletonShelf id={id} title={title} />;
  const items = (similar.data?.items ?? []).filter((it) => it.ref !== itemRef);
  if (items.length) return <PosterShelf client={client} id={id} title={title} items={items} badges />;
  return genre ? <ListShelf id={id} title={title} kind={kind} sort="rating" genre={genre} exclude={itemRef} client={client} /> : null;
}
