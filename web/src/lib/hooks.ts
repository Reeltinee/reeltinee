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
  /** GETs under way, shared by everything asking the same thing. */
  flights: Map<string, Promise<unknown>>;
  lists: Map<string, ListEntry>;
}

// Per client: the app has one, and each test's fake starts empty.
const caches = new WeakMap<Client, Cache>();

function cacheOf(client: Client): Cache {
  let c = caches.get(client);
  if (!c) caches.set(client, (c = { got: new Map(), flights: new Map(), lists: new Map() }));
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
      if (cacheable(path) && caches.get(client) === c) remember(c.got, key, d);
    },
    () => {
      c.got.delete(key);
    },
  ).finally(() => {
    if (c.flights.get(key) === p) c.flights.delete(key);
  });
  return p;
}

export interface GetOptions {
  /** Wait for the server's answer instead of showing the remembered one first. */
  fresh?: boolean;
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
  const peek = () => (key === null || opts.fresh ? undefined : (cacheOf(client).got.get(key) as T | undefined));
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
      client
        .get<Page>(path, { query: { ...query, limit: pageSize, cursor } })
        .then((p) => {
          if (g !== gen.current) return;
          const lists = cacheOf(client).lists;
          const all = cursor ? shown.current.concat(p.items) : p.items;
          remember(lists, key, { items: all, next: p.next, at: cursor ? (lists.get(key)?.at ?? Date.now()) : Date.now() });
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
