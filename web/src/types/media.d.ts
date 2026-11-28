// Browser APIs lib.dom leaves out: Safari's AirPlay target picker and the
// parts of the Google Cast sender SDK (loaded at run time) the player uses.
// Minimal on purpose: nothing else in the app needs to know about them.

interface CastMediaMetadata {
  title?: string;
  images?: { url: string }[];
}

interface CastMediaInfo {
  contentId: string;
  contentType: string;
  streamType: string;
  metadata?: CastMediaMetadata;
  currentTime?: number;
}

interface CastLoadRequest {
  mediaInfo: CastMediaInfo;
}

interface CastMediaSession {
  getEstimatedTime?: () => number;
  currentTime?: number;
}

interface CastSession {
  getCastDevice?(): { friendlyName?: string };
  getMediaSession?(): CastMediaSession | null;
  loadMedia(request: CastLoadRequest): Promise<CastMediaSession | null> | void;
}

interface CastContext {
  setOptions(options: { receiverApplicationId: string; autoJoinPolicy?: string }): void;
  requestSession(): Promise<void>;
  getCurrentSession(): CastSession | null;
  getCastState(): string;
  addEventListener(type: string, handler: (event: { castState?: string; sessionState?: string }) => void): void;
  removeEventListener(type: string, handler: (event: { castState?: string; sessionState?: string }) => void): void;
}

interface CastFramework {
  CastContext: { getInstance(): CastContext };
  CastContextEventType: { CAST_STATE_CHANGED: string; SESSION_STATE_CHANGED: string };
  CastState: { NO_DEVICES_AVAILABLE: string; NOT_CONNECTED: string; CONNECTING: string; CONNECTED: string };
  SessionState: { SESSION_STARTED: string; SESSION_RESUMED: string; SESSION_ENDED: string };
}

interface CastMediaNamespace {
  DEFAULT_MEDIA_RECEIVER_APP_ID: string;
  StreamType: { LIVE: string; BUFFERED: string };
  MediaInfo: new (contentId: string, contentType: string) => CastMediaInfo;
  GenericMediaMetadata: new () => CastMediaMetadata;
  LoadRequest: new (mediaInfo: CastMediaInfo) => CastLoadRequest;
}

interface CastNamespace {
  framework?: CastFramework;
  media?: CastMediaNamespace;
  AutoJoinPolicy?: { ORIGIN_SCOPED: string };
}

interface Window {
  cast?: CastNamespace;
  chrome?: { cast?: CastNamespace };
  /** The Cast loader calls this once its framework (and extras) have loaded. */
  __onGCastApiAvailable?: (available: boolean) => void;
  /** Safari's AirPlay availability event constructor: absent elsewhere. */
  WebKitPlaybackTargetAvailabilityEvent?: typeof Event;
}

interface HTMLVideoElement {
  webkitShowPlaybackTargetPicker?: () => void;
}

interface WebKitPlaybackTargetAvailabilityEvent extends Event {
  readonly availability: 'available' | 'not-available';
}
