// Google Cast for the player, through the Cast sender SDK's Default Media
// Receiver. The SDK is a script from gstatic, so it is loaded only when a
// player page asks (loadCastSdk), only in Chromium, and only once. The
// receiver fetches the ticket's signed URL itself, so no cookie goes with
// it. The SDK's types are in types/media.d.ts.

import type { Ticket } from '../api/types';

const SDK_URL = 'https://www.gstatic.com/cv/js/sender/v1/cast_sender.js?loadCastFramework=1';

/** What the player shows: whether the framework sees a receiver, and if one plays. */
export interface CastStatus {
  /** The SDK loaded: casting works here, found receiver or not. */
  ready: boolean;
  /** CastState is anything but NO_DEVICES_AVAILABLE. */
  available: boolean;
  connected: boolean;
  deviceName: string;
}

/** Where a receiver should fetch a ticket, and where in it to start. */
export interface CastTarget {
  /** The ticket URL made absolute: the receiver has no page to resolve it against. */
  contentId: string;
  contentType: string;
  /** The receiver's own time to start at, in seconds. */
  currentTime: number;
}

/** A ticket on a receiver: its target plus what the receiver's screen names it. */
export interface CastMedia extends CastTarget {
  title: string;
  poster?: string;
  live: boolean;
}

export interface CastCallbacks {
  onChange(status: CastStatus): void;
  /** A receiver session started: the local video pauses. */
  onSessionStart(): void;
  onLoadError(): void;
  /** The session ended; position is the receiver's last time in seconds, or null if unknown. */
  onSessionEnd(position: number | null): void;
}

/** The SDK's two namespaces, once both have loaded. */
export interface CastApi {
  framework: CastFramework;
  media: CastMediaNamespace;
  autoJoinPolicy: string;
}

/** Chromium has the Cast SDK; Chrome on iOS (CriOS) is WebKit and has not. */
export function castSupported(ua = navigator.userAgent): boolean {
  return /(Chrome|Chromium)\//.test(ua) && !/CriOS\//.test(ua);
}

/** The loaded SDK, from either of its two globals; null until it loads. */
export function castApi(): CastApi | null {
  const framework = window.cast?.framework;
  const media = window.chrome?.cast?.media ?? window.cast?.media;
  if (!framework || !media) return null;
  return {
    framework,
    media,
    autoJoinPolicy: window.chrome?.cast?.AutoJoinPolicy?.ORIGIN_SCOPED ?? window.cast?.AutoJoinPolicy?.ORIGIN_SCOPED ?? 'origin_scoped',
  };
}

let sdk: Promise<CastApi | null> | null = null;

/**
 * Loads the Cast sender SDK when the player first offers it. The loader in
 * turn loads the framework and its extras, all from www.gstatic.com, and
 * calls window.__onGCastApiAvailable when they are ready; its own load
 * event comes before that, so it is only a fallback.
 */
export function loadCastSdk(): Promise<CastApi | null> {
  if (sdk) return sdk;
  const ready = castApi();
  if (ready) return Promise.resolve(ready);
  if (!castSupported()) return Promise.resolve(null);
  sdk = new Promise<CastApi | null>((resolve) => {
    let done = false;
    let poll: ReturnType<typeof setInterval> | null = null;
    const finish = (api: CastApi | null) => {
      if (done) return;
      done = true;
      if (poll) clearInterval(poll);
      // A failure can be tried again when the player next opens; a loaded
      // SDK stays loaded.
      if (!api) sdk = null;
      resolve(api);
    };
    window.__onGCastApiAvailable = (available) => finish(available ? castApi() : null);
    const script = document.createElement('script');
    script.src = SDK_URL;
    script.async = true;
    script.onerror = () => finish(null);
    script.onload = () => {
      const api = castApi();
      if (api) {
        finish(api);
        return;
      }
      // A loader that doesn't call the global still leaves the framework
      // loading just behind it: watch for it for a few seconds.
      let tries = 0;
      poll = setInterval(() => {
        const found = castApi();
        if (found || ++tries > 50) finish(found);
      }, 100);
    };
    document.head.appendChild(script);
  });
  return sdk;
}

/** The ticket's URL as a receiver can fetch it; null if it can't. */
export function castTarget(t: Ticket, positionMs: number): CastTarget | null {
  if (!t.url) return null;
  let url: URL;
  try {
    url = new URL(t.url, location.href);
  } catch {
    return null;
  }
  if (url.protocol !== 'http:' && url.protocol !== 'https:') return null;
  // A direct play's time 0 is the item's; an HLS session's is start_offset_ms.
  const offset = t.method === 'direct' ? 0 : t.start_offset_ms;
  return {
    contentId: url.href,
    contentType: castContentType(t),
    currentTime: t.live ? 0 : Math.max(0, (positionMs - offset) / 1000),
  };
}

const DIRECT_TYPES: Record<string, string> = {
  mp4: 'video/mp4',
  m4v: 'video/mp4',
  webm: 'video/webm',
  mkv: 'video/x-matroska',
  mov: 'video/quicktime',
  ts: 'video/mp2t',
  m2ts: 'video/mp2t',
  m3u8: 'application/x-mpegURL',
  ogg: 'video/ogg',
  ogv: 'video/ogg',
  avi: 'video/x-msvideo',
};

/**
 * An HLS session is an HLS playlist; a direct ticket's type comes from its
 * URL when it has an extension, and is taken for MP4 otherwise (the
 * server's signed direct URL has none).
 */
export function castContentType(t: Pick<Ticket, 'url' | 'method'>): string {
  if (t.method !== 'direct') return 'application/x-mpegURL';
  const path = t.url.split('?')[0]!.toLowerCase();
  const dot = path.lastIndexOf('.');
  return (dot >= 0 ? DIRECT_TYPES[path.slice(dot + 1)] : undefined) ?? 'video/mp4';
}

/**
 * A Cast session from the framework: its cast state drives the button and a
 * started session loads the chosen media. The receiver's position is polled
 * while it plays so the page can go back to it when the session ends.
 */
export class Cast {
  private readonly cb: CastCallbacks;
  private api: CastApi | null = null;
  private ctx: CastContext | null = null;
  private session: CastSession | null = null;
  /** The media the viewer asked to cast, waiting for a session. */
  private pending: CastMedia | null = null;
  /** Ignore a late session event after load failure until the viewer retries. */
  private failedSession: CastSession | null = null;
  /** The session pending was loaded on, so session events don't load it twice. */
  private loadedFor: CastSession | null = null;
  private lastTime: number | null = null;
  private poll: ReturnType<typeof setInterval> | null = null;
  private stopped = false;
  private status: CastStatus = { ready: false, available: false, connected: false, deviceName: '' };

  constructor(cb: CastCallbacks) {
    this.cb = cb;
  }

  /** Loads the SDK and starts reporting the framework's cast state. */
  async start(): Promise<void> {
    const api = await loadCastSdk();
    if (!api) console.info('[reeltinee cast] the Cast SDK is not available in this browser');
    if (!api || this.stopped) return;
    this.api = api;
    const ctx = api.framework.CastContext.getInstance();
    this.ctx = ctx;
    ctx.setOptions({
      receiverApplicationId: api.media.DEFAULT_MEDIA_RECEIVER_APP_ID,
      autoJoinPolicy: api.autoJoinPolicy,
    });
    ctx.addEventListener(api.framework.CastContextEventType.CAST_STATE_CHANGED, this.onCastState);
    ctx.addEventListener(api.framework.CastContextEventType.SESSION_STATE_CHANGED, this.onSessionState);
    this.setStatus({ ready: true });
    this.onCastState({ castState: ctx.getCastState() });
    // A page opened while a receiver session already runs joins it.
    const session = ctx.getCurrentSession();
    if (session) {
      this.adopt(session);
      this.loadPending();
    }
  }

  /** Casts media: requests a session if there is none, then loads it. */
  async cast(media: CastMedia): Promise<void> {
    const ctx = this.ctx;
    if (!ctx) return;
    this.failedSession = null;
    this.pending = media;
    this.loadedFor = null;
    const current = ctx.getCurrentSession();
    if (current) {
      this.adopt(current);
      this.loadPending();
      return;
    }
    try {
      await ctx.requestSession();
    } catch (e) {
      this.pending = null;
      throw e;
    }
    if (this.stopped || this.pending !== media) return;
    // The session event usually adopts and loads it; this covers a
    // framework that answers only the promise.
    const session = ctx.getCurrentSession();
    if (session) {
      this.adopt(session);
      this.loadPending();
    }
  }

  /** Stops listening; the receiver keeps playing. */
  stop(): void {
    this.stopped = true;
    this.stopPolling();
    const api = this.api;
    const ctx = this.ctx;
    if (api && ctx) {
      ctx.removeEventListener(api.framework.CastContextEventType.CAST_STATE_CHANGED, this.onCastState);
      ctx.removeEventListener(api.framework.CastContextEventType.SESSION_STATE_CHANGED, this.onSessionState);
    }
    this.ctx = null;
    this.session = null;
  }

  private adopt(session: CastSession) {
    if (this.session === session || this.failedSession === session) return;
    this.session = session;
    this.setStatus({ connected: true, deviceName: session.getCastDevice?.()?.friendlyName ?? '' });
    this.cb.onSessionStart();
    this.startPolling();
  }

  private loadPending() {
    const media = this.pending;
    const session = this.session;
    const api = this.api;
    if (!media || !session || !api || this.loadedFor === session) return;
    this.loadedFor = session;
    const info = new api.media.MediaInfo(media.contentId, media.contentType);
    info.streamType = media.live ? api.media.StreamType.LIVE : api.media.StreamType.BUFFERED;
    const metadata = new api.media.GenericMediaMetadata();
    metadata.title = media.title;
    if (media.poster) metadata.images = [{ url: media.poster }];
    info.metadata = metadata;
    if (!media.live) info.currentTime = media.currentTime;
    const request = new api.media.LoadRequest(info);
    // The session event and requestSession can answer in either order.
    // Ignore late answers for a previous request or receiver.
    const current = () => !this.stopped && this.pending === media && this.session === session;
    const failed = () => {
      if (!current()) return;
      this.failedSession = session;
      this.disconnect();
      this.cb.onLoadError();
    };
    let result: Promise<CastMediaSession | null> | void;
    try {
      result = session.loadMedia(request);
    } catch {
      failed();
      return;
    }
    if (result && typeof result.then === 'function') {
      result.then(
        (loaded) => { if (current()) this.loaded(media, loaded); },
        failed,
      );
    } else {
      this.loaded(media, session.getMediaSession?.() ?? null);
    }
  }

  private loaded(media: CastMedia, receiver: CastMediaSession | null) {
    if (this.stopped) return;
    this.lastTime = media.live ? null : media.currentTime;
    this.readPosition(receiver);
    this.startPolling();
  }

  private readPosition(receiver: CastMediaSession | null) {
    if (!receiver) return;
    const at = typeof receiver.getEstimatedTime === 'function' ? receiver.getEstimatedTime() : receiver.currentTime;
    if (typeof at === 'number' && Number.isFinite(at)) this.lastTime = at;
  }

  private startPolling() {
    if (this.poll) return;
    this.poll = setInterval(() => this.readPosition(this.session?.getMediaSession?.() ?? null), 1000);
  }

  private stopPolling() {
    if (this.poll) clearInterval(this.poll);
    this.poll = null;
  }

  private setStatus(patch: Partial<CastStatus>) {
    const next = { ...this.status, ...patch };
    if (next.ready === this.status.ready && next.available === this.status.available && next.connected === this.status.connected && next.deviceName === this.status.deviceName) return;
    this.status = next;
    this.cb.onChange({ ...next });
  }

  private onCastState = (event: { castState?: string }) => {
    const state = event.castState ?? this.ctx?.getCastState() ?? '';
    const none = this.api?.framework.CastState.NO_DEVICES_AVAILABLE;
    this.setStatus({ available: !!state && !!none && state !== none });
  };

  private onSessionState = (event: { sessionState?: string }) => {
    const states = this.api?.framework.SessionState;
    const ctx = this.ctx;
    if (!states || !ctx) return;
    const state = event.sessionState;
    if (state === states.SESSION_STARTED || state === states.SESSION_RESUMED) {
      const session = ctx.getCurrentSession();
      if (session) {
        this.adopt(session);
        this.loadPending();
      }
      return;
    }
    if (state !== states.SESSION_ENDED) return;
    const wasConnected = this.status.connected;
    const at = this.lastTime;
    this.failedSession = null;
    this.disconnect();
    if (wasConnected) this.cb.onSessionEnd(at);
  };

  private disconnect() {
    this.stopPolling();
    this.session = null;
    this.pending = null;
    this.loadedFor = null;
    this.lastTime = null;
    this.setStatus({ connected: false, deviceName: '' });
  }
}
