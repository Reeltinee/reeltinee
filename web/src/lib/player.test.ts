import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AudioTrack, DeviceProfile, MediaVersion, SubtitleTrack, Ticket } from '../api/types';
import { ApiError } from '../api/client';
import { FakeEngine, FakeHls, FakeVideo, FakeVTTCue, json, noContent, routedFetch, ticket } from '../test/fakes';
import {
  autoSkipEntered,
  CHANNEL_BUSY_LIMIT_MS,
  CHANNEL_BUSY_RETRY_MS,
  channelBusy,
  browserProfile,
  CONVERT_FALLBACK,
  fallbackCode,
  fallbackDetail,
  GAVE_UP,
  MAX_FRAGMENT_LOADS,
  OWNED_FALLBACK,
  pathOnly,
  RETRIES_PER_PATH,
  RETRIES_TOTAL,
  RETRY_WINDOW_MS,
  retryPlan,
  patchHlsCaptionTracks,
  PlaybackController,
  RETRY_BACKOFF_MS,
  RECONNECT_DELAYS_MS,
  RECONNECT_GAVE_UP,
  RECONNECT_LIMIT_MS,
  lostKind,
  reconnectRetries,
  REACH_POLL_MS,
  REACH_RELOAD_MS,
  REACH_WAIT_MS,
  skippable,
  STALL_GRACE_MS,
  STREAMED_FALLBACK,
  STREAMED_RETRIES,
  upNextAt,
  VERSION_FALLBACK,
  type TicketPath,
} from './player';

beforeEach(() => {
  vi.useFakeTimers();
  FakeHls.instances = [];
});
afterEach(() => {
  vi.useRealTimers();
});

const HLS_URL = '/api/v1/playback/t1/master.m3u8?exp=9&sig=s';

describe('empty WebVTT caption tracks', () => {
  it("uses one blob URL that the CSP allows, not hls.js's data: URL", () => {
    const create = vi.fn(() => 'blob:reeltinee-empty-vtt');
    const had = Object.prototype.hasOwnProperty.call(URL, 'createObjectURL');
    const original = URL.createObjectURL;
    Object.defineProperty(URL, 'createObjectURL', { value: create, configurable: true, writable: true });
    try {
      patchHlsCaptionTracks();
      const a = document.createElement('track');
      a.src = 'data:,WEBVTT';
      const b = document.createElement('track');
      b.src = 'data:,WEBVTT';
      expect(a.src).toBe('blob:reeltinee-empty-vtt');
      expect(b.src).toBe('blob:reeltinee-empty-vtt');
      expect(create).toHaveBeenCalledTimes(1);
      expect(create).toHaveBeenCalledWith(expect.any(Blob));
    } finally {
      if (had) Object.defineProperty(URL, 'createObjectURL', { value: original, configurable: true, writable: true });
      else delete (URL as { createObjectURL?: unknown }).createObjectURL;
    }
  });
});

describe('browserProfile', () => {
  it('names the built-in profiles', () => {
    expect(browserProfile('Mozilla/5.0 Chrome/140.0 Safari/537.36 Edg/140.0')).toBe('edge');
    expect(browserProfile('Mozilla/5.0 Chrome/140.0 Safari/537.36')).toBe('chrome');
    expect(browserProfile('Mozilla/5.0 (Macintosh) Version/18.0 Safari/605.1.15')).toBe('safari');
    expect(browserProfile('Mozilla/5.0 Gecko/20100101 Firefox/140.0')).toBe('default');
  });
});

describe('skippable', () => {
  const t = ticket({
    segments: [
      { type: 'recap', start_ms: 0, end_ms: 20_000 },
      { type: 'intro', start_ms: 30_000, end_ms: 90_000 },
      { type: 'credits', start_ms: 550_000, end_ms: 600_000 },
    ],
  });
  it('is the intro, recap or preview the position is in, until a second before its end', () => {
    expect(skippable(t, 5_000)?.type).toBe('recap');
    expect(skippable(t, 25_000)).toBeNull();
    expect(skippable(t, 30_000)?.type).toBe('intro');
    expect(skippable(t, 88_999)?.type).toBe('intro');
    expect(skippable(t, 89_000)).toBeNull();
    // The credits lead to the next episode instead.
    expect(skippable(t, 560_000)).toBeNull();
    expect(skippable(ticket(), 5_000)).toBeNull();
    expect(skippable(null, 5_000)).toBeNull();
  });
});

describe('upNextAt', () => {
  it('is where the credits start, else 30 seconds before the end', () => {
    expect(upNextAt(ticket({ segments: [{ type: 'credits', start_ms: 540_000, end_ms: 600_000 }] }))).toBe(540_000);
    // Credits in the first half are something else (a cold open's).
    expect(upNextAt(ticket({ segments: [{ type: 'credits', start_ms: 60_000, end_ms: 90_000 }] }))).toBe(570_000);
    expect(upNextAt(ticket())).toBe(570_000);
    expect(upNextAt(ticket({ duration_ms: 0 }))).toBeNull();
    expect(upNextAt(ticket({ live: true }))).toBeNull();
  });
});

describe('PlaybackController, direct', () => {
  it('asks for a trailer ticket for a trailer file', async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket()),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:t1', startMs: 0, trailer: true, client: f.client, profile: 'chrome' });
    await c.start();
    expect(f.calls[0]!.body).toEqual({ client: 'web', item: 'src:t1', start_ms: 0, profile: 'chrome', trailer: true });
    await c.stop(true);
  });

  it('opens a ticket, plays the file from the start point, reports and stops', async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket()),
      'POST /api/v1/playback/t1/progress': () => noContent(),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 30_000, client: f.client, profile: 'chrome' });
    await c.start();
    expect(f.calls[0]!.body).toEqual({ client: 'web', item: 'src:m1', start_ms: 30000, profile: 'chrome' });
    expect(c.state.phase).toBe('ready');
    expect(c.state.mode).toBe('direct');
    expect(v.src).toBe('/api/v1/playback/t1/file?exp=9&sig=s');
    expect(v.play).toHaveBeenCalled();
    expect(c.positionMs()).toBe(30_000);
    v.fire('loadedmetadata');
    expect(v.currentTime).toBe(30);

    // A direct play seeks in the file, without the server.
    c.seekBy(10_000);
    expect(v.currentTime).toBe(40);
    expect(f.calls.some((x) => x.url.endsWith('/seek'))).toBe(false);

    await vi.advanceTimersByTimeAsync(10_000);
    const prog = f.calls.filter((x) => x.url.endsWith('/progress'));
    expect(prog).toHaveLength(1);
    expect(prog[0]!.body).toEqual({ position_ms: 40000, paused: false });

    v.currentTime = 45;
    v.pause();
    await vi.advanceTimersByTimeAsync(0);
    expect(f.calls.at(-1)!.body).toEqual({ position_ms: 45000, paused: true });

    await c.stop();
    const del = f.calls.at(-1)!;
    expect(del.method).toBe('DELETE');
    expect(del.body).toEqual({ position_ms: 45000 });
    expect(del.keepalive).toBe(true);
    expect(c.state.phase).toBe('closed');
    expect(v.src).toBe('');

    // Idempotent, and nothing reports after.
    await c.stop();
    await vi.advanceTimersByTimeAsync(30_000);
    expect(f.calls.filter((x) => x.method === 'DELETE')).toHaveLength(1);
    expect(f.calls.filter((x) => x.url.endsWith('/progress'))).toHaveLength(2);
  });

  it('ends a ticket that arrives after the player closed', async () => {
    let answer!: (r: Response) => void;
    const f = routedFetch({
      'POST /api/v1/playback': () => new Promise<Response>((r) => (answer = r)),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client });
    const started = c.start();
    await vi.advanceTimersByTimeAsync(0);
    await c.stop();
    answer(json(201, ticket()));
    await started;
    await vi.advanceTimersByTimeAsync(0);
    expect(v.src).toBe('');
    expect(f.calls.map((x) => x.method)).toEqual(['POST', 'DELETE']);
  });

  it('records the end as played and ends the ticket', async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket()),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client });
    await c.start();
    v.currentTime = 599.5;
    v.ended = true;
    v.fire('ended');
    await vi.advanceTimersByTimeAsync(0);
    expect(c.state.phase).toBe('ended');
    expect(f.calls.at(-1)).toMatchObject({ method: 'DELETE', body: { position_ms: 600000 } });
  });

  it('ends a ticket as watched when the viewer moves on to the next episode', async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket()),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:e1', startMs: 0, client: f.client });
    await c.start();
    v.currentTime = 560;
    await c.finish();
    expect(f.calls.at(-1)).toMatchObject({ method: 'DELETE', body: { position_ms: 600000 } });
    expect(c.state.phase).toBe('closed');
  });

  it('starts again where it was by itself when the server lost the ticket', async () => {
    let n = 0;
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket({ id: 't' + ++n })),
      // An older server says 404; a newer one 410 ticket_gone (the reconnect tests).
      'POST /api/v1/playback/t1/progress': () => json(404, { error: { code: 'not_found', message: 'no such playback session' } }),
      'POST /api/v1/playback/t2/progress': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client });
    await c.start();
    v.currentTime = 120;
    await vi.advanceTimersByTimeAsync(10_000);
    // The first new ticket is asked for at once (RECONNECT_DELAYS_MS[0]).
    await vi.advanceTimersByTimeAsync(0);
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    const posts = f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback');
    expect(posts).toHaveLength(2);
    expect(posts[1]!.body).toMatchObject({ start_ms: 120000 });
    expect(c.state.ticket?.id).toBe('t2');
    expect(c.state.phase).toBe('ready');
    expect(c.state.reconnecting).toBe(true);
    // The server has it no more: nothing to end.
    expect(f.calls.some((x) => x.method === 'DELETE' && x.url.endsWith('/t1'))).toBe(false);
    v.fire('playing');
    expect(c.state.reconnecting).toBe(false);
    await c.stop();
  });

  it('says why a ticket was refused', async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(503, { error: { code: 'busy', message: 'busy' } }),
    });
    const c = new PlaybackController(new FakeVideo().asVideo(), { item: 'x', startMs: 0, client: f.client });
    await c.start();
    expect(c.state.phase).toBe('error');
    expect(c.state.error).toMatch(/busy/);
  });
});

describe('PlaybackController, HLS', () => {
  const hlsTicket = ticket({ method: 'transcode', url: HLS_URL, start_offset_ms: 58_000 });

  it('plays through hls.js from the offset and seeks through the server', async () => {
    const seeks: { offset_ms: number; restarted: boolean }[] = [
      { offset_ms: 58_000, restarted: false },
      { offset_ms: 300_000, restarted: true },
    ];
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, hlsTicket),
      'POST /api/v1/playback/t1/seek': () => json(200, seeks.shift()),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), {
      item: 'src:m1',
      startMs: 60_000,
      client: f.client,
      profile: 'chrome',
      loadHls: async () => FakeHls.asClass(),
    });
    await c.start();
    const hls = FakeHls.instances[0]!;
    expect(c.state.mode).toBe('hls.js');
    expect(hls.config).toMatchObject({ autoStartLoad: false, enableWorker: false });
    expect(hls.attachMedia).toHaveBeenCalledWith(v);
    expect(hls.loadSource).toHaveBeenCalledWith(HLS_URL);
    hls.emit(FakeHls.Events.MANIFEST_PARSED);
    // Player time 0 is the item's 58 s.
    expect(hls.startLoad).toHaveBeenCalledWith(2);
    v.currentTime = 2;
    expect(c.positionMs()).toBe(60_000);

    // A run of key presses settles into one seek.
    c.seekBy(10_000);
    c.seekBy(10_000);
    expect(c.state.phase).toBe('seeking');
    expect(c.positionMs()).toBe(80_000);
    await vi.advanceTimersByTimeAsync(400);
    let sk = f.calls.filter((x) => x.url.endsWith('/seek'));
    expect(sk).toHaveLength(1);
    expect(sk[0]!.body).toEqual({ position_ms: 80000 });
    expect(v.currentTime).toBe(22);
    expect(c.state.phase).toBe('ready');

    // Far ahead the server restarts: reload the playlist at the new offset.
    c.seekTo(310_000);
    await vi.advanceTimersByTimeAsync(400);
    sk = f.calls.filter((x) => x.url.endsWith('/seek'));
    expect(sk[1]!.body).toEqual({ position_ms: 310000 });
    expect(hls.stopLoad).toHaveBeenCalled();
    expect(hls.loadSource).toHaveBeenCalledTimes(2);
    hls.emit(FakeHls.Events.MANIFEST_PARSED);
    expect(hls.startLoad).toHaveBeenLastCalledWith(10);
    v.currentTime = 10;
    expect(c.positionMs()).toBe(310_000);

    await c.stop();
    expect(hls.destroy).toHaveBeenCalled();
    expect(f.calls.at(-1)).toMatchObject({ method: 'DELETE', body: { position_ms: 310000 } });
  });

  // Early in a conversion the playlist holds ~8 s. A jump to 0:19
  // that the server answers without a restart (its run will reach it in a
  // few segments) went to the browser at once, which clamped it to 0:08.
  describe('a seek the run has not written yet', () => {
    const fresh = ticket({ method: 'transcode', url: HLS_URL, start_offset_ms: 0 });
    /** A video whose jumps stop at the playlist's end, as a browser's do, and hls.js's playlist reaching edge seconds. */
    function setupGrowing() {
      const f = routedFetch({
        'POST /api/v1/playback': () => json(201, fresh),
        'POST /api/v1/playback/t1/seek': () => json(200, { offset_ms: 0, restarted: false }),
        'DELETE /api/v1/playback/t1': () => noContent(),
      });
      const v = new FakeVideo();
      const playlist = { edge: 8 };
      let time = 0;
      Object.defineProperty(v, 'currentTime', {
        get: () => time,
        set: (s: number) => {
          time = Math.min(s, playlist.edge);
        },
      });
      const c = new PlaybackController(v.asVideo(), { item: 'src:e2', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
      return { f, v, c, playlist };
    }
    async function started(g: ReturnType<typeof setupGrowing>) {
      await g.c.start();
      const hls = FakeHls.instances[0]!;
      Object.assign(hls, { currentLevel: 0, levels: [{ details: g.playlist }] });
      hls.emit(FakeHls.Events.MANIFEST_PARSED);
      g.v.currentTime = 0.5;
      return hls;
    }

    it('waits for the playlist to reach it, then lands there', async () => {
      const g = setupGrowing();
      const hls = await started(g);
      let landed: boolean | null = null;
      void g.c.seekTo(19_000).then((ok) => (landed = ok));
      await vi.advanceTimersByTimeAsync(400);
      expect(g.f.calls.filter((x) => x.url.endsWith('/seek'))).toHaveLength(1);
      // Not a jump the browser would clamp to 0:08: still seeking, loading on.
      expect(g.c.state.phase).toBe('seeking');
      expect(g.v.currentTime).toBe(0.5);
      expect(g.c.positionMs()).toBe(19_000);
      expect(hls.startLoad).toHaveBeenLastCalledWith(0.5);
      await vi.advanceTimersByTimeAsync(2000);
      expect(landed).toBeNull();
      // The run writes on; once the playlist has the target, the jump goes.
      g.playlist.edge = 16;
      await vi.advanceTimersByTimeAsync(1000);
      expect(g.c.state.phase).toBe('seeking');
      g.playlist.edge = 24;
      await vi.advanceTimersByTimeAsync(REACH_POLL_MS);
      expect(g.c.state.phase).toBe('ready');
      expect(g.v.currentTime).toBe(19);
      await vi.advanceTimersByTimeAsync(REACH_POLL_MS * 3);
      expect(landed).toBe(true);
      await g.c.stop();
    });

    // The picture used to play on, with its sound, under "Seeking..." until
    // the jump: an auto-skip played the intro's first seconds.
    it('holds the picture while it waits, and plays on once it lands', async () => {
      const g = setupGrowing();
      const hls = await started(g);
      void g.v.play();
      await vi.advanceTimersByTimeAsync(0);
      expect(g.v.paused).toBe(false);
      void g.c.seekTo(19_000);
      // From the seek on, not only once the server has answered.
      expect(g.v.paused).toBe(true);
      expect(g.c.state.held).toBe(true);
      // Not reported as the viewer's pause.
      expect(g.f.calls.filter((x) => x.url.endsWith('/progress'))).toHaveLength(0);
      await vi.advanceTimersByTimeAsync(400);
      expect(g.c.state.phase).toBe('seeking');
      expect(g.v.paused).toBe(true);
      // The playlist is read again sooner than hls.js would (every 4 s).
      const reads = hls.startLoad.mock.calls.length;
      await vi.advanceTimersByTimeAsync(REACH_RELOAD_MS + REACH_POLL_MS);
      expect(hls.startLoad.mock.calls.length).toBeGreaterThan(reads);
      g.playlist.edge = 24;
      await vi.advanceTimersByTimeAsync(REACH_POLL_MS);
      expect(g.c.state.phase).toBe('ready');
      expect(g.v.currentTime).toBe(19);
      expect(g.v.paused).toBe(false);
      expect(g.c.state.held).toBe(false);
      await g.c.stop();
    });

    // An auto-skip seeks as the ticket comes, before hls.js has read the
    // playlist and the video has started: the hold used to wait for the
    // video to play, so the intro played with its sound until the server
    // answered (the whole wait here).
    it('holds from a seek made before the video has started', async () => {
      const g = setupGrowing();
      await g.c.start();
      const hls = FakeHls.instances[0]!;
      Object.assign(hls, { currentLevel: 0, levels: [{ details: g.playlist }] });
      expect(g.v.paused).toBe(true);
      void g.c.seekTo(19_000);
      expect(g.c.state.phase).toBe('seeking');
      expect(g.c.state.held).toBe(true);
      // The playlist comes: it loads, but doesn't play the intro.
      hls.emit(FakeHls.Events.MANIFEST_PARSED);
      await vi.advanceTimersByTimeAsync(0);
      expect(g.v.play).not.toHaveBeenCalled();
      expect(g.v.paused).toBe(true);
      await vi.advanceTimersByTimeAsync(400);
      expect(g.v.paused).toBe(true);
      g.playlist.edge = 24;
      await vi.advanceTimersByTimeAsync(REACH_POLL_MS);
      expect(g.c.state.phase).toBe('ready');
      expect(g.v.currentTime).toBe(19);
      expect(g.v.paused).toBe(false);
      expect(g.c.state.held).toBe(false);
      await g.c.stop();
    });

    // hls.js's interstitials controller played the video itself on a
    // playlist update just after the hold paused it (1 run in 4 in a real
    // browser): it's off, and a play from elsewhere during the hold pauses again.
    it('holds against a play from elsewhere during the wait', async () => {
      const g = setupGrowing();
      const hls = await started(g);
      expect(hls.config).toMatchObject({ enableInterstitialPlayback: false });
      void g.v.play();
      await vi.advanceTimersByTimeAsync(0);
      void g.c.seekTo(19_000);
      expect(g.v.paused).toBe(true);
      void g.v.play();
      expect(g.v.paused).toBe(true);
      expect(g.c.state.held).toBe(true);
      await vi.advanceTimersByTimeAsync(400);
      g.playlist.edge = 24;
      await vi.advanceTimersByTimeAsync(REACH_POLL_MS);
      expect(g.v.currentTime).toBe(19);
      expect(g.v.paused).toBe(false);
      expect(g.c.state.held).toBe(false);
      await g.c.stop();
    });

    it('stays paused after the jump when the viewer pauses during the hold', async () => {
      const g = setupGrowing();
      await started(g);
      void g.v.play();
      await vi.advanceTimersByTimeAsync(0);
      void g.c.seekTo(19_000);
      expect(g.c.state.held).toBe(true);
      g.v.play.mockClear();
      g.c.togglePlay();
      expect(g.c.state.held).toBe(false);
      await vi.advanceTimersByTimeAsync(400);
      g.playlist.edge = 24;
      await vi.advanceTimersByTimeAsync(REACH_POLL_MS);
      expect(g.c.state.phase).toBe('ready');
      expect(g.v.currentTime).toBe(19);
      expect(g.v.paused).toBe(true);
      expect(g.v.play).not.toHaveBeenCalled();
      await g.c.stop();
    });

    it('leaves a video the viewer paused paused', async () => {
      const g = setupGrowing();
      await started(g);
      g.v.pause();
      g.v.play.mockClear();
      void g.c.seekTo(19_000);
      expect(g.c.state.held).toBe(false);
      await vi.advanceTimersByTimeAsync(400);
      g.playlist.edge = 24;
      await vi.advanceTimersByTimeAsync(REACH_POLL_MS);
      expect(g.v.currentTime).toBe(19);
      expect(g.v.paused).toBe(true);
      expect(g.v.play).not.toHaveBeenCalled();
      await g.c.stop();
    });

    it('says the jump fell short when the playlist never gets there', async () => {
      const g = setupGrowing();
      await started(g);
      let landed: boolean | null = null;
      void g.c.seekTo(19_000).then((ok) => (landed = ok));
      await vi.advanceTimersByTimeAsync(400 + REACH_WAIT_MS + REACH_POLL_MS);
      // It jumps after REACH_WAIT_MS, as before, and the browser clamps it.
      expect(g.c.state.phase).toBe('ready');
      expect(g.v.currentTime).toBe(8);
      await vi.advanceTimersByTimeAsync(REACH_POLL_MS * 3);
      expect(landed).toBe(false);
      await g.c.stop();
    });

    it('a newer seek takes the place of the waiting one', async () => {
      const g = setupGrowing();
      await started(g);
      let first: boolean | null = null;
      void g.c.seekTo(19_000).then((ok) => (first = ok));
      await vi.advanceTimersByTimeAsync(400);
      expect(g.c.state.phase).toBe('seeking');
      void g.c.seekTo(4000);
      await vi.advanceTimersByTimeAsync(0);
      expect(first).toBe(false);
      await vi.advanceTimersByTimeAsync(400);
      expect(g.c.state.phase).toBe('ready');
      expect(g.v.currentTime).toBe(4);
      // The first's wait is over: no late jump to 0:19.
      g.playlist.edge = 30;
      await vi.advanceTimersByTimeAsync(REACH_POLL_MS * 4);
      expect(g.v.currentTime).toBe(4);
      await g.c.stop();
    });
  });

  it('a seek answering after a newer seek leaves the newer one to go out', async () => {
    const answers: ((r: Response) => void)[] = [];
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, hlsTicket),
      'POST /api/v1/playback/t1/seek': () => new Promise<Response>((resolve) => answers.push(resolve)),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 60_000, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    FakeHls.instances[0]!.emit(FakeHls.Events.MANIFEST_PARSED);
    c.seekTo(100_000);
    await vi.advanceTimersByTimeAsync(400);
    // The first seek is out; the viewer seeks again before it answers.
    c.seekTo(200_000);
    answers[0]!(json(200, { offset_ms: 58_000, restarted: false }));
    await vi.advanceTimersByTimeAsync(0);
    expect(c.positionMs()).toBe(200_000);
    await vi.advanceTimersByTimeAsync(400);
    const sk = f.calls.filter((x) => x.url.endsWith('/seek'));
    expect(sk.map((x) => x.body)).toEqual([{ position_ms: 100000 }, { position_ms: 200000 }]);
    answers[1]!(json(200, { offset_ms: 58_000, restarted: false }));
    await vi.advanceTimersByTimeAsync(0);
    expect(v.currentTime).toBe(142);
    expect(c.state.phase).toBe('ready');
    await c.stop();
  });

  it('loads nothing from the old run while a seek is out', async () => {
    let answer: (r: Response) => void = () => {};
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, hlsTicket),
      'POST /api/v1/playback/t1/seek': () => new Promise<Response>((resolve) => (answer = resolve)),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 60_000, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    const hls = FakeHls.instances[0]!;
    hls.emit(FakeHls.Events.MANIFEST_PARSED);
    c.seekTo(70_000);
    await vi.advanceTimersByTimeAsync(400);
    // The server may delete the run before it answers: hls.js stops first.
    expect(hls.stopLoad).toHaveBeenCalledTimes(1);
    answer(json(200, { offset_ms: 58_000, restarted: false }));
    await vi.advanceTimersByTimeAsync(0);
    // The same run: loading goes on from the new place, no reload.
    expect(hls.startLoad).toHaveBeenLastCalledWith(12);
    expect(v.currentTime).toBe(12);
    expect(hls.loadSource).toHaveBeenCalledTimes(1);
    await c.stop();
  });

  it('reloads after two quick seeks when the first restarted the run', async () => {
    const answers: ((r: Response) => void)[] = [];
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, hlsTicket),
      'POST /api/v1/playback/t1/seek': () => new Promise<Response>((resolve) => answers.push(resolve)),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 60_000, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    const hls = FakeHls.instances[0]!;
    hls.emit(FakeHls.Events.MANIFEST_PARSED);
    c.seekTo(30_000);
    await vi.advanceTimersByTimeAsync(400);
    c.seekTo(20_000);
    await vi.advanceTimersByTimeAsync(400);
    expect(f.calls.filter((x) => x.url.endsWith('/seek'))).toHaveLength(2);
    // The first restarted FFmpeg at 30 s; its answer is for a seek since replaced.
    answers[0]!(json(200, { offset_ms: 30_000, restarted: true }));
    await vi.advanceTimersByTimeAsync(0);
    expect(hls.loadSource).toHaveBeenCalledTimes(1);
    // The second, before it, restarted again.
    answers[1]!(json(200, { offset_ms: 20_000, restarted: true }));
    await vi.advanceTimersByTimeAsync(0);
    expect(hls.loadSource).toHaveBeenCalledTimes(2);
    hls.emit(FakeHls.Events.MANIFEST_PARSED);
    expect(hls.startLoad).toHaveBeenLastCalledWith(0);

    // Again, with the second inside the first's new run: the server says
    // restarted: false, but hls.js still has the run before, which is gone.
    c.seekTo(200_000);
    await vi.advanceTimersByTimeAsync(400);
    c.seekTo(210_000);
    await vi.advanceTimersByTimeAsync(400);
    answers[2]!(json(200, { offset_ms: 200_000, restarted: true }));
    await vi.advanceTimersByTimeAsync(0);
    answers[3]!(json(200, { offset_ms: 200_000, restarted: false }));
    await vi.advanceTimersByTimeAsync(0);
    expect(hls.loadSource).toHaveBeenCalledTimes(3);
    hls.emit(FakeHls.Events.MANIFEST_PARSED);
    expect(hls.startLoad).toHaveBeenLastCalledWith(10);
    v.currentTime = 10;
    expect(c.positionMs()).toBe(210_000);

    // A later seek in the same run doesn't reload.
    c.seekTo(215_000);
    await vi.advanceTimersByTimeAsync(400);
    answers[4]!(json(200, { offset_ms: 200_000, restarted: false }));
    await vi.advanceTimersByTimeAsync(0);
    expect(hls.loadSource).toHaveBeenCalledTimes(3);
    expect(v.currentTime).toBe(15);
    await c.stop();
  });

  it('takes a new ticket from the target when a seek fails', async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, hlsTicket),
      'POST /api/v1/playback/t1/seek': () => json(502, { error: { code: 'failed', message: 'the run stopped' } }),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const c = new PlaybackController(new FakeVideo().asVideo(), {
      item: 'src:m1',
      startMs: 60_000,
      client: f.client,
      profile: 'chrome',
      loadHls: async () => FakeHls.asClass(),
    });
    await c.start();
    c.seekTo(300_000);
    await vi.advanceTimersByTimeAsync(400);
    const plays = f.calls.filter((x) => x.method === 'POST' && x.url.endsWith('/api/v1/playback'));
    expect(plays).toHaveLength(2);
    expect(plays[1]!.body).toMatchObject({ start_ms: 300_000 });
    expect(f.calls.find((x) => x.method === 'DELETE')).toMatchObject({ body: { position_ms: 300_000 } });
    await c.stop();
  });

  it('fails on a fatal hls.js error and stops loading', async () => {
    const f = routedFetch({ 'POST /api/v1/playback': () => json(201, hlsTicket) });
    const c = new PlaybackController(new FakeVideo().asVideo(), {
      item: 'x',
      startMs: 0,
      client: f.client,
      profile: 'chrome',
      loadHls: async () => FakeHls.asClass(),
    });
    await c.start();
    const hls = FakeHls.instances[0]!;
    hls.emit(FakeHls.Events.ERROR, { fatal: false, details: 'bufferStalledError' });
    expect(c.state.phase).toBe('ready');
    hls.emit(FakeHls.Events.ERROR, { fatal: true, details: 'manifestLoadError' });
    expect(c.state.phase).toBe('error');
    expect(hls.stopLoad).toHaveBeenCalled();
    expect(hls.destroy).toHaveBeenCalled();
  });

  it('fails when hls.js keeps loading the same fragment', async () => {
    const f = routedFetch({ 'POST /api/v1/playback': () => json(201, hlsTicket) });
    const c = new PlaybackController(new FakeVideo().asVideo(), {
      item: 'x',
      startMs: 0,
      client: f.client,
      profile: 'chrome',
      loadHls: async () => FakeHls.asClass(),
    });
    await c.start();
    const hls = FakeHls.instances[0]!;
    const load = (sn: number) => hls.emit(FakeHls.Events.FRAG_LOADING, { frag: { type: 'main', sn, start: sn * 4 } });
    for (let sn = 0; sn < 8; sn++) load(sn);
    // The init segment, loaded again on playlist reloads, doesn't count.
    for (let i = 0; i < 8; i++) hls.emit(FakeHls.Events.FRAG_LOADING, { frag: { type: 'main', sn: 'initSegment', start: 0 } });
    expect(c.state.phase).toBe('ready');
    // A refetch now and then is hls.js recovering.
    for (let i = 1; i < MAX_FRAGMENT_LOADS; i++) {
      load(6);
      load(7);
    }
    expect(c.state.phase).toBe('ready');
    load(6);
    expect(c.state.phase).toBe('error');
    expect(c.state.error).toMatch(/same place/);
    expect(hls.stopLoad).toHaveBeenCalled();
  });

  it('lets go of a long-paused stream and opens a new one on play', async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, hlsTicket),
      'POST /api/v1/playback/t1/progress': () => noContent(),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const v = new FakeVideo();
    v.nativeHls = true;
    const c = new PlaybackController(v.asVideo(), { item: 'x', startMs: 60_000, client: f.client, profile: 'safari' });
    await c.start();
    v.fire('loadedmetadata');
    v.currentTime = 12;
    v.pause();
    // Paused heartbeats keep it for now.
    await vi.advanceTimersByTimeAsync(9 * 60_000);
    expect(c.state.phase).toBe('ready');
    await vi.advanceTimersByTimeAsync(60_000);
    expect(c.state.phase).toBe('parked');
    expect(f.calls.at(-1)).toMatchObject({ method: 'DELETE', body: { position_ms: 70_000 } });
    const posts = () => f.calls.filter((x) => x.method === 'POST' && x.url.endsWith('/playback'));
    expect(posts()).toHaveLength(1);
    c.togglePlay();
    await vi.advanceTimersByTimeAsync(0);
    expect(posts()).toHaveLength(2);
    expect(posts()[1]!.body).toMatchObject({ start_ms: 70_000 });
    expect(c.state.phase).toBe('ready');
  });

  it("uses Safari's own HLS", async () => {
    const f = routedFetch({ 'POST /api/v1/playback': () => json(201, hlsTicket) });
    const v = new FakeVideo();
    v.nativeHls = true;
    const loadHls = vi.fn(async () => FakeHls.asClass());
    const c = new PlaybackController(v.asVideo(), { item: 'x', startMs: 60_000, client: f.client, profile: 'safari', loadHls });
    await c.start();
    expect(loadHls).not.toHaveBeenCalled();
    expect(c.state.mode).toBe('native');
    expect(v.src).toBe(HLS_URL);
    v.fire('loadedmetadata');
    expect(v.currentTime).toBe(2);
  });

  it('asks once for the video converted when the browser refuses it before a frame', async () => {
    let n = 0;
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, { ...hlsTicket, id: 't' + ++n }),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const v = new FakeVideo();
    v.nativeHls = true;
    const c = new PlaybackController(v.asVideo(), { item: 'x', startMs: 60_000, client: f.client, profile: 'safari' });
    await c.start();
    v.readyState = 0;
    v.fire('error');
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    const posts = f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback');
    expect(posts[0]!.body).not.toHaveProperty('convert');
    expect(posts[1]!.body).toMatchObject({ convert: true, start_ms: 60000 });
    expect(c.state.phase).toBe('ready');

    v.readyState = 0;
    v.fire('error');
    expect(c.state.phase).toBe('error');
    expect(c.state.error).toBe('The video could not be played.');
  });
});

describe('PlaybackController, live', () => {
  const liveTicket = ticket({ method: 'remux', url: HLS_URL, duration_ms: 0, start_offset_ms: 0, live: true });

  it('plays from the live edge, never seeks, and reports and stops with no position', async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, liveTicket),
      'POST /api/v1/playback/t1/progress': () => noContent(),
      'POST /api/v1/playback/t1/seek': () => json(409, { error: { code: 'not_seekable', message: 'live' } }),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), {
      item: 'src:c1',
      startMs: 0,
      client: f.client,
      profile: 'chrome',
      loadHls: async () => FakeHls.asClass(),
    });
    await c.start();
    expect(c.live).toBe(true);
    const hls = FakeHls.instances[0]!;
    hls.emit(FakeHls.Events.MANIFEST_PARSED);
    expect(hls.startLoad).toHaveBeenCalledWith(-1);
    v.currentTime = 170;

    c.seekBy(-10_000);
    c.seekTo(5_000);
    await vi.advanceTimersByTimeAsync(1000);
    expect(c.state.phase).toBe('ready');
    expect(f.calls.some((x) => x.url.endsWith('/seek'))).toBe(false);

    await vi.advanceTimersByTimeAsync(10_000);
    const prog = f.calls.filter((x) => x.url.endsWith('/progress'));
    expect(prog.at(-1)!.body).toEqual({ position_ms: 0, paused: false });

    await c.stop();
    const del = f.calls.at(-1)!;
    expect(del.method).toBe('DELETE');
    expect(del.body).toBeUndefined();
  });

  it('a live stream that ends offers retry and records no position', async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, liveTicket),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const v = new FakeVideo();
    v.nativeHls = true;
    const c = new PlaybackController(v.asVideo(), { item: 'src:c1', startMs: 0, client: f.client, profile: 'safari' });
    await c.start();
    expect(c.state.mode).toBe('native');
    v.fire('loadedmetadata');
    expect(v.currentTime).toBe(0);
    v.fire('ended');
    await vi.advanceTimersByTimeAsync(0);
    expect(c.state.phase).toBe('error');
    expect(c.state.error).toBe('The live stream ended.');
    expect(f.calls.at(-1)).toMatchObject({ method: 'DELETE', body: undefined });
    // Native HLS stops fetching from the video's src.
    expect(v.src).toBe('');
    expect(v.load).toHaveBeenCalled();
  });

  it('stops hls.js loading and joins again at the live edge when the server lost the session', async () => {
    let n = 0;
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, { ...liveTicket, id: 't' + ++n }),
      'POST /api/v1/playback/t1/progress': () => json(410, { error: { code: 'ticket_gone', message: 'gone' } }),
      'POST /api/v1/playback/t2/progress': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), {
      item: 'src:c1',
      startMs: 0,
      client: f.client,
      profile: 'chrome',
      loadHls: async () => FakeHls.asClass(),
    });
    await c.start();
    const hls = FakeHls.instances[0]!;
    await vi.advanceTimersByTimeAsync(10_000);
    expect(hls.stopLoad).toHaveBeenCalled();
    expect(hls.destroy).toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(0);
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    expect(FakeHls.instances).toHaveLength(2);
    const posts = f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback');
    expect(posts[1]!.body).toMatchObject({ start_ms: 0 });
    await c.stop();
  });

  it("shows the server's reason when every tuner is busy, and tries again", async () => {
    let busy = true;
    const f = routedFetch({
      'POST /api/v1/playback': () =>
        busy ? json(503, { error: { code: 'busy', message: 'every tuner of this source is in use' } }) : json(201, liveTicket),
    });
    const c = new PlaybackController(new FakeVideo().asVideo(), {
      item: 'src:c1',
      startMs: 0,
      client: f.client,
      loadHls: async () => FakeHls.asClass(),
    });
    await c.start();
    expect(c.state.phase).toBe('error');
    expect(c.state.error).toBe('every tuner of this source is in use');
    busy = false;
    await c.retry();
    expect(c.state.phase).toBe('ready');
    expect(f.calls.filter((x) => x.method === 'POST').map((x) => (x.body as { start_ms: number }).start_ms)).toEqual([0, 0]);
  });
});

describe('PlaybackController, tracks', () => {
  const audio: AudioTrack[] = [
    { index: 1, label: 'English', codec: 'aac', channels: 2, default: true, selected: true },
    { index: 2, label: 'French', codec: 'ac3', channels: 6 },
  ];
  const sub = (over: Partial<SubtitleTrack> & { index: number }): SubtitleTrack => ({
    label: 'Subtitles',
    delivery: 'none',
    ...over,
  });
  const vtt = (id: string) => `/api/v1/playback/${id}/sub0.vtt?exp=9&sig=s`;

  beforeEach(() => {
    vi.stubGlobal('VTTCue', FakeVTTCue);
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  /** A server that answers each POST /playback with the next ticket. */
  function server(tickets: ReturnType<typeof ticket>[], subs: Record<string, string[]> = {}) {
    return routedFetch({
      'POST /api/v1/playback': () => json(201, tickets.shift()),
      'POST /api/v1/playback/*': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
      'GET /api/v1/playback/*': (c) => {
        const id = c.url.split('/')[4]!;
        const list = subs[id] ?? [];
        return new Response(list.length > 1 ? list.shift() : list[0] ?? 'WEBVTT\n\n', { status: 200 });
      },
    });
  }
  const posts = (f: ReturnType<typeof routedFetch>) => f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback');

  it('switches audio with a new ticket at the current position', async () => {
    const f = server([
      ticket({ tracks: { audio, subtitles: [] } }),
      ticket({ id: 't2', method: 'remux', url: HLS_URL, start_offset_ms: 40_000, tracks: { audio: [{ ...audio[0]!, selected: false }, { ...audio[1]!, selected: true }], subtitles: [] } }),
    ]);
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    c.setAudio(1); // already playing: nothing
    expect(posts(f)).toHaveLength(1);
    v.currentTime = 40;
    c.setAudio(2);
    await vi.advanceTimersByTimeAsync(0);
    expect(f.calls.find((x) => x.method === 'DELETE')).toMatchObject({ url: '/api/v1/playback/t1', body: { position_ms: 40000 } });
    expect(posts(f)[1]!.body).toEqual({ client: 'web', item: 'src:m1', start_ms: 40000, start_duration_ms: 600000, profile: 'chrome', audio: 2 });
    expect(c.state.ticket!.id).toBe('t2');
    expect(c.state.phase).toBe('ready');
    await c.stop();
  });

  it('asks for the chosen tracks from the start', async () => {
    const f = server([ticket()]);
    const c = new PlaybackController(new FakeVideo().asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome', audio: 2, subtitle: 3 });
    await c.start();
    expect(posts(f)[0]!.body).toEqual({ client: 'web', item: 'src:m1', start_ms: 0, profile: 'chrome', audio: 2, subtitle: 3 });
    expect(c.state.subtitle).toBe(3);
    await c.stop();
  });

  it('reads a downloaded subtitle file once, not again while it plays', async () => {
    const t = ticket({
      method: 'remux',
      url: HLS_URL,
      tracks: { audio, subtitles: [sub({ index: 7, label: 'English', language: 'eng', delivery: 'webvtt', external: true, url: vtt('t1'), selected: true })] },
    });
    const f = server([t], { t1: ['WEBVTT\n\n00:01.000 --> 00:02.000\nOne\n\n'] });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), {
      item: 'src:m1',
      startMs: 0,
      client: f.client,
      profile: 'chrome',
      loadHls: async () => FakeHls.asClass(),
      subtitleRefreshMs: 5000,
    });
    await c.start();
    c.setSubtitle(7);
    await vi.advanceTimersByTimeAsync(0);
    const gets = () => f.calls.filter((x) => x.method === 'GET').length;
    expect(gets()).toBe(1);
    expect(v.textTracks[0]!.cues.map((x) => x.text)).toEqual(['One']);
    await vi.advanceTimersByTimeAsync(30_000);
    expect(gets()).toBe(1);
    await c.stop();
  });

  it('shows WebVTT in place, and restarts for a direct or burned-in subtitle', async () => {
    const subtitles = [sub({ index: 3, label: 'English' }), sub({ index: 4, label: 'French', delivery: 'burn-in' })];
    const remux = ticket({
      id: 't2',
      method: 'remux',
      url: HLS_URL,
      start_offset_ms: 10_000,
      tracks: {
        audio,
        subtitles: [sub({ index: 3, label: 'English', language: 'eng', delivery: 'webvtt', url: vtt('t2'), selected: true }), subtitles[1]!],
      },
    });
    const burned = ticket({
      id: 't3',
      method: 'transcode',
      url: HLS_URL,
      tracks: { audio, subtitles: [sub({ index: 3, delivery: 'webvtt', url: vtt('t3') }), { ...subtitles[1]!, selected: true }] },
    });
    const plain = ticket({ id: 't4', tracks: { audio, subtitles } });
    const f = server([ticket({ tracks: { audio, subtitles } }), remux, burned, plain], {
      t2: ['WEBVTT\n\n00:01.000 --> 00:02.000\nOne\n\n', 'WEBVTT\n\n00:01.000 --> 00:02.000\nOne\n\n00:03.000 --> 00:04.000\nTwo\n\n'],
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), {
      item: 'src:m1',
      startMs: 0,
      client: f.client,
      profile: 'chrome',
      loadHls: async () => FakeHls.asClass(),
      subtitleRefreshMs: 5000,
    });
    await c.start();
    expect(v.addTextTrack).not.toHaveBeenCalled();

    // A direct play's text track: the server remuxes to serve it.
    v.currentTime = 10;
    c.setSubtitle(3);
    await vi.advanceTimersByTimeAsync(0);
    expect(posts(f)[1]!.body).toMatchObject({ start_ms: 10000, subtitle: 3 });
    expect(c.state.ticket!.id).toBe('t2');
    expect(v.addTextTrack).toHaveBeenCalledWith('subtitles', 'English', 'eng');
    const tt = v.textTracks[0]!;
    expect(tt.mode).toBe('showing');
    expect(tt.cues.map((x) => x.text)).toEqual(['One']);
    // Read again for what FFmpeg has written since, without repeats.
    await vi.advanceTimersByTimeAsync(5000);
    expect(tt.cues.map((x) => [x.startTime, x.text])).toEqual([
      [1, 'One'],
      [3, 'Two'],
    ]);

    // Off, and on again: in place.
    c.setSubtitle(null);
    expect(tt.mode).toBe('disabled');
    expect(tt.cues).toEqual([]);
    const reads = f.calls.filter((x) => x.method === 'GET').length;
    await vi.advanceTimersByTimeAsync(20_000);
    expect(f.calls.filter((x) => x.method === 'GET')).toHaveLength(reads);
    c.setSubtitle(3);
    await vi.advanceTimersByTimeAsync(0);
    expect(tt.mode).toBe('showing');
    expect(posts(f)).toHaveLength(2);

    // A picture-based track is burned in by a new ticket...
    c.setSubtitle(4);
    await vi.advanceTimersByTimeAsync(0);
    expect(posts(f)[2]!.body).toMatchObject({ subtitle: 4 });
    expect(c.state.ticket!.id).toBe('t3');
    expect(tt.mode).toBe('disabled');
    // ...and hiding it takes another, asking for none.
    c.setSubtitle(null);
    await vi.advanceTimersByTimeAsync(0);
    expect(posts(f)[3]!.body).not.toHaveProperty('subtitle');
    expect(c.state.ticket!.id).toBe('t4');
    await c.stop();
  });

  describe('on a channel', () => {
    const cc = (over: Partial<SubtitleTrack> = {}) => sub({ index: 0, label: 'Captions (CC1)', delivery: 'captions', ...over });
    const dvb = (over: Partial<SubtitleTrack> = {}) => sub({ index: 5, label: 'German', delivery: 'burn-in', ...over });
    const live = (over: Partial<ReturnType<typeof ticket>>) =>
      ticket({ method: 'remux', url: HLS_URL, duration_ms: 0, live: true, tracks: { audio, subtitles: [cc(), dvb()] }, ...over });

    it('switches audio with a new ticket at the live edge, once the old one has ended', async () => {
      let ended = false;
      let endedFirst = false;
      const tickets = [live({}), live({ id: 't2', tracks: { audio: [{ ...audio[0]!, selected: false }, { ...audio[1]!, selected: true }], subtitles: [] } })];
      const f = routedFetch({
        'POST /api/v1/playback': () => {
          if (tickets.length === 1) endedFirst = ended;
          return json(201, tickets.shift());
        },
        'POST /api/v1/playback/*': () => noContent(),
        'DELETE /api/v1/playback/*': () => {
          ended = true;
          return noContent();
        },
      });
      const v = new FakeVideo();
      const c = new PlaybackController(v.asVideo(), { item: 'src:c1', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
      await c.start();
      v.currentTime = 170;
      c.setAudio(2);
      await vi.advanceTimersByTimeAsync(0);
      expect(f.calls.find((x) => x.method === 'DELETE')).toMatchObject({ url: '/api/v1/playback/t1', body: undefined });
      expect(endedFirst).toBe(true);
      expect(posts(f)[1]!.body).toEqual({ client: 'web', item: 'src:c1', start_ms: 0, profile: 'chrome', audio: 2 });
      expect(c.state.ticket!.id).toBe('t2');
      const hls = FakeHls.instances.at(-1)!;
      hls.emit(FakeHls.Events.MANIFEST_PARSED);
      expect(hls.startLoad).toHaveBeenCalledWith(-1);
      await c.stop();
    });

    it("shows closed captions in place, on the player's own captions track, and burns in a picture-based subtitle", async () => {
      const f = server([live({}), live({ id: 't2', tracks: { audio, subtitles: [cc(), dvb({ selected: true })] } })]);
      const v = new FakeVideo();
      const c = new PlaybackController(v.asVideo(), { item: 'src:c1', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
      await c.start();
      // hls.js makes its captions track (hidden) when it meets CEA-608: off until chosen.
      const captions = v.addOwnTrack('captions', 'Captions (CC1)');
      expect(captions.mode).toBe('disabled');
      c.setSubtitle(0);
      expect(captions.mode).toBe('showing');
      expect(posts(f)).toHaveLength(1);
      expect(v.addTextTrack).not.toHaveBeenCalled();
      // A second captions track (the browser's own) stays off.
      const other = v.addOwnTrack('captions', 'CC1', 'showing');
      expect(other.mode).toBe('disabled');
      expect(captions.mode).toBe('showing');
      c.setSubtitle(null);
      expect(captions.mode).toBe('disabled');

      c.setSubtitle(5);
      await vi.advanceTimersByTimeAsync(0);
      expect(posts(f)[1]!.body).toEqual({ client: 'web', item: 'src:c1', start_ms: 0, profile: 'chrome', subtitle: 5 });
      expect(c.state.ticket!.id).toBe('t2');
      await c.stop();
    });

    it('turns captions on when the player makes its track after they were chosen', async () => {
      const f = server([live({ tracks: { audio, subtitles: [cc({ selected: true })] } })]);
      const v = new FakeVideo();
      const c = new PlaybackController(v.asVideo(), { item: 'src:c1', startMs: 0, client: f.client, profile: 'chrome', subtitle: 0, loadHls: async () => FakeHls.asClass() });
      await c.start();
      expect(posts(f)[0]!.body).toMatchObject({ subtitle: 0 });
      const captions = v.addOwnTrack('captions', 'Captions (CC1)');
      expect(captions.mode).toBe('showing');
      // hls.js or the browser turning it off is undone while captions are chosen.
      captions.mode = 'hidden';
      v.textTracks.dispatchEvent(new Event('change'));
      expect(captions.mode).toBe('showing');
      await c.stop();
    });
  });
});

describe('PlaybackController, versions', () => {
  const versions = (sel: string): MediaVersion[] =>
    ['v0', 'v8'].map((id) => ({ id, label: id === 'v0' ? '2160p HEVC · TrueHD 7.1 · 31 Mbps' : '1080p H.264 · DD+ 5.1 · 10 Mbps', selected: id === sel }));
  const audio: AudioTrack[] = [
    { index: 1, label: 'English', language: 'eng', codec: 'eac3', channels: 6, default: true, selected: true },
    { index: 2, label: 'French', language: 'fre', codec: 'eac3', channels: 6 },
  ];
  const subs: SubtitleTrack[] = [{ index: 3, label: 'Spanish', language: 'spa', delivery: 'none' }];

  function server(tickets: ReturnType<typeof ticket>[]) {
    return routedFetch({
      'POST /api/v1/playback': () => json(201, tickets.shift()),
      'POST /api/v1/playback/*': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
      'GET /api/v1/playback/*': () => new Response('WEBVTT\n\n', { status: 200 }),
    });
  }
  const posts = (f: ReturnType<typeof routedFetch>) => f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback');

  it('names the version playing with the track indexes it asks for', async () => {
    const f = server([
      ticket({ versions: versions('v8'), tracks: { audio, subtitles: subs } }),
      ticket({ id: 't2', versions: versions('v8'), tracks: { audio: [{ ...audio[0]!, selected: false }, { ...audio[1]!, selected: true }], subtitles: subs } }),
    ]);
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    expect(posts(f)[0]!.body).toEqual({ client: 'web', item: 'src:m1', start_ms: 0, profile: 'chrome' });

    // Another audio track: the indexes are the version's, so it is named,
    // as the server's choice.
    v.currentTime = 30;
    c.setAudio(2);
    await vi.advanceTimersByTimeAsync(0);
    expect(posts(f)[1]!.body).toEqual({
      client: 'web',
      item: 'src:m1', start_ms: 30000, start_duration_ms: 600000, profile: 'chrome', audio: 2, version: 'v8', version_auto: true, audio_language: 'fre',
    });
    expect(c.choice()).toEqual({ audio: 2, subtitle: null, version: 'v8', audioLanguage: 'fre' });

    // The version playing: nothing.
    c.setVersion('v8');
    await vi.advanceTimersByTimeAsync(0);
    expect(posts(f)).toHaveLength(2);
    await c.stop();
  });

  it("asks by the account's language lists until the viewer picks a track", async () => {
    const f = server([
      ticket({ versions: versions('v8'), tracks: { audio, subtitles: subs } }),
      ticket({ id: 't2', versions: versions('v8'), tracks: { audio: [{ ...audio[0]!, selected: false }, { ...audio[1]!, selected: true }], subtitles: subs } }),
    ]);
    const v = new FakeVideo();
    const languagePrefs = { audio_languages: ['jpn', 'eng'], subtitle_languages: ['spa'], subtitles: 'auto' as const };
    const c = new PlaybackController(v.asVideo(), {
      item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass(), languagePrefs,
    });
    await c.start();
    expect(posts(f)[0]!.body).toEqual({ client: 'web', item: 'src:m1', start_ms: 0, profile: 'chrome', ...languagePrefs });
    // The viewer's pick goes on as its track and language, not the lists.
    v.currentTime = 30;
    c.setAudio(2);
    await vi.advanceTimersByTimeAsync(0);
    expect(posts(f)[1]!.body).toEqual({
      client: 'web',
      item: 'src:m1', start_ms: 30000, start_duration_ms: 600000, profile: 'chrome', audio: 2, version: 'v8', version_auto: true, audio_language: 'fre',
    });
    await c.stop();
  });

  it('switches version at the current position', async () => {
    const f = server([
      ticket({ versions: versions('v8'), tracks: { audio, subtitles: subs } }),
      ticket({
        id: 't2',
        method: 'transcode',
        url: HLS_URL,
        versions: versions('v0'),
        tracks: {
          audio: [{ index: 1, label: 'French', language: 'fre', codec: 'truehd', channels: 8, selected: true }],
          subtitles: [{ index: 5, label: 'Spanish', language: 'spa', delivery: 'webvtt', url: '/api/v1/playback/t2/sub0.vtt?exp=9&sig=s', selected: true }],
        },
      }),
    ]);
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), {
      item: 'src:m1',
      startMs: 0,
      client: f.client,
      profile: 'chrome',
      loadHls: async () => FakeHls.asClass(),
      audio: 2,
      audioLanguage: 'fre',
      subtitle: 3,
      subtitleLanguage: 'spa',
      version: 'v8',
      versionPicked: true,
    });
    await c.start();
    expect(posts(f)[0]!.body).toEqual({
      client: 'web',
      item: 'src:m1', start_ms: 0, profile: 'chrome', audio: 2, subtitle: 3, version: 'v8', audio_language: 'fre', subtitle_language: 'spa',
    });
    v.currentTime = 50;
    c.setVersion('v0');
    await vi.advanceTimersByTimeAsync(0);
    expect(f.calls.find((x) => x.method === 'DELETE')).toMatchObject({ url: '/api/v1/playback/t1', body: { position_ms: 50000 } });
    expect(posts(f)[1]!.body).toEqual({
      client: 'web',
      item: 'src:m1', start_ms: 50000, start_duration_ms: 600000, profile: 'chrome', version: 'v0', audio_language: 'eng', subtitle_language: 'spa',
    });
    expect(c.state.ticket!.id).toBe('t2');
    // The subtitle the server chose by language is the one shown.
    expect(c.state.subtitle).toBe(5);
    expect(c.choice()).toEqual({ audio: 1, subtitle: 5, version: 'v0', versionPicked: true, audioLanguage: 'eng', subtitleLanguage: 'spa' });
    await c.stop();
  });

  it("carries a position to another copy with its copy's length, and starts where the server scaled it to", async () => {
    // v0 is 580 seconds long, v8 600: the server scales 50s in v8 to 48.333s in v0.
    const f = server([
      ticket({ versions: versions('v8'), tracks: { audio, subtitles: subs } }),
      ticket({ id: 't2', versions: versions('v0'), duration_ms: 580_000, start_ms: 48_333, tracks: { audio, subtitles: subs } }),
      ticket({ id: 't3', versions: versions('v8'), start_ms: 30_000, tracks: { audio, subtitles: subs } }),
    ]);
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    expect(posts(f)[0]!.body).not.toHaveProperty('start_duration_ms');
    v.currentTime = 50;
    c.setVersion('v0');
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    expect(posts(f)[1]!.body).toMatchObject({ start_ms: 50000, start_duration_ms: 600000, version: 'v0' });
    // The direct play seeks to the ticket's start, not the request's.
    expect(c.positionMs()).toBe(48_333);
    v.fire('loadedmetadata');
    v.currentTime = 29;
    c.setVersion('v8');
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t3'));
    expect(posts(f)[2]!.body).toMatchObject({ start_ms: 29000, start_duration_ms: 580000, version: 'v8' });
    expect(c.positionMs()).toBe(30_000);
    await c.stop();
  });

  it("drops the version Reeltinee chose when low data mode changes, but keeps the viewer's pick", async () => {
    const f = server([
      ticket({ versions: versions('v8'), tracks: { audio, subtitles: subs } }),
      ticket({ id: 't2', versions: versions('v0'), tracks: { audio, subtitles: subs } }),
      ticket({ id: 't3', versions: versions('v0'), tracks: { audio, subtitles: subs } }),
      ticket({ id: 't4', versions: versions('v8'), tracks: { audio, subtitles: subs } }),
      ticket({ id: 't5', versions: versions('v8'), tracks: { audio, subtitles: subs } }),
    ]);
    let lowData = false;
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), {
      item: 'src:ld', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass(), lowData: () => lowData,
    });
    await c.start();
    // Low data on mid-play: the next ticket (an audio switch here) names
    // neither the version the server chose nor that copy's audio index,
    // only the language, so the server chooses again.
    lowData = true;
    v.currentTime = 30;
    c.setAudio(2);
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    expect(posts(f)[1]!.body).toMatchObject({ low_data: true, audio_language: 'fre' });
    for (const key of ['version', 'version_auto', 'audio']) expect(posts(f)[1]!.body).not.toHaveProperty(key);
    // The same mode again: the version the server chose is named, as before.
    c.setAudio(2);
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t3'));
    expect(posts(f)[2]!.body).toMatchObject({ low_data: true, version: 'v0', version_auto: true, audio: 2 });

    // The viewer's pick stays when the mode changes back.
    c.setVersion('v8');
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t4'));
    lowData = false;
    c.setAudio(2);
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t5'));
    expect(posts(f)[4]!.body).toMatchObject({ version: 'v8', audio: 2 });
    expect(posts(f)[4]!.body).not.toHaveProperty('low_data');
    expect(posts(f)[4]!.body).not.toHaveProperty('version_auto');
    await c.stop();
  });

  const hls = (id: string, sel: string) =>
    ticket({ id, method: 'remux', url: HLS_URL, versions: versions(sel), tracks: { audio, subtitles: subs } });
  const safari = (f: ReturnType<typeof routedFetch>, item: string, over: object = {}) => {
    const v = new FakeVideo();
    v.nativeHls = true;
    const c = new PlaybackController(v.asVideo(), { item, startMs: 60_000, client: f.client, profile: 'safari', ...over });
    return { v, c };
  };
  /** The browser refuses the ticket playing; the next is next, asked after waitMs (a retry's backoff). */
  const refuse = async (v: FakeVideo, c: PlaybackController, next: string, waitMs = 0) => {
    v.readyState = 0;
    v.fire('error');
    if (waitMs) await vi.advanceTimersByTimeAsync(waitMs);
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe(next));
  };

  it('moves to another version when the browser refuses the one the server chose, then a conversion, then the error', async () => {
    // The server's answers: v0, then v8 without v0, then (nothing left
    // that plays as it is) v0 converted.
    const converted = { ...hls('t3', 'v0'), method: 'transcode' as const };
    const f = server([hls('t1', 'v0'), hls('t2', 'v8'), converted, { ...converted, id: 't4' }]);
    const { v, c } = safari(f, 'src:refused');
    await c.start();
    expect(posts(f)[0]!.body).toEqual({ client: 'web', item: 'src:refused', start_ms: 60000, profile: 'safari' });

    await refuse(v, c, 't2');
    expect(c.state.notice).toBe(VERSION_FALLBACK);
    // No version, so no stream indexes: the audio goes on as its language.
    expect(posts(f)[1]!.body).toEqual({
      client: 'web',
      item: 'src:refused', start_ms: 60000, start_duration_ms: 600000, profile: 'safari', exclude_versions: ['v0'], audio_language: 'eng',
    });

    // The second retry waits a little.
    await refuse(v, c, 't3', RETRY_BACKOFF_MS);
    expect(posts(f)[2]!.body).toEqual({
      client: 'web',
      item: 'src:refused', start_ms: 60000, start_duration_ms: 600000, profile: 'safari', exclude_versions: ['v0', 'v8'], audio_language: 'eng',
    });
    // A version it refused came back: the server converted it.
    expect(c.state.notice).toBe(CONVERT_FALLBACK);
    expect(c.state.phase).toBe('ready');
    // The version stays the server's choice, and later tickets keep converting it.
    expect(c.choice()).toEqual({ audio: 1, subtitle: null, version: 'v0', audioLanguage: 'eng' });
    c.setAudio(2);
    await vi.waitFor(() => expect(posts(f)).toHaveLength(4));
    expect(posts(f)[3]!.body).toMatchObject({ version: 'v0', version_auto: true, convert: true, audio: 2 });
    expect(posts(f)[3]!.body).not.toHaveProperty('exclude_versions');
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t4'));
    await c.stop();
  });

  it('gives up when the conversion is refused too, and remembers what the device refused for the item', async () => {
    const f = server([hls('t1', 'v0'), { ...hls('t2', 'v0'), method: 'transcode' }, hls('t3', 'v8')]);
    const { v, c } = safari(f, 'src:refused');
    await c.start();
    // The page's earlier play of the item refused both.
    expect(posts(f)[0]!.body).toMatchObject({ exclude_versions: ['v0', 'v8'] });
    expect(c.state.notice).toBe(CONVERT_FALLBACK);
    v.readyState = 0;
    v.fire('error');
    expect(c.state.phase).toBe('error');
    expect(c.state.error).toBe('The video could not be played.');
    expect(posts(f)).toHaveLength(1);
  });

  it('converts a version the viewer picked rather than swap it', async () => {
    const f = server([hls('t1', 'v8'), hls('t2', 'v0'), { ...hls('t3', 'v0'), method: 'transcode' }]);
    const { v, c } = safari(f, 'src:picked');
    await c.start();
    v.fire('loadedmetadata');
    c.setVersion('v0');
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    expect(posts(f)[1]!.body).toMatchObject({ version: 'v0' });
    expect(posts(f)[1]!.body).not.toHaveProperty('version_auto');

    await refuse(v, c, 't3');
    expect(c.state.notice).toBe(CONVERT_FALLBACK);
    expect(posts(f)[2]!.body).toMatchObject({ version: 'v0', convert: true });
    expect(posts(f)[2]!.body).not.toHaveProperty('exclude_versions');
    expect(posts(f)[2]!.body).not.toHaveProperty('version_auto');

    v.readyState = 0;
    v.fire('error');
    expect(c.state.phase).toBe('error');
    expect(posts(f)).toHaveLength(3);
  });

  it('does the same for a picked version the page remembered, and for hls.js', async () => {
    const f = server([hls('t1', 'v0'), { ...hls('t2', 'v0'), method: 'transcode' }]);
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), {
      item: 'src:kept', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass(), version: 'v0', versionPicked: true,
    });
    await c.start();
    v.readyState = 0;
    FakeHls.instances[0]!.emit(FakeHls.Events.ERROR, { fatal: true, type: 'mediaError', details: 'bufferAddCodecError' });
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    expect(posts(f)[1]!.body).toMatchObject({ version: 'v0', convert: true });
    FakeHls.instances[1]!.emit(FakeHls.Events.ERROR, { fatal: true, type: 'mediaError', details: 'bufferAddCodecError' });
    expect(c.state.phase).toBe('error');
    expect(c.state.error).toBe('The video could not be played (bufferAddCodecError).');
  });
});

describe('PlaybackController, device profile', () => {
  const measuredProfile: DeviceProfile = {
    name: 'safari (measured)',
    containers: ['mp4', 'mov', 'hls'],
    video: [{ codec: 'h264', max_level: 52 }],
    audio: [{ codec: 'aac', max_channels: 6 }],
    hls: true,
    fmp4: true,
  };

  it('sends the measured profile, unless one is given', async () => {
    const f = routedFetch({ 'POST /api/v1/playback': () => json(201, ticket()), 'DELETE /api/v1/playback/*': () => noContent() });
    const measure = vi.fn(async () => measuredProfile);
    const c = new PlaybackController(new FakeVideo().asVideo(), { item: 'x', startMs: 0, client: f.client, measure });
    await c.start();
    expect(f.calls[0]!.body).toEqual({ client: 'web', item: 'x', start_ms: 0, profile: measuredProfile });
    await c.stop();

    const given = new PlaybackController(new FakeVideo().asVideo(), { item: 'x', startMs: 0, client: f.client, measure, profile: 'chrome' });
    await given.start();
    expect(f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback')[1]!.body).toMatchObject({ profile: 'chrome' });
    expect(measure).toHaveBeenCalledTimes(1);
  });

  it('measures the profile while the new player loads, not after it', async () => {
    const f = routedFetch({ 'POST /api/v1/playback': () => json(201, ticket()), 'DELETE /api/v1/playback/*': () => noContent() });
    let loaded!: (e: null) => void;
    const measure = vi.fn(async () => measuredProfile);
    const c = new PlaybackController(new FakeVideo().asVideo(), {
      item: 'x', startMs: 0, client: f.client, measure,
      newPlayer: { wanted: true, surface: () => document.createElement('div'), load: () => new Promise<null>((r) => (loaded = r)) },
    });
    const started = c.start();
    await Promise.resolve();
    // Asked before the engine has answered.
    expect(measure).toHaveBeenCalledTimes(1);
    loaded(null);
    await started;
    expect(f.calls[0]!.body).toMatchObject({ profile: measuredProfile });
    await c.stop();
  });

  it("sends the built-in profile's name when measuring fails or there is nothing to measure with", async () => {
    const f = routedFetch({ 'POST /api/v1/playback': () => json(201, ticket()) });
    const failing = new PlaybackController(new FakeVideo().asVideo(), {
      item: 'x', startMs: 0, client: f.client, measure: () => Promise.reject(new Error('no')),
    });
    await failing.start();
    // This test page has none of the browser's media questions.
    const bare = new PlaybackController(new FakeVideo().asVideo(), { item: 'x', startMs: 0, client: f.client });
    await bare.start();
    expect(f.calls.map((x) => (x.body as { profile: unknown }).profile)).toEqual(['default', 'default']);
  });
});

describe('PlaybackController, stalls', () => {
  async function playing() {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket()),
      'POST /api/v1/playback/*': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome' });
    await c.start();
    v.fire('loadedmetadata');
    v.fire('playing');
    // Past the start, which fills the buffer anyway.
    vi.advanceTimersByTime(STALL_GRACE_MS);
    return { c, v, f };
  }
  /** A wait for data of ms, then playing again. */
  function stall(v: FakeVideo, ms: number) {
    v.fire('waiting');
    vi.advanceTimersByTime(ms);
    v.fire('playing');
    vi.advanceTimersByTime(20_000);
  }

  it('says so after three stalls of over a second within two minutes', async () => {
    const { c, v } = await playing();
    stall(v, 1500);
    stall(v, 1500);
    // A short wait is not a stall.
    stall(v, 500);
    expect(c.state.stalling).toBe(false);
    stall(v, 1500);
    expect(c.state.stalling).toBe(true);

    // Keep watching: not again for this play, however it stalls.
    c.dismissStalls();
    expect(c.state.stalling).toBe(false);
    for (let i = 0; i < 4; i++) stall(v, 2000);
    expect(c.state.stalling).toBe(false);
    await c.stop();
  });

  it('forgets stalls older than two minutes', async () => {
    const { c, v } = await playing();
    stall(v, 1500);
    stall(v, 1500);
    vi.advanceTimersByTime(120_000);
    stall(v, 1500);
    expect(c.state.stalling).toBe(false);
    await c.stop();
  });

  it('does not count the first seconds, a seek, or a paused video', async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket()),
      'POST /api/v1/playback/*': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome' });
    await c.start();
    v.fire('loadedmetadata');
    v.fire('playing');
    // The start: three long waits, none counted.
    for (let i = 0; i < 3; i++) {
      v.fire('waiting');
      vi.advanceTimersByTime(2000);
      v.fire('playing');
    }
    expect(c.state.stalling).toBe(false);
    vi.advanceTimersByTime(STALL_GRACE_MS);

    // After a seek, each time.
    for (let i = 0; i < 3; i++) {
      c.seekBy(10_000);
      v.fire('waiting');
      vi.advanceTimersByTime(3000);
      v.fire('playing');
      vi.advanceTimersByTime(10_000);
    }
    expect(c.state.stalling).toBe(false);

    // Paused part way through a wait.
    for (let i = 0; i < 3; i++) {
      v.fire('waiting');
      vi.advanceTimersByTime(500);
      v.pause();
      vi.advanceTimersByTime(2000);
      void v.play();
      v.fire('playing');
      vi.advanceTimersByTime(10_000);
    }
    expect(c.state.stalling).toBe(false);
    await c.stop();
  });

  it('starts again for another ticket', async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket()),
      'POST /api/v1/playback/*': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome' });
    await c.start();
    v.fire('playing');
    vi.advanceTimersByTime(STALL_GRACE_MS);
    for (let i = 0; i < 3; i++) stall(v, 1500);
    expect(c.state.stalling).toBe(true);
    await c.start(60_000);
    expect(c.state.stalling).toBe(false);
    await c.stop();
  });
});

describe('fallback reports', () => {
  it('codes the new player\'s reasons', () => {
    expect(fallbackCode(null, true)).toBe('unsupported');
    expect(fallbackCode('it kept loading', false)).toBe('kept_loading');
    expect(fallbackCode('it stopped playing', false)).toBe('stopped_playing');
    expect(fallbackCode("it didn't start in time (opened, status loading)", true)).toBe('start_timeout');
    expect(fallbackCode('the picture stayed solid green (an empty decode)', true)).toBe('picture');
    expect(fallbackCode('TypeError: Load failed', true)).toBe('start_failed');
    expect(fallbackCode('decoder error', false)).toBe('failed');
  });

  it('sends a detail without URLs, on one line, short', () => {
    expect(fallbackDetail('Load failed \u2190 https://k.example/api/v1/playback/t1/file?exp=1&sig=SECRET\nagain'))
      .toBe('Load failed \u2190 [url] again');
    expect(fallbackDetail('x'.repeat(1000))).toHaveLength(301);
  });
});

describe('PlaybackController, streamed copies', () => {
  const S1 = 'streamed:aio:imdb-tt3659388:2.1a2b3c4d';
  const S2 = 'streamed:aio:imdb-tt3659388:3.5e6f7a8b';
  const audio: AudioTrack[] = [{ index: 1, label: 'English', language: 'eng', codec: 'aac', channels: 2, default: true, selected: true }];
  const versions = (sel: string): MediaVersion[] => [
    { id: 'only', label: '2160p HEVC HDR10 · TrueHD 7.1', selected: sel === 'only' },
    { id: S1, label: 'Streamed · 1080p H.264', streamed: true, selected: sel === S1 },
    { id: S2, label: 'Streamed · 720p H.264', streamed: true, selected: sel === S2 },
  ];
  const hls = (id: string, sel: string, over: object = {}) =>
    ticket({ id, method: 'remux', url: `/api/v1/playback/${id}/master.m3u8?exp=9&sig=s`, versions: versions(sel), tracks: { audio, subtitles: [] }, ...over });
  function server(tickets: ReturnType<typeof ticket>[]) {
    let n = 0;
    return routedFetch({
      'POST /api/v1/playback': () => {
        const t = tickets.shift();
        // Past the list: a fresh copy of the last, under a new ID.
        return json(201, t ?? { ...hls('x' + ++n, S1), streamed: true, method: 'transcode' });
      },
      'POST /api/v1/playback/*': () => noContent(),
      'POST /api/v1/player-reports': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
  }
  const posts = (f: ReturnType<typeof routedFetch>) => f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback');
  const safari = (f: ReturnType<typeof routedFetch>, item: string) => {
    const v = new FakeVideo();
    v.nativeHls = true;
    const c = new PlaybackController(v.asVideo(), { item, startMs: 60_000, client: f.client, profile: 'safari' });
    return { v, c };
  };
  const refuse = async (v: FakeVideo, c: PlaybackController, next: string, waitMs = 0) => {
    v.readyState = 0;
    v.fire('error');
    if (waitMs) await vi.advanceTimersByTimeAsync(waitMs);
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe(next));
  };

  it('plays the first streamed copy when the owned copy fails after its tries, labeled, with its own tries, then the error', async () => {
    const f = server([
      hls('t1', 'only'),
      hls('t2', 'only', { method: 'transcode' }),
      hls('t3', S1, { streamed: true }),
      hls('t4', S1, { streamed: true, method: 'transcode' }),
    ]);
    const { v, c } = safari(f, 'src:owned-fails');
    await c.start();
    // The owned copy: refused as it is, then converted and refused again.
    await refuse(v, c, 't2');
    expect(posts(f)[1]!.body).toMatchObject({ exclude_versions: ['only'] });
    expect(c.state.notice).toBe(CONVERT_FALLBACK);
    await refuse(v, c, 't3', RETRY_BACKOFF_MS);
    // No error: the first streamed copy, asked for by name as the fallback, from where it was.
    expect(c.state.phase).toBe('ready');
    expect(c.state.error).toBe('');
    expect(c.state.notice).toBe(STREAMED_FALLBACK);
    expect(c.state.ticket!.streamed).toBe(true);
    expect(posts(f)[2]!.body).toEqual({
      client: 'web',
      item: 'src:owned-fails', start_ms: 60000, start_duration_ms: 600000, profile: 'safari', version: S1, version_auto: true, streamed_fallback: true, audio_language: 'eng',
    });
    // The fallback's version is not kept as the item's choice.
    expect(c.choice()).not.toHaveProperty('version');
    // A track switch keeps the streamed copy.
    c.setAudio(1);
    expect(posts(f)).toHaveLength(3);

    // The streamed copy refused: converted, never swapped for the owned one.
    await refuse(v, c, 't4');
    expect(posts(f)[3]!.body).toMatchObject({ version: S1, convert: true, streamed_fallback: true });
    expect(posts(f)[3]!.body).not.toHaveProperty('exclude_versions');
    // Refused converted too: now the error.
    v.readyState = 0;
    v.fire('error');
    expect(c.state.phase).toBe('error');
    expect(c.state.error).toBe('The video could not be played.');
    expect(posts(f)).toHaveLength(4);
    await c.stop();
  });

  it(`gives the streamed copy its own tickets (${STREAMED_RETRIES.perPath} of one kind), apart from the owned copy's, then gives up`, async () => {
    const f = server([hls('t1', 'only')]);
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:budget', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    // The owned copy's playlist fails to load: the streamed copy instead.
    FakeHls.instances[0]!.emit(FakeHls.Events.ERROR, { fatal: true, type: 'networkError', details: 'manifestLoadError' });
    await vi.waitFor(() => expect(c.state.ticket?.streamed).toBe(true));
    expect(posts(f)[1]!.body).toMatchObject({ version: S1, streamed_fallback: true });
    // The streamed copy keeps failing; the viewer keeps pressing Try again.
    for (let i = 0; i < 20; i++) {
      if (c.state.phase === 'ready') FakeHls.instances.at(-1)!.emit(FakeHls.Events.ERROR, { fatal: true, type: 'networkError', details: 'manifestLoadError' });
      if (c.state.phase === 'error' && c.state.retryable) void c.retry();
      await vi.advanceTimersByTimeAsync(5000);
    }
    expect(c.state.error).toBe(GAVE_UP);
    expect(c.state.retryable).toBe(false);
    // The owned ticket, then the streamed copy's own budget: every ticket
    // here is of one kind, so its per-kind cap ends it.
    expect(posts(f)).toHaveLength(1 + STREAMED_RETRIES.perPath);
    expect(posts(f).slice(1).every((p) => (p.body as { version?: string }).version === S1)).toBe(true);
    await c.stop();
  });

  it('shows the error, without a fallback, when the server is busy', async () => {
    const f = server([hls('t1', 'only')]);
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:busy', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    FakeHls.instances[0]!.emit(FakeHls.Events.ERROR, { fatal: true, type: 'networkError', details: 'manifestLoadError', response: { code: 503 } });
    expect(c.state.phase).toBe('error');
    expect(posts(f)).toHaveLength(1);
    await c.stop();
  });

  it('labels a ticket the server fell back on, and counts it as the fallback', async () => {
    const f = server([hls('t1', S1, { streamed: true })]);
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:server-fell-back', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    expect(c.state.notice).toBe(STREAMED_FALLBACK);
    expect(c.choice()).not.toHaveProperty('version');
    // Its failure is the error: there is nothing further to fall back on.
    FakeHls.instances[0]!.emit(FakeHls.Events.ERROR, { fatal: true, type: 'networkError', details: 'manifestLoadError' });
    expect(c.state.phase).toBe('error');
    expect(posts(f)).toHaveLength(1);
    await c.stop();
  });

  it("plays a streamed copy the viewer picks as theirs, and never falls back on one when there's none", async () => {
    const f = server([hls('t1', 'only'), hls('t2', S2, { streamed: true }), ticket({ id: 't3', method: 'remux', url: HLS_URL })]);
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:pick', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    c.setVersion(S2);
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    expect(posts(f)[1]!.body).toMatchObject({ version: S2 });
    expect(posts(f)[1]!.body).not.toHaveProperty('streamed_fallback');
    expect(posts(f)[1]!.body).not.toHaveProperty('version_auto');
    expect(c.choice()).toMatchObject({ version: S2, versionPicked: true });
    expect(c.state.notice).toBe('');
    await c.stop();

    // An item with no streamed copy: the error, as before.
    const g = server([ticket({ id: 'u1', method: 'remux', url: HLS_URL })]);
    const d = new PlaybackController(new FakeVideo().asVideo(), { item: 'src:none', startMs: 0, client: g.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await d.start();
    FakeHls.instances.at(-1)!.emit(FakeHls.Events.ERROR, { fatal: true, type: 'networkError', details: 'manifestLoadError' });
    expect(d.state.phase).toBe('error');
    expect(posts(g)).toHaveLength(1);
    await d.stop();
  });
});

describe('PlaybackController, preferred streamed copies', () => {
  const S1 = 'streamed:aio:imdb-tt3659388:2.1a2b3c4d';
  const S2 = 'streamed:aio:imdb-tt3659388:3.5e6f7a8b';
  const audio: AudioTrack[] = [{ index: 1, label: 'English', language: 'eng', codec: 'aac', channels: 2, default: true, selected: true }];
  const versions = (sel: string): MediaVersion[] => [
    { id: 'own', label: '2160p HEVC HDR10 · TrueHD 7.1', selected: sel === 'own' },
    { id: S1, label: 'Streamed · 2160p HEVC', streamed: true, selected: sel === S1 },
    { id: S2, label: 'Streamed · 1080p H.264', streamed: true, selected: sel === S2 },
  ];
  const hls = (id: string, sel: string, over: object = {}) =>
    ticket({ id, method: 'remux', url: `/api/v1/playback/${id}/master.m3u8?exp=9&sig=s`, versions: versions(sel), tracks: { audio, subtitles: [] }, ...over });
  function server(tickets: ReturnType<typeof ticket>[]) {
    return routedFetch({
      'POST /api/v1/playback': () => json(201, tickets.shift() ?? hls('x', 'own', { method: 'transcode' })),
      'POST /api/v1/playback/*': () => noContent(),
      'POST /api/v1/player-reports': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
  }
  const posts = (f: ReturnType<typeof routedFetch>) => f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback');
  const chrome = (f: ReturnType<typeof routedFetch>, item: string) =>
    new PlaybackController(new FakeVideo().asVideo(), { item, startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
  const fatal = () => FakeHls.instances.at(-1)!.emit(FakeHls.Events.ERROR, { fatal: true, type: 'networkError', details: 'manifestLoadError' });

  it('plays a preferred streamed copy without a notice, and asks for the owned copy when it fails here', async () => {
    const f = server([hls('t1', S1, { streamed: true, streamed_preferred: true }), hls('t2', 'own', { method: 'transcode' })]);
    const c = chrome(f, 'src:preferred');
    await c.start();
    // No fallback: nothing to say, and not kept as the item's choice.
    expect(c.state.notice).toBe('');
    expect(c.state.ticket!.streamed).toBe(true);
    expect(c.choice()).not.toHaveProperty('version');
    fatal();
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    expect(c.state.phase).toBe('ready');
    expect(c.state.notice).toBe(OWNED_FALLBACK);
    const body = posts(f)[1]!.body as Record<string, unknown>;
    expect(body).toMatchObject({ owned: true, audio_language: 'eng' });
    expect(body).not.toHaveProperty('version');
    expect(body).not.toHaveProperty('streamed_fallback');
    // The first ticket was ended.
    expect(f.calls.some((x) => x.method === 'DELETE' && x.url.includes('/t1'))).toBe(true);
    await c.stop();
  });

  it('asks for the owned copy when the browser refuses a preferred streamed copy before a frame', async () => {
    const f = server([hls('t1', S1, { streamed: true, streamed_preferred: true }), hls('t2', 'own', { method: 'transcode' })]);
    const v = new FakeVideo();
    v.nativeHls = true;
    const c = new PlaybackController(v.asVideo(), { item: 'src:preferred-refused', startMs: 0, client: f.client, profile: 'safari' });
    await c.start();
    v.readyState = 0;
    v.fire('error');
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    expect(posts(f)[1]!.body).toMatchObject({ owned: true });
    expect(posts(f)[1]!.body).not.toHaveProperty('convert');
    expect(c.state.notice).toBe(OWNED_FALLBACK);
    await c.stop();
  });

  it('then falls back on another streamed copy, never the one that failed, when the owned copy fails too', async () => {
    const f = server([
      hls('t1', S1, { streamed: true, streamed_preferred: true }),
      hls('t2', 'own', { method: 'transcode' }),
      hls('t3', S2, { streamed: true }),
    ]);
    const c = chrome(f, 'src:preferred-both');
    await c.start();
    fatal();
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    fatal();
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t3'));
    expect(posts(f)[2]!.body).toMatchObject({ version: S2, streamed_fallback: true });
    expect(c.state.notice).toBe(STREAMED_FALLBACK);
    await c.stop();
  });

  it('keeps reconnecting when the preferred copy no longer opens after a restart, then lets the server choose again', async () => {
    vi.spyOn(Math, 'random').mockReturnValue(0);
    const answers: (() => Response)[] = [
      () => json(201, hls('t1', S1, { streamed: true, streamed_preferred: true })),
      // The server restarted: the remembered streamed copy is no longer listed, then its source times out.
      () => json(404, { error: { code: 'not_found', message: 'the stream is no longer listed' } }),
      () => json(502, { error: { code: 'source_unavailable', message: 'the source did not answer' } }),
      () => json(500, { error: { code: 'internal', message: 'internal error' } }),
      () => json(201, hls('t2', 'own', { method: 'transcode' })),
    ];
    const f = routedFetch({
      'POST /api/v1/playback': () => answers.shift()!(),
      'POST /api/v1/playback/t1/progress': () => json(410, { error: { code: 'ticket_gone', message: 'gone' } }),
      'POST /api/v1/playback/*': () => noContent(),
      'POST /api/v1/player-reports': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const c = chrome(f, 'src:preferred-reconnect');
    await c.start();
    FakeHls.instances.at(-1)!.emit(FakeHls.Events.MANIFEST_PARSED);
    // Asked again on the schedule: 0, 3, 5 and 10 seconds.
    await vi.advanceTimersByTimeAsync(40_000);
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    const p = posts(f);
    expect(p).toHaveLength(5);
    // The first reconnect asks for the copy it was playing; after it failed, the server chooses.
    expect(p[1]!.body).toMatchObject({ version: S1, version_auto: true });
    for (const later of p.slice(2)) {
      expect(later.body).not.toHaveProperty('version');
      expect(later.body).not.toHaveProperty('audio');
    }
    expect(c.state.phase).toBe('ready');
    vi.restoreAllMocks();
    await c.stop();
  });

  it('stops reconnecting at once on a refusal', async () => {
    const answers: (() => Response)[] = [
      () => json(201, hls('t1', S1, { streamed: true, streamed_preferred: true })),
      () => json(403, { error: { code: 'forbidden', message: 'not allowed' } }),
    ];
    const f = routedFetch({
      'POST /api/v1/playback': () => answers.shift()?.() ?? json(403, { error: { code: 'forbidden', message: 'not allowed' } }),
      'POST /api/v1/playback/t1/progress': () => json(410, { error: { code: 'ticket_gone', message: 'gone' } }),
      'POST /api/v1/playback/*': () => noContent(),
      'POST /api/v1/player-reports': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const c = chrome(f, 'src:preferred-refused-reconnect');
    await c.start();
    FakeHls.instances.at(-1)!.emit(FakeHls.Events.MANIFEST_PARSED);
    await vi.advanceTimersByTimeAsync(60_000);
    // The refusal ends reconnecting; what follows is the failed start's own
    // fallback on the other streamed copy, once, not a schedule.
    expect(posts(f).length).toBeLessThanOrEqual(3);
    expect(c.state.phase).toBe('error');
    expect(c.state.reconnecting).toBe(false);
    await c.stop();
  });

  it('keeps a preferred copy across a track switch, with no fallback notice', async () => {
    const f = server([hls('t1', S1, { streamed: true, streamed_preferred: true }), hls('t2', S1, { streamed: true })]);
    const c = chrome(f, 'src:preferred-tracks');
    await c.start();
    c.setSubtitle(null);
    c.setAudio(1);
    // The audio playing: no new ticket. A retry asks for the same copy.
    void c.retry();
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    expect(posts(f)[1]!.body).toMatchObject({ version: S1, version_auto: true });
    expect(posts(f)[1]!.body).not.toHaveProperty('streamed_fallback');
    expect(c.state.notice).toBe('');
    await c.stop();
  });
});

describe('PlaybackController, low data mode', () => {
  const measured: DeviceProfile = {
    name: 'chrome (measured)',
    containers: ['mp4', 'hls'],
    video: [{ codec: 'h264', max_level: 52 }],
    audio: [{ codec: 'aac', max_channels: 2 }],
    hls: true,
    fmp4: true,
    max_height: 2160,
    max_bitrate: 40_000_000,
  };

  it('holds the request to 720p and 4 Mbps, read again for each ticket', async () => {
    const f = routedFetch({ 'POST /api/v1/playback': () => json(201, ticket()), 'DELETE /api/v1/playback/*': () => noContent() });
    let on = true;
    const c = new PlaybackController(new FakeVideo().asVideo(), {
      item: 'x', startMs: 0, client: f.client, measure: async () => measured, maxHeight: 1080, lowData: () => on,
    });
    await c.start();
    expect(f.calls[0]!.body).toEqual({
      client: 'web',
      item: 'x', start_ms: 0, low_data: true, max_height: 720, profile: { ...measured, max_height: 720, max_bitrate: 4_000_000 },
    });
    expect(c.state.lowData).toBe(true);
    on = false;
    await c.retry();
    expect(f.calls.filter((x) => x.method === 'POST')[1]!.body).toEqual({ client: 'web', item: 'x', start_ms: 0, max_height: 1080, profile: measured });
    expect(c.state.lowData).toBe(false);
    await c.stop();
  });

  it('keeps a lower quality preference, and sends a profile name as it is', async () => {
    const f = routedFetch({ 'POST /api/v1/playback': () => json(201, ticket()), 'DELETE /api/v1/playback/*': () => noContent() });
    const c = new PlaybackController(new FakeVideo().asVideo(), { item: 'x', startMs: 0, client: f.client, profile: 'safari', maxHeight: 480, lowData: true });
    await c.start();
    expect(f.calls[0]!.body).toEqual({ client: 'web', item: 'x', start_ms: 0, profile: 'safari', low_data: true, max_height: 480 });
    await c.stop();
  });
});

describe('retryPlan', () => {
  it('takes the streamed copy\'s smaller limits', () => {
    const at = (path: TicketPath, ago: number) => ({ path, at: 1_000_000 - ago });
    expect(retryPlan([at('as-is', 10)], 'as-is', 1_000_000, STREAMED_RETRIES).ok).toBe(true);
    expect(retryPlan([at('as-is', 20), at('as-is', 10)], 'as-is', 1_000_000, STREAMED_RETRIES).ok).toBe(false);
    expect(retryPlan([at('as-is', 20), at('as-is', 10)], 'convert', 1_000_000, STREAMED_RETRIES).ok).toBe(true);
    expect(retryPlan([at('as-is', 30), at('as-is', 20), at('convert', 10)], 'convert', 1_000_000, STREAMED_RETRIES).ok).toBe(false);
    // The owned copy's limits allow more.
    expect(retryPlan([at('as-is', 30), at('as-is', 20), at('convert', 10)], 'convert', 1_000_000).ok).toBe(true);
  });

  const at = (s: number, path: 'raw' | 'as-is' | 'version' | 'convert') => ({ at: s * 1000, path });
  it('lets the first retry go at once, then waits longer each time', () => {
    expect(retryPlan([at(0, 'raw')], 'as-is', 1000)).toEqual({ ok: true, waitMs: 0 });
    expect(retryPlan([at(0, 'raw'), at(1, 'as-is')], 'convert', 2000)).toEqual({ ok: true, waitMs: RETRY_BACKOFF_MS });
    expect(retryPlan([at(0, 'raw'), at(1, 'as-is'), at(3, 'convert')], 'convert', 4000)).toEqual({ ok: true, waitMs: 2 * RETRY_BACKOFF_MS });
  });
  it(`allows ${RETRIES_PER_PATH} of a kind and ${RETRIES_TOTAL} in all within the window`, () => {
    expect(retryPlan([at(0, 'convert'), at(5, 'convert')], 'convert', 10_000).ok).toBe(false);
    expect(retryPlan([at(0, 'raw'), at(1, 'as-is'), at(2, 'version'), at(3, 'convert')], 'version', 10_000).ok).toBe(false);
    // Older tickets than the window don't count.
    expect(retryPlan([at(0, 'convert'), at(5, 'convert')], 'convert', 5000 + RETRY_WINDOW_MS)).toEqual({ ok: true, waitMs: 0 });
  });
});

describe('PlaybackController, retries', () => {
  /** A server whose every ticket is a new conversion, t1, t2, ...; DELETEs are counted per ticket. */
  function converting() {
    let n = 0;
    const deletes = new Map<string, number>();
    const f = routedFetch({
      'POST /api/v1/playback': () => {
        const id = 't' + ++n;
        return json(201, ticket({ id, method: 'transcode', url: `/api/v1/playback/${id}/master.m3u8?exp=9&sig=s` }));
      },
      'POST /api/v1/playback/*': () => noContent(),
      'POST /api/v1/player-reports': () => noContent(),
      'DELETE /api/v1/playback/*': (c) => {
        const id = c.url.split('/')[4]!;
        deletes.set(id, (deletes.get(id) ?? 0) + 1);
        return noContent();
      },
    });
    const posts = () => f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback');
    return { f, posts, deletes };
  }

  it('stops asking for conversions an iPhone keeps refusing, and ends each ticket once', async () => {
    const { f, posts, deletes } = converting();
    const v = new FakeVideo();
    v.nativeHls = true;
    const c = new PlaybackController(v.asVideo(), { item: 'src:4k', startMs: 0, client: f.client, profile: 'safari' });
    await c.start();
    expect(c.state.ticket!.id).toBe('t1');
    // Safari loads the playlist, then fails: the same converted, at once.
    v.readyState = 0;
    v.fire('error');
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    expect(posts()[1]!.body).toMatchObject({ convert: true });
    // That fails too: the error, and its ticket ended at once.
    v.fire('error');
    expect(c.state.phase).toBe('error');
    expect(c.state.retryable).toBe(true);
    await vi.advanceTimersByTimeAsync(0);
    expect(deletes.get('t2')).toBe(1);

    // The viewer presses Try again every 4 s for over two minutes: one more
    // ticket, after a wait, then no more.
    for (let i = 0; i < 40; i++) {
      if (c.state.phase === 'error' && c.state.retryable) void c.retry();
      await vi.advanceTimersByTimeAsync(2000);
      if (c.state.phase === 'ready') {
        v.fire('error');
        await vi.advanceTimersByTimeAsync(0);
      }
      await vi.advanceTimersByTimeAsync(2000);
    }
    expect(posts()).toHaveLength(3);
    expect(c.state.phase).toBe('error');
    expect(c.state.error).toBe(GAVE_UP);
    expect(c.state.retryable).toBe(false);
    // A retry asked anyway (a track switch, say) asks for nothing.
    await c.retry();
    expect(posts()).toHaveLength(3);
    await c.stop();
    expect([...deletes.entries()].sort()).toEqual([['t1', 1], ['t2', 1], ['t3', 1]]);
    expect(f.calls.filter((x) => x.method === 'DELETE')).toHaveLength(3);
  });

  it("doesn't count a viewer's track switches as retries", async () => {
    const { f, posts } = converting();
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:switch', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    for (let i = 0; i < RETRIES_TOTAL + 2; i++) {
      await c.retry();
      expect(c.state.phase).toBe('ready');
    }
    expect(posts()).toHaveLength(RETRIES_TOTAL + 3);
    await c.stop();
  });

  it('ends a failed ticket once, not again when the player closes', async () => {
    const { f, deletes } = converting();
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:once', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    FakeHls.instances[0]!.emit(FakeHls.Events.ERROR, { fatal: true, type: 'networkError', details: 'manifestLoadError' });
    expect(c.state.phase).toBe('error');
    await c.stop();
    expect(deletes.get('t1')).toBe(1);
  });
});

describe("the usual player's failure reports", () => {
  function reporting() {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket({ id: 't1', method: 'transcode', url: HLS_URL, reasons: ['video codec hevc'] })),
      'POST /api/v1/playback/*': () => noContent(),
      'POST /api/v1/player-reports': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const reports = () => f.calls.filter((x) => x.url === '/api/v1/player-reports').map((x) => x.body as { reason: string; player?: string; item?: string; ticket?: string });
    return { f, reports };
  }

  it("reports Safari's media error, once per ticket, with no URL", async () => {
    const { f, reports } = reporting();
    const v = new FakeVideo();
    v.nativeHls = true;
    const c = new PlaybackController(v.asVideo(), { item: 'src:4k', startMs: 0, client: f.client, profile: 'safari' });
    await c.start();
    v.readyState = 1;
    (v as unknown as { error: unknown }).error = { code: 3, message: 'PIPELINE_ERROR_DECODE' };
    v.fire('error');
    v.fire('error');
    await vi.advanceTimersByTimeAsync(0);
    expect(reports()).toHaveLength(1);
    const r = reports()[0]!;
    expect(r).toMatchObject({ player: 'usual', item: 'src:4k', ticket: 't1' });
    expect(r.reason).toContain('mode: native');
    expect(r.reason).toContain('media error: code 3 (MEDIA_ERR_DECODE): PIPELINE_ERROR_DECODE');
    expect(r.reason).toContain('method transcode (video codec hevc)');
    expect(r.reason).not.toMatch(/sig=|exp=/);
    await c.stop();
  });

  it("reports hls.js's error and the last segment it loaded", async () => {
    const { f, reports } = reporting();
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:4k', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    const h = FakeHls.instances[0]!;
    h.emit(FakeHls.Events.FRAG_LOADED, { frag: { type: 'main', sn: 0, url: 'https://k.example/api/v1/playback/t1/seg0.m4s?exp=9&sig=SECRET' } });
    h.emit(FakeHls.Events.ERROR, {
      fatal: true, type: 'networkError', details: 'fragLoadError', response: { code: 500 },
      frag: { type: 'main', sn: 1, url: '/api/v1/playback/t1/seg1.m4s?exp=9&sig=SECRET' },
    });
    await vi.advanceTimersByTimeAsync(0);
    const r = reports()[0]!;
    expect(r.player).toBe('usual');
    expect(r.reason).toContain('mode: hls.js');
    expect(r.reason).toContain('hls.js: type networkError, details fragLoadError, fatal, response 500, fragment main:1 /api/v1/playback/t1/seg1.m4s');
    expect(r.reason).toContain('last segment loaded: main:0 /api/v1/playback/t1/seg0.m4s');
    expect(r.reason).not.toContain('SECRET');
    await c.stop();
  });

  it('keeps only the path of a URL', () => {
    expect(pathOnly('https://k.example/api/v1/playback/t1/seg0.m4s?exp=9&sig=s')).toBe('/api/v1/playback/t1/seg0.m4s');
    expect(pathOnly('/api/v1/playback/t1/master.m3u8?sig=s#x')).toBe('/api/v1/playback/t1/master.m3u8');
  });
});

describe('PlaybackController, the engine play summary', () => {
  const RAW = { raw_url: '/api/v1/playback/t1/raw.m3u8?exp=1&sig=r', probe_url: '/api/v1/playback/t1/probe?exp=1&sig=p' };

  async function engineOn() {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket({ id: 't1', live: true, duration_ms: 0, ...RAW })),
      'POST /api/v1/playback/*': () => noContent(),
      'POST /api/v1/player-plays': () => noContent(),
      'POST /api/v1/player-fallbacks': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const engine = new FakeEngine();
    const surface = document.createElement('div');
    const c = new PlaybackController(new FakeVideo().asVideo(), {
      item: 'src:c1', startMs: 0, client: f.client, profile: 'chrome',
      newPlayer: { wanted: true, surface: () => surface, load: async () => engine },
    });
    await c.start();
    await vi.waitFor(() => expect(engine.players).toHaveLength(1));
    engine.status('playing');
    return { c, f, engine };
  }
  /** Moves the engine's clock along with time, for ms (or holds it still). */
  async function play(engine: FakeEngine, ms: number, moving = true) {
    for (let t = 0; t < ms; t += 500) {
      if (moving) engine.time(engine.times[engine.times.length - 1]!.s + 0.5);
      await vi.advanceTimersByTimeAsync(500);
    }
  }
  const plays = (f: ReturnType<typeof routedFetch>) => f.calls.filter((x) => x.url === '/api/v1/player-plays');

  it('sends how the play went once, when it stops', async () => {
    const { c, f, engine } = await engineOn();
    await play(engine, 10_000);
    await play(engine, 3000, false);
    await play(engine, 10_000);
    await c.stop();
    await c.stop();
    expect(plays(f)).toHaveLength(1);
    expect(plays(f)[0]!.body).toMatchObject({
      decode: 'live', stalls: 1, ended_by: 'stopped', item: 'src:c1', ticket: 't1', loading: 0,
    });
    const body = plays(f)[0]!.body as { played_s: number; stalled_s: number };
    expect(body.played_s).toBeGreaterThan(20);
    expect(body.stalled_s).toBeGreaterThanOrEqual(2.5);
  });

  it('keeps an ended live engine open for a choice and releases its ticket once', async () => {
    const { c, f, engine } = await engineOn();
    await play(engine, 10_000);
    engine.status('ended');
    await vi.advanceTimersByTimeAsync(0);
    expect(c.state.phase).toBe('error');
    expect(c.state.error).toBe('The live stream ended.');
    await c.stop();
    expect(f.calls.filter(call => call.method === 'DELETE')).toHaveLength(1);
  });

  it('says it ended in a fallback', async () => {
    const { f, engine } = await engineOn();
    await play(engine, 10_000);
    engine.status('failed', 'rejoined too often');
    await vi.advanceTimersByTimeAsync(0);
    expect(plays(f)[0]!.body).toMatchObject({ ended_by: 'failed' });
  });

  it('sends nothing for a play that never started', async () => {
    const { c, f } = await engineOn();
    await c.stop();
    expect(plays(f)).toHaveLength(0);
  });
});

describe('PlaybackController, closed captions in the engine', () => {
  const RAW = { raw_url: '/api/v1/playback/t1/raw.m3u8?exp=1&sig=r', probe_url: '/api/v1/playback/t1/probe?exp=1&sig=p' };
  const cc = (over: Partial<SubtitleTrack> = {}): SubtitleTrack => ({ index: 0, label: 'Captions (CC1)', delivery: 'captions', ...over });

  async function engineOn(t: Ticket, subtitle?: number) {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, t),
      'POST /api/v1/playback/*': () => noContent(),
      'POST /api/v1/player-plays': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const engine = new FakeEngine();
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), {
      item: 'src:c1', startMs: 0, client: f.client, profile: 'chrome', ...(subtitle !== undefined ? { subtitle } : {}),
      newPlayer: { wanted: true, surface: () => document.createElement('div'), load: async () => engine },
    });
    await c.start();
    await vi.waitFor(() => expect(engine.players).toHaveLength(1));
    engine.status('playing');
    return { c, f, v, engine };
  }

  it("draws a channel's captions from the engine while they are chosen, with no new ticket", async () => {
    const { c, f, engine } = await engineOn(ticket({ live: true, method: 'remux', duration_ms: 0, ...RAW, tracks: { audio: [], subtitles: [cc()] } }));
    expect(engine.starts[0]).toHaveProperty('onCaptions');
    engine.captions('HELLO');
    // Not chosen: nothing shows.
    expect(c.state.subtitleText).toBe('');
    c.setSubtitle(0);
    expect(c.state.subtitleText).toBe('HELLO');
    engine.captions('Rolling\nup');
    expect(c.state.subtitleText).toBe('Rolling\nup');
    c.setSubtitle(null);
    expect(c.state.subtitleText).toBe('');
    engine.captions('more');
    expect(c.state.subtitleText).toBe('');
    expect(f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback')).toHaveLength(1);
    await c.stop();
    expect(c.state.subtitleText).toBe('');
  });

  it("draws a film's captions chosen from the start, and its cues no more", async () => {
    const { c, engine } = await engineOn(
      ticket({ method: 'direct', ...RAW, tracks: { audio: [], subtitles: [cc({ selected: true })] } }),
      0,
    );
    expect(c.state.mode).toBe('webgpu');
    engine.captions('A caption');
    expect(c.state.subtitleText).toBe('A caption');
    // The file's clock moving on keeps the captions the engine last said.
    engine.time(5);
    await vi.advanceTimersByTimeAsync(1000);
    expect(c.state.subtitleText).toBe('A caption');
    engine.captions('');
    expect(c.state.subtitleText).toBe('');
    await c.stop();
  });

  it('keeps closed caption text as the decoder gave it: brackets and ampersands are words there, not WebVTT', async () => {
    const { c, engine } = await engineOn(ticket({ live: true, method: 'remux', duration_ms: 0, ...RAW, tracks: { audio: [], subtitles: [cc({ selected: true })] } }), 0);
    engine.captions('<APPLAUSE> &amp; <i>cheers</i>');
    expect(c.state.subtitleText).toBe('<APPLAUSE> &amp; <i>cheers</i>');
    await c.stop();
  });

  it('ignores captions from a stopped engine', async () => {
    const { c, engine } = await engineOn(ticket({ live: true, method: 'remux', duration_ms: 0, ...RAW, tracks: { audio: [], subtitles: [cc({ selected: true })] } }), 0);
    const late = engine.starts[0]!.onCaptions!;
    await c.stop();
    late('late');
    expect(c.state.subtitleText).toBe('');
  });
});

describe('PlaybackController, catch-up in the engine', () => {
  const CATCHUP = { start: '2026-11-24T18:00:00Z', stop: '2026-11-24T19:00:00Z' };
  const COPY = { raw_url: '/api/v1/playback/t1/raw.m3u8?exp=1&sig=r', probe_url: '/api/v1/playback/t1/probe?exp=1&sig=p' };

  /** A server that answers raw catch-up with a copy from 60 s before the start asked, and otherwise a transcode. */
  async function catchupOn(startMs = 600_000) {
    let n = 0;
    const f = routedFetch({
      'POST /api/v1/playback': (c) => {
        n++;
        const body = c.body as { raw?: boolean; start_ms: number };
        const offset = Math.max(0, body.start_ms - 60_000);
        const id = 't' + n;
        return json(201, ticket(body.raw
          ? { id, method: 'remux', live: false, duration_ms: 3_600_000, start_offset_ms: offset, reasons: ['copied for the Reeltinee engine'],
              url: COPY.raw_url.replace('t1', id), raw_url: COPY.raw_url.replace('t1', id), probe_url: COPY.probe_url.replace('t1', id) }
          : { id, method: 'transcode', live: false, duration_ms: 3_600_000, start_offset_ms: offset, url: `/api/v1/playback/${id}/master.m3u8?exp=1&sig=s` }));
      },
      'POST /api/v1/playback/*': () => noContent(),
      'POST /api/v1/player-plays': () => noContent(),
      'POST /api/v1/player-fallbacks': () => noContent(),
      'POST /api/v1/player-reports': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const engine = new FakeEngine();
    const surface = document.createElement('div');
    const c = new PlaybackController(new FakeVideo().asVideo(), {
      item: 'src:c1', startMs, catchup: CATCHUP, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass(),
      newPlayer: { wanted: true, surface: () => surface, load: async () => engine },
    });
    await c.start();
    await vi.waitFor(() => expect(engine.players).toHaveLength(1));
    return { c, f, engine };
  }
  const tickets = (f: ReturnType<typeof routedFetch>) =>
    f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback').map((x) => x.body as { raw?: boolean; start_ms: number });
  /** Plays the engine's clock on from where it is, as a playing copy does. */
  async function playFor(engine: FakeEngine, ms: number) {
    engine.status('playing');
    for (let t = 0; t < ms; t += 500) {
      engine.time(engine.times[engine.times.length - 1]!.s + 0.5);
      await vi.advanceTimersByTimeAsync(500);
    }
  }

  it('asks raw and plays the copy from where the program was asked, in program time', async () => {
    const { c, f, engine } = await catchupOn(600_000);
    expect(tickets(f)[0]).toMatchObject({ raw: true, start_ms: 600_000, catchup: CATCHUP });
    // The copy starts a minute earlier: the engine starts 60 s into it.
    expect(engine.starts[0]).toMatchObject({ fileURL: expect.stringContaining('/raw.m3u8'), startAt: 60 });
    await playFor(engine, 3000);
    expect(c.positionMs()).toBeCloseTo(540_000 + (60 + 3) * 1000, -3);
    expect(c.state.mode).toBe('webgpu');
  });

  it('seeks in what the copy has written, and takes a new copy past it', async () => {
    const { c, f, engine } = await catchupOn(600_000);
    await playFor(engine, 2000);
    engine.players[0]!.duration!.mockReturnValue(300);
    c.seekTo(540_000 + 200_000);
    expect(engine.players[0]!.seek).toHaveBeenCalledWith(200);
    c.seekTo(2_000_000);
    await vi.waitFor(() => expect(tickets(f)).toHaveLength(2));
    expect(tickets(f)[1]).toMatchObject({ raw: true, start_ms: 2_000_000 });
    expect(f.calls.some((x) => x.method === 'DELETE' && x.url.startsWith('/api/v1/playback/t1'))).toBe(true);
    await vi.waitFor(() => expect(engine.players).toHaveLength(2));
    expect(engine.starts[1]).toMatchObject({ startAt: 60 });
  });

  it('takes a Quality pick at once: a new catch-up ticket at the position, its copy held to the size', async () => {
    const { c, f, engine } = await catchupOn(600_000);
    await playFor(engine, 2000);
    const at = c.positionMs();
    c.setMaxHeight(480);
    await vi.waitFor(() => expect(tickets(f)).toHaveLength(2));
    expect(tickets(f)[1]).toMatchObject({ catchup: CATCHUP, max_height: 480, raw: true, raw_limit: { max_height: 480 } });
    expect(tickets(f)[1]!.start_ms).toBeGreaterThanOrEqual(at - 1000);
    expect(f.calls.some((x) => x.method === 'DELETE' && x.url.startsWith('/api/v1/playback/t1'))).toBe(true);
    // Auto again: no height held, in the request or the engine's limit.
    await vi.waitFor(() => expect(engine.players).toHaveLength(2));
    await playFor(engine, 1000);
    c.setMaxHeight(0);
    await vi.waitFor(() => expect(tickets(f)).toHaveLength(3));
    expect(tickets(f)[2]).not.toHaveProperty('max_height');
    expect((tickets(f)[2] as { raw_limit?: { max_height?: number } }).raw_limit?.max_height).toBeUndefined();
    await c.stop();
  });

  it('switches to the browser\'s player and back with the setting: a new catch-up ticket at the position each time', async () => {
    const { c, f, engine } = await catchupOn(600_000);
    await playFor(engine, 2000);
    const at = c.positionMs();
    c.setNewPlayer(false);
    await vi.waitFor(() => expect(tickets(f)).toHaveLength(2));
    expect(tickets(f)[1]).toMatchObject({ catchup: CATCHUP });
    expect(tickets(f)[1]).not.toHaveProperty('raw');
    expect(tickets(f)[1]!.start_ms).toBeGreaterThanOrEqual(at - 1000);
    expect(f.calls.some((x) => x.method === 'DELETE' && x.url.startsWith('/api/v1/playback/t1'))).toBe(true);
    await vi.waitFor(() => expect(c.state.mode).toBe('hls.js'));
    c.setNewPlayer(true);
    await vi.waitFor(() => expect(tickets(f)).toHaveLength(3));
    expect(tickets(f)[2]).toMatchObject({ catchup: CATCHUP, raw: true });
    await vi.waitFor(() => expect(engine.players).toHaveLength(2));
    await c.stop();
  });

  it('goes on in a new copy when the playlist ends before the program does', async () => {
    const { f, engine } = await catchupOn(600_000);
    await playFor(engine, 2000);
    engine.status('ended');
    await vi.waitFor(() => expect(tickets(f)).toHaveLength(2));
    expect(tickets(f)[1]!.raw).toBe(true);
    expect(tickets(f)[1]!.start_ms).toBeGreaterThan(600_000);
  });

  it('falls back to a ticket without raw at the position, and the channel itself still plays live in the engine', async () => {
    const { c, f, engine } = await catchupOn(600_000);
    await playFor(engine, 2000);
    engine.status('failed', 'it fell behind');
    await vi.waitFor(() => expect(tickets(f)).toHaveLength(2));
    expect(tickets(f)[1]).not.toHaveProperty('raw');
    expect(tickets(f)[1]!.start_ms).toBeGreaterThanOrEqual(600_000);
    await c.stop();

    const live = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket({ id: 'l1', live: true, duration_ms: 0, ...COPY })),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const lc = new PlaybackController(new FakeVideo().asVideo(), {
      item: 'src:c1', startMs: 0, client: live.client, profile: 'chrome',
      newPlayer: { wanted: true, surface: () => document.createElement('div'), load: async () => new FakeEngine() },
    });
    await lc.start();
    expect(live.calls[0]!.body).toMatchObject({ raw: true });
  });
});

describe('PlaybackController, a passed-through channel', () => {
  function server() {
    let n = 0;
    return routedFetch({
      'POST /api/v1/playback': (c) => {
        n++;
        const convert = !!(c.body as { convert?: boolean }).convert;
        return json(201, ticket({
          id: 'p' + n, live: true, duration_ms: 0, method: convert ? 'transcode' : 'remux',
          url: `/api/v1/playback/p${n}/master.m3u8?exp=1&sig=s`, ...(convert ? {} : { passthrough: true }),
        }));
      },
      'POST /api/v1/player-reports': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
  }
  const posts = (f: ReturnType<typeof routedFetch>) => f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback');

  it("asks for it converted when the browser's player can't play the provider's HLS, once", async () => {
    const f = server();
    const c = new PlaybackController(new FakeVideo().asVideo(), {
      item: 'src:c9', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass(),
    });
    await c.start();
    FakeHls.instances[0]!.emit(FakeHls.Events.ERROR, { fatal: true, type: 'networkError', details: 'manifestParsingError' });
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('p2'));
    expect(posts(f)[1]!.body).toMatchObject({ convert: true });
    expect(posts(f)[1]!.body).not.toHaveProperty('raw');
    expect(f.calls.some((x) => x.method === 'DELETE' && x.url.startsWith('/api/v1/playback/p1'))).toBe(true);
    // The converted one failing is an error as usual: nothing more is asked.
    FakeHls.instances[FakeHls.instances.length - 1]!.emit(FakeHls.Events.ERROR, { fatal: true, type: 'networkError', details: 'fragLoadError' });
    await vi.waitFor(() => expect(c.state.phase).toBe('error'));
    expect(posts(f)).toHaveLength(2);
  });
});

describe('PlaybackController, reconnecting', () => {
  // No jitter, for exact waits.
  beforeEach(() => {
    vi.spyOn(Math, 'random').mockReturnValue(0);
  });
  afterEach(() => {
    vi.restoreAllMocks();
  });
  const gone = () => json(410, { error: { code: 'ticket_gone', message: 'this playback session has ended; start it again' } });
  const draining = () => json(503, { error: { code: 'draining', message: 'the server is restarting; try again in a few seconds' } });
  const hlsTicket = (id: string) => ticket({ id, method: 'transcode', url: '/api/v1/playback/' + id + '/master.m3u8?exp=9&sig=s', start_offset_ms: 0 });

  it('ignores a seek that answers after its ticket was lost', async () => {
    let n = 0;
    let answer: (r: Response) => void = () => {};
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, hlsTicket('t' + ++n)),
      'POST /api/v1/playback/t1/seek': () => new Promise<Response>((resolve) => (answer = resolve)),
      'POST /api/v1/playback/t1/progress': () => gone(),
      'POST /api/v1/playback/t2/progress': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    FakeHls.instances[0]!.emit(FakeHls.Events.MANIFEST_PARSED);
    c.seekTo(60_000);
    await vi.advanceTimersByTimeAsync(400);
    // The seek is out; meanwhile the playlist says the ticket is gone.
    FakeHls.instances[0]!.emit(FakeHls.Events.ERROR, { type: 'networkError', details: 'levelLoadError', fatal: true, response: { code: 410 } });
    await vi.advanceTimersByTimeAsync(0);
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    answer(json(500, { error: { code: 'internal', message: 'internal error' } }));
    await vi.advanceTimersByTimeAsync(0);
    expect(c.state.ticket?.id).toBe('t2');
    expect(c.state.phase).toBe('ready');
    expect(f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback')).toHaveLength(2);
    await c.stop();
  });

  it('reads what a failed request says', () => {
    expect(lostKind(new ApiError(410, 'ticket_gone', ''))).toBe('gone');
    expect(lostKind(new ApiError(404, 'not_found', ''))).toBe('gone');
    expect(lostKind(new ApiError(409, 'ticket_ended', ''))).toBe('ended');
    expect(lostKind(new ApiError(409, 'not_seekable', ''))).toBe('other');
    expect(lostKind(new ApiError(503, 'draining', ''))).toBe('away');
    expect(lostKind(new ApiError(429, 'rate_limited', ''))).toBe('away');
    expect(lostKind(new ApiError(502, 'http_502', ''))).toBe('away');
    // The server's own 503s and 502s are answers, not a server away.
    expect(lostKind(new ApiError(503, 'busy', ''))).toBe('other');
    expect(lostKind(new ApiError(502, 'playback_failed', ''))).toBe('other');
    expect(lostKind(new TypeError('Failed to fetch'))).toBe('away');
    expect(lostKind(new ApiError(403, 'forbidden', ''))).toBe('other');
  });

  it('asks again, while reconnecting, after a server failure but not a refusal', () => {
    expect(reconnectRetries(new ApiError(404, 'not_found', ''))).toBe(true);
    expect(reconnectRetries(new ApiError(404, 'source_not_found', ''))).toBe(true);
    expect(reconnectRetries(new ApiError(502, 'source_unavailable', ''))).toBe(true);
    expect(reconnectRetries(new ApiError(500, 'internal', ''))).toBe(true);
    expect(reconnectRetries(new ApiError(503, 'draining', ''))).toBe(true);
    expect(reconnectRetries(new TypeError('Failed to fetch'))).toBe(true);
    expect(reconnectRetries(new ApiError(503, 'busy', ''))).toBe(false);
    expect(reconnectRetries(new ApiError(403, 'forbidden', ''))).toBe(false);
    expect(reconnectRetries(new ApiError(409, 'ticket_ended', ''))).toBe(false);
    expect(reconnectRetries(new ApiError(415, 'unplayable', ''))).toBe(false);
    expect(reconnectRetries(new ApiError(400, 'bad_request', ''))).toBe(false);
  });

  it('waits out a server that is restarting, with growing waits, and stops after the limit', async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => draining(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 5000, client: f.client, profile: 'chrome' });
    await c.start();
    expect(c.state.phase).toBe('starting');
    expect(c.state.reconnecting).toBe(true);
    const posts = () => f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback');
    await vi.advanceTimersByTimeAsync(0);
    expect(posts()).toHaveLength(2);
    await vi.advanceTimersByTimeAsync(RECONNECT_DELAYS_MS[1]! - 1);
    expect(posts()).toHaveLength(2);
    await vi.advanceTimersByTimeAsync(1);
    expect(posts()).toHaveLength(3);
    await vi.advanceTimersByTimeAsync(RECONNECT_DELAYS_MS[2]!);
    expect(posts()).toHaveLength(4);
    expect(posts().every((x) => (x.body as { start_ms: number }).start_ms === 5000)).toBe(true);
    await vi.advanceTimersByTimeAsync(RECONNECT_LIMIT_MS);
    expect(c.state.phase).toBe('error');
    expect(c.state.error).toBe(RECONNECT_GAVE_UP);
    expect(c.state.reconnecting).toBe(false);
    expect(c.state.retryable).toBe(true);
    const n = posts().length;
    // Every 30 seconds at most after the schedule's start, not a request storm.
    expect(n).toBeLessThan(20);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(posts()).toHaveLength(n);
    await c.stop();
  });

  it('spreads the waits by up to a fifth', async () => {
    vi.spyOn(Math, 'random').mockReturnValue(0.99);
    const f = routedFetch({
      'POST /api/v1/playback': () => draining(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const c = new PlaybackController(new FakeVideo().asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome' });
    await c.start();
    await vi.advanceTimersByTimeAsync(0);
    const posts = () => f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback').length;
    expect(posts()).toBe(2);
    await vi.advanceTimersByTimeAsync(RECONNECT_DELAYS_MS[1]!);
    expect(posts()).toBe(2);
    await vi.advanceTimersByTimeAsync(RECONNECT_DELAYS_MS[1]! * 0.2);
    expect(posts()).toBe(3);
    await c.stop();
  });

  it('plays once the server is back', async () => {
    let up = false;
    const f = routedFetch({
      'POST /api/v1/playback': () => (up ? json(201, ticket()) : json(502, { error: { code: 'http_502', message: 'bad gateway' } })),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome' });
    await c.start();
    await vi.advanceTimersByTimeAsync(0);
    up = true;
    await vi.advanceTimersByTimeAsync(RECONNECT_DELAYS_MS[1]!);
    expect(c.state.phase).toBe('ready');
    expect(c.state.ticket?.id).toBe('t1');
    v.fire('loadeddata');
    expect(c.state.reconnecting).toBe(false);
    await c.stop();
  });

  it("shows the server's words for a ticket it ended on purpose, and doesn't start again", async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket()),
      'POST /api/v1/playback/t1/progress': () => json(409, { error: { code: 'ticket_ended', message: 'an admin stopped this play' } }),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome' });
    await c.start();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(c.state.phase).toBe('error');
    expect(c.state.error).toBe('An admin stopped this play.');
    expect(c.state.reconnecting).toBe(false);
    expect(f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback')).toHaveLength(1);
    expect(f.calls.some((x) => x.method === 'DELETE')).toBe(false);
    await c.stop();
  });

  it('parks a paused play the server lost', async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket()),
      'POST /api/v1/playback/t1/progress': () => gone(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome' });
    await c.start();
    v.currentTime = 50;
    v.pause();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(c.state.phase).toBe('parked');
    expect(f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback')).toHaveLength(1);
    c.togglePlay();
    await vi.advanceTimersByTimeAsync(0);
    expect(f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback').at(-1)!.body).toMatchObject({ start_ms: 50000 });
    await c.stop();
  });

  it("asks the server about hls.js's network error once it played: gone is reconnected, served is the error", async () => {
    let n = 0;
    let t1 = gone;
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, hlsTicket('t' + ++n)),
      'POST /api/v1/playback/t1/progress': () => t1(),
      'POST /api/v1/playback/t2/progress': () => noContent(),
      'POST /api/v1/player-reports': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    FakeHls.instances[0]!.emit(FakeHls.Events.MANIFEST_PARSED);
    v.fire('playing');
    v.currentTime = 30;
    FakeHls.instances[0]!.emit(FakeHls.Events.ERROR, { type: 'networkError', details: 'fragLoadError', fatal: true, response: { code: 0 } });
    await vi.advanceTimersByTimeAsync(0);
    expect(c.state.ticket?.id).toBe('t2');
    expect(f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback')[1]!.body).toMatchObject({ start_ms: 30000 });

    // Still served: hls.js's failure is the error it was.
    t1 = () => noContent();
    n = 0;
    const v2 = new FakeVideo();
    const c2 = new PlaybackController(v2.asVideo(), { item: 'src:m2', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c2.start();
    v2.fire('playing');
    FakeHls.instances.at(-1)!.emit(FakeHls.Events.ERROR, { type: 'networkError', details: 'fragLoadError', fatal: true, response: { code: 500 } });
    await vi.advanceTimersByTimeAsync(0);
    expect(c2.state.phase).toBe('error');
    expect(c2.state.error).toContain('fragLoadError');
    await c.stop();
    await c2.stop();
  });

  it("reconnects at once on a playlist's 410, before any frame, and never asks about a 403", async () => {
    let n = 0;
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, hlsTicket('t' + ++n)),
      'POST /api/v1/playback/t1/progress': () => gone(),
      'POST /api/v1/player-reports': () => noContent(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    FakeHls.instances[0]!.emit(FakeHls.Events.ERROR, { type: 'networkError', details: 'manifestLoadError', fatal: true, response: { code: 410 } });
    await vi.advanceTimersByTimeAsync(0);
    expect(c.state.ticket?.id).toBe('t2');
    expect(c.state.reconnecting).toBe(true);
    v.fire('playing');
    const before = f.calls.length;
    FakeHls.instances.at(-1)!.emit(FakeHls.Events.ERROR, { type: 'networkError', details: 'fragLoadError', fatal: true, response: { code: 403 } });
    await vi.advanceTimersByTimeAsync(0);
    expect(c.state.phase).toBe('error');
    expect(f.calls.slice(before).some((x) => x.url.endsWith('/progress'))).toBe(false);
    await c.stop();
  });

  it("asks about the video's network error once a direct play played", async () => {
    let n = 0;
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket({ id: 't' + ++n })),
      'POST /api/v1/playback/t1/progress': () => gone(),
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome' });
    await c.start();
    v.fire('playing');
    v.currentTime = 70;
    (v as unknown as { error: { code: number } }).error = { code: 2 };
    v.fire('error');
    await vi.advanceTimersByTimeAsync(0);
    expect(c.state.ticket?.id).toBe('t2');
    expect(f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback')[1]!.body).toMatchObject({ start_ms: 70000 });
    await c.stop();
  });

  it('reconnects a picture waiting on a server that stopped answering, ending the old ticket', async () => {
    let n = 0;
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket({ id: 't' + ++n })),
      'POST /api/v1/playback/t1/progress': () => {
        throw new TypeError('Failed to fetch');
      },
      'DELETE /api/v1/playback/*': () => noContent(),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome' });
    await c.start();
    v.fire('playing');
    // Still playing from its buffer: a missed report is nothing yet.
    await vi.advanceTimersByTimeAsync(10_000);
    expect(c.state.ticket?.id).toBe('t1');
    v.readyState = 2;
    await vi.advanceTimersByTimeAsync(10_000);
    await vi.advanceTimersByTimeAsync(0);
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    expect(f.calls.some((x) => x.method === 'DELETE' && x.url.endsWith('/t1'))).toBe(true);
    await c.stop();
  });
});

describe('autoSkipEntered', () => {
  const intro = { type: 'intro' as const, start_ms: 10_000, end_ms: 40_000 };
  const recap = { type: 'recap' as const, start_ms: 0, end_ms: 9_000 };
  const t = ticket({ segments: [recap, intro], auto_skip: ['intro'] });
  const none = new Set<number>();

  it('skips an intro played into, not one seeked into', () => {
    expect(autoSkipEntered(t, 9_000, 10_000, none)).toBe(intro);
    expect(autoSkipEntered(t, 8_000, 11_000, none)).toBe(intro);
    // A jump of more than a few seconds is a seek.
    expect(autoSkipEntered(t, 2_000, 12_000, none)).toBeNull();
    // Already inside, or seeking back into it.
    expect(autoSkipEntered(t, 11_000, 12_000, none)).toBeNull();
    expect(autoSkipEntered(t, 50_000, 20_000, none)).toBeNull();
    // Its last second isn't worth a skip.
    expect(autoSkipEntered(t, 38_500, 39_500, none)).toBeNull();
  });

  it('skips one a play starts at the start of, not one it resumes inside', () => {
    expect(autoSkipEntered(t, null, 10_000, none)).toBe(intro);
    expect(autoSkipEntered(t, null, 11_000, none)).toBe(intro);
    expect(autoSkipEntered(t, null, 25_000, none)).toBeNull();
  });

  it('skips only the kinds the ticket says, each once, and nothing live', () => {
    // The recap is a segment, but not one to skip.
    expect(autoSkipEntered(t, null, 0, none)).toBeNull();
    expect(autoSkipEntered(t, 9_000, 10_000, new Set([10_000]))).toBeNull();
    expect(autoSkipEntered(ticket({ segments: [intro] }), 9_000, 10_000, none)).toBeNull();
    expect(autoSkipEntered(ticket({ segments: [intro], auto_skip: ['intro'], live: true }), 9_000, 10_000, none)).toBeNull();
    expect(autoSkipEntered(null, 9_000, 10_000, none)).toBeNull();
  });
});

describe('PlaybackController, a busy channel', () => {
  const busy = (retryAfter?: string) =>
    new Response(JSON.stringify({ error: { code: 'channel_busy', message: 'all connections for this channel are in use; try again in a moment' } }), {
      status: 503,
      headers: { 'Content-Type': 'application/json', ...(retryAfter ? { 'Retry-After': retryAfter } : {}) },
    });
  const liveTicket = ticket({ id: 't1', live: true, method: 'transcode', url: '/api/v1/playback/t1/master.m3u8?exp=9&sig=s', start_offset_ms: 0 });

  it('tells a busy channel from other refusals', () => {
    expect(channelBusy(new ApiError(503, 'channel_busy', ''), false)).toBe(true);
    expect(channelBusy(new ApiError(503, 'busy', ''), true)).toBe(true);
    expect(channelBusy(new ApiError(503, 'busy', ''), false)).toBe(false);
    expect(channelBusy(new ApiError(429, 'busy', ''), true)).toBe(false);
    expect(channelBusy(new ApiError(502, 'source_unavailable', ''), true)).toBe(false);
  });

  it("says so, asks again after the server's Retry-After, and plays when a connection frees", async () => {
    let n = 0;
    const f = routedFetch({
      'POST /api/v1/playback': () => (n++ < 2 ? busy('7') : json(201, liveTicket)),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const posts = () => f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback');
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:live-1', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    expect(c.state.phase).toBe('starting');
    expect(c.state.channelBusy).toBe(true);
    expect(c.state.error).toBe('');
    await vi.advanceTimersByTimeAsync(6999);
    expect(posts()).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(posts()).toHaveLength(2);
    expect(c.state.channelBusy).toBe(true);
    await vi.advanceTimersByTimeAsync(7000);
    expect(posts()).toHaveLength(3);
    expect(c.state.ticket?.id).toBe('t1');
    expect(c.state.channelBusy).toBe(false);
    await c.stop();
  });

  it('keeps the final refusal after a minute of automatic retries and waits for Retry', async () => {
    const f = routedFetch({ 'POST /api/v1/playback': () =>
      json(503, { error: { code: 'channel_busy', message: 'both tuners are in use' } }) });
    const posts = () => f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback');
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:live-1', startMs: 0, client: f.client, profile: 'chrome' });
    await c.start();
    await vi.advanceTimersByTimeAsync(CHANNEL_BUSY_RETRY_MS);
    expect(posts()).toHaveLength(2);
    await vi.advanceTimersByTimeAsync(CHANNEL_BUSY_LIMIT_MS);
    expect(c.state.phase).toBe('error');
    expect(c.state.error).toBe('both tuners are in use');
    expect(c.state.channelBusy).toBe(false);
    expect(c.state.retryable).toBe(true);
    const asked = posts().length;
    expect(asked).toBe(1 + CHANNEL_BUSY_LIMIT_MS / CHANNEL_BUSY_RETRY_MS);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(posts()).toHaveLength(asked);
    await Promise.all([c.restartChannel(), c.restartChannel()]);
    expect(posts()).toHaveLength(asked + 1);
    expect(c.state.channelBusy).toBe(true);
    await c.stop();
  });

  it("shows a film's busy server as the error at once", async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(503, { error: { code: 'busy', message: 'the server is playing as many videos as it can at once' } }),
    });
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome' });
    await c.start();
    expect(c.state.phase).toBe('error');
    expect(c.state.channelBusy).toBeFalsy();
    await c.stop();
  });
});
