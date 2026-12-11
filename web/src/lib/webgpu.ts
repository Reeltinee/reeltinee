// The new player: Reeltinee's WebGPU player (webgpu/ in the repository,
// built from alchemyyy/WebGPU-Player), which decodes a live channel's raw
// ingest, or a movie's or an episode's original file, in the browser and
// draws it with WebGPU. It is not
// part of this build: the server image carries its prebuilt files under
// /webgpu/ (server-image.yml), and the app imports them at run time, so a
// build or server without them simply has no new player.
//
// It is the player a play starts in unless the viewer switched it off (the
// account's new_player preference, mirrored per browser); it runs only in
// a secure context with WebGPU, once its files load and find an adapter,
// and anywhere else the usual player plays with nothing said. A browser
// where it failed to start on NEW_PLAYER_START_FAILURES plays in a row
// leaves it out for NEW_PLAYER_PAUSE_MS, so a device it can't start on
// doesn't wait for it at every play.

import { audioWaiting, guardAudioResume, onAudioRunning, preferPlaybackAudio, resumeAudio } from './audioStart';

/** Where the viewer's choice is kept, per browser: 'off', or 'on' (or nothing) for on. */
export const NEW_PLAYER_KEY = 'reeltinee.newPlayer';
/** Where this browser's failed starts in a row, and its pause, are kept. */
const NEW_PLAYER_STARTS_KEY = NEW_PLAYER_KEY + '.starts';
/** The failed starts in a row that pause the new player in a browser. */
export const NEW_PLAYER_START_FAILURES = 2;
/** How long that pause lasts. */
export const NEW_PLAYER_PAUSE_MS = 24 * 60 * 60 * 1000;

/** The player's module and style sheet, served by the Go server. */
export const ENGINE_URL = '/webgpu/reeltinee-webgpu.js';
export const ENGINE_CSS = '/webgpu/reeltinee-webgpu.css';

/** 'ended' comes only from a file. */
export type EngineStatus = 'ended' | 'failed' | 'loading' | 'paused' | 'playing';

interface CommonOptions {
  container: HTMLElement;
  /** The server-side probe (ticket.probe_url); the player adds kind=streams|frame. */
  probeURL: string;
  /** 'failed' is final: the player gave up (it couldn't start, or rejoined too often). */
  onStatus?: (status: EngineStatus, detail: string | null) => void;
  /**
   * The closed captions showing, whenever they change: CEA-608 CC1 the
   * player reads from the video ('' for none; rows on their own lines).
   * Absent from builds before 1.1.0, which call nothing.
   */
  onCaptions?: (text: string) => void;
}

export interface LiveEngineOptions extends CommonOptions {
  /** The live session's raw MPEG-TS playlist (ticket.raw_url). */
  playlistURL: string;
}

export interface FileEngineOptions extends CommonOptions {
  /** The item's original file, read in byte ranges (ticket.raw_url). */
  fileURL: string;
  /** Where to start, in seconds of the file's time. */
  startAt?: number;
  /** The audio track's stream index (ticket.tracks.audio[].index). */
  audioTrack?: number;
}

export type EngineOptions = LiveEngineOptions | FileEngineOptions;

export interface EnginePlayer {
  stop(): void;
  pause(): void;
  play(): Promise<void>;
  setMuted(muted: boolean): void;
  setVolume(volume: number): void;
  /** Absent from a build before files played. */
  seek?(seconds: number): void;
  currentTime?(): number;
  duration?(): number | null;
  /**
   * A live stream's window it can seek in, in seconds of currentTime()'s
   * time, ending where it joins live; null for a file or before it knows.
   * Absent from builds before live rewind, which play live at the edge.
   */
  liveWindow?(): { start: number; end: number } | null;
}

/** What reeltinee-webgpu.js exports. */
export interface Engine {
  isSupported(): Promise<boolean>;
  start(options: EngineOptions): Promise<EnginePlayer>;
  /** Starts its audio; called in a tap (absent from older builds). */
  primeAudio?(): void;
  /** A short note on its state, for a start that ran out of time. */
  diagnostics?(): string;
  /** Audio past the server's table it decodes in this browser, sent as raw_audio (absent from older builds). */
  rawAudio?(): Promise<string[]>;
}

/** Whether the new player is on in this browser: it is unless the viewer switched it off. */
export function newPlayerWanted(): boolean {
  try {
    return localStorage.getItem(NEW_PLAYER_KEY) !== 'off';
  } catch {
    return true;
  }
}

/** Keeps the viewer's choice; a choice either way ends this browser's pause. */
export function setNewPlayerWanted(on: boolean) {
  try {
    localStorage.setItem(NEW_PLAYER_KEY, on ? 'on' : 'off');
    localStorage.removeItem(NEW_PLAYER_STARTS_KEY);
  } catch {
    // Not kept: it applies to this play only.
  }
}

/** This browser's failed starts in a row, and when its pause ends (0 for none). */
function startFailures(): { failed: number; until: number } {
  try {
    const v = JSON.parse(localStorage.getItem(NEW_PLAYER_STARTS_KEY) ?? 'null') as { failed?: unknown; until?: unknown } | null;
    return { failed: typeof v?.failed === 'number' ? v.failed : 0, until: typeof v?.until === 'number' ? v.until : 0 };
  } catch {
    return { failed: 0, until: 0 };
  }
}

/** Whether the new player is left out here for now, after failing to start. */
export function newPlayerPaused(): boolean {
  const { until } = startFailures();
  // A pause that ends further off than one lasts is a changed clock's: it is over.
  return until > Date.now() && until <= Date.now() + NEW_PLAYER_PAUSE_MS;
}

/** Counts a play the new player failed to start; true when that pauses it here. */
export function newPlayerStartFailed(): boolean {
  const failed = startFailures().failed + 1;
  const paused = failed >= NEW_PLAYER_START_FAILURES;
  try {
    localStorage.setItem(NEW_PLAYER_STARTS_KEY, JSON.stringify({ failed: paused ? 0 : failed, until: paused ? Date.now() + NEW_PLAYER_PAUSE_MS : 0 }));
  } catch {
    // Not kept: the next play tries it again.
    return false;
  }
  return paused;
}

/** The new player started: its failed starts no longer count. */
export function newPlayerStarted() {
  try {
    localStorage.removeItem(NEW_PLAYER_STARTS_KEY);
  } catch {
    // Nothing was kept.
  }
}

/** Whether this page could run it at all: a secure context with WebGPU. */
export function webgpuPossible(): boolean {
  try {
    return window.isSecureContext === true && !!(navigator as { gpu?: unknown }).gpu;
  } catch {
    return false;
  }
}

/**
 * Whether WebGPU here has an adapter now: without one the player can't
 * run. It asks as the engine does (high performance first), and falls
 * back to the browser's own choice when that one is refused.
 */
async function adapterAvailable(): Promise<boolean> {
  const gpu = (navigator as { gpu?: { requestAdapter?: (options?: { powerPreference?: string }) => Promise<unknown | null> } }).gpu;
  if (typeof gpu?.requestAdapter !== 'function') return false;
  try {
    if (await gpu.requestAdapter({ powerPreference: 'high-performance' })) return true;
    return !!(await gpu.requestAdapter());
  } catch {
    return false;
  }
}

/** The engine's imported module, kept once it loads and can run. */
let moduleLoading: Promise<Engine | null> | null = null;
/** The same, once loaded, for a tap's handler, which can't wait. */
let loaded: Engine | null = null;

/** Imports and checks the engine once per page; a failed load is asked again. */
async function loadEngineModule(): Promise<Engine | null> {
  moduleLoading ??= (async () => {
    try {
      // Before the engine makes its AudioContext: its resume may not hold up the picture (audioStart.ts).
      guardAudioResume();
      preferPlaybackAudio();
      const m = (await import(/* @vite-ignore */ ENGINE_URL)) as Partial<Engine>;
      if (typeof m.start !== 'function' || typeof m.isSupported !== 'function') return null;
      if (!(await m.isSupported())) return null;
      addStyle();
      loaded = m as Engine;
      return loaded;
    } catch {
      return null;
    }
  })();
  const engine = await moduleLoading;
  // A failed load is asked again on the next call; one that works is kept.
  if (!engine) moduleLoading = null;
  return engine;
}

/**
 * The player, when this page could run it and WebGPU has an adapter now;
 * null otherwise (no files on this server, no adapter, or a failed load,
 * which is asked again on the next call). The module is loaded once, but
 * the adapter is checked on every call: a browser's adapter can come and
 * go without the page reloading.
 */
export async function loadEngine(): Promise<Engine | null> {
  if (!webgpuPossible()) return null;
  // Its audio needs an AudioContext, which a page nobody has touched yet
  // (a reload that starts playing by itself) can't start, and it gives up
  // without audio: such a page plays in the usual player.
  if ((navigator as { userActivation?: { hasBeenActive: boolean } }).userActivation?.hasBeenActive === false) return null;
  // A browser may have WebGPU but no adapter (a blocked or absent GPU).
  // Check before the engine is imported, so no raw ticket is ever asked.
  if (!(await adapterAvailable())) return null;
  return loadEngineModule();
}

/**
 * Whether the new player could be offered here: its files are on this
 * server and WebGPU has an adapter. Nothing of the player is downloaded
 * to find out.
 */
export async function newPlayerAvailable(): Promise<boolean> {
  return webgpuPossible() && (await filesPresent()) && (await adapterAvailable());
}

/** Whether this server has the player's files; asked once, a failed ask again. */
let filesAsked: Promise<boolean> | null = null;

function filesPresent(): Promise<boolean> {
  filesAsked ??= (async () => {
    try {
      // A server without them answers with the app's page, not a script.
      const r = await fetch(ENGINE_URL, { method: 'HEAD' });
      return r.ok && /javascript/i.test(r.headers.get('content-type') ?? '');
    } catch {
      filesAsked = null;
      return false;
    }
  })();
  return filesAsked;
}

const GESTURES = ['click', 'touchend', 'keydown'] as const;
let gesturesWatched = false;

function onGesture() {
  if (newPlayerWanted() && !newPlayerPaused()) primeNewPlayer();
}

/** Starts the loaded player's audio, or a playing one's that waits; call it in a tap's handler. */
export function primeNewPlayer() {
  preferPlaybackAudio();
  try {
    loaded?.primeAudio?.();
  } catch {
    // Without it, it starts as before.
  }
  resumeAudio();
}

/**
 * The new player's sound, for the page: whether it waits for its
 * AudioContext to run (the picture plays meanwhile), when it starts, and
 * asking it again in a tap.
 */
export const newPlayerSound = { waiting: audioWaiting, onRunning: onAudioRunning, resume: primeNewPlayer };

/**
 * Where the new player is on and not paused, loads it ahead and starts its
 * audio on each tap or key: Safari starts audio only in a user gesture,
 * and the player itself starts after its ticket loads, outside the tap
 * that asked for it. Called as the app starts and when the player is
 * turned on; it does nothing otherwise.
 */
export function prepareNewPlayer() {
  if (!newPlayerWanted() || newPlayerPaused() || !webgpuPossible()) return;
  if (!gesturesWatched) {
    gesturesWatched = true;
    for (const g of GESTURES) document.addEventListener(g, onGesture, { capture: true, passive: true });
  }
  // The module only: loadEngine waits for a tap, and this is for the first.
  void loadEngineModule();
}

function addStyle() {
  if (document.querySelector('link[data-webgpu-player]')) return;
  const l = document.createElement('link');
  l.rel = 'stylesheet';
  l.href = ENGINE_CSS;
  l.dataset.webgpuPlayer = '';
  document.head.appendChild(l);
}
