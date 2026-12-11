import { describe, expect, it, vi } from 'vitest';
import { ApiError, Client } from './client';
import { getHome, reportPlayerFailure, reportPlayerFallback, reportProgress, seekPlayback, setFavorite, setPlayed, setWebVersion, startPlayback, stopPlayback } from './playback';
import type { Ticket } from './types';

type Call = { url: string; init: RequestInit };

function fakeFetch(...responses: Response[]) {
  const calls: Call[] = [];
  const fn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(input), init: init ?? {} });
    const r = responses.shift();
    if (!r) throw new Error('unexpected request ' + String(input));
    return r;
  });
  return { client: new Client({ fetch: fn as unknown as typeof fetch }), calls };
}

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
const none = () => new Response(null, { status: 204 });
const header = (c: Call, name: string) => (c.init.headers as Record<string, string>)[name];

const TICKET: Ticket = {
  id: 't1',
  method: 'transcode',
  url: '/api/v1/playback/t1/master.m3u8?exp=1&sig=x',
  start_offset_ms: 58000,
  duration_ms: 3600000,
  tracks: { audio: [], subtitles: [] },
  reasons: ['video codec hevc'],
};

describe('playback API', () => {
  it('reports a new player failure with POST /player-reports', async () => {
    const f = fakeFetch(none());
    await reportPlayerFailure('x'.repeat(600_000), f.client);
    const c = f.calls[0]!;
    expect(c.url).toBe('/api/v1/player-reports');
    expect((JSON.parse(String(c.init.body)) as { reason: string }).reason).toHaveLength(500_000);
  });

  it("reports the usual player's failure with its item and ticket", async () => {
    const f = fakeFetch(none());
    await reportPlayerFailure('MediaError 4', f.client, { player: 'usual', item: 'src:1', ticket: 't1' });
    expect(JSON.parse(String(f.calls[0]!.init.body))).toEqual({ reason: 'MediaError 4', player: 'usual', item: 'src:1', ticket: 't1' });
  });

  it('reports a new player fallback with POST /player-fallbacks', async () => {
    const f = fakeFetch(none());
    await reportPlayerFallback({ reason: 'kept_loading', item: 'src:1', ticket: 't1', decode: 'file' }, f.client);
    const c = f.calls[0]!;
    expect(c.url).toBe('/api/v1/player-fallbacks');
    expect(c.init.method).toBe('POST');
    expect(JSON.parse(String(c.init.body))).toEqual({ reason: 'kept_loading', item: 'src:1', ticket: 't1', decode: 'file' });
  });

  it('opens a ticket with POST /playback', async () => {
    const f = fakeFetch(json(201, TICKET));
    const t = await startPlayback({ item: 'src:1', start_ms: 60000, profile: 'chrome' }, f.client);
    expect(t).toEqual(TICKET);
    const c = f.calls[0]!;
    expect(c.url).toBe('/api/v1/playback');
    expect(c.init.method).toBe('POST');
    expect(JSON.parse(c.init.body as string)).toEqual({ client: 'web', item: 'src:1', start_ms: 60000, profile: 'chrome' });
    expect(header(c, 'X-Reeltinee-CSRF')).toBe('1');
  });

  it("says which app asks and the server's version, for the usage counts", async () => {
    const f = fakeFetch(json(201, TICKET), json(201, TICKET));
    setWebVersion('1.16.0');
    try {
      await startPlayback({ item: 'src:1', start_ms: 0 }, f.client);
      await startPlayback({ item: 'src:1', start_ms: 0, app_version: '9' }, f.client);
    } finally {
      setWebVersion('');
    }
    expect(JSON.parse(f.calls[0]!.init.body as string)).toEqual({ client: 'web', app_version: '1.16.0', item: 'src:1', start_ms: 0 });
    expect(JSON.parse(f.calls[1]!.init.body as string)).toMatchObject({ client: 'web', app_version: '9' });
  });

  it('throws the server error for an unplayable item', async () => {
    const f = fakeFetch(json(415, { error: { code: 'unplayable', message: 'no' } }));
    const err = await startPlayback({ item: 'x', start_ms: 0 }, f.client).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).code).toBe('unplayable');
  });

  it('seeks, reports and stops on the ticket', async () => {
    const f = fakeFetch(json(200, { offset_ms: 120000, restarted: true }), none(), none(), none());
    expect(await seekPlayback('t/1', 120400.6, f.client)).toEqual({ offset_ms: 120000, restarted: true });
    await reportProgress('t/1', 5000, true, f.client);
    await stopPlayback('t/1', 7000, f.client, true);
    await stopPlayback('t/1', undefined, f.client);
    const [seek, prog, stop, bare] = f.calls;
    expect(seek!.url).toBe('/api/v1/playback/t%2F1/seek');
    expect(JSON.parse(seek!.init.body as string)).toEqual({ position_ms: 120401 });
    expect(prog!.url).toBe('/api/v1/playback/t%2F1/progress');
    expect(JSON.parse(prog!.init.body as string)).toEqual({ position_ms: 5000, paused: true });
    expect(stop!.init.method).toBe('DELETE');
    expect(stop!.url).toBe('/api/v1/playback/t%2F1');
    expect(JSON.parse(stop!.init.body as string)).toEqual({ position_ms: 7000 });
    expect(stop!.init.keepalive).toBe(true);
    expect(header(stop!, 'X-Reeltinee-CSRF')).toBe('1');
    expect(bare!.init.body).toBeUndefined();
    expect(bare!.init.keepalive).toBeUndefined();
  });

  it('sets and clears the marks', async () => {
    const f = fakeFetch(none(), none(), none(), none());
    await setPlayed('src:a/b', true, f.client);
    await setPlayed('src:a/b', false, f.client);
    await setFavorite('src:a/b', true, f.client);
    await setFavorite('src:a/b', false, f.client);
    expect(f.calls.map((c) => `${c.init.method} ${c.url}`)).toEqual([
      'PUT /api/v1/items/src%3Aa%2Fb/played',
      'DELETE /api/v1/items/src%3Aa%2Fb/played',
      'PUT /api/v1/items/src%3Aa%2Fb/favorite',
      'DELETE /api/v1/items/src%3Aa%2Fb/favorite',
    ]);
  });

  it('gets the home rows', async () => {
    const home = { rows: [{ id: 'continue_watching', title: 'Continue watching', items: [] }] };
    const f = fakeFetch(json(200, home));
    expect(await getHome(f.client)).toEqual(home);
    expect(f.calls[0]!.url).toBe('/api/v1/home');
  });
});
