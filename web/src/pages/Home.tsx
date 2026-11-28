// Home, "what should I watch now?", where the app opens: a hero carousel,
// then rows. The carousel's first slide is a channel with something on now
// (LIVE NOW, Watch live and Guide): the one last watched, else the server's
// recent or On now channels. Then the library's hero, what is being watched
// else the newest added, and a couple more titles. Under it "On now", then
// Continue watching, Up next (the next episode of each series), any
// "Because you watched" rows, the sources' shelves (trending, each poster
// marked YOURS or STREAM), Coming soon (titles yet to come out, each poster
// marked with its date), Today's pick and Recently added. The library,
// "what do I have?", is pages/Library.tsx, under Library in the tabs.
//
// What's on comes from GET /channels/{ref}/now, a request per channel (a
// dozen or so at most), asked again as programmes end. Which channels, and
// the slides, are lib/home.ts's.

import { pageTitle } from '../brand/theme';
import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import { api, type Client } from '../api/client';
import { getNowNext } from '../api/guide';
import type { Home, HomeItem, HomeRow, Item, NowNext, Programme } from '../api/types';
import { PlayIcon } from '../components/Icons';
import { GUTTER, PosterShelf, Shelf, SkeletonShelf } from '../components/Shelf';
import { PhoneHeader } from '../components/Shell';
import { Artwork, ErrorBox, LINK, NAV, playHref, Poster, tint } from '../components/ui';
import { guidePlayHref, setLastChannel, timeRange } from '../lib/guide';
import { useClock, useGet } from '../lib/hooks';
import {
  heroSlides,
  homeOnNowRefs,
  LIVE_ASK,
  liveCandidates,
  onNowCards,
  progressOf,
  recentChannels,
  refreshIn,
  slideLabel,
  type HomeHero,
  type OnNowCard,
} from '../lib/home';
import { markIntroReady } from '../lib/intro';
import { usePrefs } from '../lib/prefs';
import { Link } from '../lib/router';
import { arrowNav } from '../lib/spatial';
import { ContinueShelf, Hero, HERO_H, pickHero, RecordingsShelf, rowOf } from './Watch';

/** How often the progress bars move. */
const TICK_MS = 30_000;

interface NowNexts {
  nn: ReadonlyMap<string, NowNext>;
  /** The channels that have answered, or failed to. */
  settled: ReadonlySet<string>;
}

// What's on each channel as last seen (null: it failed), shown at once when Home is opened again.
const seen = new WeakMap<Client, Map<string, NowNext | null>>();

/** What's on each of refs, asked again as programmes end. */
function useNowNexts(refs: string[], client: Client): NowNexts {
  const key = refs.join('\n');
  const cached = (): NowNexts => {
    const m = seen.get(client);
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
      void Promise.allSettled(refs.map((r) => getNowNext(r, client, ac.signal))).then((rs) => {
        if (ac.signal.aborted) return;
        let m = seen.get(client);
        if (!m) seen.set(client, (m = new Map()));
        if (m.size >= 200) m.clear();
        const nn = new Map<string, NowNext>();
        rs.forEach((r, i) => {
          const d = r.status === 'fulfilled' ? r.value : null;
          m.set(refs[i]!, d);
          if (d) nn.set(refs[i]!, d);
        });
        setGot({ nn, settled: new Set(refs) });
        timer = setTimeout(load, nn.size ? refreshIn(nn.values(), Date.now()) : 60_000);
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

/** A channel's name as the guide writes it: its number, then its name. */
const channelName = (c: Item) => (c.number ? c.number + ' ' : '') + c.title;

/** A bar in the theme's progress colour: how far through what's on now is. */
function LiveProgress({ pct, class: cls }: { pct: number; class: string }) {
  return (
    <span
      class={'block rounded-full bg-white/25 overflow-hidden ' + cls}
      role="progressbar"
      aria-label="Program progress"
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(pct)}
    >
      <span class="block h-full bg-progress" style={{ width: `${pct}%` }} />
    </span>
  );
}

/** The hero for a channel with something on now: Watch live, or the guide. */
function LiveHero({ channel, programme, now, titleId = 'hero-title' }: { channel: Item; programme: Programme; now: number; titleId?: string }) {
  const { clock } = usePrefs();
  const [failed, setFailed] = useState(false);
  const [wideFailed, setWideFailed] = useState('');
  const logo = channel.image && !failed ? channel.image : undefined;
  // The programme's own wide art when the guide has it; else (or if it fails) the logo's look.
  const wide = programme.backdrop && wideFailed !== programme.backdrop ? programme.backdrop : undefined;
  const times = timeRange(Date.parse(programme.start), Date.parse(programme.stop), clock);
  return (
    <section aria-labelledby={titleId} class={'relative overflow-hidden ' + HERO_H} style={{ backgroundColor: tint(channel.title, 20) }}>
      {wide ? (
        <img
          src={wide}
          alt=""
          class="absolute inset-0 w-full h-full object-cover object-[50%_20%]"
          decoding="async"
          data-testid="live-backdrop"
          onError={() => setWideFailed(wide)}
        />
      ) : logo && (
        <>
          {/* No picture of the programme: the logo's colours, blurred, and on a wide screen the logo itself. */}
          <img src={logo} alt="" class="absolute inset-0 w-full h-full object-cover scale-125 blur-3xl opacity-40" decoding="async" onError={() => setFailed(true)} />
          <img src={logo} alt="" class="hidden md:block absolute right-16 top-[42%] -translate-y-1/2 w-[26%] h-[36%] object-contain drop-shadow-2xl" decoding="async" />
        </>
      )}
      <div class="hero-shade absolute inset-0" />
      <PhoneHeader class="sm:hidden absolute top-0 inset-x-0 px-4 pt-[calc(0.875rem+env(safe-area-inset-top))]" />
      <div class="absolute inset-x-4 bottom-[22px] sm:left-12 sm:right-auto sm:bottom-14 sm:w-[620px] sm:max-w-[calc(100%-6rem)] flex flex-col gap-2.5 sm:gap-3.5">
        <p class="eyebrow flex items-center gap-2 text-xs sm:text-[14px]">
          <span class="w-2 h-2 sm:w-2.5 sm:h-2.5 rounded-full bg-live" aria-hidden="true" />
          Live now · {channelName(channel)}
        </p>
        <h1
          id={titleId}
          class={`text-[32px] ${programme.title.length > 24 ? 'sm:text-[clamp(30px,5.4svh,44px)]' : 'sm:text-[clamp(34px,6.8svh,56px)]'} font-bold leading-[1.04] line-clamp-3 sm:line-clamp-2 break-words`}
        >
          {programme.title}
        </h1>
        <p class="text-sm sm:text-[17px] text-gray-300">{[programme.subtitle, times].filter(Boolean).join(' · ')}</p>
        {programme.description && <p class="hidden sm:block sm:line-clamp-2 text-[15px] leading-normal text-gray-300">{programme.description}</p>}
        <LiveProgress pct={progressOf(programme, now)} class="h-[3px] sm:h-1 sm:max-w-[420px]" />
        <div class="flex gap-2.5 sm:gap-3 mt-1.5 sm:mt-2.5">
          <Link {...NAV} href={guidePlayHref(channel.ref)} onClick={() => setLastChannel(channel.ref)} class="hero-btn bg-action text-action-text hover:brightness-110">
            <PlayIcon />
            Watch live
          </Link>
          <Link {...NAV} href="/channels" class="hero-btn btn-outline backdrop-blur-sm">
            Guide
          </Link>
        </div>
      </div>
    </section>
  );
}

/**
 * A 16:9 card for a channel: its badge, what's on and how far through, and
 * the programme's art with the channel's logo small in a corner, or the logo
 * alone when there is no art. Plays it live.
 */
function ChannelNowCard({ card, now }: { card: OnNowCard; now: number }) {
  const { channel: c, now: on } = card;
  const name = channelName(c);
  const [artFailed, setArtFailed] = useState('');
  // What's on's own art, wide first; with none (or if it fails) the channel's logo alone.
  const want = on?.backdrop || on?.image;
  const art = want && artFailed !== want ? want : undefined;
  return (
    <li class="w-[170px] sm:w-[260px] flex-shrink-0">
      <Link
        {...NAV}
        href={guidePlayHref(c.ref)}
        onClick={() => setLastChannel(c.ref)}
        class="card group block rounded-xl"
        aria-label={`${name}, ${on ? `${on.title}, on now` : 'no guide information'}, play live`}
      >
        <span class="relative block aspect-video rounded-xl overflow-hidden" style={{ backgroundColor: tint(c.title, 24) }}>
          <span class="absolute inset-0 bg-gradient-to-br from-white/10 to-black/40" />
          {art ? (
            <>
              <img
                src={art}
                alt=""
                class="absolute inset-0 w-full h-full object-cover"
                loading="lazy"
                decoding="async"
                data-testid="on-now-art"
                onError={() => setArtFailed(art)}
              />
              <span class="absolute inset-0 bg-gradient-to-b from-black/30 via-transparent to-black/50" />
              <Poster
                src={c.image}
                alt=""
                class="absolute top-2 right-2 sm:top-2.5 sm:right-2.5 w-8 h-8 sm:w-10 sm:h-10 object-contain drop-shadow-lg"
              />
            </>
          ) : (
            <Poster src={c.image} alt="" class="absolute inset-0 m-auto w-1/2 h-1/2 object-contain" />
          )}
          <span class={'absolute top-2 left-2 sm:top-2.5 sm:left-2.5 truncate ' + (art ? 'max-w-[calc(100%-3.5rem)] sm:max-w-[calc(100%-4.25rem)]' : 'max-w-[calc(100%-1rem)]') + ' px-[7px] py-[3px] sm:px-[9px] sm:py-1 rounded-md bg-black/45 text-[11px] sm:text-sm font-bold'}>
            {name}
          </span>
          {on && <LiveProgress pct={progressOf(on, now)} class="absolute left-2 right-2 bottom-2 sm:left-2.5 sm:right-2.5 sm:bottom-2.5 h-[3px] sm:h-1" />}
        </span>
        {/* A space between the badge and the title, so the visible text reads as the name says it. */}{' '}
        <span class="block mt-1.5 sm:mt-2 text-sm sm:text-[17px] font-semibold text-gray-100 truncate">{on ? on.title : c.title}</span>
        {!on && <span class="block text-[11px] sm:text-xs text-gray-400">No guide information</span>}
      </Link>
    </li>
  );
}

/** An up-next episode's second line: "S2 · The Title", or the title when the season isn't known. */
export function upNextLine(it: HomeItem): string {
  return it.season !== undefined && it.season !== null ? `S${it.season} · ${it.title}` : it.title;
}

/** A landscape card for the next episode of a series: the series, then "S2 · The Title". Plays it. */
function UpNextCard({ item }: { item: HomeItem }) {
  const series = item.series_title || item.title;
  const line = upNextLine(item);
  return (
    <li class="w-56 sm:w-[300px] flex-shrink-0">
      <Link {...NAV} href={playHref(item.ref)} class="card group block rounded-lg" aria-label={`${series}, ${line}`}>
        <span class="relative block aspect-video rounded-lg overflow-hidden bg-white/5">
          <Artwork src={item.image} title={series} named={false} class="object-cover object-[50%_25%]" />
        </span>
        <span class="block mt-1.5 text-[13px] sm:text-sm font-semibold text-gray-100 truncate">{series}</span>
        <span class="block text-[11px] sm:text-xs text-gray-400 truncate">{line}</span>
      </Link>
    </li>
  );
}

function UpNextShelf({ row }: { row: HomeRow | undefined }) {
  const items = row?.items ?? [];
  if (!items.length) return null;
  return (
    <Shelf id="up_next" title={row?.title || 'Up next'}>
      {items.map((it) => (
        <UpNextCard key={it.ref} item={it} />
      ))}
    </Shelf>
  );
}

/**
 * Today's pick: one theme a day from the server, on a band the width of
 * the page rather than a card, so its title and posters keep the rows'
 * gutter. Owned and streamed titles mix in it, so posters are badged.
 */
function TodaysPick({ row }: { row: HomeRow | undefined }) {
  if (!row?.items.length) return null;
  return (
    <div class="py-3 sm:py-4 bg-gradient-to-b from-highlight/10 to-highlight/[.03] border-y border-highlight/15">
      <PosterShelf id="todays_pick" title={row.title} items={row.items} eyebrow="Today's pick · changes daily" badges />
    </div>
  );
}

/** How long a slide shows before the next. */
const SLIDE_MS = 7000;

const reducedMotion = () => window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false;

/** A chevron for the carousel's previous and next buttons. */
function Chevron({ left }: { left?: boolean }) {
  return (
    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
      <path d={left ? 'M15 18l-6-6 6-6' : 'M9 18l6-6-6-6'} />
    </svg>
  );
}

/**
 * The hero's slides, one shown at a time and crossfading to the next every
 * SLIDE_MS. It holds while the pointer or focus is on it, while the tab is
 * hidden, and always with reduced motion. Swipe, the arrow keys (Left on a
 * slide's first button, Right on its last) and the dots change slide. One
 * slide shows alone, without dots.
 */
function HeroCarousel({ slides, now, client }: { slides: HomeHero[]; now: number; client: Client }) {
  const [at, setAt] = useState(0);
  const [hovered, setHovered] = useState(false);
  const [focused, setFocused] = useState(false);
  const [hidden, setHidden] = useState(() => document.visibilityState === 'hidden');
  const [still] = useState(reducedMotion);
  const [said, setSaid] = useState('');
  const root = useRef<HTMLDivElement>(null);
  const touch = useRef<{ x: number; y: number } | null>(null);
  const n = slides.length;
  const i = Math.min(at, n - 1);

  useEffect(() => {
    const f = () => setHidden(document.visibilityState === 'hidden');
    document.addEventListener('visibilitychange', f);
    return () => document.removeEventListener('visibilitychange', f);
  }, []);

  const paused = hovered || focused || hidden || still || n < 2;
  useEffect(() => {
    if (paused) return;
    const t = setTimeout(() => setAt((i + 1) % n), SLIDE_MS);
    return () => clearTimeout(t);
  }, [i, n, paused]);

  /** Moves to slide to, as the person asked: it's announced, and focus can follow. */
  const go = (to: number, focusSlide = false) => {
    const k = (to + n) % n;
    setAt(k);
    setSaid(`Slide ${k + 1} of ${n}: ${slideLabel(slides[k]!)}`);
    if (focusSlide)
      requestAnimationFrame(() => root.current?.querySelector<HTMLElement>(`[data-slide="${k}"] [data-nav]`)?.focus({ preventScroll: true }));
  };

  if (!n) return null;
  const slide = (s: HomeHero, k: number) => {
    const id = `hero-title-${k}`;
    return s.kind === 'live' ? (
      <LiveHero key={s.channel.ref} channel={s.channel} programme={s.programme} now={now} titleId={id} />
    ) : (
      <Hero key={s.item.ref} item={s.item} resuming={s.resuming} client={client} titleId={id} priority={k === 0} />
    );
  };
  if (n === 1) return slide(slides[0]!, 0);

  const onKeyDown = (e: KeyboardEvent) => {
    if ((e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
    const el = e.target as HTMLElement;
    const back = e.key === 'ArrowLeft';
    if (el.closest('[data-carousel-control]')) {
      e.preventDefault();
      e.stopPropagation();
      go(back ? i - 1 : i + 1);
      return;
    }
    const navs = [...(root.current?.querySelectorAll<HTMLElement>(`[data-slide="${i}"] [data-nav]`) ?? [])];
    if (!navs.length || el !== (back ? navs[0] : navs[navs.length - 1])) return;
    e.preventDefault();
    e.stopPropagation();
    go(back ? i - 1 : i + 1, true);
  };

  return (
    <div
      ref={root}
      class={'relative ' + HERO_H}
      role="region"
      aria-roledescription="carousel"
      aria-label="Featured"
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
      onFocusIn={() => setFocused(true)}
      onFocusOut={(e: FocusEvent) => {
        if (!root.current?.contains(e.relatedTarget as Node | null)) setFocused(false);
      }}
      onKeyDown={onKeyDown}
      onTouchStart={(e: TouchEvent) => {
        const t = e.touches[0];
        touch.current = t ? { x: t.clientX, y: t.clientY } : null;
      }}
      onTouchEnd={(e: TouchEvent) => {
        const from = touch.current;
        const t = e.changedTouches[0];
        touch.current = null;
        if (!from || !t) return;
        const dx = t.clientX - from.x;
        if (Math.abs(dx) > 48 && Math.abs(dx) > Math.abs(t.clientY - from.y)) go(dx < 0 ? i + 1 : i - 1);
      }}
    >
      {slides.map((s, k) => (
        <div
          key={s.kind === 'live' ? 'live' : s.item.ref}
          data-slide={k}
          class={'hero-slide absolute inset-0 ' + (k === i ? 'opacity-100 z-10' : 'opacity-0 pointer-events-none')}
          role="group"
          aria-roledescription="slide"
          aria-label={`${k + 1} of ${n}: ${slideLabel(s)}`}
          aria-hidden={k === i ? undefined : 'true'}
          inert={k !== i}
        >
          {slide(s, k)}
        </div>
      ))}
      {/* Under a wide screen's poster (its foot is at bottom-14), not over it. */}
      <div class="absolute z-20 bottom-0 inset-x-0 flex justify-center sm:inset-x-auto sm:right-12 sm:bottom-3 sm:gap-2 items-center">
        <button
          type="button"
          data-carousel-control
          class="hidden sm:flex w-9 h-9 rounded-full bg-white/15 hover:bg-white/25 backdrop-blur-sm items-center justify-center text-white"
          aria-label="Previous slide"
          onClick={() => go(i - 1)}
        >
          <Chevron left />
        </button>
        <div class="flex items-center">
          {slides.map((s, k) => (
            <button
              key={k}
              type="button"
              data-carousel-control
              class="p-[9px] group"
              aria-label={`Show slide ${k + 1} of ${n}: ${slideLabel(s)}`}
              aria-current={k === i ? 'true' : undefined}
              onClick={() => go(k)}
            >
              <span class={'block h-1.5 rounded-full transition-all ' + (k === i ? 'w-4 bg-white' : 'w-1.5 bg-white/40 group-hover:bg-white/70')} />
            </button>
          ))}
        </div>
        <button
          type="button"
          data-carousel-control
          class="hidden sm:flex w-9 h-9 rounded-full bg-white/15 hover:bg-white/25 backdrop-blur-sm items-center justify-center text-white"
          aria-label="Next slide"
          onClick={() => go(i + 1)}
        >
          <Chevron />
        </button>
      </div>
      <span class="sr-only" aria-live="polite">
        {said}
      </span>
    </div>
  );
}

export function HomePage({ client = api }: { client?: Client }) {
  useEffect(() => {
    document.title = pageTitle('Home');
  }, []);

  const prefs = usePrefs();
  const home = useGet<Home>('/home', undefined, client);
  const [now] = useClock(TICK_MS);
  const [recent] = useState(recentChannels);
  // The row waits for the home rows; without a home (an error) it goes by the recent channels.
  const homeKnown = !home.loading;
  const rowRefs = useMemo(
    () => (homeKnown ? homeOnNowRefs(home.data, recent, prefs.hidden_channels) : []),
    [homeKnown, home.data, recent, prefs.hidden_channels],
  );
  // The live slide's channel is the first of a few likely ones with something on.
  const heroRefs = useMemo(
    () => (homeKnown ? liveCandidates(home.data, recent, prefs.hidden_channels).slice(0, LIVE_ASK) : []),
    [homeKnown, home.data, recent, prefs.hidden_channels],
  );
  const asked = useMemo(() => [...new Set([...heroRefs, ...rowRefs])], [heroRefs, rowRefs]);
  const { nn, settled } = useNowNexts(asked, client);

  // The slides wait for those channels' answers, so a live slide isn't added a moment later.
  const heroKnown = homeKnown && heroRefs.every((r) => settled.has(r));
  const slides = heroKnown ? heroSlides(heroRefs, nn, now, home.data, pickHero(home.data, 'all')) : [];
  useEffect(() => {
    if (heroKnown) markIntroReady();
  }, [heroKnown]);
  const cards = onNowCards(rowRefs, nn, now);
  const rowLoading = !homeKnown || (cards.length === 0 && rowRefs.some((r) => !settled.has(r)));
  const cont = rowOf(home.data, 'continue_watching');
  const added = rowOf(home.data, 'recently_added');
  const because = (home.data?.rows ?? []).filter((r) => r.id.startsWith('because_you_watched') && r.items.length > 0);
  // A source's own rows (AIOStreams catalogs such as trending), after the "because" rows.
  const shelves = (home.data?.rows ?? []).filter((r) => r.id.startsWith('shelf_') && r.items.length > 0);
  // Titles yet to come out, from the same catalogs, soonest first: to favorite ahead of time.
  const soon = home.data?.rows.find((r) => r.id === 'coming_soon');
  const upNext = home.data?.rows.find((r) => r.id === 'up_next');
  const pick = home.data?.rows.find((r) => r.id === 'todays_pick');
  const empty =
    homeKnown &&
    !home.error &&
    !slides.length &&
    !cards.length &&
    !rowLoading &&
    !cont.length &&
    !upNext?.items.length &&
    !because.length &&
    !shelves.length &&
    !soon?.items.length &&
    !pick?.items.length &&
    !added.length;

  return (
    <div class="min-w-0 pb-8" onKeyDown={arrowNav}>
      {!heroKnown ? (
        <div class={'bg-white/5 animate-pulse ' + HERO_H} role="status">
          <span class="sr-only">Loading…</span>
        </div>
      ) : slides.length ? (
        <HeroCarousel slides={slides} now={now} client={client} />
      ) : (
        <div class="px-4 pt-[calc(0.875rem+env(safe-area-inset-top))] pb-2 sm:pt-[calc(5rem+env(safe-area-inset-top))]">
          <PhoneHeader class="sm:hidden" />
          <h1 class="sr-only">Home</h1>
        </div>
      )}

      <div class="flex flex-col gap-5 sm:gap-9 pt-4 sm:pt-2">
        {home.error && (
          <div class={GUTTER}>
            <ErrorBox retry={home.reload}>{home.error}</ErrorBox>
          </div>
        )}
        {rowLoading && rowRefs.length > 0 ? (
          <SkeletonShelf id="on_now" title="On now" wide />
        ) : (
          cards.length > 0 && (
            <Shelf id="on_now" title="On now" more="/channels" moreLabel="Guide">
              {cards.map((c) => (
                <ChannelNowCard key={c.channel.ref} card={c} now={now} />
              ))}
            </Shelf>
          )
        )}
        {home.loading ? <SkeletonShelf id="loading" title="Continue watching" wide /> : <ContinueShelf items={cont} />}
        <UpNextShelf row={upNext} />
        <RecordingsShelf home={home.data} />
        {because.map((r) => (
          <PosterShelf key={r.id} id={r.id} title={r.title} items={r.items} />
        ))}
        {shelves.map((r) => (
          <PosterShelf key={r.id} id={r.id} title={r.title} items={r.items} badges />
        ))}
        {soon && <PosterShelf id="coming_soon" title={soon.title || 'Coming soon'} items={soon.items} badges />}
        <TodaysPick row={pick} />
        <PosterShelf id="recently_added" title={home.data?.rows.find((r) => r.id === 'recently_added')?.title ?? 'Recently added'} items={added} />
        {empty && (
          <div class="text-center text-gray-400 py-12 px-4">
            <p class="text-xl mb-2">Nothing to watch yet</p>
            <p>
              Open{' '}
              <Link href="/channels" class={LINK}>
                Live TV
              </Link>{' '}
              or the{' '}
              <Link href="/library" class={LINK}>
                Library
              </Link>
              , or ask an admin to add a source in Settings.
            </p>
          </div>
        )}
      </div>
    </div>
  );
}
