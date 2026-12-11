// Reeltinee's host for the WebGPU player engine: plays a live session's raw ingest playlist (MPEG-TS segments), or a movie's
// or an episode's original file read in byte ranges, in a container element, decoding in the browser. player.js loads
// this module only when the viewer turns the new player on.
import { CUSTOM_AUDIO_OUTPUT_SAMPLE_RATE } from 'webgpu-player/audio/CustomAudioOutputPolicy';
import { type BrowserAudioContextPrewarmLease, prewarmBrowserAudioContext } from 'webgpu-player/audio/output/BrowserAudioContextPrewarm';
import { configureCapabilityProbeStore } from 'webgpu-player/capability/CapabilityProbeStore';
import { configureCustomDecodeCapabilityBackground } from 'webgpu-player/capability/CustomDecodeCapabilities';
import { configureEngineAssets } from 'webgpu-player/EngineAssets';
import { configureEngineFeatureFlags } from 'webgpu-player/EngineConfiguration';
import { microsecondsToSeconds, secondsToMicroseconds } from 'webgpu-player/MediaTime';

import { createInitialSandboxState, type PlaybackStatus, type SandboxFailure, type SandboxState } from 'sandbox/contracts/SandboxContracts';
import { createSandboxSession, type SandboxClosedCaptions } from 'sandbox/session/SandboxSession';
import { createStore } from 'sandbox/ui/Store';

import { type CaptionTimeline, createCaptionTimeline } from './CaptionTimeline';
import { createLiveWindow, type LivePlaylist, type LiveWindow, type LiveWindowSeconds, parseLivePlaylist } from './LiveWindow';
import { setProbeEndpoint } from './ServerFFprobeTool';

export { rawAudio } from './AudioSupport';

import 'webgpu-player/style.css';
import './surface.css';

// Where Reeltinee serves the engine's assets, the pinned decoder packages, and their build key
const ASSET_BASE = new URL(/* @vite-ignore */ './', import.meta.url);
const DECODER_PACKAGES = [ 'mpeg2', 'hevc', 'vc1', 'mpeg4', 'eac3', 'truehd', 'dts', 'wma' ];
// How far behind the newest segment live playback sits, in seconds
const LIVE_EDGE_OFFSET_SECONDS = 6;
// The shortest time between two rejoins of a failed live stream
const LIVE_REJOIN_INTERVAL_MILLISECONDS = 20_000;
// Rejoins in a row, each failing within the interval after it, before the host gives up and reports failure
const MAX_QUICK_REJOINS = 3;
// How many of the latest failures a report names
const FAILURES_REPORTED = 4;
// How long a tap's audio stays started for a playback that hasn't taken it yet
const PRIMED_AUDIO_MILLISECONDS = 60_000;
// How often the closed captions shown are matched to the clock
const CAPTION_TICK_MILLISECONDS = 100;
// How often a live stream's playlist is read again, for the window it can seek in
const LIVE_WINDOW_REFRESH_MILLISECONDS = 5000;

/** A file's playback ends ('ended'); a live stream's never does. */
export type ReeltineeWebGPUStatus = 'ended' | 'failed' | 'loading' | 'paused' | 'playing';

type CommonOptions = Readonly<{
    /** The element the picture fills; it needs a layout box */
    container: HTMLDivElement
    /** The server endpoint that runs ffprobe on the session's newest segment, or on the file */
    probeURL: string
    /** Called on each playback status change, with the last failure's detail when it fails */
    onStatus?: (status: ReeltineeWebGPUStatus, detail: string | null) => void
    /**
     * Called when the closed captions shown change: the CEA-608 CC1 captions the engine reads from the video's A/53 user
     * data (H.264, HEVC and MPEG-2), as the text of the moment ('' for none), rows separated by newlines
     */
    onCaptions?: (text: string) => void
}>;

/** A live session's raw ingest */
export type ReeltineeWebGPULiveOptions = CommonOptions & Readonly<{
    /** The live session's raw ingest playlist */
    playlistURL: string
}>;

/** A movie's or an episode's file */
export type ReeltineeWebGPUFileOptions = CommonOptions & Readonly<{
    /** The original file, which answers range requests */
    fileURL: string
    /** The file's format (mkv, mp4, ts…), which only names it in the engine's diagnostics: the probe finds its container */
    format?: string
    /** Where playback starts, in seconds of the file's own time */
    startAt?: number
    /** The audio track (an ffprobe stream index) to play, instead of the file's default */
    audioTrack?: number
}>;

export type ReeltineeWebGPUOptions = ReeltineeWebGPUFileOptions | ReeltineeWebGPULiveOptions;

export type ReeltineeWebGPUPlayer = Readonly<{
    /** Stops playing for good: the player rejoins no more and reports nothing more */
    stop: () => void
    pause: () => void
    play: () => Promise<void>
    setMuted: (muted: boolean) => void
    setVolume: (volume: number) => void
    /** Seeks to a time, in seconds of the media's own time */
    seek: (seconds: number) => void
    /** The time playing, in seconds */
    currentTime: () => number
    /** The media's duration in seconds, null when unknown (a live stream's) */
    duration: () => number | null
    /**
     * A live stream's: the stretch it can seek in, in seconds of the same time as currentTime(), its end where it
     * joins live (a few seconds short of the newest segment). Null for a file, and before the playlist is read.
     */
    liveWindow: () => LiveWindowSeconds | null
}>;

type BuildInfo = Readonly<{ assetKey: string }>;
type Session = ReturnType<typeof createSandboxSession>;
type SessionStore = ReturnType<typeof createStore<SandboxState>>;

let configured: Promise<void> | null = null;

/** Configures the engine once per page, with the asset build's key that every asset URL carries. */
function configureEngine(): Promise<void> {
    configured ??= (async (): Promise<void> => {
        const response = await fetch(new URL('build-info.json', ASSET_BASE));
        if (!response.ok) {
            throw new Error(`build-info: HTTP ${response.status}`);
        }
        const { assetKey } = await response.json() as BuildInfo;
        configureEngineAssets({ baseURL: new URL('libraries/', ASSET_BASE).href, cacheKey: assetKey });
        configureCapabilityProbeStore({ buildKey: assetKey });
        configureEngineFeatureFlags({ isHDRToneMappingEnabled: () => Promise.resolve(true) });
    })();
    return configured;
}

/** Whether this browser can run the player: WebGPU in a secure context. */
export async function isSupported(): Promise<boolean> {
    if (!window.isSecureContext || !('gpu' in navigator)) {
        return false;
    }
    try {
        const adapter = await navigator.gpu.requestAdapter();
        gpuNote = adapter ? describeAdapter(adapter) : null;
        return adapter !== null;
    } catch {
        return false;
    }
}

// The adapter's maker and the limits the GPU decoders lean on, for diagnostics()
let gpuNote: string | null = null;

function describeAdapter(adapter: GPUAdapter): string {
    const { limits } = adapter;
    const maker = [ adapter.info?.vendor, adapter.info?.architecture ].filter(Boolean).join(' ') || 'unknown';
    return `${maker} sb${limits.maxStorageBuffersPerShaderStage} wg${limits.maxComputeWorkgroupStorageSize}`
        + ` inv${limits.maxComputeInvocationsPerWorkgroup} buf${Math.round(limits.maxStorageBufferBindingSize / 2 ** 20)}M`;
}

let primed: BrowserAudioContextPrewarmLease | null = null;
// The latest engine's last failures, its route and how often its live stream rejoined, for diagnostics()
let lastFailure: string | null = null;
let lastRoute: string | null = null;
let rejoins = 0;
let primedTimer: number | undefined;
let primedContext: AudioContext | null = null;

/**
 * Starts the engine's audio in the viewer's tap. Safari starts an AudioContext only in a user gesture, and the session's
 * own start comes after the ticket and the decoder packages load, outside it. The shared context it starts here is the
 * one the session then takes; it is held until a playback opens, or for PRIMED_AUDIO_MILLISECONDS. Call it
 * synchronously from the gesture's handler.
 */
export function primeAudio(): void {
    try {
        if (primed) {
            // A resume in this gesture, in case the last one didn't take
            void primed.audioContext.resume().catch((): void => undefined);
        } else {
            primed = prewarmBrowserAudioContext(CUSTOM_AUDIO_OUTPUT_SAMPLE_RATE);
            primedContext = primed.audioContext;
            primed.resumePromise.catch((): void => undefined);
        }
    } catch (error: unknown) {
        console.warn('[WEBGPU] Audio could not start:', error);
        return;
    }
    window.clearTimeout(primedTimer);
    primedTimer = window.setTimeout(releasePrimedAudio, PRIMED_AUDIO_MILLISECONDS);
}

function releasePrimedAudio(): void {
    window.clearTimeout(primedTimer);
    const lease = primed;
    primed = null;
    void lease?.close().catch((): void => undefined);
}

/**
 * What a start that timed out reports: the audio context's state ('none' before any tap started it), the adapter, and
 * the latest engine's route, live rejoins and last failures, which a rejoin otherwise hides.
 */
export function diagnostics(): string {
    const parts = [ `audio ${primedContext?.state ?? 'none'}` ];
    if (rejoins > 0) {
        parts.push(`rejoins ${rejoins}`);
    }
    if (lastFailure) {
        parts.push(`last failure ${lastFailure}`);
    }
    if (lastRoute) {
        parts.push(`route ${lastRoute}`);
    }
    if (gpuNote) {
        parts.push(`gpu ${gpuNote}`);
    }
    return parts.join(', ');
}

function toStatus(status: PlaybackStatus): ReeltineeWebGPUStatus {
    switch (status) {
        case 'ended':
            return 'ended';
        case 'failed':
            return 'failed';
        case 'paused':
            return 'paused';
        case 'playing':
            return 'playing';
        default:
            return 'loading';
    }
}

/** The last failures, newest first: the one before a fallback is usually its cause. */
function lastFailureDetail(failures: readonly SandboxFailure[]): string | null {
    const details = failures.slice(-FAILURES_REPORTED).reverse()
        .map((failure: SandboxFailure): string => `${failure.layer} ${failure.code}: ${failure.detail}`);
    // A rejoin repeats the same failures
    return details.length > 0 ? [ ...new Set(details) ].join(' <- ') : null;
}

function describeRoute(route: SandboxState['route']['active']): string | null {
    if (!route) {
        return null;
    }
    const decoder = route.gpuVideoDecoder ? ' gpu-decoder' : '';
    return `${route.videoDecoderBackend}/${route.videoOutputMode}${decoder}, audio ${route.audioOutputMode ?? 'none'}`;
}

let decoderPackages: Promise<File[]> | null = null;

/** The decoder packages, downloaded once per page; a failed download is tried again by the next start. */
function loadDecoderPackages(): Promise<File[]> {
    decoderPackages ??= Promise.all(DECODER_PACKAGES.map(async (name: string): Promise<File> => {
        const response = await fetch(new URL(`wgpud/${name}.wasm`, ASSET_BASE));
        if (!response.ok) {
            throw new Error(`decoder package ${name}: HTTP ${response.status}`);
        }
        return new File([ await response.blob() ], `${name}.wasm`);
    })).catch((error: unknown): never => {
        decoderPackages = null;
        throw error;
    });
    return decoderPackages;
}

function waitForPlaying(store: SessionStore): Promise<void> {
    return new Promise<void>((resolve: () => void): void => {
        if (store.getState().playback.status === 'playing') {
            resolve();
            return;
        }
        const unsubscribe = store.subscribe((state: SandboxState): void => {
            if (state.playback.status === 'playing') {
                unsubscribe();
                resolve();
            }
        });
    });
}

/** Where a live playlist just opened goes once it plays, on its own clock: null for the live edge. */
type LiveTarget = (playlist: LivePlaylist, window: LiveWindowSeconds) => number | null;

/**
 * Once a live playlist plays, seeks it near its newest segment, or to target. Playback starts at the oldest listed
 * segment, at media time 0, so the live edge is the listed segments' total plus the time since the playlist was read.
 */
async function joinLiveEdge(
    session: Session, store: SessionStore, playlistURL: string, isCurrent: () => boolean, liveWindow: LiveWindow,
    target: LiveTarget | null = null
): Promise<void> {
    const playlist = parseLivePlaylist(await (await fetch(playlistURL, { cache: 'no-store' })).text());
    if (playlist.ended) {
        return;
    }
    const readAt = performance.now();
    liveWindow.read(playlist, readAt);
    await waitForPlaying(store);
    // A rejoin since this join read the playlist makes its edge stale
    if (!isCurrent()) {
        return;
    }
    const bounds = liveWindow.get(performance.now(), LIVE_EDGE_OFFSET_SECONDS);
    const at = bounds && target ? target(playlist, bounds) : null;
    if (bounds && at !== null) {
        session.seek(secondsToMicroseconds(Math.min(bounds.end, Math.max(bounds.start, at))));
        return;
    }
    const edgeSeconds = bounds?.end ?? 0;
    if (edgeSeconds > LIVE_EDGE_OFFSET_SECONDS) {
        session.seek(secondsToMicroseconds(edgeSeconds));
    }
}

type Engine = Readonly<{ captions: CaptionTimeline | null; session: Session; store: SessionStore }>;

/** How long a new session waits for the previous one to close before it starts anyway. */
const CLOSE_WAIT_MILLISECONDS = 3000;

/**
 * The closes of the sessions stopped so far. The page has one audio output, which a session holds until it is closed, and
 * the next session's start fails while another holds it: a stopped session is closed, never only paused, and a new one
 * waits for that.
 */
let closing: Promise<void> = Promise.resolve();

/** Closes a stopped session, giving back its audio output and GPU device. */
function closeSession(session: Session): void {
    const closed = session.close().catch((error: unknown): void => {
        console.warn('[WEBGPU] Closing a session failed:', error);
    });
    closing = Promise.all([ closing, closed ]).then((): void => undefined);
}

/** Waits for the stopped sessions to close, for at most CLOSE_WAIT_MILLISECONDS. */
async function closed(): Promise<void> {
    let timer: number | undefined;
    const timeout = new Promise<void>((resolve): void => {
        timer = window.setTimeout(resolve, CLOSE_WAIT_MILLISECONDS);
    });
    await Promise.race([ closing, timeout ]);
    window.clearTimeout(timer);
}

/** Creates a session drawing into the container, with the decoder packages loaded. */
async function createEngine(options: CommonOptions): Promise<Engine> {
    // The packages download while the engine is set up
    const packagesLoading = loadDecoderPackages();
    packagesLoading.catch((): void => undefined);
    await configureEngine();
    await closed();
    setProbeEndpoint(options.probeURL);
    options.container.classList.add('reeltinee-webgpu-surface');
    const store = createStore<SandboxState>(createInitialSandboxState());
    lastFailure = null;
    lastRoute = null;
    rejoins = 0;
    store.subscribe((state: SandboxState, previousState: SandboxState): void => {
        if (state.failures !== previousState.failures) {
            lastFailure = lastFailureDetail(state.failures) ?? lastFailure;
            const newest = state.failures.at(-1);
            if (newest) {
                console.warn(`[WEBGPU] ${newest.layer} ${newest.code}: ${newest.detail}`);
            }
        }
        if (state.route.active && state.route.active !== previousState.route.active) {
            lastRoute = describeRoute(state.route.active);
        }
    });
    configureCustomDecodeCapabilityBackground({ isPlaybackActive: (): boolean => store.getState().playback.status !== 'idle' });
    const timeline: { captions: CaptionTimeline | null } = { captions: null };
    const session = createSandboxSession({
        onClosedCaptions: (captions: SandboxClosedCaptions): void => {
            timeline.captions?.add(captions);
        },
        store,
        surfaceContainer: options.container
    });
    const { onCaptions } = options;
    if (onCaptions) {
        timeline.captions = createCaptionTimeline((): number => session.getCurrentTimeMicroseconds(), onCaptions, CAPTION_TICK_MILLISECONDS);
    }
    try {
        await session.addDecoderPackages(await packagesLoading);
    } catch (error: unknown) {
        timeline.captions?.stop();
        throw error;
    }
    return { captions: timeline.captions, session, store };
}

/** The controls both kinds of playback share. */
function controls(engine: Engine, stop: () => void): ReeltineeWebGPUPlayer {
    const { session, store } = engine;
    return {
        stop,
        pause: (): void => {
            session.pause();
        },
        play: (): Promise<void> => session.play(),
        setMuted: (muted: boolean): void => {
            session.setMuted(muted);
        },
        setVolume: (volume: number): void => {
            session.setVolume(volume);
        },
        seek: (seconds: number): void => {
            // The seek's scan says what shows at the target as soon as it decodes there (an empty caption too): what
            // the last scan posted no longer shows meanwhile
            engine.captions?.clear();
            session.seek(secondsToMicroseconds(Math.max(0, seconds)));
        },
        currentTime: (): number => microsecondsToSeconds(session.getCurrentTimeMicroseconds()),
        duration: (): number | null => {
            const duration = store.getState().playback.durationMicroseconds;
            return duration === null ? null : microsecondsToSeconds(duration);
        },
        liveWindow: (): null => null
    };
}

/**
 * Starts playing in the container: a live session's raw ingest playlist from near its live edge, or a file from
 * startAt.
 */
export function start(options: ReeltineeWebGPUOptions): Promise<ReeltineeWebGPUPlayer> {
    return 'fileURL' in options ? startFile(options) : startLive(options);
}

/** Plays a file from startAt with its audio track. A failure is final: the page falls back to its usual player. */
async function startFile(options: ReeltineeWebGPUFileOptions): Promise<ReeltineeWebGPUPlayer> {
    const engine = await createEngine(options);
    const { session, store } = engine;
    let stopped = false;
    store.subscribe((state: SandboxState, previousState: SandboxState): void => {
        const status = state.playback.status;
        if (stopped || status === previousState.playback.status) {
            return;
        }
        options.onStatus?.(toStatus(status), status === 'failed' ? lastFailureDetail(state.failures) : null);
    });
    const stop = (): void => {
        if (stopped) {
            return;
        }
        stopped = true;
        engine.captions?.stop();
        session.pause();
        session.setMuted(true);
        closeSession(session);
    };
    // The probe runs on the server, so the media file is only a name
    const media = {
        audioTrackIndex: options.audioTrack,
        file: new File([], `media.${options.format ?? 'bin'}`),
        path: options.fileURL,
        playURL: options.fileURL,
        startMicroseconds: options.startAt === undefined ? undefined : secondsToMicroseconds(Math.max(0, options.startAt)),
        subtitleFiles: []
    };
    try {
        await session.openMedia(media);
    } catch (error: unknown) {
        stop();
        throw error;
    } finally {
        releasePrimedAudio();
    }
    return controls(engine, stop);
}

async function startLive(options: ReeltineeWebGPULiveOptions): Promise<ReeltineeWebGPUPlayer> {
    const engine = await createEngine(options);
    const { session, store } = engine;

    let quickRejoins = 0;
    let lastRejoin = -Infinity;
    let givenUp = false;
    let played = false;
    let stopped = false;
    let opening = 0;
    let rejoinTimer: number | undefined;
    // Each opening of the playlist starts the clock again at its oldest segment, so each has its own window
    let liveWindow = createLiveWindow();
    const windowNow = (): LiveWindowSeconds | null => liveWindow.get(performance.now(), LIVE_EDGE_OFFSET_SECONDS);
    store.subscribe((state: SandboxState, previousState: SandboxState): void => {
        const status = state.playback.status;
        if (stopped || status === previousState.playback.status) {
            return;
        }
        if (status !== 'failed') {
            played ||= status === 'playing';
            // A live stream reports no end, as before files played
            options.onStatus?.(status === 'ended' ? 'loading' : toStatus(status), null);
            return;
        }
        // A live stream that fell behind its window fails; it rejoins at the live edge, unless it keeps failing.
        // One that fails before it ever played (a stream or codec the engine can't read) fails for good at once: a
        // rejoin would fail the same way, and the page would wait out its start time before falling back.
        const now = performance.now();
        quickRejoins = now - lastRejoin < LIVE_REJOIN_INTERVAL_MILLISECONDS * 2 ? quickRejoins + 1 : 0;
        if (givenUp || !played || quickRejoins >= MAX_QUICK_REJOINS) {
            givenUp = true;
            options.onStatus?.('failed', lastFailureDetail(state.failures));
            return;
        }
        const delay = Math.max(0, lastRejoin + LIVE_REJOIN_INTERVAL_MILLISECONDS - now);
        lastRejoin = now + delay;
        options.onStatus?.('loading', null);
        rejoins++;
        rejoinTimer = window.setTimeout((): void => {
            // A rejoin that fails publishes the failed status again, which counts it here
            void open().catch((error: unknown): void => {
                console.warn('[WEBGPU] Rejoin failed:', error);
            });
        }, delay);
    });

    // The probe runs on the server, so the media file is only a name
    const media = { file: new File([], 'live.ts'), path: options.playlistURL, playURL: options.playlistURL, subtitleFiles: [] };
    // While the playlist opens again for a seek, the page sees the old window, with the target as the position, and
    // further seeks move the target: the new clock starts over at its oldest segment until the seek lands
    let reopening: { from: LiveWindow; target: number } | null = null;
    const open = async (target: LiveTarget | null = null): Promise<void> => {
        if (stopped) {
            return;
        }
        const attempt = ++opening;
        // A rejoin's clock starts again from its playlist's oldest segment
        engine.captions?.clear();
        liveWindow = createLiveWindow();
        const opened = liveWindow;
        await session.openMedia(media);
        await joinLiveEdge(session, store, options.playlistURL, (): boolean => !stopped && attempt === opening, opened, target);
    };
    /**
     * Seeks a session older than the window (every segment it was opened on is gone) by opening the playlist again, at
     * the same moment on the new clock (the edge when it can't be placed). Its own seek read nothing older and waited
     * until the page gave up, or read a dropped segment and failed.
     */
    const reopenAt = async (seconds: number, paused: boolean): Promise<void> => {
        const pending = { from: liveWindow, target: seconds };
        reopening = pending;
        options.onStatus?.('loading', null);
        try {
            await open((playlist: LivePlaylist): number | null => {
                const shift = pending.from.startOf(playlist.sequence);
                return shift === null ? null : pending.target - shift;
            });
            if (paused) {
                session.pause();
            }
        } catch (error: unknown) {
            console.warn('[WEBGPU] Opening again for a seek failed:', error);
        } finally {
            reopening = null;
        }
    };
    // The playlist is read again now and then, so the window follows the server's. A read that fails leaves the last
    // window, whose edge moves on with the clock for a little while.
    let refreshing = false;
    const refreshTimer = window.setInterval((): void => {
        if (stopped || refreshing) {
            return;
        }
        refreshing = true;
        const reading = liveWindow;
        void fetch(options.playlistURL, { cache: 'no-store' })
            .then(async (response: Response): Promise<void> => {
                if (response.ok) {
                    reading.read(parseLivePlaylist(await response.text()), performance.now());
                }
            })
            .catch((): void => undefined)
            .finally((): void => {
                refreshing = false;
            });
    }, LIVE_WINDOW_REFRESH_MILLISECONDS);
    const stop = (): void => {
        if (stopped) {
            return;
        }
        stopped = true;
        window.clearTimeout(rejoinTimer);
        window.clearInterval(refreshTimer);
        engine.captions?.stop();
        session.pause();
        session.setMuted(true);
        closeSession(session);
    };
    try {
        await open();
    } catch (error: unknown) {
        stop();
        throw error;
    } finally {
        releasePrimedAudio();
    }
    const shared = controls(engine, stop);
    // A live seek stays inside the window: before its start the segments are gone, past its end they aren't written
    const oldWindowNow = (from: LiveWindow): LiveWindowSeconds | null => from.get(performance.now(), LIVE_EDGE_OFFSET_SECONDS);
    const seekLive = (seconds: number, paused: boolean): Promise<void> | null => {
        if (reopening) {
            const old = oldWindowNow(reopening.from);
            reopening.target = old ? Math.min(old.end, Math.max(old.start, seconds)) : seconds;
            return null;
        }
        const now = windowNow();
        if (!now) {
            return null;
        }
        const at = Math.min(now.end, Math.max(now.start, seconds));
        if (!liveWindow.firstReadListed()) {
            return reopenAt(at, paused);
        }
        shared.seek(at);
        return null;
    };
    return {
        ...shared,
        seek: (seconds: number): void => {
            void seekLive(seconds, store.getState().playback.status === 'paused');
        },
        // A pause that outlasted the window resumes live, as the browser's player does
        play: (): Promise<void> => {
            const now = windowNow();
            if (now && shared.currentTime() < now.start) {
                const reopened = seekLive(now.end, false);
                if (reopened) {
                    return reopened;
                }
            }
            return shared.play();
        },
        currentTime: (): number => reopening ? reopening.target : shared.currentTime(),
        liveWindow: (): LiveWindowSeconds | null => reopening ? oldWindowNow(reopening.from) : windowNow()
    };
}
