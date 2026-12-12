import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import { api, type Client, errorMessage, type RequestOptions } from '../api/client';
import type { Item, Page } from '../api/types';

export interface Loaded<T> {
  data: T | undefined;
  error: string;
  /** The error itself (an ApiError, say), for AdminError. */
  failure: unknown;
  loading: boolean;
  /** The path and query data is for; null before the first response (or a null path). */
  loadedKey: string | null;
  /** GETs again; quietly keeps the data shown and skips the loading state. */
  reload: (quiet?: boolean) => void;
}

/** How many responses, and how many lists, are remembered. */
const CACHE_ENTRIES = 300;
/** How long a paged list is shown again without asking: its pages can't be checked in one request. */
const LIST_FRESH_MS = 5 * 60_000;

interface ListEntry {
  items: Item[];
  next: string | undefined;
  at: number;
}

interface Cache {
  /** The last response of each GET, shown at once the next time it is asked. */
  got: Map<string, unknown>;
  /** When each of got's answers arrived (Date.now()). */
  gotAt: Map<string, number>;
  /** GETs under way, shared by everything asking the same thing. */
  flights: Map<string, Promise<unknown>>;
  lists: Map<string, ListEntry>;
  /** Pages' own memos (clientMemo), dropped with the rest at sign-out. */
  memos: Map<string, Map<string, unknown>>;
}

// Per client: the app has one, and each test's fake starts empty.
const caches = new WeakMap<Client, Cache>();

function cacheOf(client: Client): Cache {
  let c = caches.get(client);
  if (!c) caches.set(client, (c = { got: new Map(), gotAt: new Map(), flights: new Map(), lists: new Map(), memos: new Map() }));
  return c;
}

function remember<V>(m: Map<string, V>, key: string, value: V): void {
  m.delete(key);
  m.set(key, value);
  if (m.size > CACHE_ENTRIES) m.delete(m.keys().next().value!);
}

/** Forgets every remembered response: they are one person's. */
export function clearCache(client: Client = api): void {
  caches.delete(client);
}

/**
 * A page's own memo named name, one person's like the rest of the cache:
 * clearCache drops it. Hold on to the map across an await, so an answer
 * that arrives after sign-out lands in the old person's memo, not the next.
 */
export function clientMemo<V>(client: Client, name: string): Map<string, V> {
  const memos = cacheOf(client).memos;
  let m = memos.get(name);
  if (!m) memos.set(name, (m = new Map()));
  return m as Map<string, V>;
}

/** Admin pages show what was just saved: nothing of theirs is remembered. */
function cacheable(path: string): boolean {
  return !path.startsWith('/admin');
}

function fetchShared<T>(client: Client, key: string, path: string, query: RequestOptions['query'], force: boolean): Promise<T> {
  const c = cacheOf(client);
  const flying = c.flights.get(key);
  if (flying && !force) return flying as Promise<T>;
  const p = client.get<T>(path, { query });
  c.flights.set(key, p);
  p.then(
    (d) => {
      if (cacheable(path) && caches.get(client) === c && c.flights.get(key) === p) {
        remember(c.got, key, d);
        remember(c.gotAt, key, Date.now());
      }
    },
    () => {
      c.got.delete(key);
      c.gotAt.delete(key);
    },
  ).finally(() => {
    if (c.flights.get(key) === p) c.flights.delete(key);
  });
  return p;
}

export interface GetOptions {
  /** Wait for the server's answer instead of showing the remembered one first. */
  fresh?: boolean;
  /**
   * With fresh: an answer remembered less than this long ago (ms) is used
   * without asking again, until forgetGets drops it.
   */
  reuseMs?: number;
}

/** Forgets the remembered answers to path (any query), and what is under way, after a change to what it lists. */
export function forgetGets(client: Client, path: string): void {
  const c = caches.get(client);
  if (!c) return;
  const prefix = path + '?';
  for (const m of [c.got, c.gotAt, c.flights] as Map<string, unknown>[]) {
    for (const k of [...m.keys()]) if (k.startsWith(prefix)) m.delete(k);
  }
}

/**
 * Forgets the paged lists kept for path (any query and page size), after a
 * change to what they list: coming back asks the server instead of showing
 * the old pages for up to LIST_FRESH_MS.
 */
export function forgetLists(client: Client, path: string): void {
  const c = caches.get(client);
  if (!c) return;
  const prefix = path + '?';
  for (const k of [...c.lists.keys()]) if (k.startsWith(prefix)) c.lists.delete(k);
}

/**
 * GETs path whenever it (or the query) changes. A null path loads nothing.
 * An answer seen before is shown at once while the server is asked again,
 * so going back to a page doesn't start from a skeleton.
 */
export function useGet<T>(
  path: string | null,
  query?: RequestOptions['query'],
  client: Client = api,
  opts: GetOptions = {},
): Loaded<T> {
  const key = path === null ? null : path + '?' + JSON.stringify(query ?? {});
  const peek = () => {
    if (key === null) return undefined;
    const c = cacheOf(client);
    if (opts.fresh && !(opts.reuseMs !== undefined && Date.now() - (c.gotAt.get(key) ?? -Infinity) < opts.reuseMs)) return undefined;
    return c.got.get(key) as T | undefined;
  };
  const [data, setData] = useState<T | undefined>(peek);
  const [error, setError] = useState('');
  const [failure, setFailure] = useState<unknown>(null);
  const [loading, setLoading] = useState(() => path !== null && peek() === undefined);
  const [loadedKey, setLoadedKey] = useState<string | null>(() => (peek() === undefined ? null : key));
  const [tick, setTick] = useState(0);
  const quiet = useRef(false);
  const asked = useRef(0);
  useEffect(() => {
    const silently = quiet.current;
    quiet.current = false;
    // A reload asks again even if the same GET is under way: that one may predate a change.
    const force = asked.current !== tick;
    asked.current = tick;
    if (path === null || key === null) {
      setLoading(false);
      setLoadedKey(null);
      return;
    }
    let gone = false;
    const seen = force ? undefined : peek();
    if (seen !== undefined) {
      setData(seen);
      setLoadedKey(key);
      setLoading(false);
    } else if (!silently) setLoading(true);
    setError('');
    setFailure(null);
    // A recent enough answer is used as it is.
    if (seen !== undefined && opts.fresh) return;
    fetchShared<T>(client, key, path, query, force)
      .then((d) => {
        if (gone) return;
        setData(d);
        setLoadedKey(key);
        setLoading(false);
      })
      .catch((e: unknown) => {
        if (gone) return;
        setError(errorMessage(e));
        setFailure(e);
        setLoading(false);
      });
    return () => {
      gone = true;
    };
    // key stands for path and query.
  }, [key, tick, client]);
  const reload = useCallback((silently = false) => {
    quiet.current = silently;
    setTick((t) => t + 1);
  }, []);
  return { data, error, failure, loading, loadedKey, reload };
}

export interface CursorList {
  items: Item[];
  error: string;
  loading: boolean;
  done: boolean;
  /** Put on an element at the end of the list: reaching it loads the next page. */
  sentinel: (el: Element | null) => void;
  /** Asks again for the page that failed. */
  retry: () => void;
}

/**
 * Pages through a cursor-paged list (/movies, /series, /channels), loading
 * the next page as the end of the list scrolls into view.
 */
export function useCursorList(
  path: string,
  query: Record<string, string | undefined>,
  pageSize = 60,
  client: Client = api,
): CursorList {
  const key = path + '?' + JSON.stringify(query) + '#' + pageSize;
  // What this list showed lately, so coming back to it finds the same pages.
  const kept = (): ListEntry | undefined => {
    const e = cacheOf(client).lists.get(key);
    return e && Date.now() - e.at < LIST_FRESH_MS ? e : undefined;
  };
  const [items, setItems] = useState<Item[]>(() => kept()?.items ?? []);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(() => !kept());
  const [next, setNext] = useState<string | undefined>(() => kept()?.next);
  const [done, setDone] = useState(() => {
    const e = kept();
    return !!e && !e.next;
  });
  const shown = useRef(items);
  shown.current = items;
  const gen = useRef(0);
  const busy = useRef(false);
  const visible = useRef(false);

  const load = useCallback(
    (cursor: string | undefined, g: number) => {
      busy.current = true;
      setLoading(true);
      // The cache of whoever asked: a page that arrives after sign-out isn't the next viewer's.
      const c = cacheOf(client);
      client
        .get<Page>(path, { query: { ...query, limit: pageSize, cursor } })
        .then((p) => {
          if (g !== gen.current) return;
          const all = cursor ? shown.current.concat(p.items) : p.items;
          if (caches.get(client) === c) {
            remember(c.lists, key, { items: all, next: p.next, at: cursor ? (c.lists.get(key)?.at ?? Date.now()) : Date.now() });
          }
          setItems(all);
          setNext(p.next);
          setDone(!p.next);
          setError('');
        })
        .catch((e: unknown) => {
          if (g !== gen.current) return;
          setError(errorMessage(e));
        })
        .finally(() => {
          if (g !== gen.current) return;
          busy.current = false;
          setLoading(false);
        });
    },
    // key stands for path and query.
    [key, pageSize, client],
  );

  useEffect(() => {
    gen.current++;
    busy.current = false;
    const e = kept();
    setItems(e?.items ?? []);
    setNext(e?.next);
    setDone(!!e && !e.next);
    setError('');
    if (e) setLoading(false);
    else load(undefined, gen.current);
    // A page that arrives after the list has gone answers no one.
    return () => {
      gen.current++;
    };
  }, [load]);

  // After a page arrives, keep going while the sentinel is still on screen
  // (a tall window shows more than one page).
  useEffect(() => {
    if (!loading && visible.current && next && !error && !busy.current) load(next, gen.current);
  }, [loading, next, error, load]);

  const observer = useRef<IntersectionObserver | null>(null);
  const nextRef = useRef(next);
  nextRef.current = next;
  const errRef = useRef(error);
  errRef.current = error;
  const sentinel = useCallback(
    (el: Element | null) => {
      observer.current?.disconnect();
      observer.current = null;
      if (!el || typeof IntersectionObserver === 'undefined') return;
      observer.current = new IntersectionObserver(
        (entries) => {
          visible.current = entries.some((e) => e.isIntersecting);
          if (visible.current && nextRef.current && !busy.current && !errRef.current) load(nextRef.current, gen.current);
        },
        { rootMargin: '600px' },
      );
      observer.current.observe(el);
    },
    [load],
  );

  const retry = useCallback(() => {
    if (busy.current) return;
    load(shown.current.length > 0 ? nextRef.current : undefined, gen.current);
  }, [load]);

  return { items, error, loading, done, sentinel, retry };
}

/**
 * Date.now(), updated every intervalMs while the page is visible. The
 * timer stops while the tab is hidden and the clock catches up at once
 * when it shows again. sync sets it to now (and returns it), for a change
 * the person makes.
 */
export function useClock(intervalMs: number): [number, () => number] {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    let t: ReturnType<typeof setInterval> | undefined;
    const start = () => {
      t ??= setInterval(() => setNow(Date.now()), intervalMs);
    };
    const stop = () => {
      if (t !== undefined) clearInterval(t);
      t = undefined;
    };
    const onVisibility = () => {
      if (document.visibilityState === 'hidden') {
        stop();
      } else {
        setNow(Date.now());
        start();
      }
    };
    if (document.visibilityState !== 'hidden') start();
    document.addEventListener('visibilitychange', onVisibility);
    return () => {
      stop();
      document.removeEventListener('visibilitychange', onVisibility);
    };
  }, [intervalMs]);
  const sync = useCallback(() => {
    const t = Date.now();
    setNow(t);
    return t;
  }, []);
  return [now, sync];
}
