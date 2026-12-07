// The play ticket's lifecycle, apart from any UI: open a ticket, play its
// URL in a <video> (directly, through hls.js, or with the browser's own
// HLS), report progress, seek through the server when the ticket is an
// HLS session, and end the ticket when done.
//
// Positions here are the item's, in milliseconds. An HLS ticket's player
// time 0 is the item's offset (start_offset_ms, then each seek's
// offset_ms); a direct ticket's is 0.
//
// A live ticket (a channel) has no item positions: it plays from the live
// edge of a sliding playlist, doesn't seek, and reports and stops with no
// position (progress only keeps it alive). A catch-up ticket (a past
// program on a channel, opts.catchup) is not live: it plays and seeks
// like a film, its positions the program's.
//
// Tracks: another audio track, a subtitle the ticket doesn't serve (a
// direct play's, served once the server remuxes) and a burned-in one each
// need a new ticket at the current position. A WebVTT subtitle of an HLS
// session is shown and hidden in place: its cues are read from the
// server's growing WebVTT file into a TextTrack, again every few seconds
// and after each restarting seek (cue times are the run's, as the
// video's are). Closed captions (CEA-608 in a channel's video) are shown
// and hidden in place too, as the captions track the player makes. A
// channel switches tracks the same way, its new ticket at the live edge.
//
// Versions: an item with several (ticket.versions) plays the one the
// server chose, or opts.version; another is a new ticket at the current
// position. Stream indexes are a version's own, so every ticket after the
// first names the version playing, and a switch carries the audio and
// subtitle choice across as languages.
//
// A ticket the browser refuses before it shows a frame (a video error,
// or a fatal media error of hls.js's) is asked for again, once each
// way: when the server chose the version, without the versions refused
// so far (exclude_versions: it picks another that plays as it is, or
// converts the best when there is none); when the viewer picked it, or
// there is only one, the same converted. A refused conversion is the
// error. The versions refused are kept per item for the page's life.
//
// The new player (lib/webgpu.ts): with opts.newPlayer wanted and
// the player loaded (it is loaded before the ticket is asked for; when it
// can't run here, nothing more is said), a ticket is asked with raw. A
// channel's ticket that serves its raw ingest, or a film's or episode's
// direct ticket with raw_url (the server plays it from the file when the
// new player can), plays in the new player, drawn in
// opts.newPlayer.surface over the video, which stays without a source:
// the controls still play, pause and set the volume of the video, and the
// new player follows its events.
//
// A channel joins at the live edge and rejoins by itself; when it can't
// start, doesn't play within NEW_PLAYER_START_MS, or gives up (three
// quick rejoins), the same ticket plays in the usual player and
// state.notice says so for a moment, in a plain sentence: the reason is
// state.noticeDetail, which the page keeps behind a "Details" disclosure.
//
// Once it starts, two things are watched. Its picture: a few tiny samples
// over its first seconds (opts.newPlayer.sample, lib/pictureCheck.ts),
// and the solid green of an empty decode on every sample while its clock
// moves gives way like a failed start. Its sound: the
// picture never waits for the AudioContext (lib/audioStart.ts), so a
// sound that still waits after SOUND_HINT_MS sets state.tapForSound, and
// one that comes in late lines the player up again where it is.
//
// A file starts at the position asked for with the ticket's audio track.
// Its positions, seeks and end are the new player's, and a timeupdate is
// fired on the video every FILE_TICK_MS so the page follows. Its WebVTT
// subtitle is read from the server as it reads it from the file (from a
// position: again after a seek outside what was read), and the cue
// showing is state.subtitleText, for the page to draw over the picture;
// a picture-based one's (delivery "picture") is state.subtitlePicture.
// Closed captions chosen (delivery captions) are the new player's own, on
// a channel and a file alike: it reads them from the video and says what
// shows (onCaptions), and that is state.subtitleText instead.
// When it can't start or fails, a new ticket without raw plays where it
// left off in the usual player, and state.notice says so.
//
// Either way the new player isn't tried again for this play until the
// viewer turns it back on, and a film or episode it failed on isn't
// played in it again for the page's life (the next play of the item goes
// straight to the usual player) unless the viewer turns it on in that
// play. A raw request also carries what the new player's decode keeps up
// with on this device (opts.rawLimit, lib/deviceProfile.ts
// rawDecodeLimit): on mobile WebKit, the server plays a file whose
// picture is past it (4K HEVC, say) the usual way from the start. A play it fails to start (it loads too slowly,
// runs out of its start time, or gives up before it plays) is counted in
// this browser (lib/webgpu.ts): the second in a row pauses it there, the
// notice says so, and plays ask for no raw until the pause ends. A start
// ends the count; a failure once it played isn't counted.
//
// Retries: a new ticket asked for because one failed (the new player
// gave way, the browser refused a ticket, a server seek failed, or the
// viewer pressed Try again) is counted per item, with each play's first,
// for the page's life: at most RETRIES_PER_PATH of a kind (raw, as it is,
// another version, converted) and RETRIES_TOTAL in all within RETRY_WINDOW_MS, each after
// a growing wait (retryPlan). Past that the play stops with GAVE_UP and
// no Try again, rather than starting a conversion every few seconds
//. A ticket let go of is ended once (endTicket), never twice, and
// one that failed is ended at once, freeing its conversion. A switch the
// viewer asks for (a track, a version, the new player) isn't counted.
//
// The usual player's failures are reported (POST /player-reports, with
// player "usual"): the media error, native HLS or hls.js and its error,
// the item and ticket, and the last segment it loaded. The report names
// no URL with its query.
//
// Streamed copies: a film or episode from a media library
// may list, after its own versions, the streamed copies the server found
// of it by its exact IMDb or TMDB ID (versions marked streamed; the
// ticket is streamed when one plays). The player never picks one while
// the owned copy may still play. When the owned copy's play ends in an
// error (the tries above are spent, or a failure has no other way out)
// and the last ticket listed a streamed copy, the player asks for the
// first of them instead of showing the error (streamed_fallback, with
// the version), says so in state.notice, and keeps state.ticket.streamed
// for the page's "Streamed" label. The streamed copy has its own retries
// (STREAMED_RETRIES, counted apart from the owned copy's): a refused
// streamed ticket is asked for again converted, and only when that fails
// too does the error show. A server busy with other plays, or one that
// stopped the play, is the error as before. When the server itself fell
// back (every owned version failed to open there), the ticket comes back
// streamed and counts as the fallback. Picking a version in the menu
// ends the fallback; a fallback's version isn't kept as the item's
// choice.
//
// Preferred streamed copies: with the server's
// prefer_streamed setting, a ticket may come back streamed_preferred: the
// server chose a streamed copy because the owned one would need its video
// converted. That is no fallback (no notice, no streamed_fallback): when
// it fails here (refused before a frame, or an error that would end the
// play), the player asks for the owned copy instead (owned, no version,
// counted toward the item's retries; OWNED_FALLBACK says so), and only
// when that fails too does it fall back on a streamed copy as above,
// never the one that failed. A preferred copy isn't kept as the item's
// choice either.
//
// Copies' lengths: a ticket asked for at a position from an
// earlier one (another version, a fallback, a retry) carries that
// ticket's duration_ms as start_duration_ms, and plays from the ticket's
// start_ms: the server scales the position to the new copy's length when
// the two differ by more than 1% (a streamed copy a few minutes longer
// than the owned one, say).
//
// Low data mode (opts.lowData, lib/lowData.ts): the request carries
// low_data, max_height held to 720 and the profile's max_bitrate to 4
// Mbps, and raw_limit the same cap, past which the new player isn't used.
// When it changes during a play, the next ticket doesn't name a version
// Reeltinee chose (nor that copy's stream indexes: the tracks go as their
// languages), so the server chooses again for the new mode; a version
// the viewer picked, or a streamed copy the play fell back on, stays.
//
// Stalls: a ticket that keeps stopping to load (STALLS stalls of over
// STALL_MS within STALL_WINDOW_MS, once it has played STALL_GRACE_MS and
// not just after a seek, which loads anyway) sets state.stalling, so the
// player can suggest another version. It never switches by itself.

import type HlsType from 'hls.js';
import { api, ApiError, errorMessage, type Client } from '../api/client';
import {
  reportPlayerFailure,
  reportPlayerFallback,
  reportPlayerPlay,
  reportProgress,
  seekPlayback,
  startPlayback,
  stopPlayback,
} from '../api/playback';
import type { CatchupRequest, DeviceProfile, MediaVersion, ProfileName, RawLimit, Segment, SubtitleTrack, Ticket } from '../api/types';
import { browserProfile, measureProfile, rawDecodeLimit } from './deviceProfile';
import { heightRawLimit, lowDataHeight, lowDataProfile, lowDataRawLimit } from './lowData';
import { cueText, parseVtt, parseVttFrom, pictureCue, shiftCue, type Cue, type PictureCue } from './vtt';
import { classifyPixels, judgePicture, PICTURE_CHECK_INTERVAL_MS, type PictureSample } from './pictureCheck';
import { newPlayerPaused, newPlayerStarted, newPlayerStartFailed, type Engine, type EnginePlayer, type EngineStatus } from './webgpu';
import { PlayHealth, type PlayEnd } from './playHealth';

export { browserProfile };

export type HlsClass = typeof HlsType;
type HlsInstance = InstanceType<HlsClass>;

/** How a ticket is being played. */
/** How far short of the live window's end a jump to live lands, so the picture doesn't run dry. */
const LIVE_EDGE_GAP_S = 3;

export type Mode = 'direct' | 'hls.js' | 'native' | 'webgpu';

/**
 * 'parked': a stream paused for longer than pauseLimitMs was let go of on
 * the server (so it frees its transcode slot); play opens a new one.
 */
export type Phase = 'starting' | 'ready' | 'seeking' | 'parked' | 'ended' | 'error' | 'closed';

export interface PlayerState {
  phase: Phase;
  ticket: Ticket | null;
  mode: Mode | null;
  error: string;
  /** The subtitle stream index chosen, or null for none. */
  subtitle: number | null;
  /** The ticket was asked for in low data mode (opts.lowData). */
  lowData?: boolean;
  /** Playback keeps stopping to load (see Stalls above); false again after dismissStalls or a new ticket. */
  stalling: boolean;
  /** A short note for the viewer (the new player gave way to the usual one), cleared after noticeMs. */
  notice: string;
  /** The technical details behind the notice, for a "Details" disclosure ('' for none). */
  noticeDetail: string;
  /** The new player plays, but its sound waits for a tap (see the new player above). */
  tapForSound: boolean;
  /**
   * The subtitle showing in the new player, plain text for the page to draw
   * as it is ('' for none): a WebVTT cue's with its markup read (cueText),
   * closed captions exactly as the engine's decoder gave them ("<APPLAUSE>"
   * is text there, not a tag).
   */
  subtitleText: string;
  /** The picture subtitle cue showing in the new player, for the page to draw (null for none). */
  subtitlePicture: PictureCue | null;
  /** Whether an error may be tried again: false once the item's retries are spent (GAVE_UP). */
  retryable: boolean;
}

/** The new player (see above). */
export interface NewPlayerOptions {
  /** Whether the viewer turned it on. */
  wanted: boolean;
  /** The element it draws in, over the video. */
  surface: () => HTMLElement | null;
  /** Loads it; null if it can't run here. */
  load: () => Promise<Engine | null>;
  /**
   * Reads a small copy of its picture in a box, as RGBA pixels (null when
   * it can't): with it, a start whose picture stays the solid green of an
   * empty decode gives way (lib/pictureCheck.ts).
   */
  sample?: (box: HTMLElement) => Promise<ArrayLike<number> | null>;
  /** Its sound: whether it waits for a tap, when it starts, and asking it in a tap (lib/webgpu.ts newPlayerSound). */
  sound?: { waiting: () => boolean; onRunning: (l: () => void) => () => void; resume: () => void };
}

export interface ControllerOptions {
  item: string;
  /** Where to start, in item milliseconds. */
  startMs: number;
  /** A past program on the channel item: the ticket is the program's, positions from its start. */
  catchup?: CatchupRequest;
  /** The item is a trailer file: the server keeps no watch state for it. */
  trailer?: boolean;
  client?: Client;
  profile?: ProfileName;
  /** Measures the device's profile, sent when profile is unset (lib/deviceProfile.ts). */
  measure?: () => Promise<DeviceProfile | ProfileName>;
  /** Loads hls.js; null if it can't be used. */
  loadHls?: () => Promise<HlsClass | null>;
  onChange?: (s: PlayerState) => void;
  onRecordingInProgress?: () => void;
  /** How often progress is reported, playing or paused. */
  progressEveryMs?: number;
  /** How long an HLS stream may stay paused before it is let go of. */
  pauseLimitMs?: number;
  /** How long a run of HLS seeks waits for the next before asking the server. */
  seekSettleMs?: number;
  /** The audio stream index to ask for; the item's default if unset. */
  audio?: number;
  /** The subtitle stream index to show; none if unset or null. */
  subtitle?: number | null;
  /** The version to play, for an item with several; the server's choice if unset. */
  version?: string;
  /** The viewer picked version in the menu: it is never swapped for another. Unset, it is one the server chose before. */
  versionPicked?: boolean;
  /** The viewer's audio and subtitle languages, for an item with several versions. */
  audioLanguage?: string;
  subtitleLanguage?: string;
  /** The tallest picture to ask for (the viewer's quality preference); none if unset or 0. */
  maxHeight?: number;
  /** Whether low data mode is on (lib/lowData.ts), read for each ticket: it is held to its cap. */
  lowData?: boolean | (() => boolean);
  /** How often a shown WebVTT subtitle is read again for new cues. */
  subtitleRefreshMs?: number;
  /** The subtitle timing to start with, in seconds (see setSubtitleOffset); 0 if unset. */
  subtitleOffset?: number;
  /** Logs state changes and media events to the console; ?debug=player or localStorage reeltinee.debug. */
  debug?: boolean;
  /** The new player; never used without. */
  newPlayer?: NewPlayerOptions;
  /** How long state.notice shows. */
  noticeMs?: number;
  /** How long the new player may take to start playing before the usual one takes over. */
  newPlayerStartMs?: number;
  /** What the new player's decode keeps up with here, sent with raw; rawDecodeLimit() if unset, none if null. */
  rawLimit?: RawLimit | null;
}

/** How long the new player may take to start playing (it answers start only then). */
export const NEW_PLAYER_START_MS = 20_000;

/** A channel's start budget: its tuner can take most of NEW_PLAYER_START_MS to warm up. */
export const NEW_PLAYER_LIVE_START_MS = 35_000;

/** How far the new player's media clock must advance from its start to count as started. */
const NEW_PLAYER_START_ADVANCE_S = 0.5;

/** How often the new player's media clock is checked while it starts. */
const NEW_PLAYER_START_POLL_MS = 500;
/** A catch-up copy is sought in only up to this far before what it has written. */
const COPY_SEEK_MARGIN_S = 2;
/** A catch-up copy ending further than this before its program's end goes on in a new copy. */
const COPY_END_MARGIN_MS = 10_000;

/** A change in its clock between two checks bigger than this is a jump, not playing. */
const NEW_PLAYER_CLOCK_JUMP_S = 2;

/** state.notice when the new player gives way to the usual one. */
export const CONVERT_FALLBACK = "This device couldn't play the video as it is, so it's being converted.";
export const VERSION_FALLBACK = "This device couldn't play that version, trying another.";
/** state.notice when the owned copy couldn't be played and a streamed copy plays instead. */
export const STREAMED_FALLBACK = "Your copy couldn't be played here, so a streamed copy is playing instead.";
/** state.notice when a streamed copy the server preferred couldn't be played and the owned copy plays instead. */
export const OWNED_FALLBACK = "The streamed copy couldn't be played here, so your own copy is playing instead.";
export const NEW_PLAYER_FALLBACK = "This channel plays better in the browser's player, so we switched to it.";
export const NEW_PLAYER_FILE_FALLBACK = "This video plays better in the browser's player, so we switched to it.";
/** Added to either when the failed start pauses the new player in this browser. */
export const NEW_PLAYER_PAUSED = "We'll use the browser's player on this device for now.";

/** How long the new player's sound may wait while its picture plays before the page offers "Tap for sound". */
export const SOUND_HINT_MS = 2000;

/** How often the page is told the new player's position, playing a file. */
export const FILE_TICK_MS = 250;

/** How far past what a subtitle read has reached a seek may go before it reads from there instead. */
const SUBTITLE_AHEAD_MS = 10_000;
/** How long after the last change of subtitle timing the new player's subtitle file is read again. */
const SUBTITLE_OFFSET_REREAD_MS = 300;
// The longest a ticket waits for the engine to say what audio it decodes past the
// server's table (rawAudio): the host bounds its probe at 2 s, and a build that
// doesn't must not hold up the start. Past it the ticket asks with none.
const RAW_AUDIO_WAIT_MS = 3000;

const HLS_TYPE = 'application/vnd.apple.mpegurl';

/**
 * How many times hls.js may load one fragment before the stream counts
 * as stuck. hls.js loads a fragment again when it finds it missing from
 * the buffer; a fragment the browser never keeps (a copied video with
 * holes in its timestamps) was loaded again after every playlist
 * reload, forever, until the tab hung.
 */
export const MAX_FRAGMENT_LOADS = 4;

/**
 * How long a wait for data must last to count as a stall: a shorter one
 * is barely seen. STALLS of them within STALL_WINDOW_MS is a stream that
 * keeps stopping. The first STALL_GRACE_MS of a ticket's playing and
 * SEEK_GRACE_MS after a seek don't count: the buffer is filling then
 * however good the stream is.
 */
export const STALL_MS = 1000;
export const STALLS = 3;
export const STALL_WINDOW_MS = 120_000;
export const STALL_GRACE_MS = 10_000;
export const SEEK_GRACE_MS = 5000;

/**
 * The segment to offer to skip at item position ms: an intro, recap or
 * preview the position is in, up to a second before its end (a skip
 * then would hardly move). The credits are the next episode's cue, not
 * a skip.
 */
export function skippable(t: Ticket | null, ms: number): Segment | null {
  if (!t || t.live) return null;
  return t.segments?.find((s) => s.type !== 'credits' && ms >= s.start_ms && ms < s.end_ms - 1000) ?? null;
}

/**
 * Where to offer the next episode, in item ms: where the credits start
 * (a credits segment in the second half), or else 30 seconds before the
 * end; null when the length is unknown or too short to tell.
 */
export function upNextAt(t: Ticket | null): number | null {
  if (!t || t.live || t.programme) return null;
  const dur = t.duration_ms;
  const credits = t.segments?.find((s) => s.type === 'credits' && (dur <= 0 || s.start_ms >= dur / 2));
  if (credits) return credits.start_ms;
  return dur > 60_000 ? dur - 30_000 : null;
}

/** Whether the player's debug log was asked for in the URL or storage. */
export function debugWanted(): boolean {
  try {
    if (new URLSearchParams(location.search).get('debug') === 'player') return true;
    return localStorage.getItem('reeltinee.debug') === 'player';
  } catch {
    return false;
  }
}

/** hls.js, loaded on first use so the rest of the app doesn't carry it. */
export async function loadHlsJs(): Promise<HlsClass | null> {
  const m = await import('hls.js');
  return m.default.isSupported() ? m.default : null;
}

let emptyVtt: string | null = null;

/**
 * The empty WebVTT hls.js puts in its caption tracks, as a blob: URL:
 * the page's CSP allows media from 'self' and blob:, not data:. It is
 * made once and every track reuses it.
 */
export function emptyVttURL(): string {
  if (emptyVtt !== null) return emptyVtt;
  try {
    emptyVtt = URL.createObjectURL(new Blob(['WEBVTT\n\n'], { type: 'text/vtt' }));
  } catch {
    // No object URLs here (a test page): the track stays empty.
    emptyVtt = '';
  }
  return emptyVtt;
}

let trackSrcPatched = false;

/** hls.js gives its captions tracks a data: URL, which the CSP blocks: give them the empty blob instead. */
export function patchHlsCaptionTracks() {
  if (trackSrcPatched || typeof HTMLTrackElement === 'undefined') return;
  const d = Object.getOwnPropertyDescriptor(HTMLTrackElement.prototype, 'src');
  if (!d?.set || !d.configurable) return;
  const set = d.set;
  trackSrcPatched = true;
  Object.defineProperty(HTMLTrackElement.prototype, 'src', {
    ...d,
    set(this: HTMLTrackElement, value: string) {
      set.call(this, /^data:.*WEBVTT/.test(value) ? emptyVttURL() : value);
    },
  });
}

/** The versions this device refused, by item, for the page's life. */
const refusedVersions = new Map<string, Set<string>>();

/** The films and episodes the new player failed on, for the page's life: it isn't tried on them again. */
const newPlayerFailedItems = new Set<string>();

/**
 * The kind of ticket asked for: for the new player, as it is (the
 * server's choice), another version than those refused, or converted.
 */
export type TicketPath = 'raw' | 'as-is' | 'version' | 'convert';

/** A ticket asked for an item at a play's start or after a failure. */
export interface Attempt {
  at: number;
  path: TicketPath;
}

/** The tickets asked for each item at a play's start or after a failure, within RETRY_WINDOW_MS. */
const attempts = new Map<string, Attempt[]>();

/** How long a ticket asked for an item counts against its retries. */
export const RETRY_WINDOW_MS = 3 * 60_000;
/** The most tickets of one kind for an item within the window. */
export const RETRIES_PER_PATH = 2;
/** The most tickets for an item within the window, whatever their kind. */
export const RETRIES_TOTAL = 4;
/** The wait before the second retry within the window; it doubles for each after. */
export const RETRY_BACKOFF_MS = 2000;
/** A streamed copy's own retries, after the fallback onto it: at most total tickets, perPath of a kind. */
export const STREAMED_RETRIES = { total: 3, perPath: 2 };
/** What attempts are kept under for an item's streamed copy, beside the item's own. */
const STREAMED_KEY = '\u0000streamed';

/** state.error when the item's retries are spent. */
export const GAVE_UP =
  "This video couldn't be played on this device, even converted. We've stopped trying for now; close the player and try again later, or try another device.";

/**
 * Whether one more ticket of kind path may be asked for after a failure,
 * given the item's tickets so far (history), and how long to wait first:
 * none for the first retry, RETRY_BACKOFF_MS for the second, doubling
 * after. Tickets older than RETRY_WINDOW_MS don't count.
 */
export function retryPlan(
  history: readonly Attempt[],
  path: TicketPath,
  now: number,
  limits: { total: number; perPath: number } = { total: RETRIES_TOTAL, perPath: RETRIES_PER_PATH },
): { ok: boolean; waitMs: number } {
  const recent = history.filter((a) => now - a.at < RETRY_WINDOW_MS);
  const ofPath = recent.filter((a) => a.path === path).length;
  if (recent.length >= limits.total || ofPath >= limits.perPath) return { ok: false, waitMs: 0 };
  // The play's first ticket is no retry: the first retry goes at once.
  const retries = Math.max(0, recent.length - 1);
  return { ok: true, waitMs: retries === 0 ? 0 : RETRY_BACKOFF_MS * 2 ** (retries - 1) };
}

/** Forgets what this page learned of its items' plays: the failed new player, the retries. For tests. */
export function forgetPlayHistory() {
  newPlayerFailedItems.clear();
  attempts.clear();
}

const REASON_SHOWN = 400;

/** Why a started new player gave way, in its own words. */
const KEPT_LOADING = 'it kept loading';
const STOPPED_PLAYING = 'it stopped playing';
const NOT_STARTED = "it didn't start in time";

/** The code a fallback's reason is reported under (null: it can't run here). */
export function fallbackCode(reason: string | null, atStart: boolean): string {
  if (reason === null) return 'unsupported';
  if (reason === KEPT_LOADING) return 'kept_loading';
  if (reason === STOPPED_PLAYING) return 'stopped_playing';
  if (reason.startsWith(NOT_STARTED)) return 'start_timeout';
  if (reason.startsWith('the picture')) return 'picture';
  return atStart ? 'start_failed' : 'failed';
}

const DETAIL_SENT = 300;

/** A reason as the fallback report carries it: one line, no URLs, at most DETAIL_SENT characters. */
export function fallbackDetail(reason: string): string {
  const d = reason.replace(/[a-z][a-z0-9+.-]*:\/\/\S*/gi, '[url]').replace(/\s+/g, ' ').trim();
  return d.length > DETAIL_SENT ? d.slice(0, DETAIL_SENT) + '…' : d;
}

/** reason, or its first and last REASON_SHOWN characters if it is longer. */
export function shortReason(reason: string): string {
  if (reason.length <= 2 * REASON_SHOWN + 20) return reason;
  return `${reason.slice(0, REASON_SHOWN)} […] ${reason.slice(-REASON_SHOWN)}`;
}

export class PlaybackController {
  readonly video: HTMLVideoElement;
  private readonly opts: ControllerOptions;
  private readonly client: Client;
  private s: PlayerState;
  private hlsLoad: Promise<HlsClass | null> | null = null;
  private hls: HlsInstance | null = null;
  private offsetMs = 0;
  /** Local seconds to seek to once the media (or a reloaded playlist) is ready. */
  private pendingLocal: number | null = null;
  private timer: ReturnType<typeof setInterval> | null = null;
  private seekTimer: ReturnType<typeof setTimeout> | null = null;
  /** A seek waiting to settle, in item ms. */
  private seekTarget: number | null = null;
  private seekGen = 0;
  private stopped = false;
  /** Watched to the end: the viewer moved on to the next episode from the credits. */
  private finished = false;
  /** When the video was last paused, or null while it plays. */
  private pausedAt: number | null = null;
  private lastMs: number;
  private readonly cleanups: (() => void)[] = [];
  private audio: number | undefined;
  private subtitle: number | null;
  private version: string | undefined;
  /** The last ticket the server gave, kept while the next is asked for. */
  private lastTicket: Ticket | null = null;
  /** The last ticket's length (duration_ms): the copy whose time a position carried to the next is in. 0 before one. */
  private carriedFromMs = 0;
  /** The viewer picked this.version; otherwise it is the server's choice, kept for its track indexes. */
  private versionPicked: boolean;
  private audioLanguage: string | undefined;
  private subtitleLanguage: string | undefined;
  /** The TextTracks made for WebVTT subtitles, by stream index (a TextTrack can't be removed). */
  private readonly textTracks = new Map<number, TextTrack>();
  private subTimer: ReturnType<typeof setTimeout> | null = null;
  private subGen = 0;
  /** Loads of each fragment of the current run, by type and number. */
  private fragLoads = new Map<string, number>();
  /** When this ticket first played, or null before it has. */
  private playingSince: number | null = null;
  /** No stall counts before this time (a seek's grace). */
  private seekGraceUntil = 0;
  /** When each counted stall of this ticket began. */
  private stalls: number[] = [];
  private stallTimer: ReturnType<typeof setTimeout> | null = null;
  /** The viewer dismissed the stall notice: it isn't raised again this play. */
  private stallsDismissed = false;
  private readonly debug: boolean;
  /** The new player playing, if it is. */
  private engine: EnginePlayer | null = null;
  /** How the engine's play goes once started, sent when it stops (playHealth.ts). */
  private health: { h: PlayHealth; ticket: string; end: PlayEnd } | null = null;
  /** Bumped when the new player stops, so a late start or status of an old one is ignored. */
  private engineGen = 0;
  private surfaceEl: HTMLElement | null = null;
  /** Ends the wait for the new player to start. */
  private engineCancel: (() => void) | null = null;
  /** The new player's start deadline, from the start of its play until its media clock advances. */
  private engineStartTimer: ReturnType<typeof setTimeout> | null = null;
  /** Polls the new player's media clock until it advances enough to count as started. */
  private engineStartPoll: ReturnType<typeof setInterval> | null = null;
  /** Runs while the started new player says it is loading: it gives way if that lasts. */
  private engineLoadingTimer: ReturnType<typeof setTimeout> | null = null;
  /** The next sample of the started new player's picture check. */
  private pictureTimer: ReturnType<typeof setTimeout> | null = null;
  /** Ends watching the new player's sound start. */
  private soundOff: (() => void) | null = null;
  /** The viewer tapped "Tap for sound" this play: it isn't offered again. */
  private soundHintDone = false;
  private newWanted: boolean;
  /** The new player failed this play: the usual one plays until it is turned on again. */
  private newFailed = false;
  /** The browser refused a ticket as it is: ask for the video converted. */
  private convert = false;
  private noticeTimer: ReturnType<typeof setTimeout> | null = null;
  /** The new player plays a file (not a channel). */
  private engineFile = false;
  /** The new player plays a channel. */
  private engineLive = false;
  /** The closed captions the new player says show ('' for none). */
  private engineCaptions = '';
  private fileTimer: ReturnType<typeof setInterval> | null = null;
  /** A seek in the file the new player hasn't reached yet, which positionMs answers meanwhile. */
  private fileSeek: { ms: number; until: number } | null = null;
  /** The new player's subtitle: its cues so far, and the read in flight from subFrom, reached up to subReached (ms). */
  private cues: (Cue & { picture?: PictureCue })[] = [];
  private cueKeys = new Set<string>();
  private subAbort: AbortController | null = null;
  private subFrom = 0;
  private subReached = 0;
  private subDone = false;
  /** Seconds the subtitle shows later than its file says (negative: earlier); per playback, set by setSubtitleOffset. */
  private subOffset = 0;
  /** The cues of the WebVTT track in a TextTrack, as the file says, so a change of offset can place them again. */
  private textCues: Cue[] = [];
  private shownText: TextTrack | null = null;
  private subOffsetTimer: ReturnType<typeof setTimeout> | null = null;
  /** The language of a subtitle just downloaded, to show its file from the next ticket (restartWithSubtitles). */
  private newSubtitleIn: string | undefined;
  /** The tickets ended (DELETEd, or ended by the server): none is ended twice. */
  private readonly endedTickets = new Set<string>();
  /** Whether a ticket has been asked for yet: the first counts toward the item's retries. */
  private asked = false;
  /** The tickets whose usual-player failure was reported: one report each. */
  private readonly reportedTickets = new Set<string>();
  /** The last media segment the usual player loaded, as a path without its query. */
  private lastSegment = '';
  /** The streamed copies the last ticket that listed any listed (see Streamed copies above). */
  private streamedVersions: MediaVersion[] = [];
  /** The play fell back on a streamed copy: its tickets count toward STREAMED_RETRIES. */
  private onStreamed = false;
  /** The server preferred a streamed copy to converting the owned one: a failure asks for the owned copy. */
  private preferred = false;
  /** A preferred streamed copy failed here: the tickets ask for the owned copy. */
  private owned = false;
  /** Streamed copies that failed here, never fallen back on. */
  private failedStreamed = new Set<string>();
  /** The tallest picture the tickets ask for: opts.maxHeight, then the viewer's Quality pick (setMaxHeight). */
  private maxHeight: number | undefined;

  constructor(video: HTMLVideoElement, opts: ControllerOptions) {
    this.video = video;
    this.opts = opts;
    this.client = opts.client ?? api;
    this.debug = opts.debug ?? debugWanted();
    this.lastMs = opts.startMs;
    this.audio = opts.audio;
    this.subtitle = opts.subtitle ?? null;
    this.subOffset = opts.subtitleOffset ?? 0;
    this.version = opts.version;
    this.maxHeight = opts.maxHeight;
    this.versionPicked = opts.version !== undefined && !!opts.versionPicked;
    this.audioLanguage = opts.audioLanguage;
    this.subtitleLanguage = opts.subtitleLanguage;
    this.newWanted = !!opts.newPlayer?.wanted;
    this.s = {
      phase: 'starting',
      ticket: null,
      mode: null,
      error: '',
      subtitle: this.subtitle,
      stalling: false,
      notice: '',
      noticeDetail: '',
      tapForSound: false,
      subtitleText: '',
      subtitlePicture: null,
      retryable: true,
    };
  }

  get state(): PlayerState {
    return this.s;
  }

  private set(p: Partial<PlayerState>) {
    if (this.debug && p.phase && p.phase !== this.s.phase) this.log('phase', this.s.phase, '→', p.phase, p.error ?? '');
    this.s = { ...this.s, ...p };
    this.opts.onChange?.(this.s);
  }

  get durationMs(): number {
    return this.s.ticket?.duration_ms ?? 0;
  }

  /** Whether the ticket is a live channel's. */
  get live(): boolean {
    return !!this.s.ticket?.live;
  }

  /** The item position now: a pending seek's target, or the video's. */
  positionMs(): number {
    if (this.seekTarget !== null) return this.seekTarget;
    if (this.pendingLocal !== null) return this.offsetMs + this.pendingLocal * 1000;
    if (!this.s.ticket) return this.lastMs;
    if (this.s.mode === 'webgpu' && !this.s.ticket.live) return this.filePositionMs();
    const t = this.video.currentTime;
    return Number.isFinite(t) ? this.offsetMs + t * 1000 : this.lastMs;
  }

  /**
   * Opens a ticket at startMs and starts playing it. retry is for a ticket
   * asked for because one failed: it counts toward the item's retries, and
   * the play stops with GAVE_UP when they are spent (see Retries above).
   */
  async start(startMs = this.opts.startMs, retry = false): Promise<void> {
    // Stalls are counted afresh for each ticket (another version, say).
    this.stalls = [];
    this.playingSince = null;
    this.lastSegment = '';
    this.set({ phase: 'starting', error: '', stalling: false, retryable: true });
    // The new player is loaded first: where it can't run, no raw is asked.
    const engine = this.newPlayerOn() ? await this.loadNewPlayer() : null;
    if (this.newPlayerOn() && !engine) this.newFailed = true;
    // hls.js loads while the server opens the ticket.
    if (!this.newPlayerOn() && this.needsHlsJs()) void this.hlsJs().catch(() => {});
    const profile = this.opts.profile ?? (await (this.opts.measure ?? measureProfile)().catch(() => browserProfile()));
    if (this.stopped) return;
    const raw = !this.convert && this.newPlayerOn();
    const lowData = typeof this.opts.lowData === 'function' ? this.opts.lowData() : !!this.opts.lowData;
    if (this.s.lowData !== undefined && this.s.lowData !== lowData) this.lowDataChanged();
    const refused = this.version === undefined ? [...(refusedVersions.get(this.opts.item) ?? [])] : [];
    const excluding = refused.length > 0 && !this.opts.catchup;
    const path: TicketPath = this.convert ? 'convert' : raw ? 'raw' : excluding ? 'version' : 'as-is';
    if (retry || !this.asked) {
      const item = this.opts.item + (this.onStreamed ? STREAMED_KEY : '');
      const history = attempts.get(item) ?? [];
      if (retry) {
        const plan = retryPlan(history, path, Date.now(), this.onStreamed ? STREAMED_RETRIES : undefined);
        if (!plan.ok) {
          if (this.debug) this.log('retries spent for', item, history);
          this.giveUp(startMs);
          return;
        }
        if (plan.waitMs > 0) {
          await new Promise((resolve) => setTimeout(resolve, plan.waitMs));
          if (this.stopped || this.s.ticket) return;
        }
      }
      this.asked = true;
      const now = Date.now();
      attempts.set(item, [...history.filter((a) => now - a.at < RETRY_WINDOW_MS), { at: now, path }]);
    }
    const decodeLimit = raw ? (this.opts.rawLimit === undefined ? rawDecodeLimit() : this.opts.rawLimit) : null;
    // What it decodes past the server's table in this browser (HE-AAC): without it, the server keeps such audio off it.
    const rawAudio = raw && engine?.rawAudio ? await bounded(engine.rawAudio(), RAW_AUDIO_WAIT_MS, []) : [];
    if (this.stopped) return;
    const maxHeight = lowData ? lowDataHeight(this.maxHeight) : this.maxHeight;
    // The viewer's Quality pick holds the engine's file too: a taller one
    // is played the usual way, converted down (the server's rawOverCap).
    const limit = raw ? heightRawLimit(lowData ? lowDataRawLimit(decodeLimit) : decodeLimit, maxHeight) : null;
    // A position carried from an earlier ticket is in that copy's time:
    // its length goes with it, for the server to scale (Copies' lengths).
    const fromMs = this.opts.catchup ? 0 : this.carriedFromMs;
    let t: Ticket;
    try {
      t = await startPlayback(
        {
          item: this.opts.item,
          start_ms: Math.max(0, Math.round(startMs)),
          ...(fromMs > 0 && startMs > 0 ? { start_duration_ms: fromMs } : {}),
          profile: lowData ? lowDataProfile(profile) : profile,
          ...(lowData ? { low_data: true } : {}),
          ...(this.owned ? { owned: true } : {}),
          ...(this.opts.catchup ? { catchup: this.opts.catchup } : {}),
          ...(this.opts.trailer ? { trailer: true } : {}),
          ...(this.audio !== undefined ? { audio: this.audio } : {}),
          ...(this.subtitle !== null ? { subtitle: this.subtitle } : {}),
          ...(this.version !== undefined ? { version: this.version } : {}),
          ...(this.version !== undefined && !this.versionPicked ? { version_auto: true } : {}),
          ...(this.onStreamed && !this.versionPicked ? { streamed_fallback: true } : {}),
          ...(excluding ? { exclude_versions: refused } : {}),
          ...(this.audioLanguage ? { audio_language: this.audioLanguage } : {}),
          ...(this.subtitleLanguage ? { subtitle_language: this.subtitleLanguage } : {}),
          ...(maxHeight ? { max_height: maxHeight } : {}),
          ...(this.convert ? { convert: true } : raw
              ? { raw: true, ...(limit ? { raw_limit: limit } : {}), ...(rawAudio.length > 0 ? { raw_audio: rawAudio } : {}) }
              : {}),
        },
        this.client,
      );
    } catch (e) {
      if (this.stopped) return;
      if (e instanceof ApiError && e.status === 409 && e.code === 'recording_in_progress' && this.opts.onRecordingInProgress) {
        this.opts.onRecordingInProgress();
      } else this.fail(startError(e), !(e instanceof ApiError && e.code === 'busy'));
      return;
    }
    // Where this copy starts: startMs, or that scaled to its length.
    const at = fromMs > 0 && t.start_ms !== undefined ? t.start_ms : startMs;
    if (!t.live) this.carriedFromMs = t.duration_ms;
    if (this.stopped) {
      // Closed while the ticket was being opened: end it at once.
      void this.endTicket(t, at);
      return;
    }
    this.lastMs = t.live ? 0 : at;
    const streamed = t.versions?.filter((x) => x.streamed) ?? [];
    if (streamed.length > 0) this.streamedVersions = streamed;
    if (t.streamed_preferred && !this.versionPicked) {
      // The server chose a streamed copy over converting the owned one: no fallback.
      this.preferred = true;
    } else if (t.streamed && !this.versionPicked && !this.onStreamed && !this.preferred) {
      // The server fell back on a streamed copy: the owned one failed there.
      this.onStreamed = true;
      this.notify(STREAMED_FALLBACK);
    }
    const playing = t.versions?.find((x) => x.selected);
    if (playing) {
      // The indexes asked for from here on are this version's.
      this.version = playing.id;
      if (refused.includes(playing.id)) {
        // Nothing else plays as it is: the server converted the best.
        this.convert = true;
        this.notify(CONVERT_FALLBACK);
      }
      this.audio = t.tracks.audio.find((a) => a.selected)?.index ?? this.audio;
    }
    if (this.newSubtitleIn) {
      // A subtitle was just downloaded: the newest of the media server's own files in its language, which has the largest index.
      const language = this.newSubtitleIn;
      this.newSubtitleIn = undefined;
      const fresh = t.tracks.subtitles.filter((x) => x.external && x.language === language).sort((x, y) => y.index - x.index)[0];
      if (fresh) {
        this.subtitle = fresh.index;
        this.set({ subtitle: fresh.index });
      }
    }
    const sub = t.tracks.subtitles.find((x) => x.selected);
    if (this.subtitle === null && sub && this.subtitleLanguage) {
      // The server chose it by language (a version's, or the viewer's preference).
      this.subtitle = sub.index;
      this.set({ subtitle: sub.index });
    }
    this.lastTicket = t;
    this.set({ ticket: t, lowData });
    try {
      await this.attach(t, at);
    } catch (e) {
      if (!this.stopped && this.s.ticket === t) this.fail(errorMessage(e));
      return;
    }
    // Stopped, or another ticket took over (the new player gave way).
    if (this.stopped || this.s.ticket !== t) return;
    this.set({ phase: 'ready' });
    this.startTimer();
    this.showSubtitle();
  }

  /** Whether to ask for and play in the new player. */
  private newPlayerOn(): boolean {
    return !!this.opts.newPlayer && this.newWanted && !this.newFailed &&
      !newPlayerFailedItems.has(this.failKey()) && !newPlayerPaused();
  }

  /**
   * What a failure of the new player is remembered by for the page's life:
   * the item, or for catch-up the program on its channel (the channel
   * itself still plays live in it).
   */
  private failKey(): string {
    const c = this.opts.catchup;
    return c ? `${this.opts.item}@${c.start}` : this.opts.item;
  }

  /**
   * Whether t is a catch-up program copied for the Reeltinee engine: its only
   * stream is the raw playlist (an EVENT playlist of the archive's
   * MPEG-TS), with no HLS for the usual player behind it.
   */
  private catchupCopy(t: Ticket): boolean {
    return !!this.opts.catchup && !t.live && !!t.raw_url && t.url === t.raw_url;
  }

  /**
   * Ends ticket t on the server, recording atMs, unless it was ended
   * already: a ticket let go of is ended once, never again.
   */
  private endTicket(t: Ticket, atMs?: number, keepalive = false): Promise<void> {
    if (this.endedTickets.has(t.id)) return Promise.resolve();
    this.endedTickets.add(t.id);
    return stopPlayback(t.id, t.live ? undefined : atMs, this.client, keepalive).catch(() => {});
  }

  /** The item's retries are spent: the play stops, saying so, with nothing more to try. */
  private giveUp(atMs = this.lastMs) {
    if (this.fallBackOnStreamed(atMs)) return;
    this.fail(GAVE_UP, false);
    this.set({ retryable: false });
  }

  /**
   * The owned copy's play ended in an error: plays the first streamed
   * copy the last ticket listed instead, with its own retries. False when
   * there is none, or the play is on one already.
   */
  private fallBackOnStreamed(atMs: number): boolean {
    const sv = this.streamedVersions.find((x) => !this.failedStreamed.has(x.id));
    if (!sv || this.onStreamed || this.stopped || this.opts.catchup || this.opts.trailer || this.s.ticket?.live) return false;
    if (this.s.ticket?.streamed) return false;
    if (this.debug) this.log('falling back on the streamed copy', sv.id);
    const t = this.s.ticket;
    if (t) this.releaseTracks(t);
    this.onStreamed = true;
    this.preferred = false;
    this.convert = false;
    this.version = sv.id;
    this.versionPicked = false;
    this.notify(STREAMED_FALLBACK);
    this.set({ ticket: null, mode: null });
    void this.start(atMs, true);
    return true;
  }

  /**
   * A streamed copy the server preferred failed here: asks for the owned
   * copy instead (owned), counted toward the item's retries. False when
   * the play isn't on a preferred copy.
   */
  private fallBackOnOwned(t: Ticket | null, atMs: number): boolean {
    if (!this.preferred || this.stopped || !t?.streamed) return false;
    const sel = t.versions?.find((x) => x.selected);
    if (sel) this.failedStreamed.add(sel.id);
    if (this.debug) this.log('the preferred streamed copy failed, asking for the owned copy', sel?.id);
    this.releaseTracks(t);
    this.preferred = false;
    this.owned = true;
    this.convert = false;
    this.version = undefined;
    this.notify(OWNED_FALLBACK);
    this.teardownMedia();
    this.set({ ticket: null, mode: null });
    void this.endTicket(t, atMs);
    void this.start(atMs, true);
    return true;
  }

  /** Loads the new player within the start deadline; null when it can't run or takes too long. */
  private async loadNewPlayer(): Promise<Engine | null> {
    const load = this.opts.newPlayer!.load().catch(() => null);
    let timer: ReturnType<typeof setTimeout> | undefined;
    const deadline = new Promise<null>((resolve) => {
      timer = setTimeout(() => {
        // Too slow is a failed start; one that can't run here answers at once, and isn't.
        if (!this.stopped && newPlayerStartFailed()) this.notify(NEW_PLAYER_PAUSED);
        resolve(null);
      }, this.opts.newPlayerStartMs ?? NEW_PLAYER_START_MS);
    });
    return Promise.race([load, deadline]).finally(() => clearTimeout(timer));
  }

  /** Ends the new player's start deadline. */
  private clearEngineStartTimer() {
    if (this.engineStartTimer) clearTimeout(this.engineStartTimer);
    this.engineStartTimer = null;
  }

  /** Stops polling the new player's media clock, and the wait on its loading. */
  private clearEngineStartPoll() {
    if (this.engineStartPoll) clearInterval(this.engineStartPoll);
    this.engineStartPoll = null;
    if (this.engineLoadingTimer) clearTimeout(this.engineLoadingTimer);
    this.engineLoadingTimer = null;
  }

  private async attach(t: Ticket, startMs: number): Promise<void> {
    const v = this.video;
    this.listen('ended', () => void this.onEnded());
    this.listen('pause', () => {
      this.pausedAt = Date.now();
      this.engine?.pause();
      if (!v.ended && this.s.phase === 'ready') void this.report();
    });
    this.listen('play', () => {
      this.pausedAt = null;
      this.engine?.play().catch(() => {});
    });
    this.listen('volumechange', () => {
      this.engine?.setVolume(v.volume);
      this.engine?.setMuted(v.muted);
    });
    this.listen('waiting', () => this.onWaiting());
    this.listen('playing', () => {
      this.playingSince ??= Date.now();
      this.clearStall();
    });
    this.listen('pause', () => this.clearStall());
    this.listen('seeking', () => this.seeked());
    this.listen('loadedmetadata', () => this.applyPending());
    if (this.debug) {
      for (const type of ['waiting', 'stalled', 'playing', 'seeking', 'seeked', 'pause', 'error']) {
        this.listen(type, () => this.log('video', type, 'at', v.currentTime.toFixed(3), 'buffered', bufferedText(v)));
      }
    }
    // Closed captions are a text track the player makes itself (hls.js
    // when it first meets CEA-608 in the video, Safari from the
    // playlist): turn each on or off as it comes, and back if the
    // player changes it.
    const tracks = v.textTracks as TextTrackList | undefined;
    if (tracks && typeof tracks.addEventListener === 'function') {
      const fn = () => this.applyCaptions();
      for (const type of ['addtrack', 'change']) {
        tracks.addEventListener(type, fn);
        this.cleanups.push(() => tracks.removeEventListener(type, fn));
      }
    }
    this.listen('error', () => {
      if (this.s.mode === 'hls.js' || this.s.mode === 'webgpu' || this.stopped) return;
      if (this.s.ticket === t) this.reportUsualFailure(t, 'the video element failed');
      // The browser's own player refused it before showing a frame (Safari
      // does that to some HDR video sent as it is).
      if (this.refused(t)) return;
      this.fail('The video could not be played.');
    });

    const forNew = t.raw_url && t.probe_url && (t.live || t.method === 'direct' || this.catchupCopy(t)) && this.newPlayerOn();
    if (forNew && (await this.startEngine(t, startMs))) return;
    if (this.stopped) return;
    if (this.catchupCopy(t)) {
      // Nothing but the engine plays a copy (it was turned off meanwhile):
      // a new ticket at the position, without raw.
      this.newFailed = true;
      this.lastMs = startMs;
      this.teardownMedia();
      this.set({ ticket: null, mode: null });
      void this.endThenStart(t, startMs);
      return;
    }

    if (t.method === 'direct') {
      this.offsetMs = 0;
      this.pendingLocal = startMs > 0 ? startMs / 1000 : null;
      this.set({ mode: 'direct' });
      v.src = t.url;
      this.play();
      return;
    }
    await this.attachStream(t, startMs);
  }

  /**
   * The browser refused ticket t before showing a frame: asks for
   * another version when the server chose this one, or else for the
   * same converted. False when there is nothing more to try (it was a
   * conversion already, or a channel).
   */
  private refused(t: Ticket): boolean {
    if (t.live || this.opts.catchup || this.convert || this.video.readyState >= 2 || this.s.ticket !== t) return false;
    if (this.fallBackOnOwned(t, this.lastMs)) return true;
    const sel = t.versions?.find((x) => x.selected);
    const playing = sel?.id;
    // A streamed copy the play fell back on is converted, never swapped
    // for an owned version.
    if (playing !== undefined && !this.versionPicked && !sel?.streamed) {
      const item = this.opts.item;
      refusedVersions.set(item, (refusedVersions.get(item) ?? new Set()).add(playing));
      // The next ticket is the server's choice among the others (or the
      // best converted, which start notices), with its own tracks.
      this.releaseTracks(t);
      this.version = undefined;
      this.notify(VERSION_FALLBACK);
    } else {
      this.convert = true;
      this.notify(CONVERT_FALLBACK);
    }
    void this.retry(true);
    return true;
  }

  /**
   * Low data mode changed since the last ticket: a version Reeltinee chose
   * (not the viewer's pick, nor a streamed copy the play fell back on)
   * was chosen for the other mode, so the next ticket doesn't name it, nor
   * the stream indexes that are only its own, and the server chooses
   * again. The audio and subtitle go on as their languages.
   */
  private lowDataChanged() {
    const t = this.lastTicket;
    if (this.version === undefined || this.versionPicked || this.onStreamed || !t) return;
    if (this.debug) this.log('low data mode changed: the server chooses the version again, not', this.version);
    const a = t.tracks.audio.find((x) => x.index === this.audio);
    if (a?.language && a.language !== 'und') this.audioLanguage = a.language;
    this.audio = undefined;
    if (this.subtitle !== null) {
      const sub = t.tracks.subtitles.find((x) => x.index === this.subtitle);
      if (sub?.language && sub.language !== 'und') this.subtitleLanguage = sub.language;
      this.subtitle = null;
      this.set({ subtitle: null });
    }
    this.version = undefined;
    // A streamed copy the server preferred is chosen again, or not.
    this.preferred = false;
  }

  /** Lets go of ticket t's stream indexes: the audio and subtitle chosen go on as their languages. */
  private releaseTracks(t: Ticket) {
    const a = t.tracks.audio.find((x) => x.selected);
    if (a?.language && a.language !== 'und') this.audioLanguage = a.language;
    this.audio = undefined;
    if (this.subtitle !== null) {
      const sub = t.tracks.subtitles.find((x) => x.index === this.subtitle);
      if (sub?.language && sub.language !== 'und') this.subtitleLanguage = sub.language;
      this.subtitle = null;
      this.set({ subtitle: null });
    }
  }

  /** Whether HLS plays in hls.js here: Safari plays it by itself. */
  private needsHlsJs(): boolean {
    const native = this.video.canPlayType(HLS_TYPE) !== '';
    return !(native && (this.opts.profile ?? browserProfile()) === 'safari');
  }

  /** hls.js, loaded once; a failed load is tried again. */
  private hlsJs(): Promise<HlsClass | null> {
    if (!this.hlsLoad) {
      const p = (this.opts.loadHls ?? loadHlsJs)();
      this.hlsLoad = p;
      p.catch(() => {
        if (this.hlsLoad === p) this.hlsLoad = null;
      });
    }
    return this.hlsLoad;
  }

  /** Plays an HLS ticket in hls.js or the browser's own player. */
  private async attachStream(t: Ticket, startMs: number): Promise<void> {
    const v = this.video;
    this.offsetMs = t.start_offset_ms;
    // Live starts at the playlist's live edge (-1 to hls.js; a native
    // player starts there by itself).
    const local = t.live ? -1 : Math.max(0, (startMs - t.start_offset_ms) / 1000);
    const Hls = this.needsHlsJs() ? await this.hlsJs() : null;
    if (this.stopped) return;
    if (Hls) {
      this.set({ mode: 'hls.js' });
      // hls.js makes its captions tracks from an empty data: URL, which
      // the CSP blocks; give them the one blob: URL it allows instead.
      patchHlsCaptionTracks();
      // No worker: the app's CSP allows workers only from 'self', and
      // hls.js would make its worker from a blob. Subtitles are the
      // controller's (showSubtitle), not hls.js's renditions.
      const hls = new Hls({ autoStartLoad: false, enableWorker: false });
      hls.subtitleDisplay = false;
      this.hls = hls;
      this.pendingLocal = local;
      hls.on(Hls.Events.MANIFEST_PARSED, () => {
        const at = this.pendingLocal ?? (t.live ? -1 : 0);
        this.pendingLocal = null;
        hls.startLoad(at);
        this.play();
      });
      hls.on(Hls.Events.ERROR, (_e, data) => {
        if (this.debug) this.log('hls error', data.details, data.fatal ? 'fatal' : '');
        if (!data.fatal || this.stopped) return;
        if (this.s.ticket === t) this.reportUsualFailure(t, 'hls.js failed', data);
        // The browser took none of the media (a codec it said it plays).
        if (data.type === 'mediaError' && this.refused(t)) return;
        // The server's conversion limit, reached as the playlist starts.
        if (data.response?.code === 503) {
          this.fail('The server is busy playing other videos. Try again in a minute.', false);
          return;
        }
        this.fail('The video could not be played (' + data.details + ').');
      });
      hls.on(Hls.Events.FRAG_LOADING, (_e, data) => {
        const f = data.frag;
        const key = f.type + ':' + f.sn;
        const n = (this.fragLoads.get(key) ?? 0) + 1;
        this.fragLoads.set(key, n);
        if (this.debug) this.log('load', key, 'start', f.start.toFixed(3), 'try', n);
        // hls.js loads the init segment again on some reloads of a growing
        // playlist; counting it would end a healthy stream.
        if (f.sn !== 'initSegment' && n > MAX_FRAGMENT_LOADS && !this.stopped) {
          this.fail('The video kept stopping at the same place. Try another version, if there is one.');
        }
      });
      hls.on(Hls.Events.FRAG_LOADED, (_e, data) => {
        const f = data.frag;
        if (f.sn !== 'initSegment') this.lastSegment = `${f.type}:${f.sn} ${pathOnly(f.url)}`;
      });
      if (this.debug) {
        hls.on(Hls.Events.FRAG_BUFFERED, (_e, data) => this.log('buffered', data.frag.type + ':' + data.frag.sn));
      }
      hls.attachMedia(v);
      hls.loadSource(t.url);
      return;
    }
    if (v.canPlayType(HLS_TYPE) !== '') {
      this.set({ mode: 'native' });
      this.pendingLocal = local > 0 && !t.live ? local : null;
      v.src = t.url;
      this.play();
      return;
    }
    throw new Error("This browser can't play HLS video.");
  }

  /**
   * Plays a ticket in the new player: a channel's raw ingest, or a file
   * from startMs. False when a channel's couldn't start (the usual player
   * is then to play the ticket); true once it plays, when the play was
   * stopped or moved on meanwhile, or when a file's gave way to a new
   * ticket (fileFallBack).
   */
  private async startEngine(t: Ticket, startMs: number): Promise<boolean> {
    const np = this.opts.newPlayer!;
    const gen = ++this.engineGen;
    // A new play: nothing of an old start may answer or keep polling.
    this.engineCancel?.();
    this.engineCancel = null;
    this.clearEngineStartTimer();
    this.clearEngineStartPoll();
    const file = !t.live;
    // A catch-up copy's time 0 is start_offset_ms into the program; a file's is its start.
    this.offsetMs = this.catchupCopy(t) ? t.start_offset_ms : 0;
    const stale = () => this.stopped || gen !== this.engineGen || this.s.ticket !== t;
    try {
      const engine = await np.load();
      const surface = np.surface();
      if (stale()) return true;
      if (!engine) {
        // It can't run here after all (no WebGPU adapter): nothing to say.
        this.newFailed = true;
        if (file) this.fileFallBack(t, startMs, null);
        return file;
      }
      if (!surface) throw new Error('the new player has nowhere to draw');
      this.surfaceEl = surface;
      // Each start draws in its own box: a stopped start that is still
      // opening keeps to its box, gone from the page, and can't disturb
      // the next start or the page's layout.
      const box = document.createElement('div');
      box.style.cssText = 'position:absolute;inset:0';
      surface.appendChild(box);
      this.lastMs = startMs;
      this.set({ mode: 'webgpu' });
      /** Its media clock when it started, to tell whether it has advanced since. */
      let startClock: number | null = null;
      let lastClock: number | null = null;
      let started = false;
      let playingSeen = false;
      let lastStatus: EngineStatus | null = null;
      const settle = () => {
        if (started) return;
        started = true;
        newPlayerStarted();
        this.clearEngineStartTimer();
        this.clearEngineStartPoll();
        // Started, it is watched: a clock that stops for STALL_GRACE_MS while
        // it says it plays gives way, once.
        const p = this.engine;
        if (!p || typeof p.currentTime !== 'function') return;
        this.checkPicture(t, p, box, gen);
        const watchSound = this.watchSound(p, gen);
        let last = p.currentTime();
        let movedAt = Date.now();
        const health = new PlayHealth(this.catchupCopy(t) ? 'catchup' : file ? 'file' : 'live');
        health.tick(last, true);
        this.health = { h: health, ticket: t.id, end: 'stopped' };
        this.engineStartPoll = setInterval(() => {
          if (gen !== this.engineGen || this.stopped || this.engine !== p) return;
          watchSound(lastStatus === 'playing');
          const now = p.currentTime!();
          health.tick(now, !this.video.paused && (lastStatus === 'playing' || lastStatus === 'loading'));
          if (lastStatus !== 'playing' || this.video.paused || (Number.isFinite(now) && now !== last)) {
            last = now;
            movedAt = Date.now();
            return;
          }
          if (Date.now() - movedAt < STALL_GRACE_MS) return;
          if (file) this.fileFallBack(t, this.positionMs(), STOPPED_PLAYING);
          else this.fallBack(t, STOPPED_PLAYING);
        }, NEW_PLAYER_START_POLL_MS);
      };
      /** Whether its media clock has moved far enough since it started. */
      const clockAdvanced = (): boolean => {
        const p = this.engine;
        if (!p || typeof p.currentTime !== 'function') return false;
        const now = p.currentTime();
        if (!Number.isFinite(now)) return false;
        // A jump (a live stream's clock moving to the media's own time as it
        // opens, or back as it rejoins) is not playing: count from there.
        if (startClock === null || lastClock === null || Math.abs(now - lastClock) > NEW_PLAYER_CLOCK_JUMP_S) startClock = now;
        lastClock = now;
        return now >= startClock + NEW_PLAYER_START_ADVANCE_S;
      };
      /** A player with a clock starts only by its clock moving; 'playing' is not enough. */
      const pollStart = () => {
        if (started || gen !== this.engineGen || this.stopped) return;
        if (clockAdvanced()) settle();
      };
      const onStatus = (status: EngineStatus, detail: string | null) => {
        if (gen !== this.engineGen || this.stopped) return;
        if (this.debug) this.log('new player', status, detail ?? '');
        const previous = lastStatus;
        lastStatus = status;
        if (status === 'playing') {
          playingSeen = true;
          // An older build without a clock is started by 'playing', as before.
          if (this.engine && typeof this.engine.currentTime !== 'function') settle();
        }
        // Once started, a live rejoin or a stall reports 'loading': one that
        // lasts STALL_GRACE_MS without playing again gives way.
        if (status === 'loading' && started && previous !== 'loading') this.health?.h.loading();
        if (status === 'failed' && this.health) this.health.end = 'failed';
        if (status === 'ended' && this.health) this.health.end = 'ended';
        if (status === 'loading' && started && !this.engineLoadingTimer) {
          this.engineLoadingTimer = setTimeout(() => {
            this.engineLoadingTimer = null;
            if (gen !== this.engineGen || this.stopped) return;
            if (file) this.fileFallBack(t, this.positionMs(), KEPT_LOADING);
            else this.fallBack(t, KEPT_LOADING);
          }, STALL_GRACE_MS);
        } else if (status !== 'loading' && this.engineLoadingTimer) {
          clearTimeout(this.engineLoadingTimer);
          this.engineLoadingTimer = null;
        }
        if (status === 'failed' && file) this.fileFallBack(t, this.positionMs(), detail ?? 'it failed', !started);
        else if (status === 'failed') this.fallBack(t, detail ?? 'it gave up', !started);
        else if (status === 'ended' && file && this.catchupCopy(t) && this.positionMs() < t.duration_ms - COPY_END_MARGIN_MS) {
          // The copy's playlist ran out before the program's end (the
          // archive is still being read, or stopped): go on from here.
          this.renewCopy(t, this.positionMs());
        } else if (status === 'ended' && file) void this.onEnded();
      };
      // It has newPlayerStartMs from here until its media clock advances:
      // 'playing' alone can come before a frame is drawn. A stop or fallback
      // meanwhile ends the wait (and it, when it answers), and a start that
      // answers without advancing gives way when the deadline does.
      /** Why a start that ran out of time didn't start: how far it got. */
      const notStarted = (opened: boolean): string => {
        const clock = this.engine?.currentTime?.();
        const parts = [
          opened ? 'opened' : 'not opened',
          'status ' + (lastStatus ?? 'none'),
          ...(clock !== undefined ? ['clock ' + (Number.isFinite(clock) ? clock.toFixed(1) : String(clock))] : []),
        ];
        try {
          const d = engine.diagnostics?.();
          if (d) parts.push(d);
        } catch {
          // Only a detail.
        }
        return `${NOT_STARTED} (${parts.join(', ')})`;
      };
      const deadline = new Promise<null>((resolve) => {
        this.engineCancel = () => resolve(null);
        this.engineStartTimer = setTimeout(() => {
          this.engineStartTimer = null;
          if (gen !== this.engineGen || this.stopped || started) return;
          this.clearEngineStartPoll();
          if (this.engine) {
            // The last look: it may have advanced since the previous poll.
            if (clockAdvanced()) {
              settle();
              return;
            }
            if (playingSeen && typeof this.engine.currentTime !== 'function') {
              settle();
              return;
            }
            const why = notStarted(true);
            if (file) this.fileFallBack(t, this.positionMs(), why, true);
            else this.fallBack(t, why, true);
            return;
          }
          resolve(null);
        }, this.opts.newPlayerStartMs ?? (file ? NEW_PLAYER_START_MS : NEW_PLAYER_LIVE_START_MS));
      });
      const audio = t.tracks.audio.find((a) => a.selected)?.index;
      const onCaptions = (text: string) => {
        if (gen !== this.engineGen || this.stopped) return;
        this.engineCaptions = text;
        this.engineTick();
      };
      const starting = file
        ? engine.start({
            container: box,
            fileURL: t.raw_url!,
            probeURL: t.probe_url!,
            startAt: Math.max(0, startMs - this.offsetMs) / 1000,
            ...(audio !== undefined ? { audioTrack: audio } : {}),
            onStatus,
            onCaptions,
          })
        : engine.start({ container: box, playlistURL: t.raw_url!, probeURL: t.probe_url!, onStatus, onCaptions });
      const player = await Promise.race([starting, deadline]);
      if (!player || stale()) {
        this.clearEngineStartTimer();
        this.clearEngineStartPoll();
        if (player) player.stop();
        else starting.then((p) => p.stop(), () => {});
        // A failure while it started already put the usual player on.
        if (stale()) return true;
        throw new Error(notStarted(false));
      }
      this.engine = player;
      player.setVolume(this.video.volume);
      player.setMuted(this.video.muted);
      if (typeof player.currentTime === 'function') {
        startClock = lastClock = player.currentTime();
        this.engineStartPoll = setInterval(pollStart, NEW_PLAYER_START_POLL_MS);
        pollStart();
      } else if (playingSeen) {
        // It already said it plays, and there is no clock to check.
        settle();
      }
      if (file) {
        this.engineFile = true;
        this.fileTimer = setInterval(() => this.fileTick(), FILE_TICK_MS);
      } else {
        this.engineLive = true;
      }
      // It plays by itself; the video without a source follows, so its
      // paused state (the play button) is right.
      this.play();
      return true;
    } catch (e) {
      this.clearEngineStartTimer();
      this.clearEngineStartPoll();
      if (stale()) return true;
      if (file) {
        this.fileFallBack(t, startMs, failureDetail(e), true);
        return true;
      }
      this.stopEngine();
      this.newPlayerFailed(failureDetail(e), NEW_PLAYER_FALLBACK, true);
      return false;
    }
  }

  /**
   * The started new player's picture check (lib/pictureCheck.ts): a few
   * tiny samples of its picture over its first seconds, then no more. A
   * picture of the empty-decode green on every sample, while its clock
   * moves, is a failed start: the usual player takes over.
   */
  private checkPicture(t: Ticket, p: EnginePlayer, box: HTMLElement, gen: number) {
    const sample = this.opts.newPlayer?.sample;
    if (!sample || typeof p.currentTime !== 'function') return;
    const current = () => gen === this.engineGen && !this.stopped && this.engine === p;
    const samples: PictureSample[] = [];
    const from = p.currentTime();
    const take = async () => {
      this.pictureTimer = null;
      if (!current()) return;
      const px = await sample(box).catch(() => null);
      if (!current()) return;
      samples.push(px ? classifyPixels(px) : { kind: 'unreadable' });
      const v = judgePicture(samples, p.currentTime!() - from);
      if (v.verdict === 'pending') {
        this.pictureTimer = setTimeout(() => void take(), PICTURE_CHECK_INTERVAL_MS);
        return;
      }
      if (v.verdict === 'ok') return;
      if (this.debug) this.log('new player picture check failed:', v.reason);
      if (t.live) this.fallBack(t, v.reason, true);
      else this.fileFallBack(t, this.positionMs(), v.reason, true);
    };
    void take();
  }

  /**
   * Watches the started new player's sound, which may wait for its
   * AudioContext while the picture plays (lib/audioStart.ts): after
   * SOUND_HINT_MS of playing without it the page offers "Tap for sound",
   * and when it comes in late the player is lined up again where it is,
   * so its first sound isn't older than the picture. Returns the check the
   * player's poll calls, with whether it says it plays.
   */
  private watchSound(p: EnginePlayer, gen: number): (playing: boolean) => void {
    const sound = this.opts.newPlayer?.sound;
    if (!sound) return () => {};
    let waitedPlaying = false;
    let waitingSince: number | null = null;
    this.soundOff?.();
    this.soundOff = sound.onRunning(() => {
      if (gen !== this.engineGen || this.stopped || this.engine !== p) return;
      waitingSince = null;
      if (this.s.tapForSound) this.set({ tapForSound: false });
      if (!waitedPlaying) return;
      waitedPlaying = false;
      if (this.debug) this.log('new player sound started late: lining up again');
      if (typeof p.seek === 'function' && typeof p.currentTime === 'function') p.seek(p.currentTime());
    });
    return (playing) => {
      const waiting = playing && !this.video.paused && sound.waiting();
      if (!waiting) {
        waitingSince = null;
        if (this.s.tapForSound) this.set({ tapForSound: false });
        return;
      }
      waitedPlaying = true;
      waitingSince ??= Date.now();
      const offer = !this.soundHintDone && !this.video.muted && Date.now() - waitingSince >= SOUND_HINT_MS;
      if (offer !== this.s.tapForSound) this.set({ tapForSound: offer });
    };
  }

  /** The viewer tapped "Tap for sound" (call it in the tap): the new player's sound is asked to start, and the offer goes. */
  startSound() {
    this.opts.newPlayer?.sound?.resume();
    this.soundHintDone = true;
    if (this.s.tapForSound) this.set({ tapForSound: false });
  }

  /**
   * The new player can't play t's file (reason, or null when it can't run
   * here, which needs no note): a new ticket without raw plays from atMs
   * in the usual player. atStart is for a failure before it played.
   */
  private fileFallBack(t: Ticket, atMs: number, reason: string | null, atStart = false) {
    if (reason !== null && this.health?.end === 'stopped') this.health.end = 'fallback';
    this.stopEngine();
    if (reason === null) {
      this.newFailed = true;
      this.reportFallback(null, atStart);
    } else this.newPlayerFailed(reason, NEW_PLAYER_FILE_FALLBACK, atStart);
    if (this.stopped || this.s.ticket !== t) return;
    this.lastMs = atMs;
    this.teardownMedia();
    this.set({ ticket: null, mode: null });
    // End the old ticket before asking for the replacement: the server may
    // end a user's oldest when a new ticket takes its place, and a DELETE
    // that arrives after that is a 404.
    void this.endThenStart(t, atMs);
  }

  /** Ends t, then starts a new ticket at atMs: a retry, as t failed. */
  private async endThenStart(t: Ticket, atMs: number) {
    await this.endTicket(t, atMs);
    if (this.stopped || this.s.ticket) return;
    await this.start(atMs, true);
  }

  /** Whether a catch-up copy has written local seconds of its time yet. */
  private copyHas(local: number): boolean {
    const written = this.engine?.duration?.();
    return local >= 0 && typeof written === 'number' && Number.isFinite(written) && local <= written - COPY_SEEK_MARGIN_S;
  }

  /** Ends catch-up copy t and asks for a new one (raw, as before) at atMs. */
  private renewCopy(t: Ticket, atMs: number) {
    if (this.debug) this.log('catch-up copy renewed at', atMs);
    this.stopEngine();
    this.lastMs = atMs;
    this.teardownMedia();
    this.set({ ticket: null, mode: null });
    // Not a retry: moving on isn't a failure, so it spends none of the item's retries.
    void this.endTicket(t, atMs).then(() => {
      if (!this.stopped && !this.s.ticket) void this.start(atMs);
    });
  }

  /** Where the new player is in its file, in item ms. */
  private filePositionMs(): number {
    const e = this.engine;
    if (!e?.currentTime) return this.lastMs;
    const ms = this.offsetMs + e.currentTime() * 1000;
    const seek = this.fileSeek;
    if (seek) {
      if (Date.now() < seek.until && Math.abs(ms - seek.ms) > 1500) return seek.ms;
      this.fileSeek = null;
    }
    return ms;
  }

  /** Tells the page where the new player is, and shows the cue of the moment. */
  private fileTick() {
    if (!this.engineFile) return;
    this.video.dispatchEvent(new Event('timeupdate'));
    this.engineTick();
  }

  /** Whether the chosen subtitle is the video's closed captions. */
  private captionsChosen(): boolean {
    const t = this.s.ticket;
    return !!t && this.subtitle !== null && t.tracks.subtitles.some((x) => x.index === this.subtitle && x.delivery === 'captions');
  }

  /** Shows what the new player's picture has over it: the closed captions, if chosen, or a file's cue (text or picture) of the moment. */
  private engineTick() {
    if (!this.engineFile && !this.engineLive) return;
    let text = '';
    let picture: PictureCue | null = null;
    if (this.captionsChosen()) {
      text = this.engineCaptions;
    } else if (this.engineFile) {
      // A cue is in the file's time; the offset moves it later.
      const at = this.positionMs() / 1000 - this.subOffset;
      const now = this.cues.filter((c) => c.start <= at && at < c.end);
      text = now
        .filter((c) => !c.picture)
        .map((c) => cueText(c.text))
        .join('\n');
      picture = now.find((c) => c.picture)?.picture ?? null;
    }
    if (text !== this.s.subtitleText || picture !== this.s.subtitlePicture) this.set({ subtitleText: text, subtitlePicture: picture });
  }

  /**
   * Reads the new player's subtitle s (a ticket's text<n>.vtt, or a
   * picture<n>.vtt whose cues are pictures) from fromMs on, as the server
   * writes it.
   */
  private readFileSubtitle(s: SubtitleTrack, fromMs: number) {
    const url = s.url!;
    const pictures = s.delivery === 'picture';
    this.subAbort?.abort();
    if (this.subTimer) clearTimeout(this.subTimer);
    this.subTimer = null;
    const ac = new AbortController();
    this.subAbort = ac;
    const gen = this.subGen;
    // With the subtitle shown later, the cues for now are earlier in the file.
    const from = Math.max(0, Math.floor(fromMs - Math.max(0, this.subOffset) * 1000));
    this.subFrom = this.subReached = from;
    this.subDone = false;
    // Each read parses only what is new: a picture subtitle's cues add up to megabytes.
    let next = 0;
    const href = url + (url.includes('?') ? '&' : '?') + 'from=' + from;
    this.client
      .readText(
        href,
        (text) => {
          if (gen !== this.subGen) return;
          const read = parseVttFrom(text, next);
          next = read.next;
          for (const c of read.cues) {
            this.subReached = Math.max(this.subReached, c.start * 1000);
            const key = `${c.start}|${c.end}|${c.text}`;
            if (this.cueKeys.has(key)) continue;
            this.cueKeys.add(key);
            if (!pictures) {
              this.cues.push(c);
              continue;
            }
            const picture = pictureCue(c.text);
            if (picture) this.cues.push({ ...c, picture });
          }
        },
        ac.signal,
      )
      .then(
        () => {
          if (gen === this.subGen && this.subAbort === ac) this.subDone = true;
        },
        () => {
          // Read again from where it got to, unless it was let go of.
          if (gen !== this.subGen || this.subAbort !== ac || ac.signal.aborted) return;
          this.subTimer = setTimeout(
            () => this.readFileSubtitle(s, Math.max(this.subReached, this.positionMs())),
            this.opts.subtitleRefreshMs ?? 10_000,
          );
        },
      );
  }

  /** The new player gave up on t (atStart: before it played): the usual player plays it from here. */
  private fallBack(t: Ticket, reason: string, atStart = false) {
    if (this.health?.end === 'stopped') this.health.end = 'fallback';
    this.stopEngine();
    this.newPlayerFailed(reason, NEW_PLAYER_FALLBACK, atStart);
    if (this.stopped || this.s.ticket !== t) return;
    this.attachStream(t, 0).catch((e) => {
      if (!this.stopped) this.fail(errorMessage(e));
    });
  }

  private newPlayerFailed(reason: string, notice = NEW_PLAYER_FALLBACK, atStart = false) {
    if (this.debug) this.log('new player failed:', reason);
    console.warn('[reeltinee player] new player failed:', reason);
    this.newFailed = true;
    // A film or episode it failed on (it fell behind, say) isn't tried in it again on this page.
    const t = this.s.ticket;
    if (t && !t.live) newPlayerFailedItems.add(this.failKey());
    this.set({ mode: null });
    // A failed start counts toward this browser's pause, and the one that
    // pauses it says so.
    if (atStart && newPlayerStartFailed()) notice += ' ' + NEW_PLAYER_PAUSED;
    // The viewer is told in a plain sentence; the reason is behind its
    // Details, long enough to read or screenshot: a phone has no console
    // to look in. A browser's shader compiler can answer with a whole
    // program: the details show the reason's ends, and the server is sent
    // all of it.
    this.notify(notice, reason ? 20_000 : undefined, reason ? shortReason(reason) : '');
    if (reason) {
      void reportPlayerFailure(reason, this.client, { item: this.opts.item, ...(t ? { ticket: t.id } : {}) }).catch(() => {});
    }
    this.reportFallback(reason, atStart);
  }

  /**
   * Tells the server the usual player failed on ticket t (what, and
   * hls.js's error if it was hls.js's), once per ticket: the media error,
   * how it played, the ticket's kind, the last segment loaded and where
   * it was. The viewer sees only "could not be played", and a phone has
   * no console. Nothing waits for it.
   */
  private reportUsualFailure(t: Ticket, what: string, hlsError?: HlsErrorInfo) {
    if (this.reportedTickets.has(t.id)) return;
    this.reportedTickets.add(t.id);
    const v = this.video;
    const me = v.error;
    const lines = [
      'the usual player failed: ' + what,
      'mode: ' + (this.s.mode === 'native' ? 'native (the browser plays the HLS itself)' : (this.s.mode ?? 'none')),
      `ticket: ${t.id}, method ${t.method}${this.convert ? ', converted on request' : ''}${t.live ? ', live' : ''}` +
        (t.reasons.length ? ` (${t.reasons.join('; ')})` : ''),
      me ? `media error: code ${me.code} (${MEDIA_ERRORS[me.code] ?? 'unknown'})${me.message ? ': ' + me.message : ''}` : 'media error: none',
    ];
    if (hlsError) {
      const parts = [`type ${hlsError.type}`, `details ${hlsError.details}`, hlsError.fatal ? 'fatal' : 'not fatal'];
      if (hlsError.response?.code !== undefined) parts.push(`response ${hlsError.response.code}`);
      if (hlsError.reason) parts.push(`reason ${hlsError.reason}`);
      if (hlsError.error?.message) parts.push(`error ${hlsError.error.message}`);
      if (hlsError.frag) parts.push(`fragment ${hlsError.frag.type}:${hlsError.frag.sn} ${pathOnly(hlsError.frag.url)}`);
      lines.push('hls.js: ' + parts.join(', '));
    }
    lines.push('last segment loaded: ' + (this.lastSegment || lastFetched(t.id) || 'none'));
    const at = v.currentTime;
    lines.push(
      `at: ${Number.isFinite(at) ? at.toFixed(3) : String(at)} s of the stream (offset ${this.offsetMs} ms), ` +
        `readyState ${v.readyState}, networkState ${v.networkState}, buffered ${bufferedText(v) || 'none'}`,
    );
    const reason = lines.join('\n').replace(/[a-z][a-z0-9+.-]*:\/\/\S*/gi, (u) => pathOnly(u));
    if (this.debug) this.log(reason);
    void reportPlayerFailure(reason, this.client, { player: 'usual', item: this.opts.item, ticket: t.id }).catch(() => {});
  }

  /** Tells the server the new player gave way on the ticket playing, and why: no URLs, nothing to wait for. */
  private reportFallback(reason: string | null, atStart: boolean) {
    const t = this.s.ticket;
    void reportPlayerFallback(
      {
        reason: fallbackCode(reason, atStart),
        ...(reason ? { detail: fallbackDetail(reason) } : {}),
        item: this.opts.item,
        ...(t ? { ticket: t.id, decode: t.live ? 'live' : this.catchupCopy(t) ? 'catchup' : 'file' } : {}),
        at_start: atStart,
      },
      this.client,
    ).catch(() => {});
  }

  /** Sends how the engine's play went, once, if it started and played a while. */
  private reportPlay() {
    const ph = this.health;
    this.health = null;
    const sum = ph?.h.summary(ph.end, { item: this.opts.item, ticket: ph.ticket });
    if (sum) void reportPlayerPlay(sum, this.client).catch(() => {});
  }

  /** Stops the new player, if it plays, and empties its surface. */
  private stopEngine() {
    this.engineGen++;
    this.engineCancel?.();
    this.engineCancel = null;
    this.clearEngineStartTimer();
    this.clearEngineStartPoll();
    if (this.pictureTimer) clearTimeout(this.pictureTimer);
    this.pictureTimer = null;
    this.soundOff?.();
    this.soundOff = null;
    if (this.s.tapForSound) this.set({ tapForSound: false });
    this.engineFile = false;
    this.engineLive = false;
    this.engineCaptions = '';
    if (this.s.subtitleText) this.set({ subtitleText: '' });
    this.fileSeek = null;
    if (this.fileTimer) clearInterval(this.fileTimer);
    this.fileTimer = null;
    this.reportPlay();
    const e = this.engine;
    this.engine = null;
    if (e) {
      try {
        e.stop();
      } catch {
        // Gone already.
      }
    }
    this.surfaceEl?.replaceChildren();
    this.surfaceEl = null;
  }

  /** Shows a short note in state.notice for a while, with its details if any. */
  private notify(msg: string, ms?: number, detail = '') {
    if (this.noticeTimer) clearTimeout(this.noticeTimer);
    this.set({ notice: msg, noticeDetail: detail });
    this.noticeTimer = setTimeout(() => {
      this.noticeTimer = null;
      this.set({ notice: '', noticeDetail: '' });
    }, this.opts.noticeMs ?? ms ?? 8000);
  }

  /** Whether the new player is turned on (for the menu). */
  get newPlayerWanted(): boolean {
    return this.newWanted;
  }

  /**
   * Turns the new player on or off for this play. A channel playing
   * switches: on takes a new ticket (with the raw ingest), off plays the
   * same ticket in the usual player. A film or episode switches with a
   * new ticket at the current position.
   */
  setNewPlayer(on: boolean) {
    this.newWanted = on;
    this.newFailed = false;
    // The viewer turned it on: it is tried on this item again.
    if (on) newPlayerFailedItems.delete(this.failKey());
    const t = this.s.ticket;
    if (!t || !this.opts.newPlayer || this.opts.catchup || this.s.phase !== 'ready') return;
    if (on === (this.s.mode === 'webgpu')) return;
    if (on || !t.live) {
      void this.retry();
      return;
    }
    this.stopEngine();
    this.set({ mode: null });
    this.attachStream(t, 0).catch((e) => {
      if (!this.stopped) this.fail(errorMessage(e));
    });
  }

  /** The video waits for data: a stall, if it lasts STALL_MS and counts. */
  private onWaiting() {
    this.clearStall();
    const now = Date.now();
    if (this.stopped || this.s.phase !== 'ready' || this.video.paused || this.playingSince === null ||
        now - this.playingSince < STALL_GRACE_MS || now < this.seekGraceUntil) return;
    this.stallTimer = setTimeout(() => {
      this.stallTimer = null;
      if (this.stopped || this.s.phase !== 'ready') return;
      this.stalls = [...this.stalls.filter((t) => now - t < STALL_WINDOW_MS), now];
      if (this.debug) this.log('stall', this.stalls.length, 'in', STALL_WINDOW_MS / 1000, 's');
      if (this.stalls.length >= STALLS && !this.stallsDismissed && !this.s.stalling) this.set({ stalling: true });
    }, STALL_MS);
  }

  private clearStall() {
    if (this.stallTimer) clearTimeout(this.stallTimer);
    this.stallTimer = null;
  }

  /** A seek: the wait for data that follows isn't a stall. */
  private seeked() {
    this.clearStall();
    this.seekGraceUntil = Date.now() + SEEK_GRACE_MS;
  }

  /** The viewer chose to keep watching: no stall notice again this play. */
  dismissStalls() {
    this.stallsDismissed = true;
    if (this.s.stalling) this.set({ stalling: false });
  }

  private log(...parts: unknown[]) {
    console.debug('[reeltinee player]', ...parts);
  }

  private listen(type: string, fn: () => void) {
    this.video.addEventListener(type, fn);
    this.cleanups.push(() => this.video.removeEventListener(type, fn));
  }

  private applyPending() {
    if (this.pendingLocal === null || this.s.mode === 'hls.js') return;
    this.video.currentTime = this.pendingLocal;
    this.pendingLocal = null;
  }

  private play() {
    const p = this.video.play();
    // Autoplay may be refused (no gesture yet); the person presses play.
    if (p && typeof p.catch === 'function') p.catch(() => {});
  }

  private startTimer() {
    if (this.timer) clearInterval(this.timer);
    this.timer = setInterval(() => void this.report(), this.opts.progressEveryMs ?? 10_000);
  }

  /** Reports the position now. A ticket the server has ended is an error to recover from. */
  async report(): Promise<void> {
    const t = this.s.ticket;
    if (!t || this.stopped || this.s.phase !== 'ready') return;
    const at = t.live ? 0 : this.positionMs();
    this.lastMs = at;
    // A direct play (the new player's file too) holds nothing on the server to let go of.
    if (this.s.mode !== 'direct' && !this.engineFile && this.video.paused && this.pausedAt !== null &&
        Date.now() - this.pausedAt >= (this.opts.pauseLimitMs ?? 10 * 60_000)) {
      this.park(t, at);
      return;
    }
    try {
      await reportProgress(t.id, at, this.video.paused, this.client);
    } catch (e) {
      if (e instanceof ApiError && e.status === 404 && !this.stopped && this.s.ticket === t) {
        this.endedOnServer();
      }
    }
  }

  private endedOnServer() {
    // Ended there already: nothing to end again.
    if (this.s.ticket) this.endedTickets.add(this.s.ticket.id);
    this.teardownMedia();
    this.set({ ticket: null, mode: null });
    this.fail('Playback stopped on the server.', false);
  }

  /** Ends a long-paused HLS session, keeping the position to resume from. */
  private park(t: Ticket, at: number) {
    this.teardownMedia();
    this.pausedAt = null;
    this.set({ phase: 'parked', ticket: null, mode: null });
    void this.endTicket(t, at);
  }

  togglePlay() {
    if (this.s.phase === 'parked') {
      void this.start(this.lastMs);
      return;
    }
    if (this.s.phase !== 'ready') return;
    if (this.video.paused || this.video.ended) this.play();
    else this.video.pause();
  }

  /**
   * Live in the browser's player (hls.js or the browser's own HLS): the
   * stretch the stream keeps behind its edge (the server's live window,
   * 3 minutes by default) and where the picture is in it, in seconds of the
   * video's own time. Moving in it is the browser's alone; the server isn't
   * asked. Null otherwise: the new player plays live at its edge.
   */
  liveWindow(): { start: number; end: number; at: number } | null {
    const t = this.s.ticket;
    if (!t?.live || (this.s.mode !== 'hls.js' && this.s.mode !== 'native') || this.s.phase !== 'ready') return null;
    const r = this.video.seekable;
    if (!r || r.length === 0) return null;
    const start = r.start(0);
    const end = r.end(r.length - 1);
    if (!Number.isFinite(end) || !(end > start)) return null;
    return { start, end, at: this.video.currentTime };
  }

  /** Moves live playback to at (seconds of video time) in the live window, short of its very edge; Infinity is the live edge. */
  seekLive(at: number) {
    const w = this.liveWindow();
    if (!w) return;
    this.video.currentTime = Math.max(w.start, Math.min(at, w.end - LIVE_EDGE_GAP_S));
  }

  /** Moves by deltaMs from where the player is (or is going). */
  seekBy(deltaMs: number) {
    this.seekTo(this.positionMs() + deltaMs);
  }

  /**
   * Moves to an item position. A direct play seeks in the file; an HLS
   * session asks the server once a run of seeks settles.
   */
  seekTo(ms: number) {
    const t = this.s.ticket;
    // Live doesn't seek: the server answers 409 not_seekable.
    if (!t || t.live || (this.s.phase !== 'ready' && this.s.phase !== 'seeking')) return;
    const dur = t.duration_ms;
    const target = Math.max(0, dur > 0 ? Math.min(ms, dur - 1000) : ms);
    this.seeked();
    if (this.s.mode === 'direct') {
      this.video.currentTime = target / 1000;
      return;
    }
    if (this.engineFile && this.engine?.seek) {
      const local = (target - this.offsetMs) / 1000;
      if (this.catchupCopy(t) && !this.copyHas(local)) {
        // Outside what the copy has written: a new copy from there.
        this.renewCopy(t, target);
        return;
      }
      this.engine.seek(local);
      this.fileSeek = { ms: target, until: Date.now() + 3000 };
      this.lastMs = target;
      const s = this.shownTrack();
      const inFile = target - this.subOffset * 1000;
      if (s && (inFile < this.subFrom || (!this.subDone && inFile > this.subReached + SUBTITLE_AHEAD_MS))) {
        this.readFileSubtitle(s, target);
      }
      this.fileTick();
      return;
    }
    this.seekTarget = target;
    this.set({ phase: 'seeking' });
    if (this.seekTimer) clearTimeout(this.seekTimer);
    this.seekTimer = setTimeout(() => void this.serverSeek(t), this.opts.seekSettleMs ?? 400);
  }

  private async serverSeek(t: Ticket) {
    this.seekTimer = null;
    const target = this.seekTarget;
    if (target === null || this.stopped) return;
    const gen = ++this.seekGen;
    let res;
    try {
      res = await seekPlayback(t.id, target, this.client);
    } catch (e) {
      if (gen !== this.seekGen || this.stopped) return;
      this.seekTarget = null;
      if (e instanceof ApiError && e.status === 404) {
        this.lastMs = target;
        this.endedOnServer();
        return;
      }
      // A restart that failed has taken the old run's playlist with it:
      // a new ticket from the target, rather than a player left on nothing.
      this.lastMs = target;
      this.set({ phase: 'error', error: errorMessage(e) });
      void this.retry(true);
      return;
    }
    if (gen !== this.seekGen || this.stopped || this.s.ticket !== t) return;
    this.seekTarget = null;
    this.offsetMs = res.offset_ms;
    // The grace runs from when the new position starts loading.
    this.seeked();
    const local = Math.max(0, (target - res.offset_ms) / 1000);
    if (res.restarted) {
      // The new run's subtitle file starts again, at the new time 0.
      this.showSubtitle();
      this.pendingLocal = local;
      if (this.hls) {
        this.hls.stopLoad();
        this.fragLoads.clear();
        this.hls.loadSource(t.url);
      } else {
        this.video.src = t.url;
        this.play();
      }
    } else {
      this.video.currentTime = local;
    }
    this.lastMs = target;
    this.set({ phase: 'ready', error: '' });
  }

  private async onEnded() {
    if (this.stopped) return;
    const t = this.s.ticket;
    // A live stream that ends has no position to record.
    this.lastMs = t?.live ? 0 : t ? t.duration_ms : this.positionMs();
    this.set({ phase: 'ended' });
    await this.stop();
  }

  /** The play stops with an error, unless (fallback) a streamed copy can play instead (see Streamed copies above). */
  private fail(msg: string, fallback = true) {
    if (this.timer) clearInterval(this.timer);
    this.timer = null;
    const t = this.s.ticket;
    if (fallback && t?.live && t.passthrough && !this.convert && !this.stopped) {
      // The provider's own HLS, passed through, didn't play here: the
      // channel converted instead (a new ticket that never joins the
      // passed-through session). It counts as a retry of a new kind.
      if (this.debug) this.log('passed-through channel failed, asking for it converted:', msg);
      this.convert = true;
      void this.retry(true);
      return;
    }
    if (fallback && t && this.preferred && t.streamed && this.fallBackOnOwned(t, this.positionMs())) return;
    if (fallback && this.streamedVersions.length > 0 && !this.onStreamed && !this.stopped && !t?.live && !t?.streamed) {
      const at = t ? this.positionMs() : this.lastMs;
      if (this.fallBackOnStreamed(at)) {
        this.teardownMedia();
        if (t) void this.endTicket(t, at);
        return;
      }
    }
    if (t) this.lastMs = t.live ? 0 : this.positionMs();
    this.set({ phase: 'error', error: msg });
    // An error ends the session's media too, including Safari's native HLS,
    // and the ticket, so a conversion doesn't run on for nobody. Try again
    // takes a new one; the ticket stays in the state for the page.
    this.teardownMedia();
    if (t) void this.endTicket(t, this.lastMs);
  }

  /**
   * After an error, or for other tracks: a new ticket where this one left
   * off (a channel's at its live edge). A channel's old ticket is ended
   * first, so its tuner is free for the new one. failed says the ticket
   * failed (and an error's Try again is a retry too): the new ticket then
   * counts toward the item's retries, and none is asked once they are
   * spent (see Retries above).
   */
  async retry(failed = false): Promise<void> {
    const old = this.s.ticket;
    const afterError = this.s.phase === 'error';
    const at = old?.live ? 0 : afterError ? this.lastMs : this.positionMs();
    this.teardownMedia();
    this.set({ ticket: null, mode: null });
    if (old) {
      const stop = this.endTicket(old, at);
      if (old.live) await stop;
    }
    if (this.stopped) return;
    await this.start(at, failed || afterError);
  }

  /** Switches to an audio track: a new ticket at the current position, unless it is the one playing. */
  setAudio(index: number) {
    this.audio = index;
    const t = this.s.ticket;
    const lang = t?.tracks.audio.find((a) => a.index === index)?.language;
    if (lang && lang !== 'und') this.audioLanguage = lang;
    if (!t || (this.s.phase !== 'ready' && this.s.phase !== 'seeking')) return;
    if (t.tracks.audio.find((a) => a.selected)?.index === index) return;
    void this.retry();
  }

  /**
   * Shows a subtitle track, or none (null). A WebVTT track, a picture
   * track (the new player's) or closed captions the ticket serves are
   * shown in place; anything else, and
   * leaving a burned-in track, takes a new ticket at the current position.
   */
  setSubtitle(index: number | null) {
    this.subtitle = index;
    this.set({ subtitle: index });
    const t = this.s.ticket;
    const lang = index === null ? undefined : t?.tracks.subtitles.find((x) => x.index === index)?.language;
    if (index === null) this.subtitleLanguage = undefined;
    else if (lang && lang !== 'und') this.subtitleLanguage = lang;
    if (!t || (this.s.phase !== 'ready' && this.s.phase !== 'seeking')) return;
    const burned = t.tracks.subtitles.find((s) => s.selected && s.delivery === 'burn-in');
    const s = index === null ? null : t.tracks.subtitles.find((x) => x.index === index);
    if (s === undefined) return;
    if (burned ? s?.index === burned.index : s === null || s.delivery === 'webvtt' || s.delivery === 'picture' || s.delivery === 'captions') {
      this.showSubtitle();
      return;
    }
    void this.retry();
  }

  /**
   * The viewer picked a quality (0 for Auto): a new ticket at the current
   * position, a channel's and a catch-up program's too, asking for at most
   * h, unless it asks for that already. A version Reeltinee chose for the
   * old size is chosen again, as when low data mode changes.
   */
  setMaxHeight(h: number) {
    if ((this.maxHeight ?? 0) === h) return;
    this.maxHeight = h || undefined;
    this.lowDataChanged();
    const t = this.s.ticket;
    if (!t || (this.s.phase !== 'ready' && this.s.phase !== 'seeking')) return;
    void this.retry();
  }

  /**
   * Switches to another version: a new ticket at the current position,
   * unless it is the one playing. The audio and subtitle chosen go across
   * as their languages (the new version's tracks are its own).
   */
  setVersion(id: string) {
    this.convert = false;
    this.versionPicked = true;
    // The viewer's pick ends a fallback onto a streamed copy, or a preferred one.
    this.onStreamed = false;
    this.preferred = false;
    this.owned = false;
    const t = this.s.ticket;
    if (!t || t.live || (this.s.phase !== 'ready' && this.s.phase !== 'seeking')) {
      this.version = id;
      return;
    }
    if (t.versions?.find((x) => x.selected)?.id === id) return;
    this.version = id;
    this.releaseTracks(t);
    void this.retry();
  }

  /**
   * Plays again from the current position with the item's subtitles as the
   * server lists them now, showing the newest of the media server's own
   * subtitle files in language: for a subtitle just downloaded to it, which
   * an open ticket's tracks (fixed when it was made) don't include.
   */
  restartWithSubtitles(language: string) {
    const t = this.s.ticket;
    if (t && !t.live) this.releaseTracks(t);
    this.subtitle = null;
    this.set({ subtitle: null });
    this.subtitleLanguage = language;
    this.newSubtitleIn = language;
    if (!t || (this.s.phase !== 'ready' && this.s.phase !== 'seeking')) return;
    void this.retry();
  }

  /** What the viewer has chosen, to keep for the item. */
  choice(): {
    audio?: number;
    subtitle: number | null;
    version?: string;
    versionPicked?: boolean;
    audioLanguage?: string;
    subtitleLanguage?: string;
  } {
    // A streamed copy the play fell back on is no choice to keep: the
    // next play tries the owned copy again.
    const keep = this.version !== undefined && !((this.onStreamed || this.preferred) && !this.versionPicked);
    return {
      audio: this.audio,
      subtitle: this.subtitle,
      ...(keep ? { version: this.version } : {}),
      ...(this.version !== undefined && this.versionPicked ? { versionPicked: true } : {}),
      ...(this.audioLanguage ? { audioLanguage: this.audioLanguage } : {}),
      ...(this.subtitleLanguage ? { subtitleLanguage: this.subtitleLanguage } : {}),
    };
  }

  /** The chosen subtitle, if this ticket serves it as WebVTT (as pictures, for the new player). */
  private shownTrack(): SubtitleTrack | null {
    const t = this.s.ticket;
    if (!t || this.subtitle === null) return null;
    const s = t.tracks.subtitles.find((x) => x.index === this.subtitle);
    if (!s?.url) return null;
    return s.delivery === 'webvtt' || (s.delivery === 'picture' && this.engineFile) ? s : null;
  }

  /** Shows the chosen WebVTT subtitle from the start of its file, and hides any other. */
  private showSubtitle() {
    this.hideSubtitles();
    this.applyCaptions();
    const s = this.shownTrack();
    if (this.engineFile || this.engineLive) {
      // Drawn by the page over the new player's picture.
      if (s && this.engineFile) this.readFileSubtitle(s, this.positionMs());
      this.engineTick();
      return;
    }
    const v = this.video;
    if (!s || typeof v.addTextTrack !== 'function') return;
    let tt = this.textTracks.get(s.index);
    if (!tt) {
      tt = v.addTextTrack('subtitles', s.label, s.language ?? '');
      this.textTracks.set(s.index, tt);
    }
    // A native HLS player's own renditions stay off.
    for (const x of Array.from(v.textTracks ?? [])) if (x !== tt) x.mode = 'disabled';
    tt.mode = 'showing';
    const track = tt;
    this.shownText = tt;
    this.textCues = [];
    const url = s.url!;
    const gen = this.subGen;
    const seen = new Set<string>();
    const load = async () => {
      let text: string | null = null;
      try {
        text = await this.client.text(url);
      } catch {
        // Asked again below.
      }
      if (gen !== this.subGen) return;
      if (text !== null && typeof VTTCue !== 'undefined') {
        for (const c of parseVtt(text)) {
          const key = `${c.start}|${c.end}|${c.text}`;
          if (seen.has(key)) continue;
          seen.add(key);
          this.textCues.push(c);
          this.addTextCue(track, c);
        }
      }
      this.subTimer = setTimeout(() => void load(), this.opts.subtitleRefreshMs ?? 10_000);
    };
    void load();
  }

  /** Adds cue c to a TextTrack, moved by the subtitle offset; a cue moved before the start is left out. */
  private addTextCue(track: TextTrack, c: Cue) {
    const moved = shiftCue(c, this.subOffset);
    if (moved) track.addCue(new VTTCue(moved.start, moved.end, moved.text));
  }

  /** The subtitle timing now, in seconds. */
  subtitleOffset(): number {
    return this.subOffset;
  }

  /**
   * Whether the subtitle showing can be moved in time: a WebVTT track, or a
   * picture track the new player draws. Burned-in subtitles are part of the
   * picture and closed captions are the video's own, so neither can.
   */
  canOffsetSubtitle(): boolean {
    return this.shownTrack() !== null;
  }

  /**
   * Shows the subtitle seconds later than its file says (negative: earlier),
   * for this playback only. A TextTrack's cues are placed again; the new
   * player's cues are moved as it draws them, and the file is read again
   * from where the moved cues begin.
   */
  setSubtitleOffset(seconds: number) {
    if (!Number.isFinite(seconds) || seconds === this.subOffset) return;
    this.subOffset = seconds;
    const tt = this.shownText;
    if (tt) {
      for (const c of Array.from(tt.cues ?? [])) tt.removeCue(c);
      for (const c of this.textCues) this.addTextCue(tt, c);
      return;
    }
    if (!this.engineFile) return;
    this.engineTick();
    const s = this.shownTrack();
    if (!s) return;
    // Cues from before now, which the offset brings into view, may not have been read: read again once the presses stop.
    if (this.subOffsetTimer) clearTimeout(this.subOffsetTimer);
    this.subOffsetTimer = setTimeout(() => {
      this.subOffsetTimer = null;
      const again = this.shownTrack();
      if (again) this.readFileSubtitle(again, this.positionMs());
    }, SUBTITLE_OFFSET_REREAD_MS);
  }

  /**
   * Shows the video's closed captions if they are the chosen subtitle (the
   * first captions track the player made: hls.js's from CEA-608 in the
   * video, or Safari's from the playlist), and keeps them off otherwise.
   */
  private applyCaptions() {
    const on = this.captionsChosen();
    let shown = false;
    for (const x of Array.from(this.video.textTracks ?? [])) {
      if (x.kind !== 'captions') continue;
      const mode: TextTrackMode = on && !shown ? 'showing' : 'disabled';
      shown ||= mode === 'showing';
      if (x.mode !== mode) x.mode = mode;
    }
  }

  /** Hides every subtitle the controller shows and stops reading them. */
  private hideSubtitles() {
    this.subGen++;
    if (this.subTimer) clearTimeout(this.subTimer);
    this.subTimer = null;
    this.subAbort?.abort();
    this.subAbort = null;
    if (this.subOffsetTimer) clearTimeout(this.subOffsetTimer);
    this.subOffsetTimer = null;
    this.shownText = null;
    this.textCues = [];
    this.cues = [];
    this.cueKeys.clear();
    if (this.s.subtitleText || this.s.subtitlePicture) this.set({ subtitleText: '', subtitlePicture: null });
    for (const tt of this.textTracks.values()) {
      tt.mode = 'disabled';
      for (const c of Array.from(tt.cues ?? [])) tt.removeCue(c);
    }
  }

  private teardownMedia() {
    this.stopEngine();
    this.hideSubtitles();
    this.clearStall();
    if (this.timer) clearInterval(this.timer);
    if (this.seekTimer) clearTimeout(this.seekTimer);
    this.timer = this.seekTimer = null;
    this.seekTarget = null;
    this.pendingLocal = null;
    for (const c of this.cleanups.splice(0)) c();
    if (this.hls) {
      this.hls.stopLoad();
      this.hls.destroy();
      this.hls = null;
    }
    this.video.pause();
    this.video.removeAttribute('src');
    this.video.load();
  }

  /**
   * Ends the ticket as watched to the end, as stop does: the viewer moved
   * on to the next episode during the credits, which can start before the
   * share of the item that counts as played.
   */
  async finish(): Promise<void> {
    const t = this.s.ticket;
    if (t && !t.live && t.duration_ms > 0) {
      this.lastMs = t.duration_ms;
      this.finished = true;
    }
    await this.stop();
  }

  /**
   * Ends the ticket, recording where it got to, and lets go of the video.
   * Safe to call more than once; keepalive lets the request outlive the
   * page.
   */
  async stop(keepalive = true): Promise<void> {
    if (this.stopped) return;
    const t = this.s.ticket;
    const at = t?.live ? undefined : this.s.phase === 'ended' || this.finished ? this.lastMs : this.positionMs();
    this.stopped = true;
    if (this.noticeTimer) clearTimeout(this.noticeTimer);
    this.noticeTimer = null;
    this.teardownMedia();
    if (this.s.phase !== 'ended') this.set({ phase: 'closed' });
    if (!t) return;
    // A failure ends by itself when nothing fetches from it.
    await this.endTicket(t, at, keepalive);
  }
}

/** What p gives, or fallback if it fails or takes longer than ms. */
function bounded<T>(p: Promise<T>, ms: number, fallback: T): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const late = new Promise<T>((resolve) => {
    timer = setTimeout(() => resolve(fallback), ms);
  });
  return Promise.race([p.catch(() => fallback), late]).finally(() => clearTimeout(timer));
}

/** An engine error as fully as it says: its name, message and causes. */
export function failureDetail(e: unknown): string {
  const parts: string[] = [];
  for (let x: unknown = e, depth = 0; x !== undefined && x !== null && depth < 4; depth++) {
    if (x instanceof Error) {
      parts.push(x.name && x.name !== 'Error' ? `${x.name}: ${x.message}` : x.message);
      x = x.cause;
    } else {
      parts.push(typeof x === 'string' ? x : JSON.stringify(x) ?? String(x));
      break;
    }
  }
  return parts.filter(Boolean).join(' ← ') || 'unknown error';
}

function startError(e: unknown): string {
  if (e instanceof ApiError) {
    switch (e.code) {
      case 'busy':
        // The server says why: every tuner in use, or its own limit.
        return e.message || 'The server is busy playing other videos. Try again in a minute.';
      case 'unplayable':
        return "This video can't be played on this device.";
      case 'not_implemented':
        return "Live TV can't be played here yet.";
    }
  }
  return errorMessage(e);
}

/** What a usual-player report reads of an hls.js error. */
interface HlsErrorInfo {
  type: string;
  details: string;
  fatal: boolean;
  reason?: string;
  response?: { code?: number };
  error?: { message?: string };
  frag?: { type: string; sn: number | string; url: string };
}

/** MediaError's codes, by number. */
const MEDIA_ERRORS: Record<number, string> = {
  1: 'MEDIA_ERR_ABORTED',
  2: 'MEDIA_ERR_NETWORK',
  3: 'MEDIA_ERR_DECODE',
  4: 'MEDIA_ERR_SRC_NOT_SUPPORTED',
};

/** A URL's path alone: no origin and no query, whose signature is its ticket's credential. */
export function pathOnly(url: string): string {
  try {
    return new URL(url, 'http://x').pathname;
  } catch {
    return url.split(/[?#]/)[0] ?? '';
  }
}

/**
 * The last file of ticket id the page fetched, as a path, from the
 * browser's resource timing: what a native HLS player loaded last, which
 * it tells the page nothing of. '' when there is none to read.
 */
function lastFetched(id: string): string {
  try {
    const mark = '/playback/' + encodeURIComponent(id) + '/';
    const entries = performance.getEntriesByType('resource').filter((e) => e.name.includes(mark));
    const last = entries.at(-1);
    return last ? pathOnly(last.name) : '';
  } catch {
    return '';
  }
}

/** A video's buffered ranges, as "0.000-36.672 40.000-52.100". */
function bufferedText(v: HTMLVideoElement): string {
  const b = v.buffered as TimeRanges | undefined;
  const out: string[] = [];
  for (let i = 0; b && i < b.length; i++) out.push(b.start(i).toFixed(3) + '-' + b.end(i).toFixed(3));
  return out.join(' ');
}
