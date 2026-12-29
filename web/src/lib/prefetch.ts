// Title pages that open complete: when the pointer rests on a link to a
// film, series or collection page for HOVER_MS, or keyboard focus lands
// on one, what that page shows first is fetched ahead of the click: its
// details (and a series' seasons) into the cache useGet reads, and its
// artwork decoded at the size the page asks for. One listener on the
// document covers every card and link, wherever it is drawn.
//
// It is held back so it never competes with what's on screen: at most
// MAX_PER_SECOND start a second, a page already remembered isn't asked
// again, and nothing is prefetched when the browser asks to save data, on
// a 2G connection, or with this device's low data mode on.

import { api, type Client } from '../api/client';
import type { CollectionDetail, Detail } from '../api/types';
import { prefetchGet } from './hooks';
import { decodeImage, COLLECTION_SIZES, TITLE_SIZES } from './images';
import { lowDataSetting } from './lowData';

/** How long the pointer rests on a link before its page is fetched. */
export const HOVER_MS = 120;
/** How many prefetches may start in any one second. */
export const MAX_PER_SECOND = 2;

type Connection = { saveData?: boolean; effectiveType?: string };

/** Whether this connection is one to spare: no data saving, not 2G, low data mode not on. */
export function prefetchAllowed(conn: Connection | undefined = (navigator as Navigator & { connection?: Connection }).connection): boolean {
  if (conn?.saveData) return false;
  if (conn?.effectiveType === '2g' || conn?.effectiveType === 'slow-2g') return false;
  return lowDataSetting() !== 'on';
}

/** The GETs a title page at path makes first, and whether its details carry a backdrop; null for any other path. */
export function titleRequests(path: string): { details: string; more: string[] } | null {
  const m = /^\/(movies|series|collections)\/([^/?#]+)\/?$/.exec(path);
  if (!m) return null;
  let ref: string;
  try {
    ref = decodeURIComponent(m[2]!);
  } catch {
    return null;
  }
  const enc = encodeURIComponent(ref);
  if (m[1] === 'collections') return { details: '/collections/' + enc, more: [] };
  if (m[1] === 'series') return { details: '/items/' + enc, more: ['/series/' + enc + '/seasons'] };
  return { details: '/items/' + enc, more: [] };
}

/** Starts of recent prefetches (ms), for the rate limit. */
let starts: number[] = [];

/**
 * Prefetches what the title page at path shows first, if the rate limit
 * and the connection allow. Returns whether it started.
 */
export function prefetchTitle(path: string, client: Client = api, now = Date.now()): boolean {
  const req = titleRequests(path);
  if (!req || !prefetchAllowed()) return false;
  starts = starts.filter((t) => now - t < 1000);
  if (starts.length >= MAX_PER_SECOND) return false;
  starts.push(now);
  void prefetchGet<Detail | CollectionDetail>(req.details, client).then((d) => {
    if (!d) return;
    const collection = req.details.startsWith('/collections/');
    const art = collection ? d.backdrop : d.image || d.backdrop;
    if (art) void decodeImage(art, collection ? COLLECTION_SIZES : TITLE_SIZES);
  });
  for (const p of req.more) void prefetchGet(p, client);
  return true;
}

/** Forgets the rate limit's starts, for tests. */
export function resetPrefetch(): void {
  starts = [];
}

/** The same-origin path a link goes to, or null. */
function linkPath(target: EventTarget | null): { a: HTMLAnchorElement; path: string } | null {
  const a = target instanceof Element ? target.closest('a[href]') : null;
  if (!(a instanceof HTMLAnchorElement) || a.origin !== location.origin) return null;
  return titleRequests(a.pathname) ? { a, path: a.pathname } : null;
}

/**
 * Listens on doc for the pointer resting on, and focus landing on, links to
 * title pages. Returns a function that stops listening.
 */
export function installTitlePrefetch(doc: Document = document, client: Client = api): () => void {
  let timer: ReturnType<typeof setTimeout> | undefined;
  let over: HTMLAnchorElement | null = null;
  const cancel = () => {
    clearTimeout(timer);
    timer = undefined;
    over = null;
  };
  const onOver = (e: Event) => {
    const hit = linkPath(e.target);
    if (!hit || hit.a === over) return;
    cancel();
    over = hit.a;
    timer = setTimeout(() => {
      timer = undefined;
      prefetchTitle(hit.path, client);
    }, HOVER_MS);
  };
  const onOut = (e: Event) => {
    if (!over) return;
    const to = (e as MouseEvent).relatedTarget;
    if (to instanceof Node && over.contains(to)) return;
    cancel();
  };
  const onFocus = (e: Event) => {
    const hit = linkPath(e.target);
    if (hit) prefetchTitle(hit.path, client);
  };
  doc.addEventListener('mouseover', onOver);
  doc.addEventListener('mouseout', onOut);
  doc.addEventListener('focusin', onFocus);
  return () => {
    cancel();
    doc.removeEventListener('mouseover', onOver);
    doc.removeEventListener('mouseout', onOut);
    doc.removeEventListener('focusin', onFocus);
  };
}
