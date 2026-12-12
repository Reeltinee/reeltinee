// Home, "what should I watch now?", where the app opens (owner; rows from 2026-12-01; Ready for you second from
// 2026-12-08: what became ready for you, the owner's pick of a badge and a row): one Continue Watching row of
// 16:9 cards (what you were watching, the next episode of each series, then
// your channels live now), then Unfinished series (with Start a series
// after), Your channels, Favorites, Top rated you haven't seen, New films
// and New episodes, then Because you watched (a row for each film or series
// the server picked, last by default: shown since the owner's 2026-12-08 pick,
// replacing the 2026-11-29 layout that left it off). On a computer
// the card focused or under the pointer shows its backdrop and title above
// the row; a phone has the row alone. The full lineup is under Live TV,
// recordings too, and Coming soon is under Movies and Shows. Favorites shows its first
// few with a See all tile to the Favorites page (owner, 2026-12-11); the library's featured
// lists and Collections are Home rows too. Today's pick, the one
// title the server chooses a day, is a wide card, at the bottom by default
// (owner, 2026-12-08). Each person orders and
// hides these rows in Settings (lib/homeRows.ts; the account's home_rows).
//
// What's on comes from GET /channels/{ref}/now, a request per channel (a
// dozen or so at most), asked again as programs end. Which cards and
// channels are lib/home.ts's.

import { pageTitle } from '../brand/theme';
import { Fragment, type ComponentChildren } from 'preact';
import { useEffect, useMemo, useState } from 'preact/hooks';
import { api, type Client } from '../api/client';
import { getNowNexts, NOW_NEXT_BATCH } from '../api/guide';
import type { Detail, Home, HomeItem, Item, Landing, NowNext } from '../api/types';
import { cardHref, GUTTER, percent, POSTER_W, PosterShelf, resumeLine, Shelf, SkeletonShelf } from '../components/Shelf';
import { CloseIcon } from '../components/Icons';
import { PhoneHeader } from '../components/Shell';
import { Artwork, BTN_PRIMARY, ErrorBox, LINK, NAV, playHref, Poster, PosterCard, Progress, tint, titleHref } from '../components/ui';
import { guidePlayHref, setLastChannel } from '../lib/guide';
import { timeOfDay } from '../lib/format';
import { clientMemo, useClock, useGet } from '../lib/hooks';
import {
  continueCards,
  favoriteChannels,
  favoriteTitles,
  liveCards,
  newTitles,
  progressOf,
  readyItems,
  recentChannels,
  refreshIn,
  rowLiveRefs,
  startLine,
  startSeries,
  topRatedUnseen,
  unfinishedSeries,
  yourChannelRefs,
  becauseRows,
  todaysPick,
  type ContinueCard,
  type LiveCard,
} from '../lib/home';
import { homeRowOrder, type HomeRowId } from '../lib/homeRows';
import { markIntroReady } from '../lib/intro';
import { dismissReady, markReadySeen } from '../lib/ready';
import { usePrefs, usePrefsStatus } from '../lib/prefs';
import { useSession } from '../lib/session';
import { personKey } from '../lib/profiles';
import { FirstRun, wantsFirstRun } from '../components/FirstRun';
import { Link } from '../lib/router';
import { SportsNowShelf } from './Sports';
import { arrowNav } from '../lib/spatial';
import { CollectionCard, featuredLists, gridHref } from './Library';
import { FAVORITES } from './Favorites';

/** How often the progress bars move. */
const TICK_MS = 30_000;

interface NowNexts {
  nn: ReadonlyMap<string, NowNext>;
  /** The channels that have answered, or failed to. */
  settled: ReadonlySet<string>;
}

// What's on each channel as last seen (null: it failed), shown at once when Home is opened again.
const seen = (client: Client) => clientMemo<NowNext | null>(client, 'home.nowNext');

/** What's on each of refs, asked again as programs end. */
function useNowNexts(refs: string[], client: Client): NowNexts {
  const key = refs.join('\n');
  const cached = (): NowNexts => {
    const m = seen(client);
    const nn = new Map<string, NowNext>();
    const settled = new Set<string>();
    for (const r of refs) {
      const d = m?.get(r);
      if (d !== undefined) settled.add(r);
      if (d) nn.set(r, d);
    }
    return { nn, settled };
  };
  const [got, setGot] = useState<NowNexts>(cached);
  useEffect(() => {
    setGot(cached());
    if (!refs.length) return;
    const ac = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const load = () => {
      const m = seen(client);
      if (m.size >= 200) m.clear();
      // One request for the lot (NOW_NEXT_BATCH at a time), each batch shown as it answers.
      const batches: string[][] = [];
      for (let i = 0; i < refs.length; i += NOW_NEXT_BATCH) batches.push(refs.slice(i, i + NOW_NEXT_BATCH));
      const asks = batches.map((batch) =>
        getNowNexts(batch, client, ac.signal)
          // A failed batch counts as each channel failed, as one request each did.
          .catch(() => new Map<string, NowNext>())
          .then((got) => {
            const ds = batch.map((r) => got.get(r) ?? null);
            if (ac.signal.aborted) return ds;
            batch.forEach((r, i) => m.set(r, ds[i] ?? null));
            setGot((g) => {
              const nn = new Map(g.nn);
              const settled = new Set(g.settled);
              batch.forEach((r, i) => {
                const d = ds[i];
                if (d) nn.set(r, d);
                else nn.delete(r);
                settled.add(r);
              });
              return { nn, settled };
            });
            return ds;
          }),
      );
      void Promise.all(asks).then((all) => {
        if (ac.signal.aborted) return;
        const nn = all.flat().filter((d): d is NowNext => !!d);
        timer = setTimeout(load, nn.length ? refreshIn(nn, Date.now()) : 60_000);
      });
    };
    load();
    return () => {
      ac.abort();
      if (timer) clearTimeout(timer);
    };
    // key stands for refs.
  }, [key, client]);
  return got;
}

/** refs up to the first that hasn't answered yet. */
export function answered(refs: string[], settled: ReadonlySet<string>): string[] {
  const i = refs.findIndex((r) => !settled.has(r));
  return i < 0 ? refs : refs.slice(0, i);
}

/** A channel's name as the guide writes it: its number, then its name. */
const channelName = (c: Item) => (c.number ? c.number + ' ' : '') + c.title;

/** An up-next episode's second line: "S2 · The Title", or the title when the season isn't known. */
export function upNextLine(it: HomeItem): string {
  return it.season !== undefined && it.season !== null ? `S${it.season} · ${it.title}` : it.title;
}

/**
 * A live card's line: "Ends 5:00 PM · next The Title"; for a channel with
 * nothing on in its guide, "Next at 6:00 PM · The Title", or "Watch live".
 */
export function liveLine(c: LiveCard): string {
  if (!c.now) return c.next ? `Next at ${timeOfDay(Date.parse(c.next.start))} · ${c.next.title}` : 'Watch live';
  const ends = `Ends ${timeOfDay(Date.parse(c.now.stop))}`;
  return c.next ? `${ends} · next ${c.next.title}` : ends;
}

/** Each card's label, as the row and the backdrop above it show it. */
const LABEL = { resume: 'Resume', next: 'Next episode', live: 'Live' } as const;

/** A card's title, line and where it goes. */
function about(c: ContinueCard): { key: string; title: string; line: string; href: string; label: string } {
  if (c.kind === 'live') {
    return { key: c.channel.ref, title: c.now?.title ?? c.channel.title, line: liveLine(c), href: guidePlayHref(c.channel.ref), label: `${LABEL.live} · ${channelName(c.channel)}` };
  }
  if (c.kind === 'next') {
    const series = c.item.series_title || c.item.title;
    return { key: c.item.ref, title: series, line: upNextLine(c.item), href: playHref(c.item.ref), label: LABEL.next };
  }
  return { key: c.item.ref, title: c.item.title, line: resumeLine(c.item), href: playHref(c.item.ref, c.item.position_ms ?? 0), label: LABEL.resume };
}

/** How far through what's on now is, in the live color (the resume bars are the progress color). */
function Airtime({ pct, class: cls }: { pct: number; class: string }) {
  return (
    <span
      class={'block rounded-full bg-white/25 overflow-hidden ' + cls}
      role="progressbar"
      aria-label="Program progress"
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(pct)}
    >
      <span class="block h-full bg-highlight" style={{ width: `${pct}%` }} />
    </span>
  );
}

/**
 * A live card's art: what's on's picture, chosen as the backdrop above the
 * row is (useLiveBackdrop: landscape only, never a portrait poster), with the
 * channel's logo in a corner; the logo alone, centered, without it.
 */
function LiveArt({ card }: { card: LiveCard }) {
  const [failed, setFailed] = useState('');
  const want = useLiveBackdrop(card);
  // The channel's own picture is the logo: shown whole, not as the art.
  const art = want && want !== card.channel.image && failed !== want ? want : undefined;
  return (
    <>
      <span class="absolute inset-0" style={{ backgroundColor: tint(card.channel.title, 24) }} />
      {art ? (
        <>
          <img src={art} alt="" class="absolute inset-0 w-full h-full object-cover" loading="lazy" decoding="async" data-testid="live-art" onError={() => setFailed(art)} />
          <Poster src={card.channel.image} alt="" class="absolute top-2 right-2 w-8 h-8 sm:w-10 sm:h-10 object-contain drop-shadow-lg" />
        </>
      ) : (
        <Poster src={card.channel.image} alt="" class="absolute inset-0 m-auto w-1/2 h-1/2 object-contain" />
      )}
    </>
  );
}

/**
 * A Continue Watching card: 16:9 art with its label (RESUME, NEXT EPISODE,
 * LIVE and the channel), a bar (how far you got, or how far through what's
 * on), then its title and line. Focus or the pointer on it tells the row.
 */
function RowCard({ card, now, onActive }: { card: ContinueCard; now: number; onActive: () => void }) {
  // The pointer resting on a card doesn't take the stage from a card the keyboard is on.
  const onHover = () => {
    if (!keyboardOnCard()) onActive();
  };
  const a = about(card);
  const live = card.kind === 'live';
  return (
    <li class="w-56 sm:w-[300px] flex-shrink-0">
      <Link
        {...NAV}
        href={a.href}
        onClick={live ? () => setLastChannel(card.channel.ref) : undefined}
        onFocus={onActive}
        onMouseEnter={onHover}
        class="card group block rounded-xl"
      >
        <span class="relative block aspect-video rounded-xl overflow-hidden bg-white/5">
          {live ? <LiveArt card={card} /> : <Artwork src={card.item.image} title={a.title} named={false} class="object-cover object-[50%_25%]" />}
          <span class="absolute inset-0 bg-gradient-to-b from-black/35 via-transparent to-black/45" />
          <span
            class={
              'absolute top-2 left-2 max-w-[calc(100%-3.5rem)] truncate px-[7px] py-[3px] rounded-md text-[10px] sm:text-[11px] font-extrabold uppercase tracking-[.08em] ' +
              (live ? 'bg-live text-live-text' : card.kind === 'next' ? 'bg-highlight text-ink' : 'bg-black/60 text-gray-100')
            }
            data-testid="card-label"
          >
            {a.label}
          </span>{' '}
          {/* The line under the card says as much, so the bar stays out of the card's name. */}
          <span aria-hidden="true">
            {live ? (
              card.now && <Airtime pct={progressOf(card.now, now)} class="absolute left-2 right-2 bottom-2 h-[3px] sm:h-1" />
            ) : (
              card.kind === 'resume' && <Progress pct={percent(card.item)} />
            )}
          </span>
        </span>{' '}
        <span class="block mt-1.5 text-[13px] sm:text-sm font-semibold text-gray-100 truncate">{a.title}</span>{' '}
        <span class="block text-[11px] sm:text-xs text-gray-400 truncate">{a.line}</span>
      </Link>
    </li>
  );
}

/** Whether keyboard focus (focus-visible) is on a card in a row. */
function keyboardOnCard(): boolean {
  const el = document.activeElement;
  if (!(el instanceof HTMLElement) || !el.classList.contains('card')) return false;
  try {
    return el.matches(':focus-visible');
  } catch {
    return true;
  }
}

// Titles' backdrops found so far, shown at once when Home is opened again.
const backdrops = (client: Client) => clientMemo<string | null>(client, 'home.backdrops');

/**
 * A title's 16:9 backdrop (never a poster): its own, else its parents'
 * (an episode's season, then the series), from GET /items/{ref}.
 */
function useBackdrop(ref: string | undefined, client: Client): string | undefined {
  const cached = () => (ref ? backdrops(client).get(ref) : undefined);
  const [got, setGot] = useState<string | null | undefined>(cached);
  useEffect(() => {
    setGot(cached());
    if (!ref || cached() !== undefined) return;
    let gone = false;
    void findBackdrop(ref, client).then((found) => {
      if (!gone) setGot(found);
    });
    return () => {
      gone = true;
    };
    // ref stands for the item.
  }, [ref, client]);
  return got ?? undefined;
}

/**
 * Looks for ref's backdrop: its own, else its parents'. Cards asking for
 * the same title share one search. A title found to have none is
 * remembered; one whose search failed is asked about again next time.
 */
export function findBackdrop(ref: string, client: Client): Promise<string | null> {
  const flights = clientMemo<Promise<string | null>>(client, 'home.backdropFlights');
  const flying = flights.get(ref);
  if (flying) return flying;
  const m = backdrops(client);
  const p = (async () => {
    let next: string | undefined = ref;
    let found: string | null = null;
    try {
      for (let i = 0; next && i < 3 && !found; i++) {
        const d: Detail = await client.get<Detail>('/items/' + encodeURIComponent(next));
        found = d.backdrop || null;
        next = d.parent;
      }
    } catch {
      // The backdrop makes do without for now (the card's color), and is asked for again later.
      return null;
    }
    if (m.size >= 100) m.clear();
    m.set(ref, found);
    return found;
  })().finally(() => flights.delete(ref));
  flights.set(ref, p);
  return p;
}

/** Wider than tall by this much counts as landscape (a 4:3 frame is 1.33). */
const LANDSCAPE = 1.2;
// Pictures measured so far: whether each is landscape (false for one that failed).
const measured = new Map<string, boolean>();

/** Whether a picture is landscape, measured once by loading it. */
function landscape(src: string): Promise<boolean> {
  const known = measured.get(src);
  if (known !== undefined) return Promise.resolve(known);
  return new Promise((ok) => {
    const img = new Image();
    const done = (wide: boolean) => {
      if (measured.size >= 200) measured.clear();
      measured.set(src, wide);
      ok(wide);
    };
    img.onload = () => done(img.naturalWidth > 0 && img.naturalWidth >= img.naturalHeight * LANDSCAPE);
    img.onerror = () => done(false);
    img.src = src;
  });
}

/** How the live art is measured: a seam for tests, which answer at once. */
export const artMeasure = { landscape };

/**
 * A live card's backdrop, 16:9 and never a portrait poster: what's on's
 * picture (the guide's frame) if it is landscape, else its wide art, else
 * the channel's picture if it is landscape; none for the plain color.
 */
export function useLiveBackdrop(card: LiveCard | undefined): string | undefined {
  const image = card?.now?.image;
  const backdrop = card?.now?.backdrop;
  const logo = card?.channel.image;
  const quick = () => {
    // Known at once: no flash of the color when the card was shown before.
    for (const [src, check] of [[image, true], [backdrop, false], [logo, true]] as const) {
      if (!src) continue;
      const wide = check ? measured.get(src) : true;
      if (wide === undefined) return undefined;
      if (wide) return src;
    }
    return undefined;
  };
  const [art, setArt] = useState<string | undefined>(quick);
  useEffect(() => {
    setArt(quick());
    if (!card) return;
    let gone = false;
    void (async () => {
      let pick: string | undefined;
      if (image && (await artMeasure.landscape(image))) pick = image;
      else if (backdrop) pick = backdrop;
      else if (logo && (await artMeasure.landscape(logo))) pick = logo;
      if (!gone) setArt(pick);
    })();
    return () => {
      gone = true;
    };
    // The three pictures stand for the card.
  }, [image, backdrop, logo]);
  return art;
}

/**
 * On a computer, above the row: the active card's backdrop, label, title,
 * line and bar. It repeats the card, so screen readers skip it.
 */
function RowBackdrop({ card, now, client }: { card: ContinueCard; now: number; client: Client }) {
  const a = about(card);
  const fetched = useBackdrop(card.kind === 'live' ? undefined : card.kind === 'next' ? card.item.series || card.item.ref : card.item.ref, client);
  const liveArt = useLiveBackdrop(card.kind === 'live' ? card : undefined);
  const art = card.kind === 'live' ? liveArt : fetched;
  const tintOf = card.kind === 'live' ? card.channel.title : a.title;
  return (
    <div
      aria-hidden="true"
      data-testid="row-backdrop"
      class="hidden sm:flex relative flex-col justify-end h-[clamp(320px,46svh,480px)] pt-[calc(5rem+env(safe-area-inset-top))] pb-6 px-12 overflow-hidden"
      style={{ backgroundColor: tint(tintOf, 18) }}
    >
      {art && <img key={art} src={art} alt="" class="absolute inset-0 w-full h-full object-cover object-[50%_30%]" decoding="async" data-testid="row-backdrop-art" />}
      <div class="detail-shade absolute inset-0" />
      <div class="relative max-w-[640px] flex flex-col gap-2">
        <p class={'eyebrow text-xs ' + (card.kind === 'live' ? 'text-accent' : '')}>{a.label}</p>
        <p class="text-6xl font-bold leading-none text-white truncate [font-family:var(--font-display)]">{a.title}</p>
        <p class="text-[15px] text-gray-200 truncate">{a.line}</p>
        {card.kind === 'live' ? (
          card.now && <Airtime pct={progressOf(card.now, now)} class="w-80 h-1" />
        ) : (
          card.kind === 'resume' && <Progress pct={percent(card.item)} class="relative w-80 rounded-full overflow-hidden" />
        )}
      </div>
    </div>
  );
}

/** Unfinished series: the series, its next episode under it; opens the series. */
function SeriesCard({ item }: { item: HomeItem }) {
  const series = item.series_title || item.title;
  const line = `Next: ${upNextLine(item)}`;
  return (
    <li class="w-56 sm:w-[300px] flex-shrink-0">
      <Link {...NAV} href={'/series/' + item.series} class="card group block rounded-xl">
        <span class="relative block aspect-video rounded-xl overflow-hidden bg-white/5">
          <Artwork src={item.image} title={series} named={false} class="object-cover object-[50%_25%]" />
        </span>
        <span class="block mt-1.5 text-[13px] sm:text-sm font-semibold text-gray-100 truncate">{series}</span>{' '}
        <span class="block text-[11px] sm:text-xs text-gray-400 truncate">{line}</span>
      </Link>
    </li>
  );
}

/** Start a series: the series, "Start S1 E1 · ★ 8.5" under it; opens the series. */
function StartCard({ item }: { item: HomeItem }) {
  return (
    <li class="w-56 sm:w-[300px] flex-shrink-0">
      <Link {...NAV} href={'/series/' + item.ref} class="card group block rounded-xl">
        <span class="relative block aspect-video rounded-xl overflow-hidden bg-white/5">
          <Artwork src={item.image} title={item.title} named={false} class="object-cover object-[50%_25%]" />
        </span>
        <span class="block mt-1.5 text-[13px] sm:text-sm font-semibold text-gray-100 truncate">{item.title}</span>{' '}
        <span class="block text-[11px] sm:text-xs text-gray-400 truncate">{startLine(item)}</span>
      </Link>
    </li>
  );
}

/**
 * A Ready for you card: the poster, why it's here (the server's body: "In the
 * library now", "Your recording finished", "New episode: S2 E5"), and a button
 * that takes it off the row.
 */
function ReadyCard({ item, onDismiss }: { item: HomeItem; onDismiss: () => void }) {
  const why = item.ready?.body ?? '';
  const name = item.kind === 'episode' && item.series_title ? item.series_title : item.title;
  return (
    <li class={'relative group ' + POSTER_W}>
      <PosterCard item={item} href={cardHref(item)} />
      <button
        type="button"
        onClick={onDismiss}
        aria-label={`Dismiss ${name}`}
        title="Dismiss"
        class="absolute top-1.5 right-1.5 flex items-center justify-center w-8 h-8 rounded-full bg-black/70 text-gray-100 sm:opacity-0 group-hover:opacity-100 focus-visible:opacity-100 hover:bg-black/90"
      >
        <CloseIcon class="w-4 h-4" />
      </button>
      <span class="block mt-1.5 text-[13px] sm:text-sm font-semibold text-gray-100 truncate">{name}</span>
      {why && <span class="block text-[11px] sm:text-xs text-accent truncate">{why}</span>}
    </li>
  );
}

/**
 * Today's pick: the server's one title for the day on a wide card (owner,
 * 2026-12-08): its backdrop, title, year, a line of its story and Play.
 * The card says nothing about changing daily; the title opens its page.
 */
function TodaysPickCard({ item, client }: { item: HomeItem; client: Client }) {
  const detail = useGet<Detail>('/items/' + encodeURIComponent(item.ref), undefined, client);
  const backdrop = detail.data?.backdrop || undefined;
  const overview = detail.data?.overview?.trim();
  return (
    <section aria-label="Today's pick" data-testid="todays-pick" class={GUTTER}>
      <div class="relative overflow-hidden rounded-2xl min-h-[220px] sm:min-h-[300px] flex items-end" style={{ backgroundColor: tint(item.title, 18) }}>
        <Artwork src={backdrop} title={item.title} named={false} class="object-cover object-[50%_30%]" />
        <div class="absolute inset-0 bg-gradient-to-r from-black/80 via-black/40 to-black/5" />
        <div class="absolute inset-0 bg-gradient-to-t from-black/60 via-transparent to-transparent" />
        <div class="relative w-full max-w-[640px] flex flex-col gap-2 p-5 sm:p-8">
          <p class="text-3xl sm:text-5xl font-bold leading-tight text-white truncate [font-family:var(--font-display)]">
            <Link {...NAV} href={titleHref(item)} class="hover:underline">
              {item.title}
            </Link>
          </p>
          {item.year ? <p class="text-sm text-gray-300">{item.year}</p> : null}
          {overview && <p class="text-[15px] text-gray-200 truncate">{overview}</p>}
          <div class="mt-1">
            <Link {...NAV} href={playHref(item.ref)} class={BTN_PRIMARY} aria-label={`Play ${item.title}`}>
              Play
            </Link>
          </div>
        </div>
      </div>
    </section>
  );
}

/**
 * A person whose media server account isn't linked sees live TV only: say
 * so, and who can fix it. The server gives the admin a line in its log at
 * their sign-in.
 */
export function LibraryNotice({ admin }: { admin: boolean }) {
  return (
    <div class={GUTTER}>
      <div role="status" class="rounded-lg border border-white/10 bg-white/5 px-4 py-3 text-sm">
        <p class="font-semibold mb-1">Your library isn't connected yet</p>
        <p class="text-gray-300">
          {admin ? (
            <>
              Live TV works now. To see films and series, link your media server account in{' '}
              <Link href="/settings/sources" class={LINK}>
                Settings → Sources
              </Link>
              .
            </>
          ) : (
            <>Live TV works now. Films and series show up once your server's admin links your account to it.</>
          )}
        </p>
      </div>
    </div>
  );
}

/** How many favorites Home's row shows before its See all tile. */
export const FAVORITES_ON_HOME = 8;

/**
 * Favorites on Home: the first few films and series, then a See all tile
 * that opens every one (the Favorites page), as the heading's link does.
 */
function FavoritesShelf({ items }: { items: HomeItem[] }) {
  if (!items.length) return null;
  return (
    <Shelf id="favorites" title="Favorites" more={FAVORITES}>
      {items.slice(0, FAVORITES_ON_HOME).map((it) => (
        <li key={it.ref} class={'relative ' + POSTER_W}>
          <PosterCard item={it} href={cardHref(it)} />
        </li>
      ))}
      <li class={POSTER_W}>
        <Link
          {...NAV}
          href={FAVORITES}
          class="card flex flex-col items-center justify-center gap-1 aspect-[2/3] rounded-lg bg-white/8 hover:bg-white/12 text-gray-100"
          aria-label="See all favorites"
        >
          <span class="text-[15px] sm:text-base font-semibold">See all</span>
          <span aria-hidden="true" class="text-2xl text-gray-400">
            ›
          </span>
        </Link>
      </li>
    </Shelf>
  );
}

export function HomePage({ client = api }: { client?: Client }) {
  useEffect(() => {
    document.title = pageTitle('Home');
  }, []);

  const prefs = usePrefs();
  const prefsReady = usePrefsStatus().ready;
  const { me } = useSession();
  // The person's order, less the rows they hid. A hidden row asks for
  // nothing: no channel's schedule is fetched for it.
  const order = homeRowOrder(prefs.home_rows);
  const on = (id: HomeRowId) => order.includes(id);
  const showLive = on('continue_watching');
  const showYours = on('your_channels');
  const home = useGet<Home>('/home', undefined, client);
  const [now] = useClock(TICK_MS);
  const user = personKey(me) || undefined;
  const [recent] = useState(() => recentChannels(user));
  const homeKnown = !home.loading;
  const liveRefs = useMemo(
    () => (homeKnown && showLive ? rowLiveRefs(home.data, recent, prefs.hidden_channels) : []),
    [homeKnown, home.data, recent, prefs.hidden_channels, showLive],
  );
  const yourRefs = useMemo(
    () => (homeKnown && showYours ? yourChannelRefs(home.data, prefs.hidden_channels) : []),
    [homeKnown, home.data, prefs.hidden_channels, showYours],
  );
  const asked = useMemo(() => [...new Set([...liveRefs, ...yourRefs])], [liveRefs, yourRefs]);
  const { nn, settled } = useNowNexts(asked, client);
  useEffect(() => {
    if (homeKnown) markIntroReady();
  }, [homeKnown]);
  // Opening Home is seeing what's ready: the Home tab's badge clears.
  useEffect(() => {
    if (homeKnown && !home.error) markReadySeen(client);
  }, [homeKnown, home.error, client]);
  const [dismissed, setDismissed] = useState<ReadonlySet<string>>(new Set());
  const ready = on('ready_for_you') ? readyItems(home.data).filter((it) => !dismissed.has(it.ready!.id)) : [];
  const dismiss = (id: string) => {
    setDismissed((d) => new Set(d).add(id));
    dismissReady(id, client).catch(() => {});
  };

  // Live cards come in as their channels answer, each once the ones before
  // it in the row have: a card never jumps in ahead of one already shown.
  const cards = showLive ? continueCards(home.data, answered(liveRefs, settled), nn, now) : [];
  // A channel live in Continue Watching stays under Your channels too (owner).
  // A channel whose guide has nothing on now is there too, by its name: it plays.
  const yours = liveCards(answered(yourRefs, settled), nn, now, yourRefs.length, true);
  const yoursLoading = yourRefs.length > 0 && !yours.length && yourRefs.some((r) => !settled.has(r));
  const series = on('unfinished_series') ? unfinishedSeries(home.data) : [];
  const starts = on('unfinished_series') ? startSeries(home.data) : [];
  const favs = on('favorites') ? favoriteTitles(home.data) : [];
  const top = on('top_rated') ? topRatedUnseen(home.data) : [];
  const fresh = on('new_films') || on('new_episodes') ? newTitles(home.data) : { films: [], series: [] };
  const pick = on('todays_pick') ? todaysPick(home.data) : undefined;
  const because = on('because_you_watched') ? becauseRows(home.data) : [];
  // Featured lists and Collections come from the library's landing (all kinds), asked only when either shows.
  const landing = useGet<Landing>(on('featured_lists') || on('collections') ? '/library/landing' : null, undefined, client);
  const featured = on('featured_lists') ? featuredLists(landing.data) : [];
  const collections = on('collections') ? (landing.data?.collections ?? []) : [];
  const [active, setActive] = useState(0);
  const rowViews: Record<HomeRowId, ComponentChildren> = {
    ready_for_you: ready.length > 0 && (
      <Shelf id="ready_for_you" title="Ready for you">
        {ready.map((it) => (
          <ReadyCard key={it.ready!.id} item={it} onDismiss={() => dismiss(it.ready!.id)} />
        ))}
      </Shelf>
    ),
    continue_watching: home.loading ? (
      <SkeletonShelf id="continue_watching" title="Continue watching" wide />
    ) : (
      cards.length > 0 && (
        <Shelf id="continue_watching" title="Continue watching">
          {cards.map((c, i) => (
            <RowCard key={about(c).key} card={c} now={now} onActive={() => setActive(i)} />
          ))}
        </Shelf>
      )
    ),
    unfinished_series: series.length + starts.length > 0 && (
      <Shelf id="unfinished_series" title="Unfinished series">
        {series.map((it) => (
          <SeriesCard key={it.series} item={it} />
        ))}
        {starts.map((it) => (
          <StartCard key={it.ref} item={it} />
        ))}
      </Shelf>
    ),
    your_channels: yoursLoading ? (
      <SkeletonShelf id="your_channels" title="Your channels" wide />
    ) : (
      yours.length > 0 && (
        <Shelf id="your_channels" title="Your channels" more="/channels" moreLabel="Guide">
          {yours.map((c) => (
            <RowCard key={c.channel.ref} card={c} now={now} onActive={() => {}} />
          ))}
        </Shelf>
      )
    ),
    sports_now: <SportsNowShelf client={client} />,
    favorites: <FavoritesShelf items={favs} />,
    featured_lists: featured.map((r) => <PosterShelf key={r.id} id={r.id.replace(/_/g, '-')} title={r.title} items={r.items} />),
    collections: collections.length > 0 && (
      <Shelf id="collections" title="Collections">
        {collections.map((c) => (
          <CollectionCard key={c.ref} c={c} />
        ))}
      </Shelf>
    ),
    top_rated: <PosterShelf id="top_rated" title="Top rated you haven't seen" items={top} more={gridHref('movie', { sort: 'rating', unwatched: true })} />,
    new_films: <PosterShelf id="new_films" title="New films" items={fresh.films} more={gridHref('movie', { sort: 'added' })} />,
    new_episodes: <PosterShelf id="new_episodes" title="New episodes" items={fresh.series} more={gridHref('series', { sort: 'added' })} />,
    because_you_watched: because.map((r) => <PosterShelf key={r.id} id={r.id} title={r.title} items={r.items} badges />),
    todays_pick: pick ? <TodaysPickCard key={pick.ref} item={pick} client={client} /> : null,
  };
  // Once offered, the first run stays until it closes itself: saving
  // first_run_done changes the preferences under it (and back, on a failure).
  const [firstRunState, setFirstRunState] = useState<'no' | 'open' | 'closed'>('no');
  const offerFirstRun = homeKnown && !home.error && wantsFirstRun(prefs, prefsReady, me, favoriteChannels(home.data).length);
  useEffect(() => {
    if (offerFirstRun) setFirstRunState((s) => (s === 'no' ? 'open' : s));
  }, [offerFirstRun]);
  const firstRun = firstRunState === 'open';
  const shown = cards[Math.min(active, cards.length - 1)];
  const allHidden = order.length === 0;
  const empty =
    !allHidden && homeKnown && !home.error && !yoursLoading && !ready.length && !cards.length && !series.length && !starts.length && !yours.length && !favs.length && !top.length && !fresh.films.length && !fresh.series.length && !because.length && !featured.length && !collections.length && !pick;

  return (
    <div class="min-w-0 pb-8" onKeyDown={arrowNav}>
      <h1 class="sr-only">Home</h1>
      <div class="px-4 pt-[calc(0.875rem+env(safe-area-inset-top))] pb-2 sm:hidden">
        <PhoneHeader />
      </div>
      {shown ? <RowBackdrop card={shown} now={now} client={client} /> : <div class="hidden sm:block h-[calc(5rem+env(safe-area-inset-top))]" />}

      <div class="flex flex-col gap-5 sm:gap-9 pt-4 sm:pt-2">
        {home.error && (
          <div class={GUTTER}>
            <ErrorBox retry={home.reload}>{home.error}</ErrorBox>
          </div>
        )}
        {me?.library === 'not_connected' && <LibraryNotice admin={me.is_admin} />}
        {firstRun && (
          <FirstRun
            prefs={prefs}
            client={client}
            onDone={() => {
              setFirstRunState('closed');
              home.reload();
            }}
          />
        )}
        {order.map((id) => (
          <Fragment key={id}>{rowViews[id]}</Fragment>
        ))}
        {allHidden && (
          <div class="text-center text-gray-400 py-12 px-4">
            <p class="text-xl mb-2">Every Home row is hidden</p>
            <p>
              Show them again in{' '}
              <Link href="/settings/live" class={LINK}>
                Settings
              </Link>
              .
            </p>
          </div>
        )}
        {empty && (
          <div class="text-center text-gray-400 py-12 px-4">
            <p class="text-xl mb-2">Nothing to watch yet</p>
            <p>
              Open{' '}
              <Link href="/channels" class={LINK}>
                Live TV
              </Link>{' '}
              or{' '}
              <Link href="/movies" class={LINK}>
                Movies
              </Link>
              , or ask an admin to add a source in Settings.
            </p>
          </div>
        )}
      </div>
    </div>
  );
}
