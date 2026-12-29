import { canHover } from '../lib/focus';
import { CardTitle } from '../components/CardTitle';
import { places, tileRows, type Place } from '../lib/tiles';
import { pageTitle } from '../brand/theme';
import { useDVR } from '../components/Record';
import { Fragment, type ComponentChildren } from 'preact';
import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import { api, type Client } from '../api/client';
import { getNowNexts, NOW_NEXT_BATCH } from '../api/guide';
import { hasRecordings, hasResume, useDockPlaces, usePreview } from '../lib/dock';
import type { Detail, Home, HomeItem, Item, Landing, NowNext } from '../api/types';
import { GUTTER, percent, PosterShelf, resumeLine, Shelf, SkeletonShelf } from '../components/Shelf';
import { ReadyCard } from '../components/Ready';
import { SearchIcon } from '../components/Icons';

import { Artwork, BTN_PRIMARY, ErrorBox, LINK, NAV, playHref, Poster, Progress, tint, titleHref, useEpisodeSeason, WIDE_SIZES } from '../components/ui';
import { useWide } from '../lib/useWide';
import { imageSizes } from '../lib/images';
import { guidePlayHref, setNumberedLineup, setLastChannel } from '../lib/guide';
import { episodeNumbers, timeOfDay } from '../lib/format';
import { clientMemo, useClock, useCursorList, useGet } from '../lib/hooks';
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
import { prepareOnIntent } from '../lib/prepare';
import { dismissReady, markReadySeen, useReadyCount } from '../lib/ready';
import { usePrefs, usePrefsStatus } from '../lib/prefs';
import { useSession } from '../lib/session';
import { canAdmin, personKey } from '../lib/profiles';
import { FirstRun, wantsFirstRun } from '../components/FirstRun';
import { Link, navigate } from '../lib/router';
import { liveStart, playKey, selectKey, useTVLayout } from '../lib/liveTV';
import { SportsNowShelf } from './Sports';
import { arrowNav } from '../lib/spatial';
import { CollectionCard, featuredLists, gridHref } from './Library';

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
export function useNowNexts(refs: string[], client: Client): NowNexts {
  const key = refs.join('\n');
  const cached = () => {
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
  // A cursor page extends the list. Keep previous requests (including
  // in-flight ones) and their program-boundary timers until the list changes.
  const batches = useRef(new Map<string[], () => void>());
  useEffect(() => () => {
    for (const stop of batches.current.values()) stop();
    batches.current.clear();
  }, [client]);
  useEffect(() => {
    const added = new Set(refs);
    for (const [batch, stop] of batches.current) {
      if (batch.every((r) => added.has(r))) {
        for (const r of batch) added.delete(r);
      } else {
        stop();
        batches.current.delete(batch);
      }
    }
    setGot((prev) => {
      const next = cached();
      for (const r of refs) {
        if (added.has(r) || !prev.settled.has(r)) continue;
        const d = prev.nn.get(r);
        if (d) next.nn.set(r, d);
        next.settled.add(r);
      }
      return next;
    });
    const pending = [...added];
    for (let i = 0; i < pending.length; i += NOW_NEXT_BATCH) {
      const batch = pending.slice(i, i + NOW_NEXT_BATCH);
      const ac = new AbortController();
      let timer: ReturnType<typeof setTimeout> | undefined;
      const load = async () => {
        const result = await getNowNexts(batch, client, ac.signal).catch(() => new Map<string, NowNext>());
        if (ac.signal.aborted) return;
        const m = seen(client);
        if (m.size >= 200) m.clear();
        for (const r of batch) m.set(r, result.get(r) ?? null);
        setGot((g) => {
          const nn = new Map(g.nn);
          const settled = new Set(g.settled);
          for (const r of batch) {
            const d = result.get(r);
            if (d) nn.set(r, d);
            else nn.delete(r);
            settled.add(r);
          }
          return { nn, settled };
        });
        timer = setTimeout(load, result.size ? refreshIn(result.values(), Date.now()) : 60_000);
      };
      batches.current.set(batch, () => {
        ac.abort();
        clearTimeout(timer);
      });
      void load();
    }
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

// The first line already uses the episode title if the series title is
// missing or identical. Only add a distinct title after the numbers.
export function upNextLine(it: HomeItem): string {
  return [episodeNumbers(it.season, it.number), it.series_title && it.series_title !== it.title ? it.title : ''].filter(Boolean).join(' · ');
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
          <Poster src={card.channel.image} alt="" class="absolute top-2 right-2 w-8 h-8 sm:w-10 sm:h-10 object-contain" />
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
function RowCard({ card, now, onActive, lineup, client, shelf }: { shelf: HomeRowId; client?: Client; lineup?: LiveCard[]; card: ContinueCard; now: number; onActive: () => void }) {
  // The pointer resting on a card doesn't take the stage from a card the keyboard is on.
  const onHover = () => {
    if (canHover() && !keyboardOnCard()) onActive();
  };
  const live = card.kind === 'live';
  // Continue watching often supplies only the parent season reference.
  const resume = card.kind === 'resume' && card.item.kind === 'episode' ? card.item : undefined;
  const row = useRef<HTMLLIElement>(null);
  const season = useEpisodeSeason(resume, row, client);
  const a = about(resume ? { kind: 'resume', item: { ...resume, season } } : card);
  // A film or episode's play is warmed while the card is pointed at or focused (lib/prepare).
  const warm = useMemo(() => prepareOnIntent(live ? undefined : card.item.ref), [live, live ? '' : card.item.ref]);
  return (
    <li ref={row} class="w-56 sm:w-[300px] flex-shrink-0">
      <Link
        {...NAV}
        href={a.href}
        data-return-key={shelf + '/' + a.key}
        onClick={live ? () => {
          if (lineup) setNumberedLineup(lineup.map((c) => c.channel));
          setLastChannel(card.channel.ref);
        } : undefined}
        onFocus={() => {
          onActive();
          warm.onFocus();
        }}
        onMouseEnter={() => {
          onHover();
          warm.onMouseEnter();
        }}
        onMouseLeave={warm.onMouseLeave}
        class="card group block rounded-xl"
      >
        <span class="relative block aspect-video rounded-xl overflow-hidden bg-white/5">
          {live ? <LiveArt card={card} /> : <Artwork src={card.item.image} title={a.title} named={false} class="object-cover object-[50%_25%]" sizes={WIDE_SIZES} />}
          <span class="absolute inset-0" />
          {!live && <span class="absolute top-2 left-2 px-2 py-1 rounded-md text-sm font-semibold bg-ink text-white" data-testid="card-label">
            {a.label}
          </span>}
          {/* The line under the card says as much, so the bar stays out of the card's name. */}
          <span aria-hidden="true">
            {live ? (
              card.now && <Airtime pct={progressOf(card.now, now)} class="absolute left-2 right-2 bottom-2 h-[3px] sm:h-1" />
            ) : (
              card.kind === 'resume' && <Progress pct={percent(card.item)} />
            )}
          </span>
        </span>
        {live && <CardTitle>{a.label}</CardTitle>}{' '}
        {(!live || card.now) && <CardTitle>{a.title}</CardTitle>}{' '}
        <span class="block text-[11px] sm:text-xs text-gray-400 line-clamp-2">{a.line}</span>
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
function useBackdrop(ref: string | undefined, client: Client, delay = 0): string | undefined {
  const cached = () => (ref ? backdrops(client).get(ref) : undefined);
  const [got, setGot] = useState<string | null | undefined>(cached);
  useEffect(() => {
    setGot(cached());
    if (!ref || cached() !== undefined) return;
    let gone = false;
    const load = () => void findBackdrop(ref, client).then((found) => {
      if (!gone) setGot(found);
    });
    const timer = delay ? setTimeout(load, delay) : undefined;
    if (!delay) load();
    return () => {
      clearTimeout(timer);
      gone = true;
    };
  }, [ref, client, delay]);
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
  const fetched = useBackdrop(card.kind === 'live' ? undefined : card.kind === 'next' ? card.item.series || card.item.ref : card.item.ref, client, 120);
  const liveArt = useLiveBackdrop(card.kind === 'live' ? card : undefined);
  const art = card.kind === 'live' ? liveArt : fetched;
  return (
    <div
      aria-hidden="true"
      data-testid="row-backdrop"
      class="preview resume-preview hidden sm:flex flex-col"
    >
      {art && <img key={art} {...imageSizes(art, '26vw')} src={art} alt="" class="aspect-video object-cover" decoding="async" data-testid="row-backdrop-art" />}

      <div class="relative max-w-[640px] flex flex-col gap-2">
        <p class="eyebrow text-sm">{a.label}</p>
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

/** Unfinished shows: the series, its next episode under it; opens the series. */
function SeriesCard({ item }: { item: HomeItem }) {
  const series = item.series_title || item.title;
  const next = upNextLine(item);
  const line = next ? 'Next: ' + next : '';
  return (
    <li class="w-56 sm:w-[300px] flex-shrink-0">
      <Link {...NAV} href={'/series/' + item.series} class="card group block rounded-xl">
        <span class="relative block aspect-video rounded-xl overflow-hidden bg-white/5">
          <Artwork src={item.image} title={series} named={false} class="object-cover object-[50%_25%]" sizes={WIDE_SIZES} />
        </span>
        <CardTitle>{series}</CardTitle>{' '}
        <span class="block text-[11px] sm:text-xs text-gray-400 line-clamp-2">{line}</span>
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
          <Artwork src={item.image} title={item.title} named={false} class="object-cover object-[50%_25%]" sizes={WIDE_SIZES} />
        </span>
        <CardTitle>{item.title}</CardTitle>{' '}
        <span class="block text-[11px] sm:text-xs text-gray-400 truncate">{startLine(item)}</span>
      </Link>
    </li>
  );
}

/**
 * Today's pick: the server's one title for the day on a wide card:
 * its backdrop, title, year, a line of its story and Play.
 * The card says nothing about changing daily; the title opens its page.
 */
function TodaysPickCard({ item, client }: { item: HomeItem; client: Client }) {
  const detail = useGet<Detail>('/items/' + encodeURIComponent(item.ref), undefined, client);
  const backdrop = detail.data?.backdrop || undefined;
  const overview = detail.data?.overview?.trim();
  return (
    <section aria-label="Today's pick" data-testid="todays-pick" class={GUTTER}>
      <div class="relative overflow-hidden rounded-2xl min-h-[220px] sm:min-h-[300px] flex items-end" style={{ backgroundColor: tint(item.title, 18) }}>
        <Artwork src={backdrop} title={item.title} named={false} class="object-cover object-[50%_30%]" sizes="auto, 100vw" />


        <div class="relative bg-ink w-full max-w-[640px] flex flex-col gap-2 p-5 sm:p-8">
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
export function LibraryNotice({ admin, live }: { admin: boolean; live: boolean }) {
  return (
    <div class={GUTTER}>
      <div role="status" class="rounded-lg border border-white/10 bg-white/5 px-4 py-3 text-sm">
        <p class="font-semibold mb-1">Your library isn't connected yet</p>
        <p class="text-gray-300">
          {live && 'Live TV works now. '}
          {admin ? (
            <>
              To see movies and shows, link your media server account in{' '}
              <Link href="/settings/sources" class={LINK}>
                Settings → Sources
              </Link>
              .
            </>
          ) : (
            <>Movies and shows show up once your server's admin links your account to it.</>
          )}
        </p>
      </div>
    </div>
  );
}

export type Destination = 'continue' | 'suggestions' | 'channels' | 'sports';
const destination = (id: HomeRowId): Destination => {
  if (id === 'continue_watching') return 'continue';
  if (id === 'your_channels' || id === 'recent_channels' || id === 'favorite_channels') return 'channels';
  if (id === 'sports_now') return 'sports';
  return 'suggestions';
};

// A request disabled by late-arriving row preferences has no content or
// failure to show, even if the initial request already returned.
function useSuggestionsLanding(order: HomeRowId[], client: Client) {
  const enabled = order.includes('featured_lists') || order.includes('collections');
  const request = useGet<Landing>(enabled ? '/library/landing' : null, undefined, client);
  return enabled ? request : null;
}

/** The same ordered shelves can appear in several places in the app. */
export function HomeRows({ include, client = api }: { include: Destination[]; client?: Client }) {
  const prefs = usePrefs();
  // The person's order, less the rows they hid. A hidden row asks for
  // nothing: no channel's schedule is fetched for it.
  const order = homeRowOrder(prefs.home_rows).filter((id) => include.includes(destination(id)));
  const on = (id: HomeRowId) => order.includes(id);
  const showLive = on('recent_channels');
  const showYours = on('your_channels');
  const home = useGet<Home>('/home', undefined, client);
  const [now] = useClock(TICK_MS);
  const user = personKey(useSession().me) || undefined;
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
  const savedRefs = on('favorite_channels') ? favoriteChannels(home.data).map((c) => c.ref).filter((r) => !prefs.hidden_channels.includes(r)) : [];
  const asked = [...new Set([...liveRefs, ...yourRefs, ...savedRefs])];
  const { nn, settled } = useNowNexts(asked, client);
  useEffect(() => {
    if (homeKnown) markIntroReady();
  }, [homeKnown]);
  const showReady = on('ready_for_you') && homeKnown && !home.error && !!readyItems(home.data).length;
  useEffect(() => {
    if (showReady) markReadySeen(client);
  }, [showReady, client]);
  const [dismissed, setDismissed] = useState<ReadonlySet<string>>(new Set());
  const ready = on('ready_for_you') ? readyItems(home.data).filter((it) => !dismissed.has(it.ready!.id)) : [];
  const dismiss = (id: string) => {
    setDismissed((d) => new Set(d).add(id));
    dismissReady(id, client).catch(() => {});
  };

  // Live cards come in as their channels answer, each once the ones before
  // it in the row have: a card never jumps in ahead of one already shown.
  const cards = on('continue_watching') ? continueCards(home.data, [], nn, now) : [];
  const recentItems = home.data?.rows.find((r) => r.id === 'recent_channels')?.items ?? [];
  const recentLive = answered(liveRefs, settled).flatMap((ref): LiveCard[] => {
    const card = liveCards([ref], nn, now, 1, true)[0];
    const channel = recentItems.find((c) => c.ref === ref);
    return card ? [card] : channel ? [{ kind: 'live', channel }] : [];
  });
  const savedLive = liveCards(answered(savedRefs, settled), nn, now, savedRefs.length, true);
  // A channel whose guide has nothing on now is there too, by its name: it plays.
  const yours = liveCards(answered(yourRefs, settled), nn, now, yourRefs.length, true);
  const yoursLoading = yourRefs.length > 0 && !yours.length && yourRefs.some((r) => !settled.has(r));
  const series = on('unfinished_series') ? unfinishedSeries(home.data) : [];
  const starts = on('unfinished_series') ? startSeries(home.data) : [];
  const top = on('top_rated') ? topRatedUnseen(home.data) : [];
  const fresh = on('new_films') || on('new_episodes') ? newTitles(home.data) : { films: [], series: [] };
  const pick = on('todays_pick') ? todaysPick(home.data) : undefined;
  const because = on('because_you_watched') ? becauseRows(home.data) : [];
  // Featured lists and Collections come from the library's landing (all kinds), asked only when either shows.
  const landing = useSuggestionsLanding(order, client);
  const featured = on('featured_lists') ? featuredLists(landing?.data) : [];
  const collections = on('collections') ? (landing?.data?.collections ?? []) : [];
  const [active, setActive] = useState(0);
  useEffect(() => {
    const place = include[0];
    if (place === 'continue' || place === 'suggestions') document.title = pageTitle(places[place][0]);
  }, []);
  const trending = (kind: string) => (home.data?.rows ?? [])
    .filter((r) => (r.id.startsWith('shelf_') || r.id.startsWith('trending_')) && r.items[0]?.kind === kind);
  const posters = (kind: string) => trending(kind).map((r) =>
    <PosterShelf client={client} key={r.id} id={r.id} title={r.title} items={r.items} badges />);
  const rowViews: Record<HomeRowId, ComponentChildren> = {
    trending_movies: posters('movie'),
    trending_shows: posters('series'),
    ready_for_you: ready.length > 0 && (
      <Shelf id="ready_for_you" title="Ready for you">
        {ready.map((it) => (
          <ReadyCard client={client} key={it.ready!.id} item={it} onDismiss={() => dismiss(it.ready!.id)} />
        ))}
      </Shelf>
    ),
    continue_watching: home.loading ? (
      <SkeletonShelf id="continue_watching" title="Continue watching" wide />
    ) : (
      cards.length > 0 && (
        <Shelf id="continue_watching" title="Continue watching">
          {cards.map((c, i) => (
            <RowCard shelf="continue_watching" client={client} key={about(c).key} card={c} now={now} onActive={() => setActive(i)} />
          ))}
        </Shelf>
      )
    ),
    unfinished_series: series.length + starts.length > 0 && (
      <Shelf id="unfinished_series" title="Unfinished shows">
        {series.map((it) => (
          <SeriesCard key={it.series} item={it} />
        ))}
        {starts.map((it) => (
          <StartCard key={it.ref} item={it} />
        ))}
      </Shelf>
    ),
    favorite_channels: savedLive.length > 0 && (
      <Shelf id="favorite_channels" title="Saved channels" more="/favorites?tab=channels">
        {savedLive.map((c) => <RowCard shelf="favorite_channels" lineup={savedLive} key={c.channel.ref} card={c} now={now} onActive={() => {}} />)}
      </Shelf>
    ),
    recent_channels: recentLive.length > 0 && (
        <Shelf id="recent_channels" title="Recent channels">
          {recentLive.map((c, i) => <RowCard shelf="recent_channels" lineup={recentLive} key={c.channel.ref} card={c} now={now} onActive={() => setActive(cards.length + i)} />)}
        </Shelf>
      ),
    your_channels: yoursLoading ? (
      <SkeletonShelf id="your_channels" title="Your channels" wide />
    ) : (
      yours.length > 0 && (
        <Shelf id="your_channels" title="Your channels" more="/channels" moreLabel="Guide">
          {yours.map((c) => (
            <RowCard shelf="your_channels" lineup={yours} key={c.channel.ref} card={c} now={now} onActive={() => {}} />
          ))}
        </Shelf>
      )
    ),
    sports_now: <SportsNowShelf client={client} />,
    featured_lists: featured.map((r) => <PosterShelf client={client} key={r.id} id={r.id.replace(/_/g, '-')} title={r.title} items={r.items} />),
    collections: collections.length > 0 && (
      <Shelf id="collections" title="Collections">
        {collections.map((c) => (
          <CollectionCard key={c.ref} c={c} />
        ))}
      </Shelf>
    ),
    top_rated: <PosterShelf client={client} id="top_rated" title="Top rated you haven't seen" items={top} more={gridHref('movie', { sort: 'rating', unwatched: true })} />,
    new_films: <PosterShelf client={client} id="new_films" title="New movies" items={fresh.films} more={gridHref('movie', { sort: 'added' })} />,
    new_episodes: <PosterShelf client={client} id="new_episodes" title="New episodes" items={fresh.series} more={gridHref('series', { sort: 'added' })} />,
    because_you_watched: because.map((r) => <PosterShelf client={client} key={r.id} id={r.id} title={r.title} items={r.items} badges />),
    todays_pick: pick ? <TodaysPickCard key={pick.ref} item={pick} client={client} /> : null,
  };
  const shown = useWide() && include.includes('continue') ? [...cards, ...recentLive][active] : undefined;
  const allHidden = order.length === 0 && include.includes('suggestions');
  const empty =
    !include.every((p) => p === 'channels' || p === 'sports') && !(on('trending_movies') && trending('movie').length) && !(on('trending_shows') && trending('series').length) && !allHidden && homeKnown && !home.error && !landing?.loading && !landing?.error && !yoursLoading && !ready.length && !cards.length && !recentLive.length && !savedLive.length && !series.length && !starts.length && !yours.length && !top.length && !fresh.films.length && !fresh.series.length && !because.length && !featured.length && !collections.length && !pick;

  return (
    <div class="rows min-w-0 pb-8" onKeyDown={arrowNav}
      aria-busy={include.includes('channels') && (!homeKnown || asked.some(ref => !settled.has(ref)))}>
      {shown ? <RowBackdrop key={about(shown).key} card={shown} now={now} client={client} /> : <div class="hidden sm:block" />}

      <div class="flex flex-col gap-5 sm:gap-9 pt-4 sm:pt-2">
        {home.error && (
          <div class={GUTTER}>
            <ErrorBox retry={home.reload}>{home.error}</ErrorBox>
          </div>
        )}
        {landing?.loading && <p class={GUTTER} role="status">Loading suggestions…</p>}
        {landing?.error && <div class={GUTTER}><ErrorBox retry={landing.reload}>{landing.error}</ErrorBox></div>}
        {order.map((id) => (
          <Fragment key={id}>{rowViews[id]}</Fragment>
        ))}
        {allHidden && (
          <div class="text-center text-gray-400 py-12 px-4">
            <p class="text-xl mb-2">Every Home row is hidden</p>
            <p>
              Show them again in{' '}
              <Link href="/settings/home" class={LINK}>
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

type TilePicture = Pick<Item, 'ref' | 'title' | 'image'>;

function Fan({ items }: { items: TilePicture[] }) {
  return <span class="fan" aria-hidden="true">{items.map((it, i) => {
    const offset = i - (items.length - 1) / 2;
    return <span key={it.ref} style={{ transform: `translateX(${offset * 65}%) rotate(${offset * 16 / Math.max(1, items.length - 1)}deg)`, top: Math.abs(offset) * 3 + '%' }}>
      <Artwork src={it.image} title={it.title} named={false} />
    </span>;
  })}</span>;
}

function ResumePicture({ item, client }: { item: HomeItem; client: Client }) {
  const wide = useBackdrop(item.ref, client);
  return <span class="relative block aspect-video overflow-hidden">
    <Artwork src={wide || item.image} title={item.title} sizes={WIDE_SIZES} named={false} />
    <CardTitle>{item.title}</CardTitle>
    <Progress pct={percent(item)} class="absolute bottom-[10%] inset-x-[6%]" />
  </span>;
}

export function HomePage({ client = api }: { client?: Client }) {
  useEffect(() => { document.title = pageTitle('Home'); }, []);
  const prefs = usePrefs();
  const prefsReady = usePrefsStatus().ready;
  const { me } = useSession();
  const home = useGet<Home>('/home', undefined, client);
  const channels = useCursorList('/channels', { sort: 'number' }, 50, client);
  const movies = usePreview('movie', client), shows = usePreview('series', client);
  const [now] = useClock(TICK_MS);
  const wide = useWide();
  const dvr = useDVR(client);
  const tv = useTVLayout();
  const [opening] = useState(liveStart);
  const [menu, setMenu] = useState(false);
  useEffect(() => {
    if (!menu) return;
    const outside = (e: Event) => {
      if (!(e.target as Element).closest('.live-places')) setMenu(false);
    };
    document.addEventListener('pointerdown', outside);
    return () => document.removeEventListener('pointerdown', outside);
  }, [menu]);
  const selecting = useRef(false);
  const openShortcuts = () => {
    setMenu(true);
    requestAnimationFrame(() => document.querySelector<HTMLElement>('#app .live-places a')?.focus({ preventScroll: true }));
  };
  const hold = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(hold.current), []);
  const order = homeRowOrder(prefs.home_rows);
  const [recent] = useState(() => recentChannels(personKey(me) || undefined));
  // The channel is the action. Program data only decorates it. The server's
  // personal recents include other devices, older servers have browser history.
  const visible = (c: Item) => !prefs.hidden_channels.includes(c.ref);
  const visibleChannels = channels.items.filter(visible);
  const personal = home.data?.rows.find((r) => r.id === 'recent_channels');
  const latest = personal?.items.find(visible);
  const local = home.data && !personal ? recent.find((ref) => !prefs.hidden_channels.includes(ref)) : undefined;
  const fallback = favoriteChannels(home.data).find(visible) ?? visibleChannels[0];
  const chosen = latest ?? visibleChannels.find((c) => c.ref === local) ?? fallback;
  const asked = new Set([chosen?.ref, !latest ? local : undefined]);
  const { nn } = useNowNexts([...asked].filter((ref): ref is string => !!ref), client);
  const channel = latest ?? (local ? nn.get(local)?.channel : undefined) ?? chosen;
  const play = channel?.ref;
  const live: LiveCard | undefined = channel && (liveCards([channel.ref], nn, now, 1, true)[0] ?? { kind: 'live', channel });
  const guideHref = tv && play ? '/channels?category=&channel=' + encodeURIComponent(play) : '/channels';
  const liveHref = tv && opening === 'channels' ? '/live'
    : !play || (tv && opening === 'guide') ? guideHref : guidePlayHref(play);
  function prepareLive() {
    if (!live || !play) return;
    setNumberedLineup(visibleChannels.some(c => c.ref === play) ? visibleChannels : [live.channel, ...visibleChannels], !channels.done);
    setLastChannel(play);
  }
  const resume = continueCards(home.data, [], nn, now).flatMap((c) => c.kind === 'live' ? [] : [c.item]);
  const saved = favoriteTitles(home.data).slice(0, 3);
  const ready = order.includes('ready_for_you') ? readyItems(home.data) : [];
  const landing = useSuggestionsLanding(order, client);
  const fresh = newTitles(home.data);
  const trending = (kind: string) => (home.data?.rows ?? [])
    .filter((r) => (r.id.startsWith('shelf_') || r.id.startsWith('trending_')) && r.items[0]?.kind === kind)
    .flatMap((r) => r.items);
  const pick = todaysPick(home.data);
  const suggestions: Partial<Record<HomeRowId, TilePicture[]>> = {
    ready_for_you: ready,
    unfinished_series: [...unfinishedSeries(home.data), ...startSeries(home.data)],
    new_films: fresh.films,
    new_episodes: fresh.series,
    top_rated: topRatedUnseen(home.data),
    because_you_watched: becauseRows(home.data).flatMap((r) => r.items),
    trending_movies: trending('movie'),
    trending_shows: trending('series'),
    todays_pick: pick ? [pick] : [],
    featured_lists: featuredLists(landing?.data).flatMap((r) => r.items),
    collections: (landing?.data?.collections ?? []).map((c) => ({
      ref: c.ref, title: c.name, image: c.image ?? c.images[0],
    })),
  };
  const suggested: TilePicture[] = [];
  for (const id of order) {
    for (const item of suggestions[id] ?? []) {
      if (suggested.length === 3) break;
      if (!suggested.some((other) => other.ref === item.ref)) suggested.push(item);
    }
  }
  const suggestionError = home.error || landing?.error;
  const rows = tileRows({
    live: !!play || channels.loading || !!channels.error || !channels.done,
    movies: me?.library !== 'not_connected' && movies.available,
    shows: me?.library !== 'not_connected' && shows.available,
    recordings: hasRecordings(home),
    resume: hasResume(order, home),
    suggestions: order.some((id) => destination(id) === 'suggestions') && (home.loading || landing?.loading || !!suggestionError || !!suggested.length),
  });
  useDockPlaces(rows);
  const noticePlace = rows.flat().includes('suggestions') ? 'suggestions' : 'saved';
  const badge = useReadyCount(client, noticePlace === 'suggestions' ? ready : ready.filter(it => it.kind === 'recording'));
  useEffect(() => { if (!home.loading) markIntroReady(); }, [home.loading]);

  const [firstRun, setFirstRun] = useState<'no' | 'open' | 'closed'>('no');
  const offer = !home.loading && !home.error && wantsFirstRun(prefs, prefsReady, me, favoriteChannels(home.data).length);
  useEffect(() => { if (offer && firstRun === 'no') setFirstRun('open'); }, [offer, firstRun]);

  function tile(key: Place) {
    const [name, href] = places[key];
    const preview = key === 'movies' ? movies : key === 'shows' ? shows : null;
    const items = preview?.items ?? (key === 'continue' ? resume.slice(0, 2) : key === 'suggestions' ? suggested : key === 'saved' ? saved : []);
    const info = key === 'live' && live ? [channelName(live.channel), live.now?.title] : items.map((i) => i.title);
    const caption = key === 'search' ? 'Movies, shows and channels' : preview?.count
      ? preview.count + ' ' + (preview.count === 1 ? (key === 'movies' ? 'movie' : 'show') : name.toLowerCase()) : '';
    const count = key === noticePlace ? badge : 0;
    const failure = preview?.error || (key === 'live' ? !play && channels.error : key === 'suggestions' ? suggestionError : ['continue', 'saved'].includes(key) ? home.error : '');
    const stopHold = () => clearTimeout(hold.current);
    return <div key={key} class={'tile place-' + key} onFocusOut={(e) => {
      if (menu && !e.currentTarget.contains(e.relatedTarget as Node)) setMenu(false);
    }}>
      <Link class={key === 'continue' || key === 'live' ? 'tile-link card' : 'tile-link'} data-tile={key} {...NAV}
      onContextMenu={(e) => { if (key === 'live') { e.preventDefault(); stopHold(); openShortcuts(); } }}
      onKeyDown={(e) => {
        if (key !== 'live') return;
        if (tv && play && playKey(e)) {
          e.preventDefault();
          if (!e.repeat) {
            prepareLive();
            navigate(guidePlayHref(play), { link: e.currentTarget });
          }
          return;
        }
        if (!selectKey(e)) return;
        e.preventDefault();
        if (e.repeat) return;
        selecting.current = true;
        hold.current = setTimeout(() => { selecting.current = false; openShortcuts(); }, 500);
      }}
      onKeyUp={(e) => {
        if (key !== 'live' || !selectKey(e) || !selecting.current) return;
        selecting.current = false;
        stopHold();
        e.currentTarget.click();
      }}
      onBlur={() => { selecting.current = false; stopHold(); }}
      onPointerDown={() => { if (key === 'live') hold.current = setTimeout(() => setMenu(true), 500); }}
      onPointerUp={stopHold} onPointerCancel={stopHold} onPointerLeave={stopHold}
      href={key === 'live' ? liveHref : href}
      onClick={(e) => {
        if (key === 'live' && menu) { e.preventDefault(); return; }
        if (failure) {
          e.preventDefault();
          if (preview) preview.retry();
          else if (key === 'live') channels.retry();
          else {
            home.reload();
            if (key === 'suggestions') landing?.reload();
          }
        } else if (key === 'live' && play && liveHref === guidePlayHref(play)) prepareLive();
      }}
      aria-label={[name, failure && "Couldn't load", count ? count + ' new for you' : '', ...info, caption].filter(Boolean).join(', ')}>
      {key === 'live' && live && !failure && <>
        <LiveArt card={live} />
        <span class="live-caption">
          <Poster src={live.channel.image} alt="" class="object-contain" />
          <span class="min-w-0"><CardTitle>{channelName(live.channel)}</CardTitle>
            <strong class="display block"><CardTitle>{live.now?.title ?? 'Watch live'}</CardTitle></strong>
            {live.now && <Airtime pct={progressOf(live.now, now)} class="h-1 mt-1" />}
          </span>
        </span>
      </>}
      <span class="tile-name display">{name}</span>
      {failure && <span class="tile-failure">Couldn't load</span>}
      {caption && <span class="tile-count">{caption}</span>}
      {!!count && <span class="ready-dot">{count > 9 ? '9+' : count}</span>}
      {key === 'continue' ? <span class="resume-images">{resume.slice(0, wide ? 2 : 1).map((it) => <ResumePicture key={it.ref} item={it} client={client} />)}</span>
        : key === 'search' ? <SearchIcon class="lens" />
        : <Fan items={items} />}
      </Link>
      {key === 'live' && <nav class={'live-places' + (menu ? ' open' : '')} aria-label="Live TV pages" onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.preventDefault();
          setMenu(false);
          e.currentTarget.parentElement?.querySelector<HTMLElement>('[data-tile]')?.focus();
        }
      }}>
        {tv && play && live && <Link class="card" href={guidePlayHref(play)} onClick={prepareLive}>
          <CardTitle>Play {channelName(live.channel)}</CardTitle>
        </Link>}
        <Link href="/live">Channels</Link><Link href={guideHref}>Guide</Link><Link href="/sports">Sports</Link>
        {dvr?.enabled && <Link href="/recordings">Recordings</Link>}
      </nav>}
    </div>;
  }

  const setup = rows.length === 1 && rows[0]!.length === 1;
  return <>
    <h1 class="sr-only">Home</h1>
    {!visibleChannels.length && !channels.done && !channels.error && <div ref={channels.sentinel} />}
    {!order.length && <Link class="home-notice" href="/settings/home">Every Home row is hidden. Choose rows in Settings</Link>}
    {me?.library === 'not_connected' && <LibraryNotice admin={canAdmin(me)} live={!!play} />}
    {firstRun === 'open' && <FirstRun prefs={prefs} client={client} onDone={() => { setFirstRun('closed'); home.reload(); }} />}
    {setup && !canAdmin(me) && <p class="home-notice">Nothing to watch yet. Ask an admin to add IPTV or a library in Settings.</p>}
    <div class="tiles">{rows.map((row) => <div class="tile-row" key={row.includes('search') ? 'bottom' : 'top'}>
      {setup && canAdmin(me) && <div class="tile place-movies">
        <Link class="tile-link" data-tile="setup" href="/settings/sources#add-source" {...NAV}>
          <span class="tile-name display">Add IPTV</span>
          <span class="tile-count">Connect your TV provider in Settings</span>
        </Link>
      </div>}
      {row.map(tile)}
    </div>)}</div>
  </>;
}
