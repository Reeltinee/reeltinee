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
// Preferences set the opening category, hidden channels, whether favorites
// come first and the clock format. Stars change at once. The order and the
// Favorites filter catch up when a filter or the guide opens again.
//
// Under 640 px (a phone) the page is a now/next list instead (PhoneList): one row a channel, with what's on, how far through,
// when it ends and what's next. The logo plays, programs open a sheet
// when there are choices, and the chevron (or a long
// press) opens the grid for the day at that channel (?grid=1&channel=). No
// hero, no Earlier/Now/Later; search is in the phone's header.
//
// With the DVR on, a program that will record has a red dot; the hero
// has Record, Record all episodes and Cancel (components/Record.tsx), and R
// records the focused program. Recordings, the other half of the Guide |
// Recordings control, lists them all.

import { useTextScale } from '../lib/useWide';
import { selectKey, useTVLayout } from '../lib/liveTV';
import { canHover } from '../lib/focus';
import { pageTitle } from '../brand/theme';
import type { Ref } from 'preact';
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'preact/hooks';
import { api, errorMessage, type Client } from '../api/client';
import { getGuide } from '../api/guide';
import type { Category, DVRInfo, GuideChannel, Home, Item, Programme, ProgrammeRecording } from '../api/types';
import { CardTitle } from '../components/CardTitle';
import { ChevronIcon, PlayIcon, SearchIcon, StarIcon } from '../components/Icons';
import { RecordControls, RecordDot, useDVR, useMayRecord } from '../components/Record';
import { Badge, BTN_PRIMARY, BTN_SECONDARY, BTN_SMALL, ChannelMark, ErrorBox, LiveTVTabs, PageTitle, Poster, tint } from '../components/ui';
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
  setLineup,
  setLastChannel,
  SHIFT_MS,
  timeOfDay,
  timeRange,
} from '../lib/guide';
import { day, span, timeLeft } from '../lib/format';
import { progressOf, recentChannels } from '../lib/home';
import { applyChange, type MarkChange, markOf, NO_CHANGES, upcoming } from '../lib/dvr';
import { useChannelStars, type ChannelStars } from '../lib/channelStars';
import { personKey } from '../lib/profiles';
import { useSession } from '../lib/session';
import { clientMemo, useClock, useGet } from '../lib/hooks';
import { usePrefs } from '../lib/prefs';
import { onNavigationInput, returnOrigin } from '../lib/passage';
import { Link, match, navigate } from '../lib/router';
import { arrangeGuideCategories, EDIT_RETURN_KEY, shownCategory } from '../lib/guideCategories';
import { categoryLabel } from './Library';
import { Allowed } from '../components/Profiles';

/** Row and header heights, px: 68 px cells with 4 px between rows. */
export const ROW_H = 72;
export const HEADER_H = 52;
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

/** A CSS length in px: Preact 11 no longer appends "px" to numeric style values. */
const px = (n: number) => `${n}px`;

interface Focus {
  row: number;
  /** A block's index in the row's blocks, -1 for play, or -2 for the star. */
  col: number;
}

interface GuideReturn {
  ref: string;
  filterKey: string;
  from: number;
  at: number;
  pages: GuidePage[];
}

interface GuidePage {
  from: number | null;
  cursor?: string;
  channels: GuideChannel[];
  next?: string;
  incomplete?: boolean;
}

export interface GuidePages {
  snapshot: GuidePage[];
  refreshVisible: (visible: GuideChannel[]) => void;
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

// Keep the cursor that produced each page. When the time window slides,
// refresh the visible pages in place and the others as they come into view.
export function useGuidePages(
  from: number,
  to: number,
  category: string,
  client: Client = api,
  pageSize = PAGE,
  keep = false,
  initial?: GuidePage[],
): GuidePages {
  // Reuse the rows immediately, then revalidate visible programs and recording marks.
  const [pages, setPages] = useState<GuidePage[]>(() => initial?.map(page => ({ ...page, from: null })) ?? []);
  const channels = useMemo(() => pages.flatMap(page => page.channels), [pages]);
  const next = pages.at(-1)?.next;
  const [loading, setLoading] = useState(!initial?.length);
  const [error, setError] = useState('');
  const [tick, setTick] = useState(0);
  const request = useRef<AbortController | null>(null);
  const failed = useRef<{ cursor?: string; index: number } | undefined>(undefined);

  const load = useCallback((cursor: string | undefined, index: number, quiet = false) => {
    if (request.current) return;
    const ac = new AbortController();
    request.current = ac;
    if (!quiet) setLoading(true);
    getGuide({ from: new Date(from), to: new Date(to), category: category || undefined, limit: pageSize, cursor },
      client, ac.signal).then(p => {
      if (ac.signal.aborted) return;
      setPages(previous => {
        const updated = previous.slice();
        updated[index] = { from, cursor, channels: p.channels, next: p.next, incomplete: p.incomplete };
        // If the lineup changed, a later page may no longer follow this one.
        if (previous[index]?.next !== p.next) updated.length = index + 1;
        return updated;
      });
      failed.current = undefined;
      setError('');
    }).catch((e: unknown) => {
      if (ac.signal.aborted) return;
      failed.current = { cursor, index };
      setError(errorMessage(e));
    }).finally(() => {
      if (ac.signal.aborted) return;
      request.current = null;
      setLoading(false);
    });
  }, [from, to, category, client, pageSize]);

  const previous = useRef<{ category: string; tick: number } | null>(null);
  useLayoutEffect(() => {
    const preserve = pages.length > 0 && (!previous.current ||
      (keep && previous.current.category === category && previous.current.tick === tick));
    previous.current = { category, tick };
    failed.current = undefined;
    setError('');
    if (preserve) setLoading(false);
    else {
      setPages([]);
      load(undefined, 0);
    }
    return () => {
      request.current?.abort();
      request.current = null;
    };
  }, [load, tick]);

  const refreshVisible = useCallback((visible: GuideChannel[]) => {
    if (request.current || failed.current || !pages.some(page => page.from !== from)) return;
    const rows = new Set(visible);
    const index = pages.findIndex(page => page.from !== from && page.channels.some(row => rows.has(row)));
    if (index >= 0) load(pages[index]!.cursor, index, true);
  }, [pages, from, load]);
  const loadMore = useCallback(() => {
    if (next && !failed.current) load(next, pages.length);
  }, [load, next, pages]);
  const reload = useCallback(() => setTick(t => t + 1), []);
  const retry = useCallback(() => {
    if (failed.current) load(failed.current.cursor, failed.current.index);
  }, [load]);
  return { snapshot: pages, channels, next, incomplete: pages.some(page => page.incomplete), loading, error, loadMore, reload, retry, refreshVisible };
}

/** The rows from first to last (inclusive) to render for a scroll position. */
export function visibleRows(scrollTop: number, viewport: number, rows: number, overscan = OVERSCAN, rowHeight = ROW_H): [number, number] {
  // The body starts below the sticky header, which covers as much of the
  // viewport: scrollTop is the body's first visible pixel.
  const top = Math.max(0, scrollTop);
  const first = Math.max(0, Math.floor(top / rowHeight) - overscan);
  const last = Math.min(rows - 1, Math.ceil((top + viewport) / rowHeight) + overscan);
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
  return w < 640 ? 76 : w < 1024 ? 176 : w < 1600 ? 224 : 360;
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

function ChannelStar({ channel, stars, row, tabIndex, onFocus }: {
  channel: Item;
  stars: ChannelStars;
  row?: number;
  tabIndex?: number;
  onFocus?: () => void;
}) {
  const on = stars.has(channel.ref);
  const name = (channel.number !== undefined ? channel.number + ' ' : '') + channel.title;
  return (
    <button
      type="button"
      data-row={row}
      data-col={row === undefined ? undefined : -2}
      tabIndex={tabIndex}
      onFocus={onFocus}
      disabled={!stars.ready}
      aria-label={`${name}: save`}
      aria-pressed={on}
      title={on ? 'Saved' : 'Save'}
      class={
        'flex-shrink-0 flex items-center justify-center rounded-full h-11 disabled:invisible hover:bg-white/10 hover:text-white focus-visible:-outline-offset-3 ' +
        (row === undefined ? 'w-[44px] ' : 'w-10 ') +
        (on ? 'text-highlight' : 'text-muted')
      }
      onClick={() => stars.star(channel.ref, !on, channel.title)}
    >
      <StarIcon on={on} />
    </button>
  );
}

export function useGuideCategories(client: Client, enabled = true) {
  // Categories, as the Library page lists them, in the person's order with
  // the ones they hid left out (the server applies guide_categories).
  const [cats, setCats] = useState<Category[]>([]);
  const [catsLoaded, setCatsLoaded] = useState(false);
  const savedCats = usePrefs().guide_categories;
  const savedKey = savedCats ? JSON.stringify(savedCats) : '';
  useEffect(() => {
    if (!enabled) return;
    const ac = new AbortController();
    client
      .get<{ categories: Category[] }>('/categories', { query: { kind: 'channel' }, signal: ac.signal })
      .then((d) => {
        setCats(d.categories ?? []);
        setCatsLoaded(true);
      })
      .catch(() => {});
    return () => ac.abort();
  }, [client, savedKey, enabled]);
  const multi = useMemo(() => new Set(cats.map((c) => c.source.id)).size > 1, [cats]);
  const sortedCats = useMemo(
    () => arrangeGuideCategories(cats, savedCats, (c) => categoryLabel(c, multi)),
    [cats, multi, savedCats],
  );
  return { sortedCats, multi, catsLoaded, savedCats };
}

export function useGuideRows(pages: GuidePages, client: Client, favorites: ReadonlySet<string> | null,
  favMode: boolean, recentMode: boolean) {
  const prefs = usePrefs();
  const { me } = useSession();
  const home = useGet<Home>(recentMode ? '/home' : null, undefined, client);
  const recent = useMemo(() => {
    if (!recentMode || !home.data) return [];
    const personal = home.data.rows?.find(row => row.id === 'recent_channels');
    const refs = personal?.items.map(c => c.ref) ?? recentChannels(personKey(me) || undefined);
    return [...new Set(refs)].filter(ref => !prefs.hidden_channels.includes(ref));
  }, [recentMode, home.data, me, prefs.hidden_channels]);
  const channels = useMemo(() => {
    const shown = arrangeChannels(pages.channels, prefs.hidden_channels, prefs.favorites_first ? favorites : null);
    if (recentMode) {
      const rows = new Map(shown.map(row => [row.channel.ref, row]));
      return recent.flatMap(ref => rows.get(ref) ?? []);
    }
    if (!favMode) return shown;
    return favorites ? shown.filter((c) => favorites.has(c.channel.ref)) : [];
  }, [pages.channels, prefs.hidden_channels, prefs.favorites_first, favorites, favMode, recentMode, recent]);

  const findingRecent = recentMode && !pages.error && !!pages.next && channels.length < recent.length;
  return { channels, home, findingRecent };
}

export type GuidePlay = (href: string, archive: boolean) => void;

export function Guide({ query, client = api, embedded = false, onPlay }: {
  query: URLSearchParams; client?: Client; embedded?: boolean; onPlay?: GuidePlay;
}) {
  const tvLayout = useTVLayout();
  const tv = tvLayout && !embedded;
  const prefs = usePrefs();
  // No category in the address opens on the preferred one; "All Channels"
  // is then an empty one in the address.
  // The Favorites chip: all channels, only the favorite ones shown.
  const favMode = query.get('favorites') === '1';
  const recentMode = tv && !favMode && query.get('recent') === '1';
  // A phone: the now/next list, or the grid for the day at one channel.
  const narrow = useNarrow() || embedded;
  const [inlineGrid, setInlineGrid] = useState(embedded && query.get('grid') === '1' ? query.get('channel') ?? '' : null);
  const dayGuide = narrow && (embedded ? inlineGrid !== null : query.get('grid') === '1');
  const list = narrow && !dayGuide;
  const { sortedCats, multi, catsLoaded, savedCats } = useGuideCategories(client);
  // A category the person has since hidden (or that is gone) opens All channels.
  const category = favMode || recentMode ? '' : shownCategory(query.get('category') ?? prefs.guide_category, sortedCats, catsLoaded);
  /** What the rows are filtered by: a new one starts at the top left. */
  const filterKey = recentMode ? 'recently-watched' : favMode ? '\u2605' : category;
  const stars = useChannelStars(client, filterKey);
  const favorites = stars.arranged;
  const waitingForFavorites = favMode && !stars.ready;
  // Channel changes replace the player route. Return to where playback began.
  const [original] = useState(() => !embedded ? match('/play/:ref', returnOrigin()?.playPath ?? '')?.ref : undefined);
  const memo = clientMemo<GuideReturn>(client, 'guide');
  const [back] = useState(() => {
    const saved = memo.get('last');
    return saved && saved.ref === original && saved.filterKey === filterKey ? saved : undefined;
  });
  // follow: the window is Now's and slides on with the clock; slid: it
  // last moved by sliding on (so the rows, scroll and focus stay).
  const [win, setWin] = useState(() => {
    const t = Date.now();
    const current = guideWindow(t);
    const target = back && !list ? guideWindow(t, back.from - current.from) : current;
    return { ...target, follow: target.from === current.from, slid: false };
  });
  const [now, syncNow] = useClock(TICK_MS);
  const pages = useGuidePages(win.from, win.to, category, client, embedded ? MAX_PAGE : PAGE, win.slid, back?.pages);
  const { channels, home, findingRecent } = useGuideRows(pages, client, favorites, favMode, recentMode);

  useEffect(() => {
    if (!embedded) document.title = pageTitle('Live TV');
  }, [embedded]);

  // Following: a new half hour slides the window on (a refetch every 30
  // minutes, or one on coming back to the tab), so the now line stays in it.
  useEffect(() => {
    if (!win.follow) return;
    const w = guideWindow(now);
    if (w.from !== win.from) setWin({ ...w, follow: true, slid: true });
  }, [now, win.follow, win.from]);
  /** How far the window is from Now's. */
  const offset = win.from - guideWindow(now).from;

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

  const { unit, scale } = useTextScale();
  const rowHeight = ROW_H * scale;
  const headerHeight = HEADER_H * scale;
  // The standalone phone grid has just a logo and number. Keep at least
  // half an hour of the schedule visible beside them at double text size.
  const chW = embedded ? 76 * scale : narrow ? Math.min(112, 76 * scale) : channelWidth() * scale;
  const ppm = timeScale() * scale;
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

  // A half hour of history can take the entire visible timeline at large
  // text sizes. Reveal Now when opening the grid, before any saved position
  // is restored. Clock ticks and further pages must not undo a manual scroll.
  const gridReady = !list && channels.length > 0;
  useLayoutEffect(() => {
    const el = scroller.current;
    if (!gridReady || !el || !win.follow || win.slid || back) return;
    const room = el.clientWidth - chW;
    if (nowX === null || room <= 0) return;
    if (dayGuide && !embedded && scale > 1 && nowX > room * .75) {
      // Align with a half-hour tick, not an arbitrary program start that
      // can leave only the end of one time and the start of the next.
      const tick = marks.filter(m => m.t <= now).at(-1);
      el.scrollLeft = Math.max(0, (tick?.left ?? 0) - 5 * scale, nowX - room + 5 * scale);
    } else if (nowX + 10 * scale > room) {
      const airing = blocks[0]?.find(b => isAiring(b, now));
      const start = Math.max(airing?.left ?? 0, nowX - room * .7);
      el.scrollLeft = Math.max(0, Math.min(start, nowX - 10 * scale));
    }
  }, [gridReady, filterKey, win.from, win.to, chW, ppm]);

  const viewport = scroll.height || 800;
  const [first, last] = visibleRows(scroll.top, viewport - headerHeight, channels.length, OVERSCAN, rowHeight);
  const pageRows = Math.max(1, Math.floor((viewport - headerHeight) / rowHeight));

  // The raw count too: a page that adds no rows (all hidden, or none a
  // favorite) still asks for the next.
  const { loadMore, refreshVisible } = pages;
  useEffect(() => {
    // A restored viewport can already be farther down than this render.
    if (!list && scroller.current?.scrollTop === scroll.top) refreshVisible(channels.slice(first, last + 1));
  }, [list, first, last, scroll.top, channels, refreshVisible]);
  const loaded = pages.channels.length;
  const wantChannel = original ?? inlineGrid ?? (tv || dayGuide || embedded ? query.get('channel') : null);
  const hiddenTarget = !!wantChannel && prefs.hidden_channels.includes(wantChannel);
  useEffect(() => {
    if (recentMode) {
      if (findingRecent) loadMore();
      return;
    }
    if (embedded && hiddenTarget && !scroll.top) return;
    if (!waitingForFavorites && loaded > 0 && last >= channels.length - AHEAD) loadMore();
  }, [recentMode, findingRecent, last, channels.length, loaded, loadMore, waitingForFavorites, embedded, hiddenTarget, scroll.top]);

  // Focus: a cell, and the time up and down keep to.
  const [focus, setFocus] = useState<Focus | null>(null);
  const anchor = useRef(now);
  const lastRow = useRef(0);
  if (focus) lastRow.current = focus.row;
  const [hover, setHover] = useState<{ row: number; index: number } | null>(null);
  const dvr = useDVR(client);
  const mayRecord = useMayRecord(dvr);
  const [sheet, setSheet] = useState<{ gc: GuideChannel; programme: Programme }>();
  useEffect(() => {
    setSheet(undefined);
  }, [narrow, filterKey, dayGuide]);
  const [recMarks, setRecMarks] = useState(NO_CHANGES);
  const onMark = useCallback((c: MarkChange) => setRecMarks((m) => applyChange(m, c)), []);
  const details = useRef<HTMLElement>(null);
  /** The cell to put DOM focus on once it is rendered. */
  const wantFocus = useRef<Focus | null>(null);

  const focusedFor = useRef({ from: win.from, filterKey });
  useLayoutEffect(() => {
    const prev = focusedFor.current;
    focusedFor.current = { from: win.from, filterKey };
    if (win.slid && prev.filterKey === filterKey) {
      anchor.current = Math.max(anchor.current, win.from);
      return;
    }
    setFocus(null);
    lastRow.current = 0;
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
      const top = f.row * rowHeight;
      if (top < st) st = top;
      else if (top + rowHeight > st + ch - headerHeight) st = top + rowHeight - (ch - headerHeight);
      if (st !== el.scrollTop) {
        el.scrollTop = st;
        setScroll({ top: st, height: ch });
      }
      const b = f.col >= 0 ? blocks[f.row]?.[f.col] : undefined;
      if (b && cw > chW) {
        const area = cw - chW;
        let sl = el.scrollLeft;
        if (embedded && b.width >= area) sl = b.left;
        else if (b.left < sl) sl = Math.max(0, b.left - 16);
        else if (b.left + Math.min(b.width, area) > sl + area) sl = b.left + Math.min(b.width, area) - area + 16;
        el.scrollLeft = sl;
      }
    },
    [blocks, chW, viewport, rowHeight, headerHeight, embedded],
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
  useLayoutEffect(() => {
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
      // The phone day grid has no star. Keep a tab stop after a resize.
      if (focus?.col === -2 && narrow) setFocus({ row: focus.row, col: -1 });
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

  // An explicit day/inline guide target takes precedence over history.
  // GET /guide has only forward cursors. Follow them for a visible playing
  // channel, but bound speculative history restoration in the full guide.
  const findPages = useRef(0);
  const restored = useRef<string | null>(null);
  const interrupted = useMemo(() => ({ current: false }), [list]);
  useLayoutEffect(() => {
    restored.current = null;
    // The grid may scroll to Now while still paging to the TV tile's target.
    // Wheel, touch, pointer and key input still cancel that automatic jump.
    return onNavigationInput(() => { interrupted.current = true; },
      target => tv && !!wantChannel && target === scroller.current);
  }, [interrupted, tv, wantChannel]);
  useLayoutEffect(() => {
    const ref = wantChannel || lastPlayedChannel();
    if ((back || (tv && wantChannel)) && (favMode || prefs.favorites_first) && !stars.ready && !stars.loadError) return;
    if (recentMode && (!home.data || findingRecent)) return;
    if (interrupted.current || !ref || restored.current === ref || pages.loading || pages.error) return;
    if (prefs.hidden_channels.includes(ref)) {
      restored.current = ref;
      return;
    }
    const row = channels.findIndex((c) => c.channel.ref === ref);
    if (row < 0 && !recentMode && !back && pages.next && (embedded || (tv && wantChannel) || findPages.current < FIND_PAGES)) {
      findPages.current++;
      loadMore();
      return;
    }
    restored.current = ref;
    if (!list && row >= 0) {
      anchor.current = Math.max(back?.at ?? Date.now(), win.from);
      moveTo({ row, col: startCol(row) });
    }
  }, [tv, recentMode, home.data, findingRecent, back, favMode, prefs.favorites_first, stars.ready, stars.loadError, wantChannel, channels, embedded, list, pages.next, pages.loading, pages.error, prefs.hidden_channels, loadMore, moveTo, startCol, win.from]);

  // Keep one return point per viewer. Share the loaded pages, never copy
  // the schedule into history or let the player’s inline Guide replace it.
  const rememberPlay = useCallback((ref: string, at = Date.now()) => {
    if (!embedded) memo.set('last', { ref, at, from: win.from, filterKey, pages: pages.snapshot });
  }, [embedded, memo, win.from, filterKey, pages.snapshot]);
  const openPlay = useCallback((href: string, archive: boolean) => {
    if (embedded) setSheet(undefined);
    if (onPlay) onPlay(href, archive);
    else navigate(href, { replace: embedded });
  }, [embedded, onPlay]);
  function play(ref: string) {
    setLineup(channels.map((c) => c.channel), !recentMode && pages.next ? {
      kind: 'guide', cursor: pages.next, category, from: win.from, to: win.to,
      limit: embedded ? MAX_PAGE : PAGE, savedOnly: favMode,
      favorites: favMode || prefs.favorites_first ? favorites : null,
    } : false);
    setLastChannel(ref);
    rememberPlay(ref);
    openPlay(guidePlayHref(ref), false);
  }

  const playArchive = (ref: string, p: Programme, startOver = false) => {
    rememberPlay(ref, Date.parse(p.start));
    openPlay(startOver ? startOverPlayHref(ref, p, true) : catchupPlayHref(ref, p), true);
  };

  // A tap still plays immediately when there is no other live action.
  const showOptions = (gc: GuideChannel, p: Programme) =>
    canStartOver(p, now) ||
    (mayRecord && (!!markOf(recMarks, gc.channel.ref, p) || !!gc.recordable));

  const chipsRef = useRef<HTMLDivElement>(null);
  const allChip = useRef<HTMLButtonElement>(null);
  const toolbar = useRef<HTMLDivElement>(null);

  const focusChip = () => {
    const chip = chipsRef.current?.querySelector('[aria-pressed="true"]') ?? null;
    if (isShown(chip) || (tv && chip instanceof HTMLElement)) {
      chip.focus();
      return true;
    }
    return false;
  };
  const focusChipsOrNav = () => {
    if (!focusChip()) document.querySelector<HTMLElement>('nav .nav-link.active, nav .nav-link')?.focus();
  };
  const focusGrid = () => {
    const row = Math.min(lastRow.current, Math.max(0, channels.length - 1));
    moveTo({ row, col: focus && focus.row === row ? focus.col : startCol(row) });
  };

  // Let the remote pass through categories without starting a request.
  const dwell = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const cancelDwell = () => clearTimeout(dwell.current);
  useLayoutEffect(() => cancelDwell, [tv]);
  const entering = useRef<HTMLButtonElement | null>(null);
  const gridCategory = useRef(category);
  useLayoutEffect(() => {
    // The old rows are still mounted on the render that starts a new request.
    if (gridCategory.current !== category) {
      gridCategory.current = category;
      return;
    }
    if (!tv || !entering.current || pages.loading || waitingForFavorites || findingRecent ||
        (recentMode && !home.data && !home.error)) return;
    if (!channels.length && pages.next && !pages.error && !recentMode) return;
    const button = entering.current;
    entering.current = null;
    if (button === document.activeElement && channels.length) moveTo({ row: 0, col: startCol(0) });
  });

  const onGridKey = (e: KeyboardEvent) => {
    if (e.altKey || e.ctrlKey || e.metaKey) return;
    if (tv && selectKey(e)) {
      e.preventDefault();
      if (!e.repeat && e.target instanceof HTMLElement) e.target.click();
      return;
    }
    const f = focus ?? { row: 0, col: -1 };
    const rowBlocks = blocks[f.row] ?? [];
    const vertical = (row: number) => moveTo({ row, col: f.col < 0 ? f.col : blockAt(blocks[row] ?? [], anchor.current) });
    switch (e.key) {
      case 'ArrowUp':
        if (f.row === 0) {
          if (embedded) scroller.current?.closest('.watch-list')?.querySelector<HTMLElement>('nav [aria-current]')?.focus();
          else toolbar.current?.querySelector<HTMLElement>('[data-now]')?.focus();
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
        } else if (f.col === -1 && !narrow && stars.ready) {
          moveTo({ row: f.row, col: -2 });
        } else {
          focusChipsOrNav();
        }
        break;
      case 'ArrowRight': {
        if (f.col === -2) {
          moveTo({ row: f.row, col: -1 });
          break;
        }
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
    if (tv) {
      const column = chipsRef.current!;
      const items = [...column.querySelectorAll<HTMLElement>('a,button')];
      const i = items.indexOf(e.target as HTMLElement);
      if (i < 0) return;
      switch (selectKey(e) ? 'Enter' : e.key) {
        case 'ArrowUp':
          if (!i) toolbar.current?.querySelector<HTMLElement>('[data-now]')?.focus();
          else items[i - 1]?.focus();
          break;
        case 'ArrowDown': items[i + 1]?.focus(); break;
        case 'ArrowRight':
          if (items[i]!.matches('button')) items[i]!.click();
          else focusGrid();
          break;
        case 'Enter':
          if (!e.repeat) items[i]!.click();
          break;
        default: return;
      }
      e.preventDefault();
      return;
    }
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
        else if (tv) focusChip();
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

  const total = channels.length;
  // A failed refresh can leave remembered favorites. Keep those rows, but
  // never use a remembered empty list to say there are no favorites.
  const waitingForRecent = recentMode && (!home.data || findingRecent);
  const unavailable = waitingForRecent || waitingForFavorites || (favMode && !!stars.loadError && total === 0);
  const empty = !pages.loading && !pages.error && total === 0 && !unavailable && !(favMode && pages.next);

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
        style={{ top: px(i * rowHeight), height: px(rowHeight), width: px(chW + span) }}
      >
        {/* The row header holds the channel's buttons: ARIA in HTML allows no
            rowheader role on a <button> itself. Opaque, so programs scrolled
            under the column don't show through. */}
        <div
          role="rowheader"
          aria-label={`${gc.channel.number ? gc.channel.number + ' ' : ''}${gc.channel.title}`}
          class="sticky left-0 z-10 flex items-center flex-shrink-0 py-0.5 pr-1 bg-ink"
          style={{ width: px(chW) }}
        >
          {!narrow && (
            <ChannelStar
              channel={gc.channel}
              stars={stars}
              row={i}
              tabIndex={tabbable(-2) ? 0 : -1}
              onFocus={() => focusedCol !== -2 && setFocus({ row: i, col: -2 })}
            />
          )}
          <button
            type="button"
            data-row={i}
            data-col={-1}
            tabIndex={tabbable(-1) ? 0 : -1}
            onClick={() => play(gc.channel.ref)}
            onFocus={() => focusedCol !== -1 && setFocus({ row: i, col: -1 })}
            class="card group h-full flex-1 min-w-0 text-left focus-visible:outline-none"
            title={gc.channel.title}
            aria-label={`${gc.channel.number ? gc.channel.number + ' ' : ''}${gc.channel.title}, play`}
          >
            <span
              class={
                'h-full w-full rounded-xl bg-card flex flex-col sm:flex-row items-center justify-center sm:justify-start gap-0.5 sm:gap-2.5 px-1.5 sm:px-2.5 transition-colors group-hover:bg-[#1c2540] group-hover:text-white group-focus-visible:ring-2 group-focus-visible:ring-accent ' +
                (selectedCol === -1 ? 'ring-2 ring-accent text-white' : 'text-gray-200')
              }
            >
              {embedded && gc.channel.number !== undefined ? <span class="guide-mark">
                <ChannelMark src={logo} />
                {gc.channel.number}
              </span> : <>
                {logo && (
                  <span class="w-11 h-7 sm:w-10 sm:h-10 flex-shrink-0 flex items-center justify-center">
                    <Poster src={logo} alt="" class="max-w-full max-h-full object-contain" />
                  </span>
                )}
                <CardTitle class="guide-channel min-w-0 max-w-full text-center sm:text-left font-semibold">
                  {gc.channel.number !== undefined && (
                    <span class="text-muted tabular-nums">{gc.channel.number} </span>
                  )}
                  <span class={logo ? 'hidden sm:inline' : ''}>{gc.channel.title}</span>
                </CardTitle>
              </>}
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
            const opensSheet = narrow && (!on || showOptions(gc, p));
            const sel = selectedCol === col;
            const w = Math.max(2, b.width - 4);
            // What's on now: the part already watched, faintly, up to the now line.
            const watched = on && nowX !== null ? Math.min(w, Math.max(0, nowX - (b.left + 2))) : 0;
            const art = !embedded && on && w >= THUMB_MIN_W * scale ? p.image || p.backdrop : undefined;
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
                aria-haspopup={opensSheet ? 'dialog' : undefined}
                onClick={() => {
                  if (opensSheet) setSheet({ gc, programme: p });
                  else if (on) play(gc.channel.ref);
                  else if (past) playArchive(gc.channel.ref, p);
                  else moveTo({ row: i, col });
                }}
                onFocus={() => focusedCol !== col && setFocus({ row: i, col })}
                onMouseEnter={() => { if (canHover()) setHover({ row: i, index: b.index }); }}
                onMouseLeave={() => setHover(null)}
                data-recording={rec ? '' : undefined}
                aria-label={`${p.title}${p.subtitle ? ', ' + p.subtitle : ''}, ${timeRange(b.start, b.stop)}${rec ? (mark?.state === 'recording' ? ', recording' : ', will record') : ''}${opensSheet ? ', program details' : on ? ', on now, play' : past ? ', catch-up, play from the start' : ''}`}
                class={
                  'card absolute top-0.5 bottom-0.5 rounded-xl overflow-hidden text-left flex items-center gap-2 px-2.5 transition-colors focus-visible:outline-none focus-visible:border-2 focus-visible:border-accent ' +
                  (sel ? 'border-2 border-accent ' : 'border border-white/5 ') +
                  (on ? 'bg-cell-now hover:brightness-110' : 'bg-cell hover:bg-card') +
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
                {/* Above the time line (5), below the sticky channel column (10). */}
                <span class="program-label relative z-[6] min-w-0 flex-1 flex flex-col gap-0.5">
                  <CardTitle class="text-sm font-semibold">
                    {b.clippedStart && <span aria-hidden="true">‹ </span>}
                    <RecordDot mark={mark} />
                    {past && (
                      <span aria-hidden="true" class="text-gray-300 mr-1" title="Catch-up: watch from the start">
                        ↺
                      </span>
                    )}
                    {p.title}
                  </CardTitle>{' '}
                  <CardTitle class="text-muted">
                    {embedded
                      ? on ? timeLeft(p.stop, now) : timeOfDay(b.start)
                      : p.subtitle || p.description || timeRange(b.start, b.stop)}
                  </CardTitle>
                </span>
              </button>
            );
          })}
        </div>
      </div>,
    );
  }

  const dayLabel = new Date(win.from).toLocaleDateString(undefined, { weekday: narrow ? undefined : 'short', day: 'numeric', month: 'short' });
  const heading = tv ? 'Live TV' : catName ?? (favMode ? 'Saved' : 'Live TV');
  const more = !recentMode && !!pages.next;
  const count = total === 1 && !more ? '1 channel' : `${total}${more ? '+' : ''} channels`;
  const all = { key: 'all', label: 'All', on: !favMode && !recentMode && !category, pick: () => setCategory('') };
  const saved = { key: 'fav', label: 'Saved', on: favMode, pick: showFavorites };
  const serverGroups = sortedCats.map(c => ({
    key: 'category/' + c.id,
    label: categoryLabel(c, multi),
    on: c.id === category,
    pick: () => setCategory(c.id),
  }));
  const chips = [all, saved, ...serverGroups];
  function group(c: typeof all) {
    return <button key={c.key} type="button" class="card" aria-pressed={c.on}
      ref={c.key === 'all' ? allChip : undefined}
      onFocus={() => {
        cancelDwell();
        entering.current = null;
        interrupted.current = true;
        if (!c.on) dwell.current = setTimeout(c.pick, 400);
      }}
      onBlur={cancelDwell}
      onClick={e => {
        cancelDwell();
        if (c.on && channels.length && !waitingForRecent && !waitingForFavorites) focusGrid();
        else {
          entering.current = e.currentTarget;
          if (!c.on) c.pick();
        }
      }}>
      <CardTitle>{c.label}</CardTitle>
    </button>;
  }
  const column = tv && <div ref={chipsRef} role="group" aria-label="Filter channels" class="guide-groups" onKeyDown={onChipsKey}>
    {group({ key: 'recent', label: 'Recently watched', on: recentMode, pick: () => navigate('/channels?recent=1', { replace: true }) })}
    {group(saved)}
    {group({ ...all, label: 'All channels' })}
    <Link href="/sports">Sports</Link>
    {dvr?.enabled && <Link href="/recordings">Recordings</Link>}
    {savedCats && <EditCategoriesLink />}
    {serverGroups.map(group)}
  </div>;
  const timeBtn = BTN_SMALL;
  const dayHref = (ref: string) => {
    const q = new URLSearchParams(query);
    q.set('grid', '1');
    q.set('channel', ref);
    return '/channels?' + q.toString();
  };

  return (
    <div class="guide-page live-page flex flex-col h-full min-w-0" data-tv={tv ? '' : undefined}>
      <span aria-hidden="true" ref={unit} class="absolute invisible w-4" />
      {!embedded && <div class="live-head shrink-0">
        <div class="guide-heading flex flex-wrap items-baseline gap-x-2 min-w-0 mr-auto wrap-anywhere">
          <PageTitle>{heading}</PageTitle>
          {!unavailable && <span class="text-xs text-gray-500 flex-shrink-0">{count}</span>}
        </div>
        <LiveTVTabs at="guide" recordings={!!dvr?.enabled} />
      </div>}
      {narrow && sheet && (
        <ProgramSheet
          {...sheet}
          now={now}
          dvr={dvr}
          mark={markOf(recMarks, sheet.gc.channel.ref, sheet.programme)}
          onMark={onMark}
          onWatch={() => play(sheet.gc.channel.ref)}
          rememberPlay={rememberPlay}
          onArchive={embedded ? href => openPlay(href, true) : undefined}
          onClose={() => setSheet(undefined)}
          client={client}
        />
      )}
      {tv && !detail && <div class="program-detail" />}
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
          onCatchup={() => detail.programme && playArchive(detail.channel.ref, detail.programme)}
          onStartOver={() => detail.programme && playArchive(detail.channel.ref, detail.programme, true)}
          client={client}
        />
      )}

      {!embedded && <div class="flex shrink-0 flex-col lg:flex-row lg:items-center gap-2 lg:gap-4 mb-2 sm:mb-3">
        {!tv && <div
          ref={chipsRef}
          role="group"
          aria-label="Filter channels"
          class="shelf flex gap-2 overflow-x-auto min-w-0 lg:flex-1 py-1 -mx-4 px-4 sm:mx-0 sm:px-0"
          onKeyDown={onChipsKey}
        >
          {chips.map((c) => (
            <button
              key={c.key}
              ref={c.key === 'all' ? allChip : undefined}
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
        </div>}
        {!tv && savedCats && (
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
      </div>}

      {embedded ? <button class={timeBtn + ' self-end'} onClick={() => setInlineGrid(list ? wantChannel ?? '' : null)}>
        {list ? 'Grid' : 'Now and next'}
      </button> : list && channels.length > 0 && <Link class={timeBtn + ' self-end'} href={dayHref(channels[0]!.channel.ref)}>Grid</Link>}

      <div class={tv ? 'guide-columns' : 'contents'}>
      {column}
      <div class={tv ? 'flex flex-col min-h-0 min-w-0' : 'contents'}>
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

      <ErrorBox class="mb-2">{stars.saveError}</ErrorBox>
      <ErrorBox class="mb-2" retry={stars.retry}>
        {stars.loadError && `Your saved channels could not be loaded. ${stars.loadError}`}
      </ErrorBox>

      {waitingForRecent ? (
        home.error ? <ErrorBox retry={() => home.reload()}>{home.error}</ErrorBox>
          : <p role="status">Loading recently watched channels</p>
      ) : unavailable ? (
        !stars.loadError && <p role="status">Loading saved channels</p>
      ) : list && !empty && !(pages.error && channels.length === 0) ? (
        <PhoneList
          channels={channels}
          stars={stars}
          now={now}
          onBoundary={syncNow}
          loading={pages.loading}
          more={!!pages.next}
          onMore={pages.loadMore}
          refreshVisible={refreshVisible}
          onPlay={play}
          showOptions={showOptions}
          onProgram={(gc, programme) => setSheet({ gc, programme })}
          marks={recMarks}
          dayHref={dayHref}
          openGrid={embedded ? setInlineGrid : undefined}
          target={wantChannel}
          interrupted={interrupted}
          embedded={embedded}
          rowHeight={Math.ceil(PHONE_ROW_H * scale)}
        />
      ) : empty ? (
        <div class="flex-1 flex items-center justify-center bg-card/60 rounded-2xl text-center text-gray-400 p-6">
          <div>
            {recentMode ? <p>No recently watched channels</p> : favMode ? (
              <>
                <p class="text-lg mb-2">No saved channels</p>
                <p class="mb-4">Select the star beside a channel to add it here.</p>
                <button
                  type="button"
                  class={BTN_SECONDARY}
                  onClick={() => {
                    setCategory('');
                    allChip.current?.focus();
                  }}
                >
                  Show all channels
                </button>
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
          id="guide-grid" data-scroll=""
          style={{ '--channel-width': px(chW), minHeight: embedded ? undefined : px(headerHeight + rowHeight) }}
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
          <div class="sticky top-0 z-20 flex bg-ink" style={{ height: px(headerHeight), width: px(chW + span) }}>
            <div
              class="sticky left-0 z-10 flex-shrink-0 flex items-center pl-1 pr-1 text-[11px] sm:text-xs font-bold text-muted bg-ink leading-tight"
              style={{ width: px(chW) }}
            >
              <span>{embedded ? 'Channel' : dayLabel}</span>
            </div>
            <div class="relative flex-shrink-0" style={{ width: px(span) }} aria-hidden="true">
              {marks.map((m) => (
                <div
                  key={m.t}
                  class="absolute top-0 text-xs text-muted pl-1 pt-1 tabular-nums whitespace-nowrap"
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
                    style={{ left: px(nowX - 5 * scale) }}
                    data-testid="now-dot"
                  />
                </>
              )}
            </div>
          </div>

          <div class="relative" style={{ height: px(total * rowHeight), width: px(chW + span) }}>
            {rows}
            {nowX !== null && total > 0 && (
              <div
                class="absolute top-0 bottom-0 w-0.5 rounded-full bg-accent/40 z-[5] pointer-events-none"
                style={{ left: px(chW + nowX - 1) }}
                aria-hidden="true"
                data-testid="now-line"
              />
            )}
          </div>
          {(pages.loading || more) && (
            <div class="sticky left-0 p-3 text-center text-sm text-gray-400" style={{ width: 'min(100%, 100vw)' }}>
              {pages.loading ? (
                <span role="status">{total ? 'Loading more channels' : 'Loading the guide'}</span>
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
      </div>
    </div>
  );
}

/** Keep the chosen airing stable if the list advances while the sheet is open. */
function ProgramSheet({
  gc, programme, mark, now, dvr, onMark, onWatch, onArchive, rememberPlay, onClose, client,
}: {
  gc: GuideChannel;
  programme: Programme;
  mark?: ProgrammeRecording;
  now: number;
  dvr?: DVRInfo;
  onMark: (change: MarkChange) => void;
  onWatch: () => void;
  rememberPlay: (ref: string, at: number) => void;
  onArchive?: (href: string) => void;
  onClose: () => void;
  client: Client;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const actions = () => [...dialog.current?.querySelectorAll<HTMLElement>('button:enabled,a[href],input:enabled') ?? []]
    .filter(el => el.closest('dialog') === dialog.current);
  useLayoutEffect(() => {
    const el = dialog.current;
    const previous = document.activeElement as HTMLElement | null;
    if (el?.showModal) el.showModal();
    else el?.setAttribute('open', '');
    actions()[0]?.focus();
    // Scheduling can replace the focused button with a recording status.
    const changed = new MutationObserver(() => {
      if (document.activeElement === document.body || document.activeElement === el) actions()[0]?.focus();
    });
    if (el) changed.observe(el, { subtree: true, childList: true, attributes: true, attributeFilter: ['disabled'] });
    return () => {
      changed.disconnect();
      el?.close?.();
      previous?.focus({ preventScroll: true });
    };
  }, []);

  const { channel } = gc;
  const start = Date.parse(programme.start);
  const stop = Date.parse(programme.stop);
  const live = isAiring({ start, stop }, now);
  const details = [programme.subtitle, programme.description].filter(Boolean).join(' · ');
  const action = BTN_SECONDARY + ' h-11';
  const archive = (href: string, label: string) => onArchive
    ? <button type="button" class={action} onClick={() => onArchive(href)}>{label}</button>
    : <Link class={action} href={href} onClick={() => rememberPlay(channel.ref, start)}>{label}</Link>;
  return (
    <dialog
      ref={dialog}
      aria-labelledby="program-title"
      aria-describedby="program-time"
      aria-modal="true"
      class="popover mx-auto mt-auto mb-0 w-full max-w-full max-h-[90dvh] overflow-y-auto overscroll-contain rounded-b-none p-5 pb-[max(1.25rem,env(safe-area-inset-bottom))] text-white backdrop:bg-black/60 [overflow-wrap:anywhere]"
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
      onKeyDown={(e) => {
        e.stopPropagation();
        if (['Escape', 'Backspace', 'BrowserBack', 'GoBack', 'XF86Back'].includes(e.key) || e.keyCode === 461 || e.keyCode === 10009) {
          e.preventDefault();
          onClose();
        } else if (e.key.startsWith('Arrow')) {
          e.preventDefault();
          const buttons = actions();
          const index = buttons.findIndex(el => el === document.activeElement);
          const step = e.key === 'ArrowUp' || e.key === 'ArrowLeft' ? -1 : 1;
          buttons[index < 0 ? 0 : (index + step + buttons.length) % buttons.length]?.focus();
        } else if (e.key === 'Select' || e.key === 'Enter' || e.keyCode === 13) {
          e.preventDefault();
          if (!e.repeat) actions().find(el => el === document.activeElement)?.click();
        }
      }}
    >
      <h2 id="program-title" class="text-2xl font-bold leading-tight outline-none">
        {programme.title}
      </h2>
      <p id="program-time" class="mt-2 text-sm text-muted">
        {live && <span class="mr-2 rounded-md bg-live text-live-text px-2 py-1 text-xs font-bold">Live</span>}
        {channel.number} {channel.title}
        <span class="block mt-1">{day(programme.start)} · {timeRange(start, stop)}</span>
      </p>
      {details && <p class="mt-3 text-sm">{details}</p>}
      <div class="mt-5 flex flex-wrap items-center gap-2">
        {live && (
          <button type="button" class={BTN_PRIMARY + ' h-11'} onClick={onWatch}>
            <PlayIcon /> Watch now
          </button>
        )}
        {canStartOver(programme, now) && archive(startOverPlayHref(channel.ref, programme, true), 'Start over')}
        {isCatchup(programme, { stop }, now) && archive(catchupPlayHref(channel.ref, programme), 'Play from the start')}
        <RecordControls
          sheet
          buttonClass={action}
          info={dvr}
          channel={channel.ref}
          recordable={gc.recordable}
          programme={programme}
          mark={mark}
          now={now}
          onChange={onMark}
          client={client}
        />
      </div>
      <button type="button" class="btn w-full h-11 mt-4 btn-outline" onClick={onClose}>Close</button>
    </dialog>
  );
}

/** Current program, 44 px next program target and a divider. */
export const PHONE_ROW_H = 113;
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
 * on, an airtime bar with when it ends, and what's next). The logo plays,
 * the chevron or a long press opens the day grid. The rows change at the
 * programs' own ends, not on the next tick.
 */
function PhoneList({
  channels,
  stars,
  now,
  onBoundary,
  loading,
  more,
  onMore,
  refreshVisible,
  onPlay,
  showOptions,
  onProgram,
  marks,
  dayHref,
  openGrid,
  target,
  interrupted,
  embedded,
  rowHeight,
}: {
  channels: GuideChannel[];
  stars: ChannelStars;
  now: number;
  onBoundary: () => void;
  loading: boolean;
  more: boolean;
  onMore: () => void;
  refreshVisible: GuidePages['refreshVisible'];
  onPlay: (ref: string) => void;
  showOptions: (gc: GuideChannel, p: Programme) => boolean;
  onProgram: (gc: GuideChannel, p: Programme) => void;
  marks: typeof NO_CHANGES;
  dayHref: (ref: string) => string;
  openGrid?: (ref: string) => void;
  target: string | null;
  interrupted: { current: boolean };
  embedded: boolean;
  rowHeight: number;
}) {
  // Only the rows on screen (and a few around them) are drawn: a long list
  // of channels would otherwise all be laid out and redrawn at every boundary.
  const list = useRef<HTMLDivElement>(null);
  const [scroll, setScroll] = useState({ top: 0, height: 0 });
  const restored = useRef(false);
  const focusRow = useRef(false);
  useLayoutEffect(() => {
    const el = list.current;
    if (!el || !target || restored.current || interrupted.current) return;
    const row = channels.findIndex(c => c.channel.ref === target);
    if (row < 0) return;
    restored.current = true;
    focusRow.current = !embedded;
    el.scrollTop = row * rowHeight;
    setScroll({ top: el.scrollTop, height: el.clientHeight });
  }, [target, channels, rowHeight, embedded]);
  useLayoutEffect(() => {
    // The virtual row may mount on the render after scrolling.
    if (!focusRow.current || interrupted.current) return;
    const button = list.current?.querySelector<HTMLButtonElement>('[data-target]');
    if (button) {
      focusRow.current = false;
      button.focus({ preventScroll: true });
    }
  });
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
  const first = Math.max(0, Math.floor(scroll.top / rowHeight) - PHONE_OVERSCAN);
  const last = Math.min(channels.length, Math.ceil((scroll.top + (scroll.height || 800)) / rowHeight) + PHONE_OVERSCAN);
  useEffect(() => {
    refreshVisible(channels.slice(first, last));
  }, [channels, first, last, refreshVisible]);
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
      if (openGrid) openGrid(ref);
      else navigate(dayHref(ref));
    }, LONG_PRESS_MS) };
    press.current = p;
  };
  const cancelPress = () => {
    if (press.current && !press.current.fired) clearTimeout(press.current.timer);
  };
  // Leaving the list mid-press doesn't open the day guide afterwards.
  useEffect(() => () => cancelPress(), []);

  return (
    <div ref={list} onScroll={() => { restored.current = true; }} class="flex-1 min-h-0 overflow-y-auto -mx-[16px] px-[16px]" data-testid="phone-list">
      <div style={{ height: px(first * rowHeight) }} data-testid="rows-above" />
      <ul aria-label="Channels on now">
        {rows.map(({ gc, now: on, next }) => {
          const c = gc.channel;
          const name = (c.number !== undefined ? c.number + ' ' : '') + c.title;
          const pct = on ? progressOf(on, now) : 0;
          const options = on && showOptions(gc, on);
          const activate = (p?: Programme) => {
            if (press.current?.fired) {
              press.current = null;
              return;
            }
            if (p) onProgram(gc, p);
            else onPlay(c.ref);
          };
          return (
            <li key={c.ref} aria-current={embedded && target === c.ref ? 'true' : undefined} class="flex items-center gap-1 border-b border-white/[.06] overflow-hidden" style={{ height: px(rowHeight) }}>
              <div
                class="flex-1 min-w-0 flex items-center gap-[12px] select-none [-webkit-touch-callout:none]"
                data-testid="channel-row"
                onPointerDown={() => startPress(c.ref)}
                onPointerUp={cancelPress}
                onPointerLeave={cancelPress}
                onPointerCancel={cancelPress}
                onContextMenu={(e) => e.preventDefault()}
              >
                <button
                  type="button"
                  class="size-[64px] flex-shrink-0 rounded-xl flex items-center justify-center overflow-hidden"
                  style={{ backgroundColor: tint(c.title, 22) }}
                  data-target={target === c.ref ? '' : undefined}
                  aria-label={`Watch now: ${name}`}
                  onClick={() => activate()}
                >
                  {c.image ? (
                    <Poster src={c.image} alt="" class="max-w-[80%] max-h-[80%] object-contain" />
                  ) : (
                    <span class="text-sm font-bold text-white/80 truncate px-1">{c.number ?? c.title.slice(0, 4)}</span>
                  )}
                </button>
                <div class="flex-1 min-w-0">
                  <button
                    type="button"
                    class="card block w-full h-[4.25rem] text-left rounded-lg"
                    aria-haspopup={options ? 'dialog' : undefined}
                    onClick={() => activate(options ? on : undefined)}
                  >
                    <CardTitle class="text-xs text-muted">{name}</CardTitle>{' '}
                    <CardTitle class="font-bold text-gray-100">
                      {on && <RecordDot mark={markOf(marks, c.ref, on)} />}
                      {on ? on.title : 'No information'}
                    </CardTitle>{' '}
                    {on && (
                      <span class="flex flex-wrap items-center gap-x-1 gap-y-0.5">
                        <span class="flex-1 min-w-[24px] h-[3px] rounded-full bg-white/15 overflow-hidden" aria-hidden="true">
                          <span class="block h-full bg-highlight" style={{ width: `${pct}%` }} data-testid="airtime" />
                        </span>
                        <span class="text-xs text-muted tabular-nums ml-auto">ends {timeOfDay(Date.parse(on.stop))}</span>
                      </span>
                    )}
                  </button>
                  {next && (
                    <button
                      type="button"
                      class="card block w-full h-11 text-left rounded-lg text-sm text-muted"
                      aria-haspopup="dialog"
                      onClick={() => activate(next)}
                    >
                      <CardTitle>
                        <RecordDot mark={markOf(marks, c.ref, next)} />
                        Next {timeOfDay(Date.parse(next.start))} · {next.title}
                      </CardTitle>
                    </button>
                  )}
                </div>
              </div>
              <div class="flex-shrink-0">
                <ChannelStar channel={c} stars={stars} />
                <Link
                  href={dayHref(c.ref)}
                  onClick={openGrid ? e => { e.preventDefault(); openGrid(c.ref); } : undefined}
                  class="w-[44px] h-11 flex items-center justify-center rounded-full text-muted hover:text-white"
                  aria-label={`${name}: Channel schedule`}
                  title="Channel schedule"
                >
                  <ChevronIcon class="w-5 h-5 -rotate-90" />
                </Link>
              </div>
            </li>
          );
        })}
      </ul>
      <div style={{ height: px((channels.length - last) * rowHeight) }} data-testid="rows-below" />
      <div ref={end} class="p-3 text-center text-sm text-gray-400">
        {loading ? (
          <span role="status">{channels.length ? 'Loading more channels' : 'Loading the guide'}</span>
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
  const name = channel.number !== undefined ? channel.number + ' · ' + channel.title : channel.title;
  const about = [programme?.subtitle, programme?.description].filter(Boolean).join(' · ');
  return (
    <section
      ref={heroRef}
      aria-labelledby="guide-hero-title"
      data-testid="guide-details"
      class="program-detail"
    >
      {art ? (
        <Poster
          key={art}
          src={art}
          alt=""
          class="object-cover"
        />
      ) : (
        channel.image && (
          <Poster
            key={channel.image}
            src={channel.image}
            alt=""
            class="object-contain"
          />
        )
      )}

      <div class="relative min-w-0 flex flex-col gap-1.5 wrap-anywhere">
        <div aria-live="polite" class="flex flex-col gap-1.5">
          <p class="flex flex-wrap items-center gap-x-2 min-w-0 text-[13px] text-gray-300">
            {live && (
              <span class="flex-shrink-0 px-[7px] py-[3px] rounded-md bg-live text-live-text text-[11px] leading-none font-extrabold">
                Live
              </span>
            )}
            {catchup && <Badge class="flex-shrink-0 text-[10px] font-bold">↺ Catch-up</Badge>}
            <span>{name}</span>
            {programme && <span> · {timeRange(start, stop)} · {when}</span>}
          </p>
          <h2
            id="guide-hero-title"
            class="text-2xl sm:text-[32px] font-bold leading-[1.05] break-words"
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
