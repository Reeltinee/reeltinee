import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { RawLimit } from '../api/types';
import { FakeEngine, FakeHls, FakeVideo, json, noContent, routedFetch, ticket } from '../test/fakes';
import {
  FILE_TICK_MS,
  STALL_GRACE_MS,
  NEW_PLAYER_FALLBACK,
  NEW_PLAYER_FILE_FALLBACK,
  NEW_PLAYER_LIVE_START_MS,
  NEW_PLAYER_PAUSED,
  NEW_PLAYER_START_MS,
  GAVE_UP,
  PlaybackController,
  RETRIES_TOTAL,
  RETRY_BACKOFF_MS,
  SOUND_HINT_MS,
  type NewPlayerOptions,
} from './player';
import { PICTURE_CHECK_INTERVAL_MS, PICTURE_CHECK_SAMPLES } from './pictureCheck';
import {
  NEW_PLAYER_KEY,
  NEW_PLAYER_PAUSE_MS,
  loadEngine,
  newPlayerAvailable,
  newPlayerPaused,
  newPlayerStartFailed,
  newPlayerStarted,
  newPlayerWanted,
  prepareNewPlayer,
  setNewPlayerWanted,
  webgpuPossible,
  type FileEngineOptions,
} from './webgpu';

const engineModule = vi.hoisted(() => ({ isSupported: vi.fn(async () => true), primeAudio: vi.fn() }));
vi.mock('/webgpu/reeltinee-webgpu.js', () => ({
  start: vi.fn(),
  isSupported: engineModule.isSupported,
  primeAudio: engineModule.primeAudio,
}));

describe('the new player setting', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    localStorage.clear();
  });

  it('is kept per browser, on unless switched off', () => {
    expect(newPlayerWanted()).toBe(true);
    setNewPlayerWanted(false);
    expect(localStorage.getItem(NEW_PLAYER_KEY)).toBe('off');
    expect(newPlayerWanted()).toBe(false);
    setNewPlayerWanted(true);
    expect(localStorage.getItem(NEW_PLAYER_KEY)).toBe('on');
    expect(newPlayerWanted()).toBe(true);
  });

  it('is on when storage is blocked, and never paused', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('blocked');
    });
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('blocked');
    });
    vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(() => {
      throw new Error('blocked');
    });
    expect(() => setNewPlayerWanted(false)).not.toThrow();
    expect(newPlayerWanted()).toBe(true);
    expect(newPlayerStartFailed()).toBe(false);
    expect(newPlayerStartFailed()).toBe(false);
    expect(() => newPlayerStarted()).not.toThrow();
    expect(newPlayerPaused()).toBe(false);
  });

  it('pauses for a day after two failed starts in a row, until then or until the switch is set', () => {
    vi.useFakeTimers();
    try {
      expect(newPlayerStartFailed()).toBe(false);
      // A start in between: the count begins again.
      newPlayerStarted();
      expect(newPlayerStartFailed()).toBe(false);
      expect(newPlayerPaused()).toBe(false);
      expect(newPlayerStartFailed()).toBe(true);
      expect(newPlayerPaused()).toBe(true);
      expect(newPlayerWanted()).toBe(true);
      vi.advanceTimersByTime(NEW_PLAYER_PAUSE_MS - 1000);
      expect(newPlayerPaused()).toBe(true);
      vi.advanceTimersByTime(1000);
      expect(newPlayerPaused()).toBe(false);
      // After a pause it takes two again.
      expect(newPlayerStartFailed()).toBe(false);
      expect(newPlayerStartFailed()).toBe(true);
      setNewPlayerWanted(false);
      setNewPlayerWanted(true);
      expect(newPlayerPaused()).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });

  it("is not offered by a server without the player's files", async () => {
    Object.defineProperty(window, 'isSecureContext', { value: true, configurable: true });
    Object.defineProperty(navigator, 'gpu', { value: { requestAdapter: async () => ({}) }, configurable: true });
    // A server without them answers with the app's page.
    const fetched = vi.fn(async () => new Response(null, { status: 200, headers: { 'content-type': 'text/html' } }));
    vi.stubGlobal('fetch', fetched);
    try {
      expect(await newPlayerAvailable()).toBe(false);
      expect(fetched).toHaveBeenCalledWith('/webgpu/reeltinee-webgpu.js', { method: 'HEAD' });
    } finally {
      vi.unstubAllGlobals();
      Object.defineProperty(navigator, 'gpu', { value: undefined, configurable: true });
    }
  });

  it('needs a secure context with WebGPU', () => {
    const secure = (on: boolean) => Object.defineProperty(window, 'isSecureContext', { value: on, configurable: true });
    const gpu = (g: unknown) => Object.defineProperty(navigator, 'gpu', { value: g, configurable: true });
    try {
      secure(true);
      gpu(undefined);
      expect(webgpuPossible()).toBe(false);
      gpu({});
      expect(webgpuPossible()).toBe(true);
      secure(false);
      expect(webgpuPossible()).toBe(false);
    } finally {
      delete (window as { isSecureContext?: boolean }).isSecureContext;
      delete (navigator as { gpu?: unknown }).gpu;
    }
  });


  it('is ineligible on a page nobody has touched yet, where audio is blocked', async () => {
    const requestAdapter = vi.fn(async () => ({}));
    Object.defineProperty(window, 'isSecureContext', { value: true, configurable: true });
    Object.defineProperty(navigator, 'gpu', { value: { requestAdapter }, configurable: true });
    Object.defineProperty(navigator, 'userActivation', { value: { hasBeenActive: false }, configurable: true });
    try {
      await expect(loadEngine()).resolves.toBeNull();
      expect(requestAdapter).not.toHaveBeenCalled();
    } finally {
      delete (window as { isSecureContext?: boolean }).isSecureContext;
      delete (navigator as { gpu?: unknown }).gpu;
      delete (navigator as { userActivation?: unknown }).userActivation;
    }
  });

  it('is ineligible without a WebGPU adapter, or when requesting one throws', async () => {
    const secure = (on: boolean) => Object.defineProperty(window, 'isSecureContext', { value: on, configurable: true });
    const requestAdapter = vi.fn(async () => null);
    const gpu = (g: unknown) => Object.defineProperty(navigator, 'gpu', { value: g, configurable: true });
    try {
      secure(true);
      gpu({ requestAdapter });
      await expect(loadEngine()).resolves.toBeNull();
      // High performance first, then the browser's own choice.
      expect(requestAdapter).toHaveBeenCalledTimes(2);
      expect(requestAdapter).toHaveBeenNthCalledWith(1, { powerPreference: 'high-performance' });
      expect(requestAdapter).toHaveBeenNthCalledWith(2);
      requestAdapter.mockRejectedValueOnce(new Error('no adapter'));
      await expect(loadEngine()).resolves.toBeNull();
      expect(requestAdapter).toHaveBeenCalledTimes(3);
      expect(requestAdapter).toHaveBeenNthCalledWith(3, { powerPreference: 'high-performance' });
    } finally {
      delete (window as { isSecureContext?: boolean }).isSecureContext;
      delete (navigator as { gpu?: unknown }).gpu;
    }
  });

  it('checks the adapter again on every load, and gives up when it has gone', async () => {
    vi.resetModules();
    engineModule.isSupported.mockClear();
    const secure = (on: boolean) => Object.defineProperty(window, 'isSecureContext', { value: on, configurable: true });
    const gpu = (g: unknown) => Object.defineProperty(navigator, 'gpu', { value: g, configurable: true });
    const requestAdapter = vi
      .fn()
      .mockResolvedValueOnce({})
      .mockResolvedValueOnce(null)
      .mockResolvedValueOnce(null)
      .mockResolvedValueOnce({});
    try {
      secure(true);
      gpu({ requestAdapter });
      const wgpu = await import('./webgpu');
      await expect(wgpu.loadEngine()).resolves.not.toBeNull();
      expect(requestAdapter).toHaveBeenCalledTimes(1);
      expect(requestAdapter).toHaveBeenNthCalledWith(1, { powerPreference: 'high-performance' });
      // The adapter went away between plays: the cached module is still
      // there, but this load must not use it.
      await expect(wgpu.loadEngine()).resolves.toBeNull();
      expect(requestAdapter).toHaveBeenCalledTimes(3);
      expect(requestAdapter).toHaveBeenNthCalledWith(2, { powerPreference: 'high-performance' });
      expect(requestAdapter).toHaveBeenNthCalledWith(3);
      // It comes back: the module was only imported once.
      await expect(wgpu.loadEngine()).resolves.not.toBeNull();
      expect(requestAdapter).toHaveBeenCalledTimes(4);
      expect(engineModule.isSupported).toHaveBeenCalledTimes(1);
    } finally {
      delete (window as { isSecureContext?: boolean }).isSecureContext;
      delete (navigator as { gpu?: unknown }).gpu;
      vi.resetModules();
    }
  });
});

const HLS_URL = '/api/v1/playback/t1/master.m3u8?exp=9&sig=s';
const RAW = '/api/v1/playback/t1/raw.m3u8?exp=9&sig=r';
const PROBE = '/api/v1/playback/t1/probe?exp=9&sig=p';

describe('the new player audio', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    localStorage.clear();
    engineModule.primeAudio.mockClear();
  });

  it('starts in a tap once it is wanted and loaded, and not otherwise', async () => {
    Object.defineProperty(window, 'isSecureContext', { value: true, configurable: true });
    Object.defineProperty(navigator, 'gpu', { value: {}, configurable: true });
    try {
      setNewPlayerWanted(false);
      prepareNewPlayer();
      document.body.click();
      expect(engineModule.primeAudio).not.toHaveBeenCalled();
      setNewPlayerWanted(true);
      prepareNewPlayer();
      await vi.waitFor(() => expect(engineModule.isSupported).toHaveBeenCalled());
      await new Promise((r) => setTimeout(r, 0));
      document.body.click();
      expect(engineModule.primeAudio).toHaveBeenCalledTimes(1);
      setNewPlayerWanted(false);
      document.body.click();
      expect(engineModule.primeAudio).toHaveBeenCalledTimes(1);
    } finally {
      delete (window as { isSecureContext?: boolean }).isSecureContext;
      delete (navigator as { gpu?: unknown }).gpu;
    }
  });
});

describe('PlaybackController, new player', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    FakeHls.instances = [];
  });
  afterEach(() => {
    vi.useRealTimers();
    localStorage.clear();
  });

  function setup(opts: { wanted?: boolean; raw?: boolean; engine?: FakeEngine | null; extra?: Pick<NewPlayerOptions, 'sample' | 'sound'> } = {}) {
    let n = 0;
    const f = routedFetch({
      'POST /api/v1/playback': (c) => {
        n++;
        const raw = opts.raw !== false && (c.body as { raw?: boolean }).raw;
        return json(201, ticket({ id: 't1', method: 'remux', url: HLS_URL, duration_ms: 0, live: true, ...(raw ? { raw_url: RAW, probe_url: PROBE } : {}) }));
      },
      'POST /api/v1/playback/t1/progress': () => noContent(),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const engine = opts.engine === undefined ? new FakeEngine() : opts.engine;
    const surface = document.createElement('div');
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), {
      item: 'src:c1',
      startMs: 0,
      client: f.client,
      profile: 'chrome',
      loadHls: async () => FakeHls.asClass(),
      noticeMs: 5000,
      newPlayer: { wanted: opts.wanted ?? true, surface: () => surface, load: async () => engine, ...opts.extra },
    });
    return { f, v, c, engine: engine!, surface, posts: () => n };
  }

  it('plays a live channel raw ingest in the new player, which follows the video controls', async () => {
    const { f, v, c, engine, surface } = setup();
    await c.start();
    expect(f.calls[0]!.body).toMatchObject({ item: 'src:c1', raw: true });
    expect(c.state.mode).toBe('webgpu');
    expect(c.state.phase).toBe('ready');
    expect(FakeHls.instances).toHaveLength(0);
    expect(engine.starts[0]).toMatchObject({ container: surface, playlistURL: RAW, probeURL: PROBE });
    const p = engine.players[0]!;
    expect(p.setVolume).toHaveBeenCalledWith(1);
    // The video, without a source, follows the player: play, pause and volume go through it.
    expect(v.src).toBe('');
    expect(v.paused).toBe(false);
    v.pause();
    expect(p.pause).toHaveBeenCalled();
    await v.play();
    expect(p.play).toHaveBeenCalled();
    v.volume = 0.3;
    v.muted = true;
    v.fire('volumechange');
    expect(p.setVolume).toHaveBeenLastCalledWith(0.3);
    expect(p.setMuted).toHaveBeenLastCalledWith(true);
    // A video error isn't the new player's.
    v.fire('error');
    expect(c.state.phase).toBe('ready');
    await c.stop();
    expect(p.stop).toHaveBeenCalled();
  });

  it('rewinds live inside the window the engine reports, and jumps back to live at its end', async () => {
    const engine = new FakeEngine();
    engine.window = { start: 8, end: 114 };
    const { c, v } = setup({ engine });
    await c.start();
    engine.time(114);
    const p = engine.players[0]!;
    expect(c.liveWindow()).toEqual({ start: 8, end: 114, at: 114 });
    // The page follows the engine's clock, as it does a file's.
    const ticks = vi.fn();
    v.addEventListener('timeupdate', ticks);
    vi.advanceTimersByTime(FILE_TICK_MS);
    expect(ticks).toHaveBeenCalled();
    // A seek goes to the engine, never to the server, and stays inside the window.
    c.seekLive(104);
    expect(p.seek).toHaveBeenLastCalledWith(104);
    c.seekLive(-50);
    expect(p.seek).toHaveBeenLastCalledWith(8);
    // Jump to live lands at the window's end, which is already short of the newest segment.
    c.seekLive(Infinity);
    expect(p.seek).toHaveBeenLastCalledWith(114);
    // Before the engine knows its window, there is none to show.
    engine.window = null;
    expect(c.liveWindow()).toBeNull();
    await c.stop();
  });

  it('shows no live window for an engine build without one', async () => {
    const { c, engine } = setup();
    await c.start();
    engine.time(100);
    expect(c.liveWindow()).toBeNull();
    c.seekLive(90);
    expect(engine.players[0]!.seek).not.toHaveBeenCalled();
    await c.stop();
  });

  it("falls back to the usual player, saying so, when the new player can't start", async () => {
    const engine = new FakeEngine();
    engine.fail = new Error('no decoder');
    const { c } = setup({ engine });
    await c.start();
    expect(c.state.mode).toBe('hls.js');
    expect(FakeHls.instances[0]!.loadSource).toHaveBeenCalledWith(HLS_URL);
    expect(c.state.notice).toContain(NEW_PLAYER_FALLBACK);
    expect(c.state.phase).toBe('ready');
    vi.advanceTimersByTime(5000);
    expect(c.state.notice).toBe('');
    // Not tried again this play: a retry asks for no raw ingest.
    await c.retry();
    expect(engine.starts).toHaveLength(1);
    await c.stop();
  });

  it('falls back when the new player gives up (rejoining too often)', async () => {
    const { c, engine, f, surface } = setup();
    await c.start();
    surface.appendChild(document.createElement('canvas'));
    engine.status('playing');
    // Its clock moves, so it really started before it gives up.
    engine.time(1);
    await vi.advanceTimersByTimeAsync(500);
    engine.status('loading');
    expect(c.state.mode).toBe('webgpu');
    engine.status('failed', 'rejoined 3 times');
    // Once it played, the server is asked first whether it still has the ticket (it has).
    await vi.waitFor(() => expect(engine.players[0]!.stop).toHaveBeenCalled());
    expect(surface.children).toHaveLength(0);
    await vi.waitFor(() => expect(FakeHls.instances).toHaveLength(1));
    expect(c.state.mode).toBe('hls.js');
    expect(c.state.notice).toContain(NEW_PLAYER_FALLBACK);
    // The same ticket: no new one.
    expect(f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback')).toHaveLength(1);
    // A late status of the old player changes nothing.
    engine.status('failed');
    expect(FakeHls.instances).toHaveLength(1);
    await c.stop();
  });

  it("falls back when the new player doesn't start playing in time, and stops it if it answers late", async () => {
    const engine = new FakeEngine();
    engine.hang = true;
    const { c } = setup({ engine });
    const started = c.start();
    await vi.waitFor(() => expect(engine.starts).toHaveLength(1));
    expect(c.state.phase).toBe('starting');
    expect(c.state.mode).toBe('webgpu');
    await vi.advanceTimersByTimeAsync(NEW_PLAYER_LIVE_START_MS);
    await started;
    expect(c.state.phase).toBe('ready');
    expect(c.state.mode).toBe('hls.js');
    expect(c.state.notice).toContain(NEW_PLAYER_FALLBACK);
    expect(c.state.notice).toBe(NEW_PLAYER_FALLBACK);
    // The technical reason is only behind the notice's Details.
    expect(c.state.noticeDetail).toContain("it didn't start in time (not opened, status none)");
    engine.release();
    await vi.waitFor(() => expect(engine.players[0]!.stop).toHaveBeenCalled());
    expect(c.state.mode).toBe('hls.js');
    await c.stop();
  });

  it('waits to start a local engine until the receiver lets go', async () => {
    const { c, engine } = setup();
    c.setCasting(true);
    const opening = c.start();
    await vi.waitFor(() => expect(c.state.ticket).toBeTruthy());
    await vi.advanceTimersByTimeAsync(NEW_PLAYER_LIVE_START_MS);
    expect(engine.starts).toHaveLength(0);
    c.setCasting(false);
    await opening;
    expect(engine.starts).toHaveLength(1);
    await c.stop();
  });

  it('pauses a late engine without counting the Cast hold as a failed start', async () => {
    const { c, engine } = setup();
    engine.hang = true;
    const opening = c.start();
    await vi.waitFor(() => expect(engine.starts).toHaveLength(1));
    c.setCasting(true);
    await vi.advanceTimersByTimeAsync(NEW_PLAYER_LIVE_START_MS);
    engine.release();
    await opening;
    expect(engine.players[0]!.pause).toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(NEW_PLAYER_LIVE_START_MS);
    expect(c.state.mode).toBe('webgpu');
    c.setCasting(false);
    await vi.advanceTimersByTimeAsync(NEW_PLAYER_LIVE_START_MS);
    expect(c.state.mode).toBe('hls.js');
    await c.stop();
  });

  it('falls back when the new player starts but never shows a frame', async () => {
    const engine = new FakeEngine();
    const { c } = setup({ engine });
    await c.start();
    expect(c.state.phase).toBe('ready');
    expect(c.state.mode).toBe('webgpu');
    await vi.advanceTimersByTimeAsync(NEW_PLAYER_LIVE_START_MS);
    await vi.waitFor(() => expect(c.state.mode).toBe('hls.js'));
    expect(FakeHls.instances).toHaveLength(1);
    expect(c.state.notice).toContain(NEW_PLAYER_FALLBACK);
    expect(c.state.noticeDetail).toContain("it didn't start in time (opened");
    expect(engine.players[0]!.stop).toHaveBeenCalled();
    await c.stop();
  });

  it("doesn't count 'playing' as started while its clock stays put, and falls back once", async () => {
    const { c, engine, f } = setup();
    await c.start();
    expect(c.state.mode).toBe('webgpu');
    // The player says it plays, but its media clock never moves.
    engine.status('playing');
    await vi.advanceTimersByTimeAsync(NEW_PLAYER_LIVE_START_MS);
    await vi.waitFor(() => expect(FakeHls.instances).toHaveLength(1));
    expect(c.state.mode).toBe('hls.js');
    expect(c.state.notice).toContain(NEW_PLAYER_FALLBACK);
    expect(engine.players[0]!.stop).toHaveBeenCalledTimes(1);
    expect(f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback')).toHaveLength(1);
    // A late failure of the stopped player must not fall back again.
    engine.status('failed', 'too late');
    expect(FakeHls.instances).toHaveLength(1);
    expect(engine.players[0]!.stop).toHaveBeenCalledTimes(1);
    await c.stop();
  });

  it('counts as started once its media clock advances, and keeps playing', async () => {
    const { c, engine } = setup();
    await c.start();
    engine.status('playing');
    engine.time(0.6);
    await vi.advanceTimersByTimeAsync(1000);
    // Past the start deadline, its clock moving: it has started, so no fallback.
    for (let i = 1; i <= NEW_PLAYER_LIVE_START_MS / 1000; i++) {
      engine.time(0.6 + i);
      await vi.advanceTimersByTimeAsync(1000);
    }
    expect(c.state.mode).toBe('webgpu');
    expect(c.state.phase).toBe('ready');
    expect(c.state.notice).toBe('');
    expect(FakeHls.instances).toHaveLength(0);
    expect(engine.players[0]!.stop).not.toHaveBeenCalled();
    await c.stop();
  });

  it("doesn't count a jump in its clock as started", async () => {
    const { c, engine } = setup();
    await c.start();
    engine.status('playing');
    // A live stream's clock moves to the media's own time as it opens.
    engine.time(48.2);
    await vi.advanceTimersByTimeAsync(NEW_PLAYER_LIVE_START_MS);
    await vi.waitFor(() => expect(c.state.mode).toBe('hls.js'));
    expect(c.state.notice).toContain(NEW_PLAYER_FALLBACK);
    await c.stop();
  });

  /** A 16x9 RGBA sample of one color, or with detail. */
  const solidSample = (rgb: [number, number, number]) => {
    const px = new Uint8ClampedArray(16 * 9 * 4);
    for (let i = 0; i < 16 * 9; i++) px.set([...rgb, 255], i * 4);
    return px;
  };
  const pictureSample = () => {
    const px = new Uint8ClampedArray(16 * 9 * 4);
    for (let i = 0; i < 16 * 9; i++) px.set([i, 255 - i, 60, 255], i * 4);
    return px;
  };
  /** Starts it, its clock moving: started after the first poll. */
  async function started(c: PlaybackController, engine: FakeEngine) {
    await c.start();
    engine.status('playing');
    engine.time(0.6);
    await vi.advanceTimersByTimeAsync(500);
  }

  it('falls back when its picture stays solid green while its clock moves (an empty GPU decode)', async () => {
    const sample = vi.fn(async () => solidSample([0, 135, 0]));
    const { c, engine, surface, f } = setup({ extra: { sample } });
    await started(c, engine);
    expect(c.state.mode).toBe('webgpu');
    // The first sample as it starts, inside its box in the surface.
    expect(sample).toHaveBeenCalledTimes(1);
    expect((sample.mock.calls[0] as unknown as [HTMLElement])[0].parentElement).toBe(surface);
    for (let i = 1; i < PICTURE_CHECK_SAMPLES; i++) {
      engine.time(0.6 + i * 0.8);
      await vi.advanceTimersByTimeAsync(PICTURE_CHECK_INTERVAL_MS);
    }
    await vi.waitFor(() => expect(c.state.mode).toBe('hls.js'));
    expect(sample).toHaveBeenCalledTimes(PICTURE_CHECK_SAMPLES);
    expect(engine.players[0]!.stop).toHaveBeenCalled();
    expect(FakeHls.instances[0]!.loadSource).toHaveBeenCalledWith(HLS_URL);
    expect(c.state.notice).toBe(NEW_PLAYER_FALLBACK);
    expect(c.state.noticeDetail).toContain('the picture stayed solid green');
    // The same ticket.
    expect(f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback')).toHaveLength(1);
    await c.stop();
  });

  it('stops checking its picture once it shows one, and keeps playing', async () => {
    const sample = vi.fn(async () => pictureSample());
    const { c, engine } = setup({ extra: { sample } });
    await started(c, engine);
    for (let i = 1; i <= 6; i++) {
      engine.time(0.6 + i);
      await vi.advanceTimersByTimeAsync(1000);
    }
    expect(sample).toHaveBeenCalledTimes(1);
    expect(c.state.mode).toBe('webgpu');
    expect(c.state.notice).toBe('');
    await c.stop();
  });

  it("doesn't fall back on a solid picture whose clock stood still, or one it can't read", async () => {
    for (const read of [async () => solidSample([0, 135, 0]), async () => null]) {
      const sample = vi.fn(read);
      const { c, engine } = setup({ extra: { sample } });
      await started(c, engine);
      // Its clock stops (paused by the viewer, say): no verdict from the picture.
      c.video.pause();
      await vi.advanceTimersByTimeAsync(PICTURE_CHECK_INTERVAL_MS * PICTURE_CHECK_SAMPLES);
      expect(c.state.mode).toBe('webgpu');
      await c.stop();
    }
  });

  it('plays its picture while its sound waits, offers "Tap for sound", and lines the sound up when it comes in', async () => {
    let waiting = true;
    let running: (() => void) | null = null;
    const sound = {
      waiting: () => waiting,
      onRunning: (l: () => void) => {
        running = l;
        return () => {
          running = null;
        };
      },
      resume: vi.fn(),
    };
    const { c, engine } = setup({ extra: { sound } });
    await started(c, engine);
    // Started without its sound: the picture plays, and nothing is offered at once.
    expect(c.state.mode).toBe('webgpu');
    expect(c.state.tapForSound).toBe(false);
    let t = 0.6;
    for (let ms = 0; ms <= SOUND_HINT_MS; ms += 500) {
      engine.time((t += 0.5));
      await vi.advanceTimersByTimeAsync(500);
    }
    expect(c.state.tapForSound).toBe(true);
    // The tap asks for the sound, and the offer goes, not to come back this play.
    c.startSound();
    expect(sound.resume).toHaveBeenCalledTimes(1);
    expect(c.state.tapForSound).toBe(false);
    for (let i = 0; i < 6; i++) {
      engine.time((t += 0.5));
      await vi.advanceTimersByTimeAsync(500);
    }
    expect(c.state.tapForSound).toBe(false);
    // It comes in late: the player is lined up again where it is.
    waiting = false;
    running!();
    expect(engine.players[0]!.seek).toHaveBeenCalledWith(t);
    expect(c.state.mode).toBe('webgpu');
    await c.stop();
    expect(running).toBeNull();
  });

  it('offers no "Tap for sound" while the video is muted, or when the sound runs', async () => {
    let waiting = true;
    const sound = { waiting: () => waiting, onRunning: () => () => {}, resume: vi.fn() };
    const { c, engine, v } = setup({ extra: { sound } });
    await started(c, engine);
    v.muted = true;
    let t = 0.6;
    for (let ms = 0; ms <= SOUND_HINT_MS * 2; ms += 500) {
      engine.time((t += 0.5));
      await vi.advanceTimersByTimeAsync(500);
    }
    expect(c.state.tapForSound).toBe(false);
    v.muted = false;
    for (let ms = 0; ms <= SOUND_HINT_MS; ms += 500) {
      engine.time((t += 0.5));
      await vi.advanceTimersByTimeAsync(500);
    }
    expect(c.state.tapForSound).toBe(true);
    waiting = false;
    engine.time(t + 0.5);
    await vi.advanceTimersByTimeAsync(500);
    expect(c.state.tapForSound).toBe(false);
    expect(engine.players[0]!.seek).not.toHaveBeenCalled();
    await c.stop();
  });

  it('falls back when it keeps loading after it started, not when it recovers', async () => {
    const { c, engine } = setup();
    await c.start();
    engine.status('playing');
    engine.time(1);
    await vi.advanceTimersByTimeAsync(1000);
    // A short rejoin that plays again stays.
    engine.status('loading');
    await vi.advanceTimersByTimeAsync(STALL_GRACE_MS - 1000);
    engine.status('playing');
    for (let i = 1; i <= STALL_GRACE_MS / 1000; i++) {
      engine.time(1 + i);
      await vi.advanceTimersByTimeAsync(1000);
    }
    expect(c.state.mode).toBe('webgpu');
    // One that lasts gives way, once.
    engine.status('loading');
    await vi.advanceTimersByTimeAsync(STALL_GRACE_MS);
    await vi.waitFor(() => expect(c.state.mode).toBe('hls.js'));
    expect(c.state.notice).toContain(NEW_PLAYER_FALLBACK);
    expect(FakeHls.instances).toHaveLength(1);
    expect(engine.players[0]!.stop).toHaveBeenCalledTimes(1);
    await c.stop();
  });

  it('falls back once when its clock stops after it started', async () => {
    const { c, engine } = setup();
    await c.start();
    engine.status('playing');
    engine.time(1);
    await vi.advanceTimersByTimeAsync(1000);
    expect(c.state.mode).toBe('webgpu');
    // It still says it plays, but nothing moves.
    await vi.advanceTimersByTimeAsync(STALL_GRACE_MS + 1000);
    await vi.waitFor(() => expect(c.state.mode).toBe('hls.js'));
    expect(c.state.notice).toContain(NEW_PLAYER_FALLBACK);
    expect(FakeHls.instances).toHaveLength(1);
    expect(engine.players[0]!.stop).toHaveBeenCalledTimes(1);
    await c.stop();
  });

  it('falls back when the new player fails while it starts', async () => {
    const engine = new FakeEngine();
    engine.hang = true;
    const { c } = setup({ engine });
    const started = c.start();
    await vi.waitFor(() => expect(engine.starts).toHaveLength(1));
    engine.status('failed', 'no decoder for the video');
    await started;
    expect(c.state.phase).toBe('ready');
    expect(c.state.mode).toBe('hls.js');
    expect(FakeHls.instances).toHaveLength(1);
    expect(c.state.notice).toContain(NEW_PLAYER_FALLBACK);
    await c.stop();
  });

  it('pauses in this browser at the second failed start in a row, saying so, and asks for no raw meanwhile', async () => {
    const failing = () => {
      const engine = new FakeEngine();
      engine.fail = new Error('no decoder');
      return engine;
    };
    const first = setup({ engine: failing() });
    await first.c.start();
    expect(first.c.state.notice).toContain(NEW_PLAYER_FALLBACK);
    expect(first.c.state.notice).not.toContain(NEW_PLAYER_PAUSED);
    await first.c.stop();
    const second = setup({ engine: failing() });
    await second.c.start();
    expect(second.f.calls[0]!.body).toMatchObject({ raw: true });
    expect(second.c.state.notice).toBe(NEW_PLAYER_FALLBACK + ' ' + NEW_PLAYER_PAUSED);
    expect(second.c.state.noticeDetail).toContain('no decoder');
    expect(newPlayerPaused()).toBe(true);
    await second.c.stop();
    // Paused: straight to the usual player, with nothing said.
    FakeHls.instances = [];
    const third = setup();
    await third.c.start();
    expect((third.f.calls[0]!.body as { raw?: boolean }).raw).toBeUndefined();
    expect(third.engine.starts).toHaveLength(0);
    expect(third.c.state.mode).toBe('hls.js');
    expect(third.c.state.notice).toBe('');
    await third.c.stop();
    // The switch set again ends the pause.
    setNewPlayerWanted(true);
    const fourth = setup();
    await fourth.c.start();
    expect(fourth.f.calls[0]!.body).toMatchObject({ raw: true });
    expect(fourth.c.state.mode).toBe('webgpu');
    await fourth.c.stop();
  });

  it('counts a start that ran out of time, and not a failure once it played', async () => {
    // Played, then gave up: not counted.
    for (let i = 0; i < 2; i++) {
      const { c, engine } = setup();
      await c.start();
      engine.status('playing');
      engine.time(1);
      await vi.advanceTimersByTimeAsync(500);
      engine.status('failed', 'rejoined 3 times');
      await vi.waitFor(() => expect(c.state.notice).toContain(NEW_PLAYER_FALLBACK));
      expect(c.state.notice).not.toContain(NEW_PLAYER_PAUSED);
      await c.stop();
    }
    expect(newPlayerPaused()).toBe(false);
    // One failed start, a start that plays, one more failed start: never two in a row.
    const plays = async (hang: boolean) => {
      const engine = new FakeEngine();
      engine.hang = hang;
      const { c } = setup({ engine });
      const started = c.start();
      await vi.waitFor(() => expect(engine.starts).toHaveLength(1));
      if (!hang) {
        engine.status('playing');
        engine.time(1);
      }
      await vi.advanceTimersByTimeAsync(NEW_PLAYER_LIVE_START_MS);
      await started;
      const notice = c.state.notice + (c.state.noticeDetail ? '\n' + c.state.noticeDetail : '');
      await c.stop();
      return notice;
    };
    expect(await plays(true)).toContain("it didn't start in time");
    expect(await plays(false)).toBe('');
    expect(await plays(true)).not.toContain(NEW_PLAYER_PAUSED);
    expect(newPlayerPaused()).toBe(false);
    expect(await plays(true)).toContain(NEW_PLAYER_PAUSED);
    expect(newPlayerPaused()).toBe(true);
  });

  it('counts a load that takes too long, and not one that says at once it cannot run here', async () => {
    const play = async (load: () => Promise<FakeEngine | null>) => {
      const f = routedFetch({
        'POST /api/v1/playback': () => json(201, ticket({ method: 'remux', url: HLS_URL, live: true })),
        'POST /api/v1/playback/t1/progress': () => noContent(),
        'DELETE /api/v1/playback/t1': () => noContent(),
      });
      const c = new PlaybackController(new FakeVideo().asVideo(), {
        item: 'src:c1',
        startMs: 0,
        client: f.client,
        profile: 'chrome',
        loadHls: async () => FakeHls.asClass(),
        noticeMs: 5000,
        newPlayer: { wanted: true, surface: () => document.createElement('div'), load },
      });
      const started = c.start();
      await vi.advanceTimersByTimeAsync(NEW_PLAYER_START_MS);
      await started;
      expect((f.calls[0]!.body as { raw?: boolean }).raw).toBeUndefined();
      const notice = c.state.notice;
      await c.stop();
      return notice;
    };
    for (let i = 0; i < 3; i++) expect(await play(async () => null)).toBe('');
    expect(newPlayerPaused()).toBe(false);
    expect(await play(() => new Promise(() => {}))).toBe('');
    expect(await play(() => new Promise(() => {}))).toBe(NEW_PLAYER_PAUSED);
    expect(newPlayerPaused()).toBe(true);
  });

  it('uses the usual player, silently, when the new player is off, unserved or unsupported', async () => {
    for (const o of [{ wanted: false }, { raw: false }, { engine: null }]) {
      FakeHls.instances = [];
      const { c, f, engine } = setup(o);
      await c.start();
      expect(c.state.mode).toBe('hls.js');
      expect(c.state.notice).toBe('');
      if (o.wanted === false) expect((f.calls[0]!.body as { raw?: boolean }).raw).toBeUndefined();
      if (engine) expect(engine.starts).toHaveLength(0);
      await c.stop();
    }
  });

  it('turns on with a new ticket and off in place', async () => {
    const { c, engine, posts } = setup({ wanted: false });
    await c.start();
    expect(c.state.mode).toBe('hls.js');
    c.setNewPlayer(true);
    await vi.waitFor(() => expect(c.state.mode).toBe('webgpu'));
    expect(posts()).toBe(2);
    expect(c.newPlayerWanted).toBe(true);
    c.setNewPlayer(false);
    await vi.waitFor(() => expect(c.state.mode).toBe('hls.js'));
    expect(engine.players[0]!.stop).toHaveBeenCalled();
    expect(posts()).toBe(2);
    expect(c.state.notice).toBe('');
    await c.stop();
  });
});

describe('PlaybackController, new player on a film', () => {
  const FILE = (id: string) => `/api/v1/playback/${id}/file?exp=9&sig=f`;
  const VTT = 'WEBVTT\n\n00:01:00.000 --> 00:01:02.000\nHello\n\n00:01:05.000 --> 00:01:06.000\n<i>there</i>\n\n';
  const PICTURE = {
    x: 100, y: 900, width: 400, height: 60, canvas_width: 1920, canvas_height: 1080, aspect: 16 / 9,
    src: 'data:image/png;base64,iVBORw0KGgo=',
  };
  const PICTURE_VTT = `WEBVTT\n\n00:01:00.000 --> 00:01:02.000\n${JSON.stringify(PICTURE)}\n\n` +
    '00:01:03.000 --> 00:01:04.000\n{"not": "a picture"}\n\n';

  beforeEach(() => {
    vi.useFakeTimers();
    FakeHls.instances = [];
  });
  afterEach(() => {
    vi.useRealTimers();
    localStorage.clear();
  });

  /** A server that plays the film from its file for raw (unless refuse), a direct ticket otherwise. */
  function setup(
    opts: {
      refuse?: boolean;
      engine?: FakeEngine | null;
      subtitle?: number;
      startMs?: number;
      item?: string;
      rawLimit?: RawLimit | null;
      lowData?: boolean;
      onStop?: (url: string) => Response | Promise<Response>;
    } = {},
  ) {
    let n = 0;
    const posts: { raw?: boolean; start_ms?: number; audio?: number; subtitle?: number }[] = [];
    const f = routedFetch({
      'POST /api/v1/playback': (c) => {
        const body = c.body as { raw?: boolean; start_ms?: number; audio?: number; subtitle?: number };
        posts.push(body);
        const id = 't' + ++n;
        const raw = body.raw && !opts.refuse;
        return json(
          201,
          ticket({
            id,
            method: raw ? 'direct' : 'remux',
            url: raw ? FILE(id) : `/api/v1/playback/${id}/master.m3u8?exp=9&sig=s`,
            duration_ms: 600_000,
            tracks: {
              audio: [
                { index: 1, label: 'English', codec: 'truehd', selected: body.audio === undefined || body.audio === 1 },
                { index: 2, label: 'French', codec: 'ac3', selected: body.audio === 2 },
              ],
              subtitles: [
                { index: 3, label: 'English', delivery: 'webvtt', url: `/api/v1/playback/${id}/text3.vtt?exp=9&sig=v` },
                raw
                  ? { index: 4, label: 'English (PGS)', delivery: 'picture', url: `/api/v1/playback/${id}/picture4.vtt?exp=9&sig=w`, selected: body.subtitle === 4 }
                  : { index: 4, label: 'English (PGS)', delivery: 'burn-in', selected: body.subtitle === 4 },
              ],
            },
            ...(raw ? { raw_url: FILE(id), probe_url: `/api/v1/playback/${id}/probe?exp=9&sig=p` } : {}),
          }),
        );
      },
      'POST /api/v1/playback/*': () => noContent(),
      'DELETE /api/v1/playback/*': (c) => (opts.onStop ? opts.onStop(c.url) : noContent()),
      'GET /api/v1/playback/*': (c) =>
        new Response(c.url.includes('/picture4.vtt') ? PICTURE_VTT : VTT, { status: 200, headers: { 'Content-Type': 'text/vtt' } }),
    });
    const engine = opts.engine === undefined ? new FakeEngine() : opts.engine;
    const surface = document.createElement('div');
    const v = new FakeVideo();
    const c = new PlaybackController(v.asVideo(), {
      item: opts.item ?? 'src:m1',
      startMs: opts.startMs ?? 90_000,
      ...(opts.rawLimit !== undefined ? { rawLimit: opts.rawLimit } : {}),
      ...(opts.lowData !== undefined ? { lowData: opts.lowData } : {}),
      client: f.client,
      profile: 'chrome',
      loadHls: async () => FakeHls.asClass(),
      noticeMs: 5000,
      ...(opts.subtitle !== undefined ? { subtitle: opts.subtitle } : {}),
      newPlayer: { wanted: true, surface: () => surface, load: async () => engine },
    });
    return { f, v, c, engine: engine!, surface, posts };
  }

  const fileStart = (e: FakeEngine, i = 0) => e.starts[i] as FileEngineOptions;

  it('plays the file from the position in the new player, which keeps the time, seeks and ends', async () => {
    const { f, v, c, engine, posts } = setup();
    await c.start();
    expect(posts[0]).toMatchObject({ raw: true, start_ms: 90_000 });
    expect(c.state.mode).toBe('webgpu');
    expect(c.state.phase).toBe('ready');
    engine.status('playing');
    expect(fileStart(engine)).toMatchObject({ fileURL: FILE('t1'), probeURL: '/api/v1/playback/t1/probe?exp=9&sig=p', startAt: 90, audioTrack: 1 });
    expect(v.src).toBe('');
    expect(v.paused).toBe(false);
    expect(c.positionMs()).toBe(90_000);
    // 'playing' alone isn't a start: its media clock has to move.
    engine.time(90.6);
    await vi.advanceTimersByTimeAsync(500);

    // The page hears of the time as the player keeps it.
    const ticks = vi.fn();
    v.addEventListener('timeupdate', ticks);
    engine.time(100);
    vi.advanceTimersByTime(FILE_TICK_MS);
    expect(ticks).toHaveBeenCalled();
    expect(c.positionMs()).toBe(100_000);

    // A seek is the player's; until it gets there, the position is the target.
    c.seekTo(300_000);
    const p = engine.players[0]!;
    expect(p.seek).toHaveBeenCalledWith(300);
    engine.time(100.2);
    expect(c.positionMs()).toBe(300_000);
    engine.time(300.1);
    expect(c.positionMs()).toBeCloseTo(300_100);

    // Progress goes from its position; a long pause lets go of nothing.
    v.pause();
    expect(p.pause).toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(11 * 60_000);
    const reports = f.calls.filter((x) => x.url === '/api/v1/playback/t1/progress');
    expect(reports.at(-1)!.body).toMatchObject({ position_ms: 300_100, paused: true });
    expect(c.state.phase).toBe('ready');

    // Its end is the item's.
    engine.status('ended');
    await vi.waitFor(() => expect(c.state.phase).toBe('ended'));
    const del = f.calls.find((x) => x.method === 'DELETE');
    expect(del!.url).toContain('/api/v1/playback/t1');
    expect(p.stop).toHaveBeenCalled();
  });

  it('asks for no raw, silently, when the new player can\'t run here', async () => {
    const { c, posts } = setup({ engine: null });
    await c.start();
    expect(posts[0]!.raw).toBeUndefined();
    expect(c.state.mode).toBe('hls.js');
    expect(c.state.notice).toBe('');
    await c.stop();
  });

  it("plays in the usual player, silently, what the server won't play from the file", async () => {
    const { c, engine } = setup({ refuse: true });
    await c.start();
    expect(engine.starts).toHaveLength(0);
    expect(c.state.mode).toBe('hls.js');
    expect(c.state.notice).toBe('');
    await c.stop();
  });

  it("takes a new ticket without raw at the position when the new player can't start", async () => {
    const engine = new FakeEngine();
    engine.fail = new Error('no decoder for the audio');
    const { c, f, posts } = setup({ engine });
    await c.start();
    await vi.waitFor(() => expect(c.state.phase).toBe('ready'));
    expect(posts).toHaveLength(2);
    expect(posts[1]).toMatchObject({ start_ms: 90_000 });
    expect(posts[1]!.raw).toBeUndefined();
    expect(f.calls.find((x) => x.method === 'DELETE')!.url).toContain('/api/v1/playback/t1');
    expect(c.state.ticket!.id).toBe('t2');
    expect(c.state.mode).toBe('hls.js');
    expect(c.state.notice).toContain(NEW_PLAYER_FILE_FALLBACK);
    expect(c.state.notice).not.toContain(NEW_PLAYER_PAUSED);
    // The server hears of it once, with the old ticket and no URL.
    const reports = f.calls.filter((x) => x.url === '/api/v1/player-fallbacks');
    expect(reports).toHaveLength(1);
    expect(reports[0]!.body).toEqual({
      reason: 'start_failed',
      detail: 'no decoder for the audio',
      item: 'src:m1',
      ticket: 't1',
      decode: 'file',
      at_start: true,
    });
    await c.stop();
    // The same film isn't tried in it again on this page: its next play asks for no raw.
    const same = setup({ engine });
    await same.c.start();
    await vi.waitFor(() => expect(same.c.state.phase).toBe('ready'));
    expect(same.posts).toHaveLength(1);
    expect(same.posts[0]!.raw).toBeUndefined();
    expect(engine.starts).toHaveLength(1);
    await same.c.stop();
    // The second failed start in a row (another film) pauses it in this browser.
    const again = setup({ engine, item: 'src:m2' });
    await again.c.start();
    await vi.waitFor(() => expect(again.c.state.phase).toBe('ready'));
    expect(again.c.state.notice).toContain(NEW_PLAYER_FILE_FALLBACK + ' ' + NEW_PLAYER_PAUSED);
    expect(newPlayerPaused()).toBe(true);
    await again.c.stop();
  });

  it('ends the first ticket before taking the next, and closes only the second', async () => {
    const engine = new FakeEngine();
    engine.fail = new Error('no decoder for the audio');
    let finishOld!: () => void;
    const oldStopped = new Promise<Response>((resolve) => {
      finishOld = () => resolve(noContent());
    });
    const { c, f } = setup({
      engine,
      onStop: (url) => (url === '/api/v1/playback/t1' ? oldStopped : noContent()),
    });
    const started = c.start();
    await vi.waitFor(() => expect(f.calls.some((x) => x.method === 'DELETE' && x.url === '/api/v1/playback/t1')).toBe(true));
    // No replacement is asked for until the old ticket has ended.
    expect(f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback')).toHaveLength(1);
    finishOld();
    await started;
    await vi.waitFor(() => expect(c.state.phase).toBe('ready'));
    await vi.advanceTimersByTimeAsync(20_000);
    const replacement = f.calls.findIndex(
      (x) => x.method === 'POST' && x.url === '/api/v1/playback' && !(x.body as { raw?: boolean }).raw,
    );
    expect(replacement).toBeGreaterThan(-1);
    expect(f.calls.filter((x) => x.method === 'DELETE' && x.url === '/api/v1/playback/t1')).toHaveLength(1);
    await c.stop();
    // Nothing more is sent for the old ticket once the new one is playing.
    expect(f.calls.slice(replacement + 1).filter((x) => x.url.includes('/api/v1/playback/t1'))).toHaveLength(0);
    expect(f.calls.filter((x) => x.method === 'DELETE' && x.url === '/api/v1/playback/t2')).toHaveLength(1);
  });

  it('takes a new ticket where it got to when the new player fails while playing', async () => {
    const { c, engine, posts } = setup();
    await c.start();
    engine.time(200);
    engine.status('failed', 'decode error');
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    await vi.waitFor(() => expect(c.state.phase).toBe('ready'));
    expect(posts[1]).toMatchObject({ start_ms: 200_000 });
    expect(posts[1]!.raw).toBeUndefined();
    expect(engine.players[0]!.stop).toHaveBeenCalled();
    expect(c.state.mode).toBe('hls.js');
    await c.stop();
  });

  it('falls back when it does not start playing in time', async () => {
    const engine = new FakeEngine();
    engine.hang = true;
    const { c, posts } = setup({ engine });
    const started = c.start();
    await vi.waitFor(() => expect(engine.starts).toHaveLength(1));
    await vi.advanceTimersByTimeAsync(NEW_PLAYER_START_MS);
    await started;
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    expect(posts[1]!.raw).toBeUndefined();
    engine.release();
    await vi.waitFor(() => expect(engine.players[0]!.stop).toHaveBeenCalled());
    await c.stop();
  });

  it('plays another audio track from a new ticket, in the new player', async () => {
    const { c, engine, posts } = setup();
    await c.start();
    engine.time(120);
    c.setAudio(2);
    await vi.waitFor(() => expect(engine.starts).toHaveLength(2));
    expect(posts[1]).toMatchObject({ raw: true, audio: 2, start_ms: 120_000 });
    expect(fileStart(engine, 1)).toMatchObject({ startAt: 120, audioTrack: 2 });
    await c.stop();
  });

  it('shows its subtitle cue by cue, read from the position, and reads again after a far seek', async () => {
    const { c, engine, f } = setup({ subtitle: 3, startMs: 55_000 });
    await c.start();
    const reads = () => f.calls.filter((x) => x.method === 'GET' && x.url.includes('/text3.vtt'));
    await vi.waitFor(() => expect(reads()).toHaveLength(1));
    expect(reads()[0]!.url).toBe('/api/v1/playback/t1/text3.vtt?exp=9&sig=v&from=55000');
    engine.time(60.5);
    await vi.advanceTimersByTimeAsync(FILE_TICK_MS);
    expect(c.state.subtitleText).toBe('Hello');
    engine.time(65.5);
    vi.advanceTimersByTime(FILE_TICK_MS);
    // A WebVTT cue's markup is read here: the page draws the text as it is (closed captions are never WebVTT).
    expect(c.state.subtitleText).toBe('there');
    engine.time(70);
    vi.advanceTimersByTime(FILE_TICK_MS);
    expect(c.state.subtitleText).toBe('');
    // Within what was read: no new read. Before it: read from there.
    c.seekTo(62_000);
    expect(reads()).toHaveLength(1);
    c.seekTo(10_000);
    await vi.waitFor(() => expect(reads()).toHaveLength(2));
    expect(reads()[1]!.url).toContain('&from=10000');
    // Hidden, it shows nothing.
    c.setSubtitle(null);
    engine.time(60.5);
    vi.advanceTimersByTime(FILE_TICK_MS);
    expect(c.state.subtitleText).toBe('');
    await c.stop();
  });

  it('draws a picture subtitle cue by cue, switches subtitles in place, and burns it in when it falls back', async () => {
    const { c, engine, f, posts } = setup({ subtitle: 4, startMs: 55_000 });
    await c.start();
    expect(posts[0]).toMatchObject({ raw: true, subtitle: 4 });
    expect(c.state.mode).toBe('webgpu');
    const reads = (name: string) => f.calls.filter((x) => x.method === 'GET' && x.url.includes(name));
    await vi.waitFor(() => expect(reads('/picture4.vtt')).toHaveLength(1));
    expect(reads('/picture4.vtt')[0]!.url).toBe('/api/v1/playback/t1/picture4.vtt?exp=9&sig=w&from=55000');
    engine.time(60.5);
    await vi.advanceTimersByTimeAsync(FILE_TICK_MS);
    expect(c.state.subtitlePicture).toEqual(PICTURE);
    expect(c.state.subtitleText).toBe('');
    // A cue that isn't a picture is left out.
    engine.time(63.5);
    vi.advanceTimersByTime(FILE_TICK_MS);
    expect(c.state.subtitlePicture).toBeNull();
    expect(c.state.subtitleText).toBe('');
    // The text track, and back: no new ticket.
    c.setSubtitle(3);
    await vi.waitFor(() => expect(reads('/text3.vtt')).toHaveLength(1));
    engine.time(60.5);
    await vi.advanceTimersByTimeAsync(FILE_TICK_MS);
    expect(c.state.subtitleText).toBe('Hello');
    expect(c.state.subtitlePicture).toBeNull();
    c.setSubtitle(4);
    await vi.waitFor(() => expect(reads('/picture4.vtt')).toHaveLength(2));
    await vi.advanceTimersByTimeAsync(FILE_TICK_MS);
    expect(c.state.subtitlePicture).toEqual(PICTURE);
    expect(c.state.subtitleText).toBe('');
    expect(posts).toHaveLength(1);
    // The usual player burns it in, from a ticket asked for it.
    engine.status('failed', 'decode error');
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    expect(posts[1]).toMatchObject({ subtitle: 4 });
    expect(posts[1]!.raw).toBeUndefined();
    expect(c.state.subtitlePicture).toBeNull();
    await c.stop();
  });

  it('sends what its decode keeps up with here, and nothing where nothing limits it', async () => {
    const limited = setup({ rawLimit: { max_pixel_rate: 1920 * 1080 * 60 } });
    await limited.c.start();
    expect(limited.posts[0]).toMatchObject({ raw: true, raw_limit: { max_pixel_rate: 124_416_000 } });
    await limited.c.stop();
    // jsdom is no iPhone: the device class sets none.
    const free = setup({ item: 'src:m2' });
    await free.c.start();
    expect(free.posts[0]).not.toHaveProperty('raw_limit');
    await free.c.stop();
  });

  it('sends the audio past the table it decodes here (HE-AAC), and none from a build that tells none', async () => {
    const heAAC = new FakeEngine();
    const rawAudio = vi.fn(async () => ['he-aac']);
    Object.assign(heAAC, { rawAudio });
    const decodes = setup({ engine: heAAC, item: 'src:he' });
    await decodes.c.start();
    expect(decodes.posts[0]).toMatchObject({ raw: true, raw_audio: ['he-aac'] });
    await decodes.c.stop();
    // A build without rawAudio, or one whose probe fails: nothing, and the server keeps HE-AAC off it.
    const older = setup({ item: 'src:he2' });
    await older.c.start();
    expect(older.posts[0]).toMatchObject({ raw: true });
    expect(older.posts[0]).not.toHaveProperty('raw_audio');
    await older.c.stop();
    const failing = new FakeEngine();
    Object.assign(failing, { rawAudio: vi.fn(async () => Promise.reject(new Error('probe'))) });
    const failed = setup({ engine: failing, item: 'src:he3' });
    await failed.c.start();
    expect(failed.posts[0]).not.toHaveProperty('raw_audio');
    await failed.c.stop();
  });

  it('asks without raw_audio when the engine never says what it decodes, rather than waiting on it', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const stalled = new FakeEngine();
      Object.assign(stalled, { rawAudio: vi.fn(() => new Promise<string[]>(() => {})) });
      const s = setup({ engine: stalled, item: 'src:he4' });
      const started = s.c.start();
      await vi.advanceTimersByTimeAsync(3000);
      await started;
      expect(s.posts[0]).toMatchObject({ raw: true });
      expect(s.posts[0]).not.toHaveProperty('raw_audio');
      await s.c.stop();
    } finally {
      vi.useRealTimers();
    }
  });

  it("sends low data mode's cap with what its decode keeps up with, so a file over it isn't decoded here", async () => {
    const low = setup({ rawLimit: { max_pixel_rate: 1920 * 1080 * 60 }, lowData: true, item: 'src:low' });
    await low.c.start();
    expect(low.posts[0]).toMatchObject({
      raw: true,
      low_data: true,
      max_height: 720,
      raw_limit: { max_pixel_rate: 124_416_000, max_height: 720, max_bitrate: 4_000_000 },
    });
    expect(low.c.state.lowData).toBe(true);
    await low.c.stop();
    // Off: no cap, as before.
    const off = setup({ item: 'src:low2', lowData: false });
    await off.c.start();
    expect(off.posts[0]).not.toHaveProperty('raw_limit');
    expect(off.posts[0]).not.toHaveProperty('low_data');
    await off.c.stop();
  });

  it("doesn't try a film it fell behind on again, until the viewer turns it on", async () => {
    const { c, engine, posts } = setup();
    await c.start();
    engine.time(91);
    await vi.advanceTimersByTimeAsync(500);
    engine.status('failed', 'session pipeline-error: Custom video decoding remained behind the playback clock');
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t2'));
    expect(posts[1]!.raw).toBeUndefined();
    await c.stop();
    // The next play of the film goes straight to the usual player.
    const again = setup({ engine });
    await again.c.start();
    expect(again.posts[0]!.raw).toBeUndefined();
    expect(engine.starts).toHaveLength(1);
    // Turned on in that play, it is tried again.
    again.c.setNewPlayer(true);
    await vi.waitFor(() => expect(again.posts).toHaveLength(2));
    expect(again.posts[1]).toMatchObject({ raw: true });
    await vi.waitFor(() => expect(engine.starts).toHaveLength(2));
    await again.c.stop();
  });

  it('falls behind, then the usual player fails: a few tickets, each ended once, then a clear error', async () => {
    const stops: string[] = [];
    const { c, v, engine, posts, f } = setup({ onStop: (url) => (stops.push(url.split('/')[4]!), noContent()) });
    await c.start();
    // No frame shows in the usual player.
    v.readyState = 0;
    engine.time(91);
    await vi.advanceTimersByTimeAsync(500);
    engine.status('failed', 'session pipeline-error: Custom video decoding remained behind the playback clock');
    await vi.waitFor(() => expect(c.state.mode).toBe('hls.js'));
    const mediaError = () =>
      FakeHls.instances.at(-1)!.emit(FakeHls.Events.ERROR, { fatal: true, type: 'mediaError', details: 'bufferAppendError' });
    // The browser takes none of it: the same converted, after a wait.
    mediaError();
    await vi.advanceTimersByTimeAsync(RETRY_BACKOFF_MS);
    await vi.waitFor(() => expect(c.state.ticket?.id).toBe('t3'));
    expect(posts[2]).toMatchObject({ convert: true });
    mediaError();
    expect(c.state.phase).toBe('error');
    // Try again, again and again.
    for (let i = 0; i < 20; i++) {
      if (c.state.phase === 'error' && c.state.retryable) void c.retry();
      await vi.advanceTimersByTimeAsync(4000);
      if (c.state.phase === 'ready') mediaError();
    }
    expect(posts).toHaveLength(RETRIES_TOTAL);
    expect(c.state.error).toBe(GAVE_UP);
    expect(c.state.retryable).toBe(false);
    await c.stop();
    expect(stops.sort()).toEqual(['t1', 't2', 't3', 't4']);
    // The usual player's failures were reported, each ticket's once.
    const reports = f.calls.filter((x) => x.url === '/api/v1/player-reports').map((x) => x.body as { player?: string; ticket?: string });
    expect(reports.filter((r) => r.player === 'usual').map((r) => r.ticket)).toEqual(['t2', 't3', 't4']);
    expect(reports.find((r) => r.player === undefined)).toMatchObject({ ticket: 't1', item: 'src:m1' });
  });

  it('turns off with a new ticket at the position', async () => {
    const { c, engine, posts } = setup();
    await c.start();
    engine.time(130);
    c.setNewPlayer(false);
    await vi.waitFor(() => expect(c.state.mode).toBe('hls.js'));
    expect(posts[1]).toMatchObject({ start_ms: 130_000 });
    expect(posts[1]!.raw).toBeUndefined();
    expect(engine.players[0]!.stop).toHaveBeenCalled();
    await c.stop();
  });
});

describe('failureDetail', () => {
  it('names the error and its causes', async () => {
    const { failureDetail } = await import('./player');
    const inner = new TypeError('createImageBitmap failed');
    expect(failureDetail(new Error('decoder open', { cause: inner }))).toBe('decoder open ← TypeError: createImageBitmap failed');
    expect(failureDetail('ineligible: hdr')).toBe('ineligible: hdr');
    expect(failureDetail({ code: 3 })).toBe('{"code":3}');
    expect(failureDetail(undefined)).toBe('unknown error');
  });
});

describe('shortReason', () => {
  it('keeps the ends of a long reason', async () => {
    const { shortReason } = await import('./player');
    expect(shortReason('short')).toBe('short');
    const long = `head ${'x'.repeat(5000)} tail`;
    const short = shortReason(long);
    expect(short.length).toBeLessThan(900);
    expect(short.startsWith('head ')).toBe(true);
    expect(short.endsWith(' tail')).toBe(true);
  });
});
