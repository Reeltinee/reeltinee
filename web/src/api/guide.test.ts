import { describe, expect, it } from 'vitest';
import { json, routedFetch } from '../test/fakes';
import { ApiError } from './client';
import { getGuide, getNowNext, getNowNexts } from './guide';
import type { Guide, NowNext } from './types';

const source = { id: 'src', name: 'Tuner', kind: 'hdhr' };
const channel = { ref: 'src:c1', kind: 'channel' as const, title: 'BBC One', number: 1, source };

const GUIDE: Guide = {
  from: '2026-11-06T09:00:00Z',
  to: '2026-11-06T16:00:00Z',
  channels: [
    {
      channel,
      programmes: [{ start: '2026-11-06T09:00:00Z', stop: '2026-11-06T10:00:00Z', title: 'News', categories: ['News'] }],
    },
  ],
  next: 'cur2',
  incomplete: true,
};

describe('guide API', () => {
  it('GETs /guide with the window as RFC 3339 seconds, and the paging', async () => {
    const f = routedFetch({ 'GET /api/v1/guide': () => json(200, GUIDE) });
    const g = await getGuide(
      {
        from: new Date('2026-11-06T09:00:00.123Z'),
        to: new Date('2026-11-06T16:00:00Z'),
        category: 'src:cat 1',
        limit: 100,
        cursor: 'cur1',
      },
      f.client,
    );
    expect(g).toEqual(GUIDE);
    const u = new URL(f.calls[0]!.url, 'http://x');
    expect(u.pathname).toBe('/api/v1/guide');
    expect(Object.fromEntries(u.searchParams)).toEqual({
      from: '2026-11-06T09:00:00Z',
      to: '2026-11-06T16:00:00Z',
      category: 'src:cat 1',
      limit: '100',
      cursor: 'cur1',
    });
  });

  it('leaves out what is not given, for the server defaults', async () => {
    const f = routedFetch({ 'GET /api/v1/guide': () => json(200, { ...GUIDE, next: undefined }) });
    await getGuide({}, f.client);
    expect(f.calls[0]!.url).toBe('/api/v1/guide');
  });

  it("GETs a channel's now and next", async () => {
    const nn: NowNext = { channel, now: GUIDE.channels[0]!.programmes[0]!, next: null };
    const f = routedFetch({ 'GET /api/v1/channels/src%3Ac1/now': () => json(200, nn) });
    expect(await getNowNext('src:c1', f.client)).toEqual(nn);
  });

  it("GETs several channels' now and next in one request", async () => {
    const nn: NowNext = { channel, now: GUIDE.channels[0]!.programmes[0]!, next: null };
    const f = routedFetch({ 'GET /api/v1/channels/now': () => json(200, { channels: { 'src:c1': nn } }) });
    const got = await getNowNexts(['src:c1', 'src:c2'], f.client);
    expect(f.calls[0]!.url).toBe('/api/v1/channels/now?refs=src%3Ac1%2Csrc%3Ac2');
    expect([...got]).toEqual([['src:c1', nn]]);
  });

  it('throws the 400 for a window the server refuses', async () => {
    const f = routedFetch({
      'GET /api/v1/guide': () => json(400, { error: { code: 'bad_request', message: 'the window is at most 24 hours' } }),
    });
    const err = await getGuide({ from: new Date(0), to: new Date(2 * 86_400_000) }, f.client).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).message).toBe('the window is at most 24 hours');
  });
});
