// The guide endpoints of /api/v1 (server/internal/api/guide.go).

import { api, type Client } from './client';
import type { Guide, NowNext } from './types';

export interface GuideQuery {
  /** The window; the server's default is an hour ago to six hours ahead. At most 24 hours, within 7 days of now. */
  from?: Date;
  to?: Date;
  /** A channel category's id, from GET /categories?kind=channel. */
  category?: string;
  /** Channels per page: 100 by default, at most 500. */
  limit?: number;
  cursor?: string;
}

/** GET /guide: a page of channels, each with its programs in the window. */
export function getGuide(q: GuideQuery = {}, c: Client = api, signal?: AbortSignal): Promise<Guide> {
  return c.get<Guide>('/guide', {
    signal,
    query: {
      from: q.from && rfc3339(q.from),
      to: q.to && rfc3339(q.to),
      category: q.category,
      limit: q.limit,
      cursor: q.cursor,
    },
  });
}

/** GET /channels/{ref}/now: a channel's current and next program. */
export function getNowNext(ref: string, c: Client = api, signal?: AbortSignal): Promise<NowNext> {
  return c.get<NowNext>('/channels/' + encodeURIComponent(ref) + '/now', { signal });
}

/** How many channels one getNowNexts request asks about (the server takes up to 100). */
export const NOW_NEXT_BATCH = 50;

/**
 * Several channels' now and next in one request: GET /channels/now?refs=.
 * The map holds those the server knows as channels the caller can see.
 */
export async function getNowNexts(refs: string[], c: Client = api, signal?: AbortSignal): Promise<Map<string, NowNext>> {
  const res = await c.get<{ channels: Record<string, NowNext> }>('/channels/now', { query: { refs: refs.join(',') }, signal });
  return new Map(Object.entries(res.channels ?? {}));
}

/** RFC 3339 to the second, as the server reads it. */
function rfc3339(d: Date): string {
  return d.toISOString().replace(/\.\d{3}Z$/, 'Z');
}
