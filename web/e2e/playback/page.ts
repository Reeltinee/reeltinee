import { Client } from '../../src/api/client';
import type { Ticket } from '../../src/api/types';
import { classifyPixels, samplePicture } from '../../src/lib/pictureCheck';
import { PlaybackController, type PlayerState } from '../../src/lib/player';
import { loadEngine, newPlayerSound, primeNewPlayer } from '../../src/lib/webgpu';

/**
 * Plays one fixture through the web app's own PlaybackController, as the
 * player page does, with an API client whose POST /playback answers the
 * fixture's ticket: in hls.js (or the file in the video element), or with
 * engine set in the Reeltinee engine (WebGPU), as the page wires it. The
 * test arms a play (armFixture) and starts it with a click on #go, a real
 * gesture, as a viewer's press of play is. What it reads back is window.fx.
 */
export interface FixtureResult {
  firstFrameMs: number | null;
  /** Video: decoded audio bytes; engine: 0 (see audioPeak). */
  audioBytes: number;
  /** The loudest sample the engine's audio sent to the speakers (engine only). */
  audioPeak: number;
  videoFrames: number;
  currentTime: number;
  width: number;
  height: number;
  picture: string;
  /** How long the engine's audio has been sounding, in ms (engine only). */
  soundMs: number;
  phase: string;
  mode: string | null;
  error: string;
  requests: string[];
}

export interface PlayOptions {
  engine?: boolean;
  /** A catch-up program: the ticket is a copy only the engine plays. */
  catchup?: boolean;
}

declare global {
  interface Window {
    armFixture: (ticket: Partial<Ticket>, opts?: PlayOptions) => void;
    fx: FixtureResult;
  }
}

// The engine's sound: an analyser beside whatever its audio worklet feeds.
let peak = 0;
let soundMs = 0;
const analysers: AnalyserNode[] = [];
const connect = AudioNode.prototype.connect as (this: AudioNode, ...a: unknown[]) => unknown;
AudioNode.prototype.connect = function (this: AudioNode, ...args: unknown[]) {
  if (typeof AudioWorkletNode !== 'undefined' && this instanceof AudioWorkletNode && !analysers.some((a) => a.context === this.context)) {
    const a = this.context.createAnalyser();
    a.fftSize = 2048;
    connect.call(this, a);
    analysers.push(a);
  }
  return connect.apply(this, args);
} as typeof AudioNode.prototype.connect;
setInterval(() => {
  const buf = new Float32Array(2048);
  let now = 0;
  for (const a of analysers) {
    a.getFloatTimeDomainData(buf);
    for (const x of buf) now = Math.max(now, Math.abs(x));
  }
  peak = Math.max(peak, now);
  if (now > 0.02) soundMs += 50;
}, 50);

let armed: { ticket: Partial<Ticket>; opts: PlayOptions } | null = null;
window.armFixture = (ticket, opts = {}) => {
  armed = { ticket, opts };
};
document.getElementById('go')!.addEventListener('click', () => {
  if (!armed) return;
  if (armed.opts.engine) primeNewPlayer();
  play(armed.ticket, armed.opts);
});

function play(fields: Partial<Ticket>, opts: PlayOptions) {
  const ticket: Ticket = {
    id: 'fx',
    method: 'remux',
    url: '',
    start_offset_ms: 0,
    duration_ms: 0,
    live: false,
    tracks: { audio: [], subtitles: [] },
    reasons: [],
    ...fields,
  } as Ticket;
  const requests: string[] = [];
  const client = new Client({
    fetch: async (input, init) => {
      const url = String(input);
      requests.push((init?.method ?? 'GET') + ' ' + url);
      if (url.endsWith('/api/v1/playback') && init?.method === 'POST') {
        return new Response(JSON.stringify(ticket), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      return new Response(null, { status: 204 });
    },
  });
  const stage = document.getElementById('stage')!;
  const video = document.getElementById('v') as HTMLVideoElement;
  const began = performance.now();
  const fx: FixtureResult = {
    firstFrameMs: null, audioBytes: 0, audioPeak: 0, videoFrames: 0, currentTime: 0, width: 0, height: 0,
    picture: '', soundMs: 0, phase: 'starting', mode: null, error: '', requests,
  };
  window.fx = fx;
  if (!opts.engine) {
    video.requestVideoFrameCallback(() => {
      fx.firstFrameMs ??= Math.round(performance.now() - began);
    });
  }
  let c: PlaybackController | null = null;
  const read = (s?: PlayerState) => {
    if (s) {
      fx.phase = s.phase;
      fx.mode = s.mode;
      fx.error = s.error;
    }
    const v = video as HTMLVideoElement & { webkitAudioDecodedByteCount?: number };
    fx.audioBytes = v.webkitAudioDecodedByteCount ?? 0;
    fx.audioPeak = peak;
    fx.soundMs = soundMs;
    fx.videoFrames = video.getVideoPlaybackQuality().totalVideoFrames;
    fx.currentTime = fx.mode === 'webgpu' && c ? c.positionMs() / 1000 : video.currentTime;
    fx.width = video.videoWidth;
    fx.height = video.videoHeight;
  };
  setInterval(() => read(), 100);
  if (opts.engine) {
    // The engine draws on a canvas: its first picture is the first sample
    // of it that isn't one flat color (lib/pictureCheck.ts, as the player's
    // own check reads it).
    const look = () => {
      if (fx.firstFrameMs !== null) return;
      void samplePicture(stage).then((px) => {
        const kind = px ? classifyPixels(px).kind : 'none';
        fx.picture = kind;
        if (kind === 'picture') fx.firstFrameMs ??= Math.round(performance.now() - began);
        else setTimeout(look, 250);
      });
    };
    setTimeout(look, 250);
  }
  c = new PlaybackController(video, {
    item: 'fixture:' + (fields.id ?? 'fx'),
    startMs: 0,
    client,
    profile: 'chrome',
    onChange: read,
    progressEveryMs: 60_000,
    ...(opts.catchup ? { catchup: { start: new Date(Date.now() - 3_600_000).toISOString() } } : {}),
    ...(opts.engine
      ? { newPlayer: { wanted: true, surface: () => stage, load: loadEngine, sample: samplePicture, sound: newPlayerSound } }
      : {}),
  });
  void c.start();
}
