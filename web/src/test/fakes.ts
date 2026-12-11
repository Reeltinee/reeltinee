// Fakes for the player's tests: a fetch that answers by route, a <video>
// stand-in, an hls.js stand-in and a stand-in for the new player.

import { vi } from 'vitest';
import { Client } from '../api/client';
import type { Ticket } from '../api/types';
import type { HlsClass } from '../lib/player';
import type { Engine, EngineOptions, EnginePlayer } from '../lib/webgpu';

export interface Call {
  method: string;
  url: string;
  body: unknown;
  keepalive: boolean;
}

type Handler = (c: Call) => Response | Promise<Response>;

/** A fetch that answers "METHOD /path" routes (query ignored), in order of registration. */
export function routedFetch(routes: Record<string, Handler>) {
  const calls: Call[] = [];
  const fn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const u = String(input);
    const c: Call = {
      method: init?.method ?? 'GET',
      url: u,
      body: typeof init?.body === 'string' ? JSON.parse(init.body) : undefined,
      keepalive: !!init?.keepalive,
    };
    calls.push(c);
    const path = u.split('?')[0]!;
    for (const [k, h] of Object.entries(routes)) {
      const [m, p] = k.split(' ');
      if (m === c.method && (p === path || (p!.endsWith('*') && path.startsWith(p!.slice(0, -1))))) return h(c);
    }
    throw new Error('unexpected request ' + c.method + ' ' + u);
  });
  return { client: new Client({ fetch: fn as unknown as typeof fetch }), calls, fetch: fn as unknown as typeof fetch };
}

export const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
export const noContent = () => new Response(null, { status: 204 });

export function ticket(over: Partial<Ticket> = {}): Ticket {
  return {
    id: 't1',
    method: 'direct',
    url: '/api/v1/playback/t1/file?exp=9&sig=s',
    start_offset_ms: 0,
    duration_ms: 600_000,
    tracks: { audio: [], subtitles: [] },
    reasons: [],
    ...over,
  };
}

/** Enough of an HTMLVideoElement for the controller. */
export class FakeVideo extends EventTarget {
  currentTime = 0;
  paused = true;
  ended = false;
  volume = 1;
  muted = false;
  src = '';
  nativeHls = false;
  readyState = 4;
  play = vi.fn(async () => {
    if (this.paused) {
      this.paused = false;
      this.dispatchEvent(new Event('play'));
    }
  });
  pause = vi.fn(() => {
    if (!this.paused) {
      this.paused = true;
      this.dispatchEvent(new Event('pause'));
    }
  });
  load = vi.fn();
  removeAttribute = vi.fn((name: string) => {
    if (name === 'src') this.src = '';
  });
  readonly textTracks = new FakeTextTrackList();
  addTextTrack = vi.fn((kind: string, label: string, language: string) => {
    const t = new FakeTextTrack(kind, label, language);
    this.textTracks.push(t);
    return t;
  });
  /** A track the player adds itself (hls.js's or Safari's closed captions), announced as a browser does. */
  addOwnTrack(kind: string, label: string, mode: TextTrackMode = 'hidden'): FakeTextTrack {
    const t = new FakeTextTrack(kind, label, '');
    t.mode = mode;
    this.textTracks.push(t);
    this.textTracks.dispatchEvent(new Event('addtrack'));
    return t;
  }
  canPlayType = vi.fn((t: string) => (this.nativeHls && t === 'application/vnd.apple.mpegurl' ? 'maybe' : ''));
  fire(type: string) {
    this.dispatchEvent(new Event(type));
  }
  asVideo(): HTMLVideoElement {
    return this as unknown as HTMLVideoElement;
  }
}

/** A video's text tracks: an array that also fires addtrack and change, as a TextTrackList. */
export class FakeTextTrackList extends Array<FakeTextTrack> {
  private readonly events = new EventTarget();
  addEventListener(type: string, fn: EventListenerOrEventListenerObject) {
    this.events.addEventListener(type, fn);
  }
  removeEventListener(type: string, fn: EventListenerOrEventListenerObject) {
    this.events.removeEventListener(type, fn);
  }
  dispatchEvent(e: Event): boolean {
    return this.events.dispatchEvent(e);
  }
}

/** Enough of a TextTrack: its mode and cues. */
export class FakeTextTrack {
  mode: TextTrackMode = 'disabled';
  cues: { startTime: number; endTime: number; text: string }[] = [];
  constructor(
    readonly kind: string,
    readonly label: string,
    readonly language: string,
  ) {}
  addCue(c: { startTime: number; endTime: number; text: string }) {
    this.cues.push(c);
  }
  removeCue(c: unknown) {
    this.cues = this.cues.filter((x) => x !== c);
  }
}

/** A VTTCue stand-in for jsdom, which has none. */
export class FakeVTTCue {
  constructor(
    readonly startTime: number,
    readonly endTime: number,
    readonly text: string,
  ) {}
}

/** An hls.js stand-in that records calls and lets a test fire its events. */
export class FakeHls {
  static Events = {
    MANIFEST_PARSED: 'hlsManifestParsed',
    ERROR: 'hlsError',
    FRAG_LOADING: 'hlsFragLoading',
    FRAG_BUFFERED: 'hlsFragBuffered',
    FRAG_LOADED: 'hlsFragLoaded',
  };
  static instances: FakeHls[] = [];
  static isSupported() {
    return true;
  }
  config: unknown;
  private handlers = new Map<string, ((e: string, d: unknown) => void)[]>();
  loadSource = vi.fn();
  attachMedia = vi.fn();
  startLoad = vi.fn();
  stopLoad = vi.fn();
  destroy = vi.fn();
  constructor(config: unknown) {
    this.config = config;
    FakeHls.instances.push(this);
  }
  on(e: string, fn: (e: string, d: unknown) => void) {
    this.handlers.set(e, [...(this.handlers.get(e) ?? []), fn]);
  }
  emit(e: string, data: unknown = {}) {
    for (const fn of this.handlers.get(e) ?? []) fn(e, data);
  }
  static asClass(): HlsClass {
    return FakeHls as unknown as HlsClass;
  }
}

/** The new player (reeltinee-webgpu.js): records its starts; fail makes start throw. */
export class FakeEngine implements Engine {
  starts: EngineOptions[] = [];
  /** Each player's time, in seconds. */
  times: { s: number }[] = [];
  players: (EnginePlayer & { [K in keyof EnginePlayer]: ReturnType<typeof vi.fn> })[] = [];
  fail: Error | null = null;
  /** A live player's window (a build with live rewind) when set; undefined leaves liveWindow out, as older builds do. */
  window: { start: number; end: number } | null | undefined = undefined;
  /** start answers only once it plays: hang keeps it from answering until release. */
  hang = false;
  private waiting: (() => void)[] = [];
  supported = true;
  isSupported = vi.fn(async () => this.supported);
  start = vi.fn(async (o: EngineOptions) => {
    this.starts.push(o);
    if (this.fail) throw this.fail;
    // A file plays from startAt; a test moves it with time.
    const at = { s: 'startAt' in o ? (o.startAt ?? 0) : 0 };
    this.times.push(at);
    const p = {
      stop: vi.fn(),
      pause: vi.fn(),
      play: vi.fn(async () => {}),
      setMuted: vi.fn(),
      setVolume: vi.fn(),
      // Getting there takes a while: a test moves the time.
      seek: vi.fn(),
      currentTime: vi.fn(() => at.s),
      duration: vi.fn(() => null),
      ...(this.window !== undefined && !('fileURL' in o) ? { liveWindow: vi.fn(() => this.window ?? null) } : {}),
    };
    this.players.push(p);
    if (this.hang) await new Promise<void>((r) => this.waiting.push(r));
    return p;
  });
  /** Moves the last player's time to s seconds. */
  time(s: number) {
    this.times[this.times.length - 1]!.s = s;
  }
  /** Lets hung starts answer. */
  release() {
    for (const r of this.waiting.splice(0)) r();
  }
  /** Reports a status as the player does. */
  status(s: 'ended' | 'failed' | 'loading' | 'paused' | 'playing', detail: string | null = null) {
    this.starts[this.starts.length - 1]!.onStatus?.(s, detail);
  }
  /** Says which closed captions show, as the player does when they change. */
  captions(text: string) {
    this.starts[this.starts.length - 1]!.onCaptions?.(text);
  }
}
