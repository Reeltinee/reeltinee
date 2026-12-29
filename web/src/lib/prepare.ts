// Warming a play up before Play is pressed: POST /playback/prepare
// (server/internal/api/prepare.go) looks the item up, asks for its
// streamed copies and probes the version it would play, without a ticket.
// The play that follows starts from that work. Sent after a moment on a
// title page, or when a Continue Watching card is pointed at or focused.

import { useEffect } from 'preact/hooks';
import { api, type Client } from '../api/client';
import { measureProfile } from './deviceProfile';

/** How long one prepare of an item stands: the server keeps its probe this long. */
export const PREPARED_MS = 5 * 60_000;
/** Time on a title page before its play is prepared. */
export const TITLE_PAGE_DELAY_MS = 1000;
/** Time a card is pointed at before its play is prepared (a pass over it sends nothing). */
export const CARD_HOVER_DELAY_MS = 120;
/** At most this many prepares start a second. */
const PER_SECOND = 2;

const sent = new Map<string, number>();
let recent: number[] = [];

/** Whether the connection asks for less: data saver on, or a slow link. */
function saving(): boolean {
  const c = (navigator as Navigator & { connection?: { saveData?: boolean; effectiveType?: string } }).connection;
  return !!c && (!!c.saveData || c.effectiveType === 'slow-2g' || c.effectiveType === '2g');
}

/**
 * Asks the server to prepare item's play, once per PREPARED_MS and within
 * PER_SECOND. Failures are ignored: a prepare is only a head start.
 */
export function preparePlay(item: string, c: Client = api, now = Date.now()): boolean {
  if (!item || saving()) return false;
  const last = sent.get(item);
  if (last !== undefined && now - last < PREPARED_MS) return false;
  recent = recent.filter((t) => now - t < 1000);
  if (recent.length >= PER_SECOND) return false;
  recent.push(now);
  sent.set(item, now);
  void (async () => {
    try {
      const profile = await measureProfile();
      await c.post<unknown>('/playback/prepare', { client: 'web', item, start_ms: 0, profile });
    } catch {
      // The play itself reports what goes wrong.
    }
  })();
  return true;
}

/** Prepares item's play after TITLE_PAGE_DELAY_MS on the page showing it. */
export function usePreparePlay(item: string | undefined) {
  useEffect(() => {
    if (!item) return;
    const t = setTimeout(() => preparePlay(item), TITLE_PAGE_DELAY_MS);
    return () => clearTimeout(t);
  }, [item]);
}

/**
 * Handlers for a card whose link plays item: pointing at it for
 * CARD_HOVER_DELAY_MS, or focusing it, prepares the play.
 */
export function prepareOnIntent(item: string | undefined) {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const cancel = () => {
    if (timer !== undefined) clearTimeout(timer);
    timer = undefined;
  };
  return {
    onMouseEnter: () => {
      if (!item) return;
      cancel();
      timer = setTimeout(() => preparePlay(item), CARD_HOVER_DELAY_MS);
    },
    onMouseLeave: cancel,
    onFocus: () => {
      if (item) preparePlay(item);
    },
  };
}

/** Forgets what was sent (tests). */
export function resetPrepared() {
  sent.clear();
  recent = [];
}
