// Live TV (/channels), design B: the page title with its Guide | Recordings
// control, a hero for the program selected (what
// is on now on the first channel until a cell is chosen; its art, a LIVE
// badge, the time left, Watch live and Record), filter chips (All,
// Favorites, then the channel categories) and a time grid: channels as
// rows of cards (logo, number) and programs as rounded cells placed by
// time, the part of what's on already watched shaded, a "now" line with a
// dot, half-hour marks, scrolling sideways through the window. Earlier,
// Now and Later move the window. Pages of channels load as the grid
// scrolls (GET /guide's next).
//
// While it shows "Now" the guide follows the clock: the now line moves,
// what is on now changes as programs end, and every half hour the window
// slides on (one refetch, keeping the rows, scroll and focus). Earlier and
// Later stop following until Now. The clock stops while the tab is hidden.
//
// Only the rows on screen are rendered, so 500 channels stay smooth. The
// arrow keys move between cells as a TV remote's would (up and down keep
// the time, left and right go program by program); Enter on a channel
// or a program on now plays the channel. A program that has ended and
// is in the channel's archive (the guide's catchup) is marked ↺, and Enter
// on it plays it from its start (catch-up); other past ones don't play.
//
// A person's preferences (lib/prefs.ts) shape it: the category it opens
// on, the channels they hid (left out), their favorite channels first
// (marked ★; GET /favorites's channels) and the clock times are written in. The Favorites
// chip shows only those channels.
//
// Under 640 px (a phone) the page is a now/next list instead (PhoneList): one row a channel, with what's on, how far through,
// when it ends and what's next; a tap plays it, and its chevron (or a long
// press) opens the grid for the day at that channel (?grid=1&channel=). No
// hero, no Earlier/Now/Later; search is in the phone's header.
//
// With the DVR on, a program that will record has a red dot; the hero
// has Record, Record series and Cancel (components/Record.tsx), and R
// records the focused program. Recordings, the other half of the Guide |
// Recordings control, lists them all.

import { pageTitle } from '../brand/theme';
import type { Ref } from 'preact';
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'preact/hooks';
import { api, errorMessage, type Client } from '../api/client';
import { getGuide } from '../api/guide';
import type { Category, DVRInfo, GuideChannel, Item, Page, Programme, ProgrammeRecording } from '../api/types';
import { ChevronIcon, PlayIcon, SearchIcon } from '../components/Icons';
import { RecordControls, RecordDot, useDVR } from '../components/Record';
import { Badge, BTN_SECONDARY, BTN_SMALL, ErrorBox, LiveTVTabs, PageTitle, Poster, tint } from '../components/ui';
import {
  anchorOf,
  arrangeChannels,
  blockAt,
  canShift,
  canStartOver,
  catchupPlayHref,
  guidePlayHref,
  guideWindow,
  halfHourMarks,
  isAiring,
  isCatchup,
  lastPlayedChannel,
  startOverPlayHref,
  layoutRow,
  MINUTE,
  nowLeft,
  setChannelOrder,
  setLastChannel,
  SHIFT_MS,
  timeOfDay,
  timeRange,
} from '../lib/guide';
import { span } from '../lib/format';
import { progressOf } from '../lib/home';
import { applyChange, type MarkChange, markOf, NO_CHANGES, upcoming } from '../lib/dvr';
import { useClock, useGet } from '../lib/hooks';
import { usePrefs } from '../lib/prefs';
import { Link, navigate } from '../lib/router';
import { arrangeGuideCategories, EDIT_RETURN_KEY, shownCategory } from '../lib/guideCategories';
import { categoryLabel } from './Library';
import { Allowed } from '../components/Profiles';

/** Row and header heights, px: 68 px cells with 4 px between rows. */
export const ROW_H = 72;
export const HEADER_H = 36;
/** 6 px a minute: 180 px a half hour. */
export const PX_PER_MS = 6 / MINUTE;
/** On a phone, 3.5 px a minute (105 px a half hour), so more than an hour fits. */
export const PHONE_PX_PER_MS = 3.5 / MINUTE;
/** An airing cell at least this wide shows a thumbnail of its art. */
const THUMB_MIN_W = 150;
/** Rows rendered above and below the visible ones. */
const OVERSCAN = 8;
/** Channels per page of GET /guide. */
const PAGE = 100;
/** Load the next page when the rows on screen come this close to the end. */
const AHEAD = 20;
/** How often the now line moves (3 px at PX_PER_MS). */
export const TICK_MS = 30_000;
/** The most channels one GET /guide returns. */
const MAX_PAGE = 500;
/** How many more pages are asked for to find a channel to come back to before giving up. */
const FIND_PAGES = 10;
/** The most favorite channels asked for: one page of GET /favorites. */
const FAVORITE_CHANNELS = 500;

/** A CSS length in px: Preact 11 no longer appends "px" to numeric style values. */
const px = (n: number) => `${n}px`;

interface Focus {
  row: number;
  /** A block's index in the row's blocks, or -1 for the channel itself. */
  col: number;
}

export interface GuidePages {
  channels: GuideChannel[];
  next: string | undefined;
  incomplete: boolean;
  loading: boolean;
  error: string;
  loadMore: () => void;
  reload: () => void;
  /** Tries what failed again: the first page, or the next. */
  retry: () => void;
}

/**
 * Pages through GET /guide for a window and category. With keep, a new
 * window (of the same category) replaces the channels already loaded only
 * once it arrives, asking for as many as are shown, so the guide doesn't
 * blank or lose its place as the window slides on.
 */
export function useGuidePages(
  from: number,
  to: number,
  category: string,
  client: Client = api,
  pageSize = PAGE,
  keep = false,
): GuidePages {
  const [channels, setChannels] = useState<GuideChannel[]>([]);
  const [next, setNext] = useState<string | undefined>();
  const [incomplete, setIncomplete] = useState(false);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [tick, setTick] = useState(0);
  const gen = useRef(0);
  const busy = useRef(false);
  const ac = useRef<AbortController | null>(null);
  const failedFirst = useRef(false);

  const load = useCallback(
    (cursor: string | undefined, g: number, limit = pageSize, quiet = false) => {
      busy.current = true;
      if (!quiet) setLoading(true);
      const c = new AbortController();
      ac.current = c;
      getGuide(
        { from: new Date(from), to: new Date(to), category: category || undefined, limit, cursor },
        client,
        c.signal,
      )
        .then((p) => {
          if (g !== gen.current) return;
          setChannels((prev) => (cursor ? prev.concat(p.channels) : p.channels));
          setNext(p.next);
          setIncomplete((was) => (cursor ? was : false) || !!p.incomplete);
          setError('');
        })
        .catch((e: unknown) => {
          if (g !== gen.current) return;
          failedFirst.current = !cursor;
          setError(errorMessage(e));
        })
        .finally(() => {
          if (g !== gen.current) return;
          busy.current = false;
          setLoading(false);
        });
    },
    [from, to, category, client, pageSize],
  );

  const shown = useRef({ category, count: 0 });
  shown.current.count = channels.length;
  const keepRef = useRef(keep);
  keepRef.current = keep;
  useEffect(() => {
    const g = ++gen.current;
    const kept = keepRef.current && shown.current.category === category ? shown.current.count : 0;
    shown.current.category = category;
    if (kept > 0) {
      load(undefined, g, Math.min(MAX_PAGE, Math.max(pageSize, kept)), true);
    } else {
      setChannels([]);
      setNext(undefined);
      setIncomplete(false);
      load(undefined, g);
    }
    return () => ac.current?.abort();
    // category and pageSize are in load.
  }, [load, tick]);

  const nextRef = useRef(next);
  nextRef.current = next;
  const errRef = useRef(error);
  errRef.current = error;
  const loadMore = useCallback(() => {
    if (nextRef.current && !busy.current && !errRef.current) load(nextRef.current, gen.current);
  }, [load]);
  const reload = useCallback(() => setTick((t) => t + 1), []);
  // A later page that failed is asked for again (loadMore holds back while an error shows).
  const retry = useCallback(() => {
    if (failedFirst.current) reload();
    else if (nextRef.current && !busy.current) load(nextRef.current, gen.current);
  }, [reload, load]);
  return { channels, next, incomplete, loading, error, loadMore, reload, retry };
}

/** The rows from first to last (inclusive) to render for a scroll position. */
export function visibleRows(scrollTop: number, viewport: number, rows: number, overscan = OVERSCAN): [number, number] {
  // The body starts below the sticky header, which covers as much of the
  // viewport: scrollTop is the body's first visible pixel.
  const top = Math.max(0, scrollTop);
  const first = Math.max(0, Math.floor(top / ROW_H) - overscan);
  const last = Math.min(rows - 1, Math.ceil((top + viewport) / ROW_H) + overscan);
  return [first, last];
}

const viewportWidth = () => (typeof window === 'undefined' ? 1024 : window.innerWidth);
/** Narrower than this (Tailwind's sm) is a phone: the now/next list. */
export const PHONE_MAX_W = 640;

/** Whether the window is phone-narrow, following resizes. */
function useNarrow(): boolean {
  const [narrow, setNarrow] = useState(() => viewportWidth() < PHONE_MAX_W);
  useEffect(() => {
    const on = () => setNarrow(viewportWidth() < PHONE_MAX_W);
    window.addEventListener('resize', on);
    return () => window.removeEventListener('resize', on);
  }, []);
  return narrow;
}

/** Channel column width: a logo-and-number card on a phone, with the name wider. */
function channelWidth(): number {
  const w = viewportWidth();
  return w < 640 ? 76 : w < 1024 ? 152 : 200;
}

/** Pixels a millisecond: the time scale. */
function timeScale(): number {
  return viewportWidth() < 640 ? PHONE_PX_PER_MS : PX_PER_MS;
}

/** "1h 8m", "40m": a duration, rounded up to the minute. */
export function minutes(ms: number): string {
  return span(ms, true);
}

/** A filter chip: selected, filled light; the others outlined. */
function filterChip(on: boolean): string {
  return (
    'chip relative flex-shrink-0 flex items-center h-8 px-3.5 rounded-full text-[13px] font-semibold whitespace-nowrap transition-colors ' +
    (on ? 'bg-gray-100 text-ink' : 'border border-white/16 text-gray-100 hover:bg-white/10')
  );
}

/** The hero's buttons: pills, the first white. */
const HERO_BTN =
  'inline-flex items-center justify-center gap-1.5 sm:gap-2 h-9 sm:h-11 px-3.5 sm:px-5 rounded-full text-[13px] sm:text-[15px] font-bold whitespace-nowrap transition-colors disabled:opacity-50';
const HERO_BTN_PRIMARY = HERO_BTN + ' bg-action text-action-text hover:brightness-110';
const HERO_BTN_SECONDARY = HERO_BTN + ' btn-outline';

const isShown = (el: Element | null): el is HTMLElement => !!el && (el as HTMLElement).offsetParent !== null;

/**
 * The channels a person favorited (GET /favorites, up to 500 of them).
 * Asked for only when wanted; null until the server answers (none if it
 * can't).
 */
export function useFavoriteChannels(wanted: boolean, client: Client = api): ReadonlySet<string> | null {
  const favs = useGet<Page>(wanted ? '/favorites' : null, { kind: 'channel', limit: FAVORITE_CHANNELS }, client);
  return useMemo(() => {
    if (!wanted || (!favs.data && !favs.error)) return null;
    return new Set((favs.data?.items ?? []).filter((it) => it.kind === 'channel').map((it) => it.ref));
  }, [wanted, favs.data, favs.error]);
}

export function Guide({ query, client = api }: { query: URLSearchParams; client?: Client }) {
  const prefs = usePrefs();
  // No category in the address opens on the preferred one; "All Channels"
  // is then an empty one in the address.
  // The Favorites chip: all channels, only the favorite ones shown.
  const favMode = query.get('favorites') === '1';
  // A phone: the now/next list, or the grid for the day at one channel.
  const narrow = useNarrow();
  const dayGuide = narrow && query.get('grid') === '1';
  const list = narrow && !dayGuide;
  // Categories, as the Library page lists them, in the person's order with
  // the ones they hid left out (the server applies guide_categories).
  const [cats, setCats] = useState<Category[]>([]);
  const [catsLoaded, setCatsLoaded] = useState(false);
  const savedCats = prefs.guide_categories;
  const savedKey = savedCats ? JSON.stringify(savedCats) : '';
  useEffect(() => {
    const ac = new AbortController();
    client
      .get<{ categories: Category[] }>('/categories', { query: { kind: 'channel' }, signal: ac.signal })
      .then((d) => {
        setCats(d.categories ?? []);
        setCatsLoaded(true);
      })
      .catch(() => {});
    return () => ac.abort();
  }, [client, savedKey]);
  // A category the person has since hidden (or that is gone) opens All channels.
  const category = favMode ? '' : shownCategory(query.get('category') ?? prefs.guide_category, cats, catsLoaded);
  /** What the rows are filtered by: a new one starts at the top left. */
  const filterKey = favMode ? '\u2605' : category;
  const favorites = useFavoriteChannels(prefs.favorites_first || favMode, client);
  // follow: the window is Now's and slides on with the clock; slid: it
  // last moved by sliding on (so the rows, scroll and focus stay).
  const [win, setWin] = useState(() => ({ ...guideWindow(Date.now()), follow: true, slid: false }));
  const [now, syncNow] = useClock(TICK_MS);
  const pages = useGuidePages(win.from, win.to, category, client, PAGE, win.slid);
  const channels = useMemo(() => {
    const shown = arrangeChannels(pages.channels, prefs.hidden_channels, prefs.favorites_first ? favorites : null);
    if (!favMode) return shown;
    return favorites ? shown.filter((c) => favorites.has(c.channel.ref)) : [];
  }, [pages.channels, prefs.hidden_channels, prefs.favorites_first, favorites, favMode]);

  useEffect(() => {
    document.title = pageTitle('Live TV');
  }, []);

  // Following: a new half hour slides the window on (a refetch every 30
  // minutes, or one on coming back to the tab), so the now line stays in it.
  useEffect(() => {
    if (!win.follow) return;
    const w = guideWindow(now);
    if (w.from !== win.from) setWin({ ...w, follow: true, slid: true });
  }, [now, win.follow, win.from]);
  /** How far the window is from Now's. */
  const offset = win.from - guideWindow(now).from;

  const multi = useMemo(() => new Set(cats.map((c) => c.source.id)).size > 1, [cats]);
  const sortedCats = useMemo(
    () => arrangeGuideCategories(cats, savedCats, (c) => categoryLabel(c, multi)),
    [cats, multi, savedCats],
  );
  const catName = sortedCats.find((c) => c.id === category)?.name;

  function setCategory(id: string) {
    navigate('/channels' + (id || prefs.guide_category ? '?category=' + encodeURIComponent(id) : ''), { replace: true });
  }
  const showFavorites = () => navigate('/channels?favorites=1', { replace: true });

  function shiftWindow(by: number | null) {
    const t = syncNow();
    const shift = by === null ? 0 : win.from - guideWindow(t).from + by;
    setWin({ ...guideWindow(t, shift), follow: shift === 0, slid: false });
  }

  const chW = channelWidth();
  const ppm = timeScale();
  const span = (win.to - win.from) * ppm;
  const blocks = useMemo(
    () => channels.map((c) => layoutRow(c.programmes, win.from, win.to, ppm)),
    [channels, win.from, win.to, ppm],
  );
  const marks = useMemo(() => halfHourMarks(win.from, win.to, ppm), [win.from, win.to, ppm]);
  const nowX = nowLeft(now, win.from, win.to, ppm);

  // Scrolling and the rows on screen.
  const scroller = useRef<HTMLDivElement>(null);
  const [scroll, setScroll] = useState({ top: 0, height: 0 });
  const raf = useRef(0);
  const onScroll = useCallback(() => {
    if (raf.current) return;
    raf.current = requestAnimationFrame(() => {
      raf.current = 0;
      const el = scroller.current;
      if (el) setScroll({ top: el.scrollTop, height: el.clientHeight });
    });
  }, []);
  // The grid is watched from whenever it mounts: it can come after a
  // loading or empty state, or a phone turned on its side.
  const resized = useRef<ResizeObserver | null>(null);
  const scrollerRef = useCallback((el: HTMLDivElement | null) => {
    resized.current?.disconnect();
    resized.current = null;
    scroller.current = el;
    if (!el) return;
    setScroll({ top: el.scrollTop, height: el.clientHeight });
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(() => setScroll({ top: el.scrollTop, height: el.clientHeight }));
    ro.observe(el);
    resized.current = ro;
  }, []);
  useEffect(
    () => () => {
      resized.current?.disconnect();
      if (raf.current) cancelAnimationFrame(raf.current);
    },
    [],
  );
  // A new window or category starts at the top left; sliding on keeps the
  // rows and the programs where they were on screen.
  const scrolledFor = useRef({ from: win.from, filterKey });
  useLayoutEffect(() => {
    const prev = scrolledFor.current;
    scrolledFor.current = { from: win.from, filterKey };
    const el = scroller.current;
    if (!el) return;
    if (win.slid && prev.filterKey === filterKey) {
      el.scrollLeft = Math.max(0, el.scrollLeft - (win.from - prev.from) * ppm);
      return;
    }
    el.scrollTop = 0;
    el.scrollLeft = 0;
    setScroll({ top: 0, height: el.clientHeight });
  }, [win.from, win.to, filterKey]);

  const viewport = scroll.height || 800;
  const [first, last] = visibleRows(scroll.top, viewport - HEADER_H, channels.length);
  const pageRows = Math.max(1, Math.floor((viewport - HEADER_H) / ROW_H));

  // The raw count too: a page that adds no rows (all hidden, or none a
  // favorite) still asks for the next.
  const { loadMore } = pages;
  const loaded = pages.channels.length;
  useEffect(() => {
    if (loaded > 0 && last >= channels.length - AHEAD) loadMore();
  }, [last, channels.length, loaded, loadMore]);

  // Focus: a cell, and the time up and down keep to.
  const [focus, setFocus] = useState<Focus | null>(null);
  const anchor = useRef(now);
  const [hover, setHover] = useState<{ row: number; index: number } | null>(null);
  const dvr = useDVR(client);
  const [recMarks, setRecMarks] = useState(NO_CHANGES);
  const onMark = useCallback((c: MarkChange) => setRecMarks((m) => applyChange(m, c)), []);
  const details = useRef<HTMLElement>(null);
  /** The cell to put DOM focus on once it is rendered. */
  const wantFocus = useRef<Focus | null>(null);

  const focusedFor = useRef({ from: win.from, filterKey });
  useEffect(() => {
    const prev = focusedFor.current;
    focusedFor.current = { from: win.from, filterKey };
    if (win.slid && prev.filterKey === filterKey) {
      anchor.current = Math.max(anchor.current, win.from);
      return;
    }
    setFocus(null);
    anchor.current = Math.max(Date.now(), win.from);
  }, [win.from, filterKey]);

  /** Scrolls a cell into the area the sticky header and channel column leave. */
  const reveal = useCallback(
    (f: Focus) => {
      const el = scroller.current;
      if (!el) return;
      const ch = el.clientHeight || viewport;
      const cw = el.clientWidth;
      let st = el.scrollTop;
      const top = f.row * ROW_H;
      if (top < st) st = top;
      else if (top + ROW_H > st + ch - HEADER_H) st = top + ROW_H - (ch - HEADER_H);
      if (st !== el.scrollTop) {
        el.scrollTop = st;
        setScroll({ top: st, height: ch });
      }
      const b = f.col >= 0 ? blocks[f.row]?.[f.col] : undefined;
      if (b && cw > chW) {
        const area = cw - chW;
        let sl = el.scrollLeft;
        if (b.left < sl) sl = Math.max(0, b.left - 16);
        else if (b.left + Math.min(b.width, area) > sl + area) sl = b.left + Math.min(b.width, area) - area + 16;
        el.scrollLeft = sl;
      }
    },
    [blocks, chW, viewport],
  );

  const moveTo = useCallback(
    (f: Focus) => {
      if (channels.length === 0) return;
      const row = Math.max(0, Math.min(channels.length - 1, f.row));
      const n = blocks[row]?.length ?? 0;
      const col = f.col >= n ? n - 1 : f.col;
      const to = { row, col };
      wantFocus.current = to;
      setFocus(to);
      setHover(null);
      reveal(to);
    },
    [channels.length, blocks, reveal],
  );

  // Put DOM focus on the focused cell once it is rendered.
  useEffect(() => {
    const f = wantFocus.current;
    if (!f) return;
    const el = scroller.current?.querySelector<HTMLElement>(`[data-row="${f.row}"][data-col="${f.col}"]`);
    if (el) {
      wantFocus.current = null;
      el.focus({ preventScroll: true });
    }
  });

  // Keep the focus on its program when the blocks change (the window slid
  // on, or its guide came back), and move it on when the program on now
  // that it was on ends.
  const focusStart = useRef<number | null>(null);
  const focusBlocks = useRef(blocks);
  const focusNow = useRef(now);
  const firstShown = useRef(channels[0]);
  useLayoutEffect(() => {
    const changed = focusBlocks.current !== blocks;
    const prevNow = focusNow.current;
    focusBlocks.current = blocks;
    focusNow.current = now;
    // New data (not just another page): the hovered index means nothing now.
    if (firstShown.current !== channels[0]) {
      firstShown.current = channels[0];
      if (hover) setHover(null);
    }
    if (!focus || focus.col < 0) {
      focusStart.current = null;
      return;
    }
    const bs = blocks[focus.row] ?? [];
    let col = focus.col;
    const t = focusStart.current;
    if (changed && t !== null) {
      col = bs.findIndex((b) => b.start === t);
      if (col < 0) col = blockAt(bs, Math.max(t, win.from));
    }
    const b = bs[col];
    if (b && isAiring(b, prevNow) && !isAiring(b, now)) {
      const on = bs.findIndex((x) => isAiring(x, now));
      if (on >= 0) col = on;
    }
    focusStart.current = bs[col]?.start ?? null;
    if (col === focus.col) return;
    const a = document.activeElement;
    const to = { row: focus.row, col };
    if (!a || a === document.body || scroller.current?.contains(a)) wantFocus.current = to;
    if (col >= 0) anchor.current = anchorOf(bs[col]!, win.from);
    setFocus(to);
  });

  /** The cell to start from in a row: the program on now (or at the anchor), else the channel. */
  const startCol = useCallback(
    (row: number) => blockAt(blocks[row] ?? [], Math.max(anchor.current, win.from)),
    [blocks, win.from],
  );

  // A channel to come back to may be on a later page: those are asked for,
  // up to FIND_PAGES of them, while it isn't found.
  const findPages = useRef(0);
  const findLater = useCallback((): boolean => {
    if (!pages.next || pages.error || findPages.current >= FIND_PAGES) return false;
    if (!pages.loading) {
      findPages.current++;
      pages.loadMore();
    }
    return true;
  }, [pages]);

  // Coming back from the player: the channel that was playing.
  const restored = useRef(false);
  useEffect(() => {
    if (restored.current || channels.length === 0) return;
    const ref = lastPlayedChannel();
    const row = ref ? channels.findIndex((c) => c.channel.ref === ref) : -1;
    if (ref && row < 0 && findLater()) return; // maybe on a later page
    restored.current = true;
    if (row >= 0) {
      anchor.current = Math.max(Date.now(), win.from);
      moveTo({ row, col: startCol(row) });
    }
  }, [channels, findLater, moveTo, startCol, win.from]);

  // The day guide opened from the phone's list: the grid at that channel.
  const wantChannel = dayGuide ? query.get('channel') : null;
  const shownChannel = useRef<string | null>(null);
  useEffect(() => {
    if (!wantChannel || shownChannel.current === wantChannel || channels.length === 0) return;
    const row = channels.findIndex((c) => c.channel.ref === wantChannel);
    if (row < 0 && findLater()) return; // maybe on a later page
    shownChannel.current = wantChannel;
    restored.current = true;
    if (row >= 0) {
      anchor.current = Math.max(Date.now(), win.from);
      moveTo({ row, col: startCol(row) });
    }
  }, [wantChannel, channels, findLater, moveTo, startCol, win.from]);

  const play = useCallback(
    (ref: string) => {
      setChannelOrder(channels.map((c) => c.channel.ref));
      setLastChannel(ref);
      navigate(guidePlayHref(ref));
    },
    [channels],
  );

  /** A past program from the channel's archive: no channel up and down, it isn't live. */
  const playCatchup = useCallback((ref: string, p: Programme) => navigate(catchupPlayHref(ref, p)), []);
  /** The program on now from its start, from the archive (Start over). */
  const playStartOver = useCallback((ref: string, p: Programme) => navigate(startOverPlayHref(ref, p, true)), []);

  const chipsRef = useRef<HTMLDivElement>(null);
  const toolbar = useRef<HTMLDivElement>(null);
  const lastRow = useRef(0);
  if (focus) lastRow.current = focus.row;

  const focusChip = () => {
    const chip = chipsRef.current?.querySelector('[aria-pressed="true"]') ?? null;
    if (isShown(chip)) {
      chip.focus();
      return true;
    }
    return false;
  };
  const focusChipsOrNav = () => {
    if (!focusChip()) 
document.querySelector<HTMLElement>('nav .nav-link.active, nav .nav-link')?.focus();
  };
  const focusGrid = () => {
    const row = Math.min(lastRow.current, Math.max(0, channels.length - 1));
    moveTo({ row, col: focus && focus.row === row ? focus.col : startCol(row) });
  };

  const onGridKey = (e: KeyboardEvent) => {
    if (e.altKey || e.ctrlKey || e.metaKey) return;
    const f = focus ?? { row: 0, col: -1 };
    const rowBlocks = blocks[f.row] ?? [];
    const vertical = (row: number) => moveTo({ row, col: f.col === -1 ? -1 : blockAt(blocks[row] ?? [], anchor.current) });
    switch (e.key) {
      case 'ArrowUp':
        if (f.row === 0) {
          toolbar.current?.querySelector<HTMLElement>('[data-now]')?.focus();
          break;
        }
        vertical(f.row - 1);
        break;
      case 'ArrowDown':
        vertical(f.row + 1);
        break;
      case 'PageUp':
        vertical(f.row - pageRows);
        break;
      case 'PageDown':
        vertical(f.row + pageRows);
        break;
      case 'Home':
        vertical(0);
        break;
      case 'End':
        vertical(channels.length - 1);
        break;
      case 'ArrowLeft':
        if (f.col > 0) {
          anchor.current = anchorOf(rowBlocks[f.col - 1]!, win.from);
          moveTo({ row: f.row, col: f.col - 1 });
        } else if (f.col === 0) {
          moveTo({ row: f.row, col: -1 });
        } else {
          focusChipsOrNav();
        }
        break;
      case 'ArrowRight': {
        const col = f.col === -1 ? blockAt(rowBlocks, Math.max(now, win.from)) : f.col + 1;
        if (col < 0 || col >= rowBlocks.length) break;
        anchor.current = anchorOf(rowBlocks[col]!, win.from);
        moveTo({ row: f.row, col });
        break;
      }
      case 'r':
      case 'R': {
        // Records the focused program, as the details panel's button.
        const b = details.current?.querySelector<HTMLButtonElement>('[data-record]:not(:disabled)');
        if (!b) return;
        b.click();
        break;
      }
      default:
        return;
    }
    e.preventDefault();
  };

  // Arrow keys with nothing focused (the page just opened) start in the grid.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const a = document.activeElement;
      if (a && a !== document.body && a.id !== 'main') return;
      if (!['ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight'].includes(e.key) || channels.length === 0) return;
      e.preventDefault();
      focusGrid();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  });

  const onChipsKey = (e: KeyboardEvent) => {
    const items = Array.from(chipsRef.current?.querySelectorAll<HTMLElement>('[data-cat]') ?? []);
    const i = items.indexOf(e.target as HTMLElement);
    if (i < 0) return;
    switch (e.key) {
      case 'ArrowLeft':
        if (i > 0) items[i - 1]!.focus();
        else document.querySelector<HTMLElement>('nav .nav-link.active, nav .nav-link')?.focus();
        break;
      case 'ArrowRight':
        items[i + 1]?.focus();
        break;
      case 'ArrowDown':
        toolbar.current?.querySelector<HTMLElement>('[data-now]')?.focus();
        break;
      default:
        return;
    }
    e.preventDefault();
  };

  const onToolbarKey = (e: KeyboardEvent) => {
    const t = e.target as HTMLElement;
    if (t.tagName === 'SELECT' || t.tagName === 'INPUT') return;
    const items = Array.from(toolbar.current?.querySelectorAll<HTMLElement>('a, button:not(:disabled)') ?? []);
    const i = items.indexOf(t);
    if (i < 0) return;
    switch (e.key) {
      case 'ArrowLeft':
        (items[i - 1] ?? null)?.focus();
        break;
      case 'ArrowRight':
        (items[i + 1] ?? null)?.focus();
        break;
      case 'ArrowDown':
        if (channels.length) focusGrid();
        break;
      case 'ArrowUp':
        if (!focusChip()) return;
        break;
      default:
        return;
    }
    e.preventDefault();
  };

  // The cell selected: the focused one, else what's on now (or first in
  // the window) on the first channel.
  const defaultCol = blockAt(blocks[0] ?? [], Math.max(now, win.from));
  const selected: Focus | null = focus ?? (channels.length ? { row: 0, col: defaultCol } : null);

  // What the hero shows: the hovered program, else the selected cell's.
  const detail = useMemo(() => {
    const pick = hover ?? (selected ? { row: selected.row, index: -1, col: selected.col } : null);
    if (!pick) return null;
    const gc = channels[pick.row];
    if (!gc) return null;
    let p: Programme | undefined;
    if ('col' in pick) {
      const bs = blocks[pick.row] ?? [];
      const b = pick.col >= 0 ? bs[pick.col] : bs.find((x) => isAiring(x, now));
      p = b ? gc.programmes[b.index] : undefined;
    } else {
      p = gc.programmes[pick.index];
    }
    return { channel: gc.channel, recordable: gc.recordable, programme: p };
    // selected is new each render; its row and col are what count.
  }, [hover, selected?.row, selected?.col, channels, blocks, now]);

  // In Favorites, there are none only once every page is in and the favorites are known.
  const empty = !pages.loading && !pages.error && channels.length === 0 && !(favMode && (pages.next || !favorites));
  const total = channels.length;

  const rows = [];
  for (let i = first; i <= last; i++) {
    const gc = channels[i]!;
    const bs = blocks[i] ?? [];
    const focusedCol = focus?.row === i ? focus.col : null;
    const selectedCol = selected?.row === i ? selected.col : null;
    // Roving tabindex: one cell in the grid is in the tab order.
    const tabbable = (col: number) => (focus ? focusedCol === col : i === 0 && col === -1);
    const logo = gc.channel.image;
    rows.push(
      <div
        key={gc.channel.ref}
        role="row"
        aria-rowindex={i + 1}
        class="absolute left-0 flex"
        style={{ top: px(i * ROW_H), height: px(ROW_H), width: px(chW + span) }}
      >
        {/* The row header holds the channel's button: ARIA in HTML allows no
            rowheader role on a <button> itself. Opaque, so programs scrolled
            under the column don't show through. */}
        <div
          role="rowheader"
          aria-label={`${gc.channel.number ? gc.channel.number + ' ' : ''}${gc.channel.title}`}
          class="sticky left-0 z-10 flex-shrink-0 py-0.5 pr-1 bg-ink"
          style={{ width: px(chW) }}
        >
          <button
            type="button"
            data-row={i}
            data-col={-1}
            tabIndex={tabbable(-1) ? 0 : -1}
            onClick={() => play(gc.channel.ref)}
            onFocus={() => focusedCol !== -1 && setFocus({ row: i, col: -1 })}
            class="group h-full w-full text-left focus-visible:outline-none"
            title={gc.channel.title}
            aria-label={`${gc.channel.number ? gc.channel.number + ' ' : ''}${gc.channel.title}, play`}
          >
            <span
              class={
                'h-full w-full rounded-xl bg-card flex flex-col sm:flex-row items-center justify-center sm:justify-start gap-0.5 sm:gap-2.5 px-1.5 sm:px-2.5 transition-colors group-hover:bg-[#1c2540] group-hover:text-white group-focus-visible:ring-2 group-focus-visible:ring-accent ' +
                (selectedCol === -1 ? 'ring-2 ring-accent text-white' : 'text-gray-200')
              }
            >
              {logo && (
                <span class="w-11 h-7 sm:w-10 sm:h-10 flex-shrink-0 flex items-center justify-center">
                  <Poster src={logo} alt="" class="max-w-full max-h-full object-contain" />
                </span>
              )}
              <span class="min-w-0 max-w-full flex flex-col items-center sm:items-start text-center sm:text-left">
                {gc.channel.number !== undefined && (
                  <span class="text-[10px] sm:text-xs leading-tight text-muted tabular-nums">{gc.channel.number}</span>
                )}
                <span
                  class={
                    (logo ? 'hidden sm:block ' : 'block ') +
                    'max-w-full text-[11px] sm:text-sm font-semibold leading-tight line-clamp-2 break-words'
                  }
                >
                  {favorites?.has(gc.channel.ref) && (
                    <span class="mr-1 text-[11px] text-muted" title="A favorite channel" aria-hidden="true">
                      ★
                    </span>
                  )}
                  {gc.channel.title}
                </span>
              </span>
            </span>
          </button>
        </div>
        <div class="relative flex-shrink-0" style={{ width: px(span) }}>
          {bs.length === 0 && (
            <div
              class="absolute top-0.5 bottom-0.5 flex items-center px-3 rounded-xl border border-white/5 bg-cell text-muted text-sm"
              style={{ left: px(2), width: px(Math.min(span, 400)) }}
            >
              No program info
            </div>
          )}
          {bs.map((b, col) => {
            const p = gc.programmes[b.index]!;
            const on = isAiring(b, now);
            const past = !on && isCatchup(p, b, now);
            const ended = !on && b.stop <= now;
            const mark = markOf(recMarks, gc.channel.ref, p);
            const rec = upcoming(mark);
            const sel = selectedCol === col;
            const w = Math.max(2, b.width - 4);
            // What's on now: the part already watched, faintly, up to the now line.
            const watched = on && nowX !== null ? Math.min(w, Math.max(0, nowX - (b.left + 2))) : 0;
            const art = on && w >= THUMB_MIN_W ? p.image || p.backdrop : undefined;
            return (
              <button
                key={b.index}
                type="button"
                role="gridcell"
                data-row={i}
                data-col={col}
                data-airing={on ? '' : undefined}
                data-catchup={past ? '' : undefined}
                data-selected={sel ? '' : undefined}
                tabIndex={tabbable(col) ? 0 : -1}
                onClick={() =>
                  on ? play(gc.channel.ref) : past ? playCatchup(gc.channel.ref, p) : moveTo({ row: i, col })
                }
                onFocus={() => focusedCol !== col && setFocus({ row: i, col })}
                onMouseEnter={() => setHover({ row: i, index: b.index })}
                onMouseLeave={() => setHover(null)}
                data-recording={rec ? '' : undefined}
                aria-label={`${p.title}${p.subtitle ? ', ' + p.subtitle : ''}, ${timeRange(b.start, b.stop)}${rec ? (mark?.state === 'recording' ? ', recording' : ', will record') : ''}${on ? ', on now, play' : past ? ', catch-up, play from the start' : ''}`}
                class={
                  'absolute top-0.5 bottom-0.5 rounded-xl overflow-hidden text-left flex items-center gap-2 px-2.5 transition-colors focus-visible:outline-none focus-visible:border-2 focus-visible:border-accent ' +
                  (sel ? 'border-2 border-accent ' : 'border border-white/5 ') +
                  (on ? 'bg-cell-now hover:bg-[#212b45]' : 'bg-cell hover:bg-card') +
                  (ended ? ' text-gray-400' : '') +
                  (b.clippedStart ? ' rounded-l-none' : '') +
                  (b.clippedEnd ? ' rounded-r-none' : '')
                }
                style={{ left: px(b.left + 2), width: px(w) }}
              >
                {watched > 0 && (
                  <span
                    aria-hidden="true"
                    data-testid="watched"
                    class="absolute inset-y-0 left-0 bg-accent/12 pointer-events-none"
                    style={{ width: px(watched) }}
                  />
                )}
                {art && (
                  <Poster key={art} src={art} alt="" class="relative flex-none w-11 h-11 rounded-md object-cover" />
                )}
                <span class="relative min-w-0 flex-1 flex flex-col gap-0.5">
                  <span class="text-sm font-semibold truncate">
                    {b.clippedStart && <span aria-hidden="true">‹ </span>}
                    <RecordDot mark={mark} />
                    {past && (
                      <span aria-hidden="true" class="text-gray-300 mr-1" title="Catch-up: watch from the start">
                        ↺
                      </span>
                    )}
                    {p.title}
                  </span>{' '}
                  <span class="text-[11px] sm:text-xs text-muted truncate">
                    {p.subtitle || p.description || timeRange(b.start, b.stop)}
                  </span>
                </span>
              </button>
            );
          })}
        </div>
      </div>,
    );
  }

  const dayLabel = new Date(win.from).toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short' });
  const heading = catName ?? (favMode ? 'Favorites' : 'Live TV');
  const count = `${total}${pages.next ? '+' : ''} channels`;
  const chips = [
    { key: 'all', label: 'All', on: !favMode && !category, pick: () => setCategory('') },
    { key: 'fav', label: 'Favorites', on: favMode, pick: showFavorites },
    ...sortedCats.map((c) => ({
      key: c.id,
      label: categoryLabel(c, multi),
      on: !favMode && c.id === category,
      pick: () => setCategory(c.id),
    })),
  ];
  const timeBtn = BTN_SMALL;

  return (
    <div class="flex flex-col h-full min-w-0">
      {/* Wraps the segments under the title on a phone, rather than cut the title to "L…". */}
      <div class="flex flex-wrap items-center gap-x-3 gap-y-2 mb-3 min-w-0">
        <div class="flex items-baseline gap-2 min-w-0 mr-auto">
          <PageTitle class="truncate">{heading}</PageTitle>
          <span class="text-xs text-gray-500 flex-shrink-0">{count}</span>
        </div>
        <LiveTVTabs at="guide" recordings={!!dvr?.enabled} />
      </div>
      {detail && !narrow && (
        <GuideHero
          heroRef={details}
          channel={detail.channel}
          programme={detail.programme}
          recordable={detail.recordable}
          now={now}
          dvr={dvr}
          mark={detail.programme ? markOf(recMarks, detail.channel.ref, detail.programme) : undefined}
          onMark={onMark}
          onWatch={() => play(detail.channel.ref)}
          onCatchup={() => detail.programme && playCatchup(detail.channel.ref, detail.programme)}
          onStartOver={() => detail.programme && playStartOver(detail.channel.ref, detail.programme)}
          client={client}
        />
      )}

      <div class="flex flex-col lg:flex-row lg:items-center gap-2 lg:gap-4 mb-2 sm:mb-3">
        <div
          ref={chipsRef}
          role="group"
          aria-label="Filter channels"
          class="shelf flex gap-2 overflow-x-auto min-w-0 lg:flex-1 py-1 -mx-4 px-4 sm:mx-0 sm:px-0"
          onKeyDown={onChipsKey}
        >
          {chips.map((c) => (
            <button
              key={c.key}
              type="button"
              data-cat=""
              aria-pressed={c.on}
              onClick={c.pick}
              title={c.label}
              class={filterChip(c.on)}
            >
              {c.label}
            </button>
          ))}
        </div>
        {savedCats && (
          <EditCategoriesLink />
        )}
        {!list && (
        <div
          ref={toolbar}
          role="toolbar"
          aria-label="Guide time"
          class="flex flex-wrap items-center gap-1.5 sm:gap-2 flex-shrink-0"
          onKeyDown={onToolbarKey}
        >
          <button
            type="button"
            class={timeBtn}
            disabled={!canShift(now, offset - SHIFT_MS)}
            onClick={() => shiftWindow(-SHIFT_MS)}
          >
            ← Earlier
          </button>
          <button type="button" data-now="" class="btn btn-sm btn-primary" onClick={() => shiftWindow(null)}>
            Now
          </button>
          <button
            type="button"
            class={timeBtn}
            disabled={!canShift(now, offset + SHIFT_MS)}
            onClick={() => shiftWindow(SHIFT_MS)}
          >
            Later →
          </button>
          <Link href="/search?kinds=channel" class={BTN_SMALL} aria-label="Search channels" title="Search channels">
            <SearchIcon class="w-4 h-4 sm:hidden" />
            <span class="hidden sm:inline">Search</span>
          </Link>
        </div>
        )}
      </div>

      {pages.incomplete && (
        <p class="text-xs text-gray-400 mb-1" role="status">
          Some guide data is still loading or couldn't be read; showing what's available.{' '}
          <button type="button" class="underline underline-offset-2 hover:text-white" onClick={pages.reload}>
            Refresh
          </button>
        </p>
      )}

      <ErrorBox class="mb-2">
        {pages.error && (
          <>
            {pages.error}{' '}
            <button type="button" class="underline" onClick={pages.retry}>
              Try again
            </button>
          </>
        )}
      </ErrorBox>

      {list && !empty && !(pages.error && channels.length === 0) ? (
        <PhoneList
          channels={channels}
          favorites={favorites}
          now={now}
          onBoundary={syncNow}
          loading={pages.loading}
          more={!!pages.next}
          onMore={pages.loadMore}
          onPlay={(ref) => {
            setChannelOrder(channels.map((c) => c.channel.ref));
            setLastChannel(ref);
          }}
          dayHref={(ref) => {
            const q = new URLSearchParams(query);
            q.set('grid', '1');
            q.set('channel', ref);
            return '/channels?' + q.toString();
          }}
        />
      ) : empty ? (
        <div class="flex-1 flex items-center justify-center bg-card/60 rounded-2xl text-center text-gray-400 p-6">
          <div>
            {favMode ? (
              <>
                <p class="text-lg mb-2">No favorite channels</p>
                <p>Favorite a channel and it shows here.</p>
              </>
            ) : (
              <>
                <p class="text-lg mb-2">No channels {category ? 'in this category' : 'yet'}</p>
                {!category && <p>Sources are indexed after an admin adds them in Settings.</p>}
              </>
            )}
          </div>
        </div>
      ) : pages.error && channels.length === 0 ? null : (
        <div
          ref={scrollerRef}
          id="guide-grid"
          role="grid"
          aria-label="TV guide"
          aria-rowcount={total}
          aria-busy={pages.loading}
          // No taller than its rows: a short category ends after its last one.
          class="flex-initial min-h-0 overflow-auto relative"
          onScroll={onScroll}
          onKeyDown={onGridKey}
        >
          {/* Half-hour header */}
          <div class="sticky top-0 z-20 flex bg-ink" style={{ height: px(HEADER_H), width: px(chW + span) }}>
            <div
              class="sticky left-0 z-10 flex-shrink-0 flex items-center pl-1 pr-1 text-[11px] sm:text-xs font-bold text-muted bg-ink truncate"
              style={{ width: px(chW) }}
            >
              <span class="truncate">{dayLabel}</span>
            </div>
            <div class="relative flex-shrink-0" style={{ width: px(span) }} aria-hidden="true">
              {marks.map((m) => (
                <div
                  key={m.t}
                  class="absolute top-0 h-full text-xs text-muted pl-1 pt-2 tabular-nums whitespace-nowrap"
                  style={{ left: px(m.left) }}
                >
                  {timeOfDay(m.t)}
                </div>
              ))}
              {nowX !== null && (
                <>
                  <div class="absolute bottom-0 w-0.5 h-2 bg-accent" style={{ left: px(nowX - 1) }} />
                  <div
                    class="absolute bottom-1 w-2.5 h-2.5 rounded-full bg-accent"
                    style={{ left: px(nowX - 5) }}
                    data-testid="now-dot"
                  />
                </>
              )}
            </div>
          </div>

          <div class="relative" style={{ height: px(total * ROW_H), width: px(chW + span) }}>
            {rows}
            {nowX !== null && total > 0 && (
              <div
                class="absolute top-0 bottom-0 w-0.5 rounded-full bg-accent z-[5] pointer-events-none"
                style={{ left: px(chW + nowX - 1) }}
                aria-hidden="true"
                data-testid="now-line"
              />
            )}
          </div>
          {(pages.loading || pages.next) && (
            <div class="sticky left-0 p-3 text-center text-sm text-gray-400" style={{ width: 'min(100%, 100vw)' }}>
              {pages.loading ? (
                <span role="status">{total ? 'Loading more channels…' : 'Loading the guide…'}</span>
              ) : (
                <button type="button" class={BTN_SECONDARY} onClick={pages.loadMore}>
                  Load more channels
                </button>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
}

/** A row of the phone's list, px: its 64 px logo, 10 px above and below, and the line under it. */
export const PHONE_ROW_H = 85;
/** Rows of the phone's list kept above and below the screen. */
const PHONE_OVERSCAN = 10;

/** A long press, ms: opens a channel's day guide from the phone's list. */
const LONG_PRESS_MS = 500;

/** What's on a channel now and next, from its programs in the window. */
export function nowNextOf(gc: GuideChannel, now: number): { now?: Programme; next?: Programme } {
  const at = gc.programmes.findIndex((p) => Date.parse(p.start) <= now && now < Date.parse(p.stop));
  if (at >= 0) {
    const stop = Date.parse(gc.programmes[at]!.stop);
    return { now: gc.programmes[at], next: gc.programmes.find((p) => Date.parse(p.start) >= stop) };
  }
  return { next: gc.programmes.find((p) => Date.parse(p.start) > now) };
}

/**
 * Live TV on a phone: one row a channel (its logo, number and name, what's
 * on, an airtime bar with when it ends, and what's next). The row plays the
 * channel; the chevron, or a long press on the row, opens the day's grid at
 * it. The rows change at the programs' own ends, not on the next tick.
 */
function PhoneList({
  channels,
  favorites,
  now,
  onBoundary,
  loading,
  more,
  onMore,
  onPlay,
  dayHref,
}: {
  channels: GuideChannel[];
  favorites: ReadonlySet<string> | null;
  now: number;
  onBoundary: () => void;
  loading: boolean;
  more: boolean;
  onMore: () => void;
  onPlay: (ref: string) => void;
  dayHref: (ref: string) => string;
}) {
  // Only the rows on screen (and a few around them) are drawn: a long list
  // of channels would otherwise all be laid out and redrawn at every boundary.
  const list = useRef<HTMLDivElement>(null);
  const [scroll, setScroll] = useState({ top: 0, height: 0 });
  useEffect(() => {
    const el = list.current;
    if (!el) return;
    const read = () => setScroll((s) => (s.top === el.scrollTop && s.height === el.clientHeight ? s : { top: el.scrollTop, height: el.clientHeight }));
    read();
    el.addEventListener('scroll', read, { passive: true });
    window.addEventListener('resize', read);
    return () => {
      el.removeEventListener('scroll', read);
      window.removeEventListener('resize', read);
    };
  }, []);
  const first = Math.max(0, Math.floor(scroll.top / PHONE_ROW_H) - PHONE_OVERSCAN);
  const last = Math.min(channels.length, Math.ceil((scroll.top + (scroll.height || 800)) / PHONE_ROW_H) + PHONE_OVERSCAN);
  const rows = channels.slice(first, last).map((gc) => ({ gc, ...nowNextOf(gc, now) }));
  // The next program boundary among the rows drawn: refresh then.
  const boundary = rows.reduce((t, r) => {
    const end = r.now ? Date.parse(r.now.stop) : r.next ? Date.parse(r.next.start) : Infinity;
    return end > now && end < t ? end : t;
  }, Infinity);
  useEffect(() => {
    if (!Number.isFinite(boundary)) return;
    const t = setTimeout(onBoundary, Math.max(0, boundary - Date.now()) + 250);
    return () => clearTimeout(t);
  }, [boundary, onBoundary]);

  // More channels as the end of the list comes into view.
  const end = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = end.current;
    if (!el || !more || typeof IntersectionObserver === 'undefined') return;
    const io = new IntersectionObserver((es) => es.some((e) => e.isIntersecting) && onMore(), { rootMargin: '600px' });
    io.observe(el);
    return () => io.disconnect();
  }, [more, onMore, channels.length]);

  // A long press opens the day guide; the click that ends it doesn't play.
  const press = useRef<{ timer: ReturnType<typeof setTimeout>; fired: boolean } | null>(null);
  const startPress = (ref: string) => {
    cancelPress();
    const p = { fired: false, timer: setTimeout(() => {
      p.fired = true;
      navigate(dayHref(ref));
    }, LONG_PRESS_MS) };
    press.current = p;
  };
  const cancelPress = () => {
    if (press.current && !press.current.fired) clearTimeout(press.current.timer);
  };
  // Leaving the list mid-press doesn't open the day guide afterwards.
  useEffect(() => () => cancelPress(), []);

  return (
    <div ref={list} class="flex-1 min-h-0 overflow-y-auto -mx-4 px-4" data-testid="phone-list">
      <div style={{ height: px(first * PHONE_ROW_H) }} data-testid="rows-above" />
      <ul aria-label="Channels on now">
        {rows.map(({ gc, now: on, next }) => {
          const c = gc.channel;
          const name = (c.number !== undefined ? c.number + ' ' : '') + c.title;
          const pct = on ? progressOf(on, now) : 0;
          return (
            <li key={c.ref} class="flex items-center gap-1 border-b border-white/[.06] overflow-hidden" style={{ height: px(PHONE_ROW_H) }}>
              <Link
                href={guidePlayHref(c.ref)}
                onClick={(e: MouseEvent) => {
                  if (press.current?.fired) {
                    e.preventDefault();
                    press.current = null;
                    return;
                  }
                  onPlay(c.ref);
                }}
                onPointerDown={() => startPress(c.ref)}
                onPointerUp={cancelPress}
                onPointerLeave={cancelPress}
                onPointerCancel={cancelPress}
                onContextMenu={(e: MouseEvent) => e.preventDefault()}
                class="flex-1 min-w-0 flex items-center gap-3 py-2.5 rounded-xl select-none [-webkit-touch-callout:none]"
                data-testid="channel-row"
              >
                <span
                  class="w-16 h-16 flex-shrink-0 rounded-xl flex items-center justify-center overflow-hidden"
                  style={{ backgroundColor: tint(c.title, 22) }}
                  aria-hidden="true"
                >
                  {c.image ? (
                    <Poster src={c.image} alt="" class="max-w-[80%] max-h-[80%] object-contain" />
                  ) : (
                    <span class="text-sm font-bold text-white/80 truncate px-1">{c.number ?? c.title.slice(0, 4)}</span>
                  )}
                </span>
                <span class="flex-1 min-w-0">
                  <span class="block text-xs text-muted truncate">
                    {favorites?.has(c.ref) && <span aria-label="Favorite">★ </span>}
                    {name}
                  </span>{' '}
                  <span class="block font-bold text-gray-100 truncate">{on ? on.title : 'No information'}</span>{' '}
                  {on && (
                    <span class="flex items-center gap-2 mt-1">
                      <span class="flex-1 h-[3px] rounded-full bg-white/15 overflow-hidden" aria-hidden="true">
                        <span class="block h-full bg-highlight" style={{ width: `${pct}%` }} data-testid="airtime" />
                      </span>
                      <span class="text-xs text-muted tabular-nums flex-shrink-0">ends {timeOfDay(Date.parse(on.stop))}</span>
                    </span>
                  )}{' '}
                  {next && (
                    <span class="block mt-0.5 text-xs text-muted truncate">
                      Next {timeOfDay(Date.parse(next.start))} · {next.title}
                    </span>
                  )}
                </span>
              </Link>
              <Link
                href={dayHref(c.ref)}
                class="flex-shrink-0 w-10 h-10 -mr-2 flex items-center justify-center rounded-full text-muted hover:text-white"
                aria-label={`${name}: today's guide`}
                title="Today's guide"
              >
                <ChevronIcon class="w-5 h-5 -rotate-90" />
              </Link>
            </li>
          );
        })}
      </ul>
      <div style={{ height: px((channels.length - last) * PHONE_ROW_H) }} data-testid="rows-below" />
      <div ref={end} class="p-3 text-center text-sm text-gray-400">
        {loading ? (
          <span role="status">{channels.length ? 'Loading more channels…' : 'Loading the guide…'}</span>
        ) : (
          more && (
            <button type="button" class={BTN_SECONDARY} onClick={onMore}>
              Load more channels
            </button>
          )
        )}
      </div>
    </div>
  );
}

/**
 * The hero for the program selected: its art (or the channel's logo on
 * the channel's tint) shading into the page, LIVE and the time left for
 * what's on now, its title, episode and description, Watch live and the
 * record buttons. Also the page's title and channel count.
 */
function GuideHero({
  heroRef,
  channel,
  programme,
  recordable,
  now,
  dvr,
  mark,
  onMark,
  onWatch,
  onCatchup,
  onStartOver,
  client,
}: {
  heroRef: Ref<HTMLElement>;
  channel: Item;
  programme: Programme | undefined;
  recordable: boolean | undefined;
  now: number;
  dvr: DVRInfo | undefined;
  mark: ProgrammeRecording | undefined;
  onMark: (c: MarkChange) => void;
  onWatch: () => void;
  onCatchup: () => void;
  onStartOver: () => void;
  client: Client;
}) {
  const start = programme ? Date.parse(programme.start) : 0;
  const stop = programme ? Date.parse(programme.stop) : 0;
  const live = !!programme && isAiring({ start, stop }, now);
  const catchup = !!programme && !live && isCatchup(programme, { stop }, now);
  const startOver = live && canStartOver(programme, now);
  const art = programme?.backdrop || programme?.image;
  const when = !programme ? '' : live ? `${minutes(stop - now)} left` : start > now ? `in ${minutes(start - now)}` : 'ended';
  const meta = [
    channel.number !== undefined ? String(channel.number) : '',
    channel.title,
    programme ? timeRange(start, stop) : '',
    when,
  ]
    .filter(Boolean)
    .join(' · ');
  const about = [programme?.subtitle, programme?.description].filter(Boolean).join(' · ');
  return (
    <section
      ref={heroRef}
      aria-labelledby="guide-hero-title"
      data-testid="guide-details"
      class="relative flex-shrink-0 overflow-hidden -mx-4 sm:mx-0 sm:rounded-2xl mb-2 sm:mb-3 min-h-[200px] lg:min-h-[232px] flex flex-col justify-end pt-8 pb-4 px-4 sm:px-6 sm:pb-5"
      style={{ backgroundColor: tint(channel.title, 20) }}
    >
      {art ? (
        <Poster
          key={art}
          src={art}
          alt=""
          class="absolute inset-0 w-full h-full object-cover object-[50%_25%]"
        />
      ) : (
        channel.image && (
          <Poster
            key={channel.image}
            src={channel.image}
            alt=""
            class="absolute right-4 top-3 sm:right-12 sm:top-1/2 sm:-translate-y-1/2 h-9 sm:h-[40%] max-w-[30%] object-contain opacity-80 drop-shadow-2xl"
          />
        )
      )}
      <div class="guide-hero-shade absolute inset-0" aria-hidden="true" />
      <div class="relative flex flex-col gap-1.5 sm:w-[640px] sm:max-w-full">
        <div aria-live="polite" class="flex flex-col gap-1.5">
          <p class="flex items-center gap-2 min-w-0 text-[13px] text-gray-300">
            {live && (
              <span class="flex-shrink-0 px-[7px] py-[3px] rounded-md bg-live text-live-text text-[11px] leading-none font-extrabold tracking-[.08em]">
                LIVE
              </span>
            )}
            {catchup && <Badge class="flex-shrink-0 text-[10px] font-bold tracking-widest">↺ CATCH-UP</Badge>}
            <span class="truncate">{meta}</span>
          </p>
          <h2
            id="guide-hero-title"
            class="text-2xl sm:text-[32px] font-bold leading-[1.05] line-clamp-2 break-words"
          >
            {programme?.title ?? channel.title}
          </h2>
          <p class="text-[13px] sm:text-sm text-gray-300 leading-snug line-clamp-2">
            {programme ? about : 'No program info'}
          </p>
        </div>
        <div class="flex flex-wrap items-center gap-2 sm:gap-2.5 mt-1.5">
          <button type="button" class={HERO_BTN_PRIMARY} onClick={onWatch} aria-label={`Watch live: ${channel.title}`}>
            <PlayIcon />
            Watch live
          </button>
          {catchup && (
            <button type="button" class={HERO_BTN_SECONDARY} onClick={onCatchup}>
              ↺ Play from the start
            </button>
          )}
          {startOver && (
            <button type="button" class={HERO_BTN_SECONDARY} onClick={onStartOver} data-testid="start-over">
              ↺ Start over
            </button>
          )}
          {programme && (
            <Allowed what="record">
              <RecordControls
                key={channel.ref + '|' + programme.start}
                buttonClass={HERO_BTN_SECONDARY}
                info={dvr}
                channel={channel.ref}
                recordable={recordable}
                programme={programme}
                mark={mark}
                now={now}
                onChange={onMark}
                client={client}
              />
            </Allowed>
          )}
        </div>
      </div>
    </section>
  );
}

/**
 * The guide's way to Settings › Live TV › Guide categories, beside the chips
 * and outside their scroll so it stays in sight. Coming back from there puts
 * the focus on it again.
 */
function EditCategoriesLink() {
  const ref = useRef<HTMLAnchorElement>(null);
  useEffect(() => {
    try {
      if (sessionStorage.getItem(EDIT_RETURN_KEY)) {
        sessionStorage.removeItem(EDIT_RETURN_KEY);
        ref.current?.focus();
      }
    } catch {
      // Storage refused: the focus starts where it always does.
    }
  }, []);
  return (
    <a
      ref={ref}
      href="/settings/live#guide-categories"
      class={BTN_SMALL + ' flex-shrink-0 self-start lg:self-auto whitespace-nowrap'}
      onClick={(e) => {
        e.preventDefault();
        try {
          sessionStorage.setItem(EDIT_RETURN_KEY, '1');
        } catch {
          // Only the focus on coming back is lost.
        }
        navigate('/settings/live#guide-categories');
      }}
    >
      Edit categories
    </a>
  );
}
