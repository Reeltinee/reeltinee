// The player: a full-window <video> on a play ticket (lib/player.ts),
// with its own controls so every seek goes through the controller, and
// keys for a keyboard or a TV remote. Its chrome follows the shared player
// spec: at the top back, the title and
// one detail line (a film's year, genre and length; an episode's series,
// S·E and title; a channel's number and name, time slot and what's next),
// with no Reeltinee mark over the picture; at the bottom one coral scrubber
// with the elapsed and remaining time, then play or pause, back 10 s,
// forward 30 s (the arrow keys too), volume and the time, and at the right
// Subtitles, Settings, Cast, picture in picture and full screen. Mute ("m") and a volume slider (↑ ↓;
// none on iOS, which ignores a page's volume); the volume is kept between
// plays, mute isn't: a play starts audible, which the browser's automatic
// picture in picture (on leaving the tab) needs. Picture in picture ("p")
// and the media session (OS media keys, the pop-out window's controls)
// where the browser has them. A live channel's scrubber spans the live
// window the stream keeps (the server's, 3 minutes by default), with a
// LIVE pill, coral at the edge and gray with how far behind ("−1:20") with
// Jump to live, and what's on (GET /channels/{ref}/now); opened from the
// guide, channel up and down buttons (and keys) move along its channels. A library
// item or channel has an audio and subtitle picker (TrackMenu, "c") when
// there is a choice to make, whose choice is kept for the item for the
// browser session; an item's picker also lists its versions when it has
// several, and a channel's offers its audio tracks, its picture-based
// subtitles (burned in) and its closed captions. Until the viewer chooses
// for an item, their preferences (lib/prefs.ts) do: the audio and subtitle
// languages, and the tallest picture to ask for; the menu's Reeltinee
// Preferred goes back to them.
// A past program on a channel (catch-up, from the guide) plays like a
// film: a seek bar over the program, which the header names.
// In an intro, recap or preview the source knows of (ticket.segments), a
// button bottom right skips to its end; OK (Enter) on a remote presses it
// without it taking focus, so Space still plays and pauses.
// An episode with a next one (GET /items/{ref}/next) shows a card where
// the credits start (or 30 s before the end): Play, or after a 10 s
// countdown while playing, or when the video ends, it opens the next in
// place of this one, this one ending as watched; Cancel or Back dismisses
// it, and the end then closes the player as a film's does. A viewer who
// turned off playing the next episode automatically gets the card with no
// countdown: it waits, at the end too, for Play or Cancel.
// A play that keeps stopping to load (the controller's state.stalling)
// A streamed copy of an owned film or episode (ticket.streamed: the
// viewer picked it in the menu, where streamed copies come last, or the
// player fell back on it when the owned file wouldn't play) shows a
// "Streamed" label under the title.
// Low data mode (lib/lowData.ts: Off, Auto or On, this device's, shown as
// Save data under Quality in the settings menu) holds each ticket asked for
// while it is on to 720p and about 4 Mbps, and such a ticket shows a "Save
// data" label there too. Quality is Auto, Reeltinee's
// own pick, or one of the sizes the ticket offers: this device's quality
// setting (lib/prefs.ts deviceMaxHeight), applied at once with a new
// ticket at the position.
// gets a notice above the controls offering the item's other versions,
// or, with none, saying the server or connection may be busy; it never
// switches by itself. OK goes into it, the arrows move along it, and
// Keep watching or Back dismisses it for the rest of the play.
// Where the browser can run it (lib/webgpu.ts), a channel, film or
// episode plays in the new player unless the viewer switched it off in the
// picker, which keeps that as the viewer's preference (not a past program,
// which the server plays as a session); it draws
// over the video, a film's subtitle cue drawn over it in turn, and when it
// gives way to the usual player a note says so briefly. Picture in
// picture with the new player (lib/pip.ts) pops its picture out through
// Document Picture-in-Picture where the browser has it (Chromium), or else
// a stream of its canvas in a hidden video; with neither there is no
// button.

import { pageTitle } from '../brand/theme';
import { createPortal } from 'preact';
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'preact/hooks';
import { api, type Client } from '../api/client';
import { listRecordings } from '../api/dvr';
import { getNowNext } from '../api/guide';
import { getNextEpisode } from '../api/playback';
import type { CatchupRequest, Detail, Item, NextEpisode, NowNext, Programme, Recording, Segment, Ticket } from '../api/types';
import {
  AirPlayIcon,
  CastIcon,
  BackIcon,
  ChevronIcon,
  FullscreenIcon,
  PauseIcon,
  PipIcon,
  PlayIcon,
  SkipBackIcon,
  SkipForwardIcon,
  VolumeIcon,
} from '../components/Icons';
import { ChoiceDialog } from '../components/ChoiceDialog';
import { SeekPreview } from '../components/SeekPreview';
import { TrackMenu } from '../components/TrackMenu';
import { RecordControls, useDVR } from '../components/Record';
import { Badge, BTN_PRIMARY, BTN_SECONDARY, ICON_BTN, ICON_BTN_PRIMARY } from '../components/ui';
import { Cast, castSupported, castTarget, type CastStatus } from '../lib/cast';
import { applyChange, type MarkChange, markOf, NO_CHANGES } from '../lib/dvr';
import { clock, runtime } from '../lib/format';
import { canStartOver, livePlayHref, startOverPlayHref, timeRange } from '../lib/guide';
import { useGet } from '../lib/hooks';
import { rememberChannel } from '../lib/home';
import { useSession } from '../lib/session';
import { personKey } from '../lib/profiles';
import { lowDataOn, lowDataSetting, type LowDataSetting, onConnectionChange, setLowDataSetting } from '../lib/lowData';
import {
  audioLanguagesOf,
  deviceEnv,
  deviceMaxHeight,
  hasLanguageLists,
  playMaxHeight,
  prefs,
  savePrefs,
  setDeviceMaxHeight,
  subtitleLanguageOf,
  subtitleLanguagesOf,
  usePrefs,
} from '../lib/prefs';
import { autoSkipEntered, CHANNEL_BUSY, PlaybackController, skippable, upNextAt, type ControllerOptions, type NewPlayerOptions, type PlayerState } from '../lib/player';
import { navigate } from '../lib/router';
import { loadTrackChoice, preferredAudio, preferredSubtitle, saveTrackChoice, type TrackChoice } from '../lib/tracks';
import { PictureSubtitle } from '../components/PictureSubtitle';
import { SubtitleSearch } from '../components/SubtitleSearch';
import { clampOffset, recalledOffset, rememberOffset } from '../lib/subtitleOffset';
import { subtitleAttrs, subtitleStyle } from '../lib/subtitleStyle';
import { samplePicture } from '../lib/pictureCheck';
import { openDocumentPip, openStreamPip, pipRoute, pipSupport, pipWindowSize, syncStreamVideo, videoPip, engineCanvas, type PipSession } from '../lib/pip';
import { useWatchIdle, WatchIdle } from '../lib/watchIdle';
import { loadEngine, newPlayerAvailable, newPlayerSound, newPlayerWanted, prepareNewPlayer, primeNewPlayer, setNewPlayerWanted, webgpuPossible, type Engine } from '../lib/webgpu';
import { Allowed } from '../components/Profiles';

const WATCH_FROM_START_MIN_AGE_MS = 2 * 60_000;
const WATCH_FROM_START_CHOICE_MS = 10_000;
const DVR_LOOKUP_MS = 2000;

export function recordingFromStart(recordings: Recording[], channel: string, now: number): Recording | undefined {
  return recordings.find((r) =>
    r.channel === channel && r.state === 'recording' && r.item && now - Date.parse(r.start) > WATCH_FROM_START_MIN_AGE_MS
  );
}

// The next episode replaces the current route. Carry the inactivity timer
// across that single navigation, including the time spent in earlier episodes.
let autoNext: { ref: string; timer: WatchIdle } | undefined;

/**
 * /play/{ref}: start is ms from the query, or null to resume where the
 * item was left; catchup, a past program on the channel to play from
 * its archive (start is then from the program's start); trailer, a
 * title's trailer file, which has no details or watch state.
 */
export function PlayerPage({
  ref_,
  start,
  catchup,
  trailer,
  live = false,
  onClose,
  onChannelStep,
  client = api,
}: {
  ref_: string;
  start: number | null;
  catchup?: CatchupRequest;
  trailer?: boolean;
  /** Straight to the channel, live (back from Start over): no "Watch from the start?". */
  live?: boolean;
  onClose: () => void;
  onChannelStep?: PlayerProps['onChannelStep'];
  client?: Client;
}) {
  // The resume point must be the server's, not a remembered one. A
  // catch-up program has none, and its channel has no details (404).
  const d = useGet<Detail>(catchup || trailer ? null : '/items/' + encodeURIComponent(ref_), undefined, client, { fresh: true });
  const [watchIdle] = useState(() => {
    const carried = autoNext?.ref === ref_ ? autoNext.timer : undefined;
    autoNext = undefined;
    return carried ?? new WatchIdle();
  });
  const checkDVR = !catchup && !trailer && !live && (!!onChannelStep || d.data?.kind === 'channel' || (!d.loading && !d.data));
  const checkingTitle = !catchup && !trailer && !onChannelStep && d.loading;
  const [tune, setTune] = useState<Recording | 'checking' | 'live'>('checking');
  const [fromStart, setFromStart] = useState<Recording>();
  useEffect(() => {
    if (!checkDVR) return;
    const ac = new AbortController();
    const timeout = setTimeout(() => {
      ac.abort();
      setTune('live');
    }, DVR_LOOKUP_MS);
    // What the server has stored: a sync with the recorders would hold up the start.
    listRecordings('scheduled', client, ac.signal, true).then((list) => {
      if (!ac.signal.aborted) setTune(recordingFromStart(list, ref_, Date.now()) ?? 'live');
    }).catch(() => {
      if (!ac.signal.aborted) setTune('live');
    }).finally(() => clearTimeout(timeout));
    return () => {
      clearTimeout(timeout);
      ac.abort();
    };
  }, [checkDVR, ref_, client]);
  useEffect(() => {
    if (typeof tune !== 'object') return;
    const timeout = setTimeout(() => setTune('live'), WATCH_FROM_START_CHOICE_MS);
    return () => clearTimeout(timeout);
  }, [tune]);
  const title = fromStart?.title ?? (trailer ? 'Trailer' : (d.data?.title ?? ''));
  // An episode's line names its series and season: its parent and grandparent.
  const seasonRef = d.data?.kind === 'episode' ? d.data.parent : undefined;
  const season = useGet<Detail>(seasonRef ? '/items/' + encodeURIComponent(seasonRef) : null, undefined, client);
  const seriesRef = season.data?.parent;
  const series = useGet<Detail>(seriesRef ? '/items/' + encodeURIComponent(seriesRef) : null, undefined, client);
  const details = trailer ? undefined : detailLine(d.data, { season: season.data?.number, series: series.data?.title });
  useEffect(() => {
    document.title = pageTitle(title || undefined);
  }, [title]);
  // Without a start, wait for the details' resume point (none if they fail).
  const startMs = start ?? (catchup || trailer ? 0 : d.loading ? null : (d.data?.resume_seconds ?? 0) * 1000);
  if (typeof tune === 'object') {
    return (
      <div class="fixed inset-0 fill-screen bg-black">
        <ChoiceDialog
          title="Watch from the start?"
          primary="Watch live"
          secondary="Watch from the start"
          onPrimary={() => setTune('live')}
          onSecondary={() => {
            setFromStart(tune);
            setTune('live');
          }}
        >
          <p class="text-sm text-gray-300">{tune.title}</p>
        </ChoiceDialog>
      </div>
    );
  }
  if (checkingTitle || startMs === null || (checkDVR && tune === 'checking')) {
    return (
      <div class="fixed inset-0 fill-screen bg-black flex items-center justify-center" role="status">
        <p class="text-lg text-gray-400">Loading...</p>
      </div>
    );
  }
  return (
    <Player
      key={fromStart?.item ?? ref_}
      item={fromStart?.item ?? ref_}
      client={client}
      title={title}
      details={fromStart ? undefined : details}
      poster={d.data?.image}
      startMs={fromStart ? 0 : startMs}
      catchup={catchup}
      trailer={trailer}
      onClose={onClose}
      onChannelStep={fromStart ? undefined : onChannelStep}
      onRecordingInProgress={fromStart ? () => setFromStart(undefined) : undefined}
      watchIdle={watchIdle}
      episode={d.data?.kind === 'episode'}
      subtitleSearch={!!d.data?.subtitle_search && !catchup && !trailer && !fromStart}
      onNext={(next, automatic) => {
        if (automatic) autoNext = { ref: next, timer: watchIdle };
        openEpisode(next);
      }}
    />
  );
}

/**
 * Opens the next episode in the player, in place of this one in history
 * (Back still returns to where Play was pressed), from its resume point.
 */
/** Whether this player opened from the guide (channel up and down), to carry across Start over and back. */
function fromGuide(): boolean {
  return new URLSearchParams(window.location.search).get('from') === 'guide';
}

function openEpisode(ref: string) {
  navigate('/play/' + encodeURIComponent(ref), { replace: true });
}

const KEY_BACK = new Set(['Escape', 'Backspace', 'BrowserBack', 'GoBack', 'XF86Back']);
// webOS and Tizen remotes' Back key, which some send with no key name.
const KEYCODE_BACK = new Set([461, 10009]);
/** Channel up (the next channel in the guide, as a TV's CH+) and down. */
const KEY_CH_UP = new Set(['ChannelUp', 'PageUp']);
const KEY_CH_DOWN = new Set(['ChannelDown', 'PageDown']);
// Tizen's and webOS's channel keys, which some send with no key name.
const KEYCODE_CH_UP = new Set([427, 33]);
const KEYCODE_CH_DOWN = new Set([428, 34]);
const HIDE_AFTER_MS = 3000;
/** The skips, the same on every device: back 10 s, forward 30 s. */
export const SKIP_BACK_MS = 10_000;
export const SKIP_FORWARD_MS = 30_000;
/** Within this of the live window's end, live counts as at the edge (a live stream plays a few segments short of it). */
const LIVE_EDGE_S = 25;

/** Skips by deltaMs: in a live channel's window, else in the item. */
function skipBy(c: PlaybackController, deltaMs: number) {
  const w = c.liveWindow();
  if (w) c.seekLive(w.at + deltaMs / 1000);
  else c.seekBy(deltaMs);
}
/** How long the next-episode card counts down, playing, before it plays the next. */
const UP_NEXT_SECONDS = 10;
/** The other versions the stall notice offers as buttons. */
const STALL_VERSIONS = 3;

/** What the skip button says in each kind of segment. */
/** How long the notice after an auto-skip offers Undo. */
export const UNDO_SKIP_MS = 8000;
const SKIPPED_LABEL: Record<string, string> = { intro: 'Skipped intro', recap: 'Skipped recap', preview: 'Skipped preview' };
const SKIP_LABEL = { intro: 'Skip intro', recap: 'Skip recap', preview: 'Skip preview', credits: 'Skip credits' };

// The controls bar's round buttons (they narrow together on a phone held
// upright, where the whole row has to fit), and the text buttons on the
// cards over the picture.
const CTRL = ICON_BTN;
const TEXT_BTN = BTN_SECONDARY;
const ICON = 'w-[22px] h-[22px]';
/** The bars' side padding, clear of a notch when the installed app turns sideways. */
const SAFE_X =
  'pl-[max(0.75rem,env(safe-area-inset-left))] pr-[max(0.75rem,env(safe-area-inset-right))] ' +
  'sm:pl-[max(1.25rem,env(safe-area-inset-left))] sm:pr-[max(1.25rem,env(safe-area-inset-right))]';

/** A message over the picture. */
const TOAST = 'px-4 py-2 rounded-lg bg-black/70 text-gray-200';
/** A card over the picture, above the controls: the stall notice, the next episode. */
const CARD = 'popover pointer-events-auto w-full sm:w-80 p-3 flex flex-col gap-2';

/** Where the viewer's volume and mute are kept between plays. */
const VOLUME_KEY = 'reeltinee.volume';

/**
 * Whether a page can set the volume: iOS ignores it (the hardware
 * buttons set it), so there only mute is offered.
 */
function volumeSettable(): boolean {
  try {
    const a = document.createElement('audio');
    a.volume = 0.5;
    return a.volume === 0.5;
  } catch {
    return false;
  }
}

/** The volume kept from the last play; none if it was silent. */
function savedVolume(): number | null {
  try {
    const v = JSON.parse(localStorage.getItem(VOLUME_KEY) ?? 'null') as { volume?: unknown } | null;
    if (!v || typeof v.volume !== 'number' || v.volume <= 0 || v.volume > 1) return null;
    return v.volume;
  } catch {
    return null;
  }
}

function saveVolume(volume: number) {
  try {
    localStorage.setItem(VOLUME_KEY, JSON.stringify({ volume }));
  } catch {
    // Not kept: private browsing, or storage blocked.
  }
}

/** The full-screen APIs beyond the standard element one (Safari's). */
type FullscreenElement = HTMLElement & {
  requestFullscreen?: () => Promise<void>;
  webkitRequestFullscreen?: () => void;
};
type FullscreenVideo = HTMLVideoElement & {
  webkitSupportsFullscreen?: boolean;
  webkitEnterFullscreen?: () => void;
};

/** Whether the container, or failing that the video, can go full screen. */
function hasFullscreen(box: HTMLElement | null, video: HTMLVideoElement | null): boolean {
  const el = box as FullscreenElement | null;
  const v = video as FullscreenVideo | null;
  return !!(el?.requestFullscreen || el?.webkitRequestFullscreen || (v?.webkitSupportsFullscreen && v.webkitEnterFullscreen));
}

export interface PlayerProps {
  item: string;
  title?: string;
  /** The line under the title: a film's year, genre and length, an episode's series, S·E and title (detailLine). */
  details?: string;
  /** The item's poster, for the receiver's screen. */
  poster?: string;
  startMs: number;
  /** A past program on the channel item, played from its archive. */
  catchup?: CatchupRequest;
  /** A trailer file: the server keeps no watch state for it. */
  trailer?: boolean;
  onClose: () => void;
  /** For tests. */
  client?: Client;
  loadHls?: ControllerOptions['loadHls'];
  /** The new player: whether this page could run it, and loading it (lib/webgpu.ts by default). */
  newPlayer?: {
    possible: () => boolean;
    available?: () => Promise<boolean>;
    load: () => Promise<Engine | null>;
    prime?: () => void;
    sample?: NewPlayerOptions['sample'];
    sound?: NewPlayerOptions['sound'];
  };
  /** Live, opened from the guide: switch to the guide's next (1) or previous (-1) channel. */
  onChannelStep?: (dir: 1 | -1) => void;
  /** The item is an episode: offer the next one near the end. */
  episode?: boolean;
  /** Plays the next episode, by ref, in place of this one. */
  onNext?: (ref: string, automatic?: true) => void;
  watchIdle?: WatchIdle;
  onRecordingInProgress?: () => void;
  /** The item's Jellyfin can search subtitle providers (Detail.subtitle_search): the subtitle menu offers "Search for subtitles…". */
  subtitleSearch?: boolean;
}

/** A live channel's line: "11 CBS · 7:00 – 8:00 PM · next The News". */
export function liveLine(nn: NowNext | null): string {
  if (!nn) return '';
  const c = nn.channel;
  const name = (c.number !== undefined ? c.number + ' ' : '') + c.title;
  const slot = nn.now ? timeRange(Date.parse(nn.now.start), Date.parse(nn.now.stop)) : '';
  return [name, slot, nn.next ? 'next ' + nn.next.title : ''].filter(Boolean).join(' · ');
}

/**
 * The line under a title: a film's year, first genre and length; an
 * episode's series, S·E and its title (series and season from its parents).
 */
export function detailLine(d: Detail | undefined, ep?: { series?: string; season?: number }): string {
  if (!d) return '';
  if (d.kind === 'episode') {
    const se = [ep?.season !== undefined ? 'S' + ep.season : '', d.number !== undefined ? 'E' + d.number : ''].filter(Boolean).join('·');
    return [ep?.series, se, d.title].filter(Boolean).join(' · ');
  }
  return [d.year ? String(d.year) : '', d.genres?.[0] ?? '', d.runtime_seconds ? runtime(d.runtime_seconds) : ''].filter(Boolean).join(' · ');
}

/** "S2 · E6 Title": an episode's place in its series and its title. */
export function episodeLabel(it: Item, season?: number): string {
  const place = [season !== undefined ? 'S' + season : '', it.number !== undefined ? 'E' + it.number : '']
    .filter(Boolean)
    .join(' · ');
  return place ? place + ' ' + it.title : it.title;
}

/**
 * What's on a live channel, refreshed when the program ends (or, with
 * no guide yet, every few minutes; an incomplete guide sooner).
 */
export function useNowNext(ref: string, enabled: boolean, client: Client = api): NowNext | null {
  const [nn, setNn] = useState<NowNext | null>(null);
  useEffect(() => {
    if (!enabled) return;
    const ac = new AbortController();
    let timer: ReturnType<typeof setTimeout> | null = null;
    const load = () => {
      getNowNext(ref, client, ac.signal)
        .then((d) => {
          if (ac.signal.aborted) return;
          setNn(d);
          const ends = d.now ? Date.parse(d.now.stop) : d.next ? Date.parse(d.next.start) : NaN;
          let wait = Number.isFinite(ends) ? ends - Date.now() + 1000 : 5 * 60_000;
          if (d.incomplete) wait = Math.min(wait, 30_000);
          timer = setTimeout(load, Math.min(Math.max(wait, 5000), 6 * 60 * 60_000));
        })
        .catch(() => {
          if (!ac.signal.aborted) timer = setTimeout(load, 60_000);
        });
    };
    load();
    return () => {
      ac.abort();
      if (timer) clearTimeout(timer);
    };
  }, [ref, enabled, client]);
  return enabled ? nn : null;
}

const NEW_PLAYER = {
  possible: webgpuPossible,
  available: newPlayerAvailable,
  load: loadEngine,
  prime: primeNewPlayer,
  sample: samplePicture,
  sound: newPlayerSound,
};

export function Player({ item, title, details, poster, startMs, catchup, trailer, onClose, client, loadHls, newPlayer = NEW_PLAYER, onChannelStep, episode, onNext, watchIdle, onRecordingInProgress, subtitleSearch }: PlayerProps) {
  const box = useRef<HTMLDivElement>(null);
  const video = useRef<HTMLVideoElement>(null);
  /** Where the new player draws, over the video. */
  const surface = useRef<HTMLDivElement>(null);
  /** The last frame, kept over the picture while the play reconnects (lib/player.ts Reconnecting). */
  const frame = useRef<HTMLCanvasElement>(null);
  /**
   * The new player's own element inside the surface, made here rather than
   * rendered, so picture in picture can move it to another window and back.
   */
  const stage = useMemo(() => {
    const d = document.createElement('div');
    d.style.cssText = 'position:absolute;inset:0';
    return d;
  }, []);
  useLayoutEffect(() => {
    surface.current?.appendChild(stage);
  }, []);
  /** The new player's picture-in-picture window, while it is open. */
  const pipSession = useRef<PipSession | null>(null);
  const pipOpening = useRef(false);
  const [pipOpen, setPipOpen] = useState<PipSession | null>(null);
  const possible = useMemo(() => newPlayer.possible(), []);
  /** The viewer's choice: their preference, which this browser keeps a copy of. */
  const [newOn, setNewOn] = useState(() => possible && newPlayerWanted());
  /** Quality: this device's pick (0 for Auto), the device's own limit or else the account's. */
  const [qualityPick, setQualityPick] = useState(() => deviceMaxHeight() ?? prefs().max_height);
  /** Low data mode: this device's setting (lib/lowData.ts), read again for each ticket. */
  const [lowDataSet, setLowDataSet] = useState<LowDataSetting>(lowDataSetting);
  const lowDataSetRef = useRef(lowDataSet);
  lowDataSetRef.current = lowDataSet;
  const [, setConnection] = useState(0);
  useEffect(() => onConnectionChange(() => setConnection((n) => n + 1)), []);
  const lowDataNow = lowDataOn(lowDataSet, deviceEnv());
  /** Subtitle size and background: this browser's (lib/subtitleStyle.ts), on the drawn text and the <video>'s text tracks. */
  const subAttrs = useMemo(() => subtitleAttrs(subtitleStyle()), []);
  /** The new player loaded and found an adapter: the picker offers it. */
  const [newAvailable, setNewAvailable] = useState(false);
  const ctl = useRef<PlaybackController | null>(null);
  const startingOver = useRef(false);
  /** Start over from live: the live ticket ends first (a source with one connection has none left for the archive otherwise). */
  const startOver = async (p: Programme | null | undefined) => {
    if (!p || startingOver.current) return;
    startingOver.current = true;
    await ctl.current?.stop();
    navigate(startOverPlayHref(item, p, fromGuide()), { replace: true });
  };
  const firstChoice = useMemo(() => loadTrackChoice(item), []);
  const choice = useRef<TrackChoice>(firstChoice ?? { subtitle: null });
  const { autoplay_next: autoplay } = usePrefs();
  const [st, setSt] = useState<PlayerState>({
    phase: 'starting',
    ticket: null,
    mode: null,
    error: '',
    subtitle: choice.current.subtitle,
    stalling: false,
    notice: '',
    noticeDetail: '',
    tapForSound: false,
    subtitleText: '',
    subtitlePicture: null,
    retryable: true,
    reconnecting: false,
  });
  const [menuOpen, setMenuOpen] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);
  // The window's player keys stand down while the search dialog is open, wherever the focus is.
  const searchOpenRef = useRef(false);
  searchOpenRef.current = searchOpen;
  /** Subtitle timing in seconds: per playback, and the last one for this item is remembered for the session (lib/subtitleOffset.ts). */
  const [subOffset, setSubOffset] = useState(() => recalledOffset(item));
  const [menuToggle, setMenuToggle] = useState(0);
  /** The last ticket's, so the picker stays put while a new ticket starts. */
  const lastTicket = useRef<Ticket | null>(null);
  if (st.ticket) lastTicket.current = st.ticket;
  /** The ticket the page shows: while reconnecting, the one lost, so a channel stays a channel. */
  const shownTicket = st.ticket ?? (st.reconnecting ? lastTicket.current : null);
  const [, setTick] = useState(0);
  const [paused, setPaused] = useState(true);
  const [volume, setVolume] = useState(1);
  const [muted, setMuted] = useState(false);
  const canSetVolume = useMemo(volumeSettable, []);
  const [shown, setShown] = useState(true);
  /** What the Cast framework reports: devices, a session, its receiver. */
  const [casting, setCasting] = useState<CastStatus>({ ready: false, available: false, connected: false, deviceName: '' });
  const [castNotice, setCastNotice] = useState('');
  const castRef = useRef<Cast | null>(null);
  /** The ticket being cast: its offset turns the receiver's time back into the item's. */
  const castTicket = useRef<Ticket | null>(null);
  const castNoticeTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  /** A cast session ended while the controller seeks: play once it is ready. */
  const resumeAfterSeek = useRef(false);
  /** Whether Safari last said AirPlay had a target; the button shows either way. */
  const [airplay, setAirplay] = useState(false);
  const airplayPossible = useMemo(() => 'WebKitPlaybackTargetAvailabilityEvent' in window, []);
  /** The slider while it is being dragged, in ms. */
  const [drag, setDrag] = useState<number | null>(null);
  /**
   * Where the seek bar's preview thumbnail is: the item time, and the
   * pointer's place across the bar (width w). Set by hovering or dragging
   * the bar, or, for a moment, by a key moving it.
   */
  const [peek, setPeek] = useState<{ ms: number; x: number; w: number } | null>(null);
  const peekTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(
    () => () => {
      if (peekTimer.current) clearTimeout(peekTimer.current);
    },
    [],
  );
  /** A pointer is over the seek bar: its place, not the slider's whole seconds, is the preview's. */
  const pointerOnBar = useRef(false);
  /** A live scrubber being dragged: seconds into the live window. */
  const [liveDrag, setLiveDrag] = useState<number | null>(null);
  const hideTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  /** The controls bar, and its height, which the overlays above it keep clear of. */
  const bar = useRef<HTMLDivElement>(null);
  const notice = useRef<HTMLDivElement>(null);
  const [barHeight, setBarHeight] = useState(0);
  /** The segment the skip button would skip now, for the keys. */
  const skipRef = useRef<Segment | null>(null);
  /**
   * Auto-skip (ticket.auto_skip): the position last drawn, of which
   * ticket, the segments skipped (by start), and the one the Undo notice
   * offers to go back to, for the keys too.
   */
  const autoPrev = useRef<{ ticket: string; ms: number } | null>(null);
  const autoDone = useRef(new Set<number>());
  const [undoSkip, setUndoSkip] = useState<Segment | null>(null);
  const undoRef = useRef<Segment | null>(null);
  undoRef.current = undoSkip;
  /** The next episode, if this is an episode with one. */
  const [next, setNext] = useState<NextEpisode | null>(null);
  /** The next-episode card was dismissed: no card, and the end closes the player. */
  const [upNextOff, setUpNextOff] = useState(false);
  const [upNextLeft, setUpNextLeft] = useState(UP_NEXT_SECONDS);
  /** Whether the next-episode card shows, for the keys. */
  const upNextRef = useRef(false);
  const nextRef = useRef<((automatic?: boolean) => void) | null>(null);
  const closeRef = useRef(onClose);
  closeRef.current = onClose;
  const stepRef = useRef(onChannelStep);
  stepRef.current = onChannelStep;
  const live = !!shownTicket?.live;
  const [idleTimer] = useState(() => watchIdle ?? new WatchIdle());
  const [watchLeft, keepWatching] = useWatchIdle(idleTimer, !!st.ticket && !trailer, live, pipOpen?.controls?.ownerDocument.defaultView ?? undefined);
  const watchPrompt = watchLeft !== null;
  const programme = (st.ticket ?? lastTicket.current)?.programme;
  const nowNext = useNowNext(item, live, client);
  const dvr = useDVR(client, live);
  const [recMarks, setRecMarks] = useState(NO_CHANGES);
  const onMark = useCallback((c: MarkChange) => setRecMarks((m) => applyChange(m, c)), []);
  // A channel playing live is one Home's hero and "On now" come back to.
  const user = personKey(useSession().me) || undefined;
  useEffect(() => {
    if (live && !catchup) rememberChannel(item, user);
  }, [live, catchup, item, user]);
  // Once a ticket plays, see whether the new player could run here. The
  // player itself (over a megabyte) is downloaded only when it is wanted.
  const hasTicket = !!st.ticket;
  useEffect(() => {
    if (!hasTicket || !possible || newAvailable) return;
    let gone = false;
    (newPlayer.available ?? (() => newPlayer.load().then((e) => !!e)))()
      .then((ok) => !gone && setNewAvailable(ok))
      .catch(() => {});
    return () => {
      gone = true;
    };
  }, [hasTicket]);

  useEffect(() => {
    const v = video.current!;
    // What the viewer chose for this item wins; with no choice yet, their
    // preferred languages go to the server, which plays those tracks.
    const p = prefs();
    const languages = firstChoice
      ? { audioLanguage: firstChoice.audioLanguage, subtitleLanguage: firstChoice.subtitleLanguage }
      : hasLanguageLists(p)
        ? {
            // A server with the lists picks by them, and by the subtitles
            // rule: "auto" shows them only for audio in none of the
            // person's languages.
            languagePrefs: {
              audio_languages: audioLanguagesOf(p),
              subtitle_languages: p.subtitles === 'on' ? subtitleLanguagesOf(p) : p.subtitle_languages ?? [],
              subtitles: p.subtitles,
            },
          }
        : {
            audioLanguage: p.audio_language || undefined,
            subtitleLanguage: p.subtitles === 'on' ? subtitleLanguageOf(p) : undefined,
          };
    let mounted = true;
    const c = new PlaybackController(v, {
      item,
      startMs,
      catchup,
      trailer,
      client,
      loadHls,
      onChange: setSt,
      onRecordingInProgress,
      // A started-over program that reached what has aired: the channel, live
      // (unless the player closed while the ticket was ending).
      onLiveEdge: catchup?.start_over ? () => mounted && navigate(livePlayHref(item, fromGuide()), { replace: true }) : undefined,
      frame: () => frame.current,
      subtitleOffset: recalledOffset(item),
      audio: choice.current.audio,
      subtitle: choice.current.subtitle,
      version: choice.current.version,
      versionPicked: choice.current.versionPicked,
      ...languages,
      maxHeight: playMaxHeight(),
      lowData: () => lowDataOn(lowDataSetRef.current, deviceEnv()),
      ...(possible
        ? {
            newPlayer: {
              wanted: newOn,
              surface: () => (surface.current ? stage : null),
              load: newPlayer.load,
              ...(newPlayer.sample ? { sample: newPlayer.sample } : {}),
              ...(newPlayer.sound ? { sound: newPlayer.sound } : {}),
            },
          }
        : {}),
    });
    ctl.current = c;
    // The clock, the bar and the skip buttons move in whole seconds: the page draws again
    // when the second changes, not at every timeupdate (four a second, the whole player).
    let shownSecond = -1;
    const tick = () => {
      // Live, the bar shows where the picture is in the window and how far behind it is, which a pause changes too.
      const w = c.liveWindow();
      const second = w ? Math.floor(w.at - w.start) * 100_000 + Math.floor(w.end - w.at) : Math.floor(c.positionMs() / 1000);
      if (second === shownSecond) return;
      shownSecond = second;
      setTick((n) => n + 1);
    };
    const play = () => setPaused(false);
    const pause = () => setPaused(true);
    const saved = savedVolume();
    if (saved) v.volume = saved;
    setVolume(v.volume);
    setMuted(v.muted);
    const vol = () => {
      setVolume(v.volume);
      setMuted(v.muted);
      if (v.volume > 0) saveVolume(v.volume);
    };
    v.addEventListener('timeupdate', tick);
    v.addEventListener('play', play);
    v.addEventListener('pause', pause);
    v.addEventListener('volumechange', vol);
    // Leaving the page ends the ticket too (keepalive gets it out).
    const gone = () => void c.stop(true);
    window.addEventListener('pagehide', gone);
    void c.start();
    return () => {
      mounted = false;
      window.removeEventListener('pagehide', gone);
      v.removeEventListener('timeupdate', tick);
      v.removeEventListener('play', play);
      v.removeEventListener('pause', pause);
      v.removeEventListener('volumechange', vol);
      void c.stop(true);
      ctl.current = null;
    };
    // One ticket per mount: the page is keyed on the item.
  }, []);

  // Cast: the SDK loads only here, and the receiver's state drives the
  // button. A started session pauses the local video; an ended one puts
  // it back where the receiver stopped.
  useEffect(() => {
    if (!castSupported()) return;
    const c = new Cast({
      onChange: setCasting,
      onSessionStart: () => {
        video.current?.pause();
      },
      onSessionEnd: (seconds) => {
        const t = castTicket.current;
        castTicket.current = null;
        if (!t) return;
        const c = ctl.current;
        if (!t.live && seconds !== null) c?.seekTo(t.start_offset_ms + seconds * 1000);
        // An HLS seek asks the server and is ready a moment later; the
        // effect below plays when it is.
        if (c?.state.phase === 'seeking') resumeAfterSeek.current = true;
        else c?.togglePlay();
      },
    });
    castRef.current = c;
    void c.start();
    return () => {
      c.stop();
      castRef.current = null;
    };
  }, []);

  // The cast session ended during an HLS seek: resume as soon as the new
  // position is ready.
  useEffect(() => {
    if (st.phase !== 'ready' || !resumeAfterSeek.current) return;
    resumeAfterSeek.current = false;
    ctl.current?.togglePlay();
  }, [st.phase]);

  // AirPlay: Safari announces when a target is available (and again when
  // it goes), and the page shows the picker. The attributes let Safari's
  // own controls offer AirPlay too, which is all iPhone has.
  useEffect(() => {
    const v = video.current;
    if (!v) return;
    v.setAttribute('x-webkit-airplay', 'allow');
    v.disableRemotePlayback = false;
    if (!('WebKitPlaybackTargetAvailabilityEvent' in window)) return;
    const onTarget = (e: Event) => setAirplay((e as WebKitPlaybackTargetAvailabilityEvent).availability === 'available');
    v.addEventListener('webkitplaybacktargetavailabilitychanged', onTarget);
    return () => v.removeEventListener('webkitplaybacktargetavailabilitychanged', onTarget);
  }, []);

  useEffect(() => () => {
    if (castNoticeTimer.current) clearTimeout(castNoticeTimer.current);
  }, []);

  useEffect(() => {
    if (!episode || !onNext || catchup) return;
    const ac = new AbortController();
    getNextEpisode(item, client, ac.signal)
      .then((n) => {
        if (!ac.signal.aborted && n.item) setNext(n);
      })
      // No next episode to offer: the player ends as a film's does.
      .catch(() => {});
    return () => ac.abort();
  }, [episode]);

  const advancing = useRef(false);
  /** Plays the next episode now, this one ending as watched. */
  const playNext = useCallback((automatic = false) => {
    const ref = next?.item?.ref;
    if (!ref || !onNext || advancing.current) return;
    advancing.current = true;
    void ctl.current?.finish();
    if (automatic) {
      idleTimer.autoplay();
      onNext(ref, true);
    } else onNext(ref);
  }, [next, onNext, idleTimer]);
  nextRef.current = next && !upNextOff ? playNext : null;

  const autoplayRef = useRef(autoplay);
  autoplayRef.current = autoplay;
  useEffect(() => {
    if (st.phase !== 'ended' || watchPrompt) return;
    // Not playing on by itself: the card stays up for Play or Cancel.
    if (nextRef.current && !autoplayRef.current) return;
    if (nextRef.current) nextRef.current(true);
    else closeRef.current();
  }, [st.phase, watchPrompt]);
  /** Dismisses the next-episode card; once the video has ended there is nothing left to watch. */
  const dismissNext = useCallback(() => {
    setUpNextOff(true);
    if (ctl.current?.state.phase === 'ended') closeRef.current();
  }, []);

  // The bar's height changes as it wraps (a phone held upright) and as
  // its buttons come and go.
  useEffect(() => {
    const el = bar.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(() => setBarHeight(el.offsetHeight));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  /** Goes back to the start of the segment auto-skip skipped; it plays from there, not skipped again. */
  const undo = useCallback(() => {
    const s = undoRef.current;
    if (!s) return;
    setUndoSkip(null);
    ctl.current?.seekTo(s.start_ms);
  }, []);

  /** Skips the segment the player is in: a seek, through the controller, to its end. */
  const skip = useCallback(() => {
    const s = skipRef.current;
    if (s) ctl.current?.seekTo(s.end_ms);
  }, []);

  // An item with versions: keep the version playing with the track
  // indexes, which are its own.
  useEffect(() => {
    if (!st.ticket?.versions?.length || !ctl.current) return;
    choice.current = ctl.current.choice();
    saveTrackChoice(item, choice.current);
  }, [st.ticket]);

  const close = useCallback(() => {
    void ctl.current?.stop(true);
    if (document.fullscreenElement) void document.exitFullscreen?.().catch(() => {});
    closeRef.current();
  }, []);

  useEffect(() => {
    if (watchLeft === 0) close();
  }, [watchLeft, close]);

  const showControls = useCallback(() => {
    setShown(true);
    if (hideTimer.current) clearTimeout(hideTimer.current);
    hideTimer.current = setTimeout(() => setShown(false), HIDE_AFTER_MS);
  }, []);
  useEffect(() => () => {
    if (hideTimer.current) clearTimeout(hideTimer.current);
  }, []);

  const pip = useCallback(() => {
    const v = video.current;
    if (pipSession.current) {
      pipSession.current.exit();
      return;
    }
    const route = pipRoute(ctl.current?.state.mode === 'webgpu', pipSupport(window, v));
    if (route === 'video') {
      if (document.pictureInPictureElement) void document.exitPictureInPicture().catch(() => {});
      else void v!.requestPictureInPicture().catch(() => {});
      return;
    }
    if (!route || !engineCanvas(stage) || pipOpening.current) return;
    const ended = (s: PipSession) => () => {
      if (pipSession.current === s) pipSession.current = null;
      setPipOpen((o) => (o === s ? null : o));
    };
    let session: PipSession | null = null;
    const onEnd = () => session && ended(session)();
    const canvas = engineCanvas(stage)!;
    const opening =
      route === 'document'
        ? openDocumentPip(window, stage, pipWindowSize(canvas.clientWidth, canvas.clientHeight), onEnd)
        : openStreamPip(
            window,
            stage,
            (playing) => {
              const c = ctl.current;
              if (c && c.video.paused === playing) c.togglePlay();
            },
            onEnd,
          );
    pipOpening.current = true;
    opening.then(
      (s) => {
        pipOpening.current = false;
        session = s;
        // Closed again while it opened, or the player went meanwhile.
        if (!ctl.current || ctl.current.state.mode !== 'webgpu') {
          s.exit();
          return;
        }
        pipSession.current = s;
        setPipOpen(s);
      },
      () => {
        // Dismissed, or this browser couldn't after all.
        pipOpening.current = false;
      },
    );
  }, []);
  // The window goes with the player, and with the new player giving way.
  useEffect(() => () => pipSession.current?.exit(), []);
  useEffect(() => {
    if (st.mode !== 'webgpu') pipSession.current?.exit();
  }, [st.mode]);
  useEffect(() => syncStreamVideo(pipOpen, paused), [pipOpen, paused]);

  /** Says for a moment why casting can't start. */
  const showCastNotice = useCallback((msg: string) => {
    setCastNotice(msg);
    if (castNoticeTimer.current) clearTimeout(castNoticeTimer.current);
    castNoticeTimer.current = setTimeout(() => {
      castNoticeTimer.current = null;
      setCastNotice('');
    }, 8000);
  }, []);

  /**
   * Casts the ticket now playing. A new-player ticket's URL is still the
   * playable HLS or direct one, so it casts like any other; only one with
   * no fetchable URL needs the new player turned off.
   */
  const castMedia = useCallback(() => {
    const t = lastTicket.current;
    if (!t) return;
    const target = castTarget(t, ctl.current?.positionMs() ?? startMs);
    if (!target) {
      showCastNotice(st.mode === 'webgpu' ? 'Switch Playback to Browser to cast this video.' : "This video can't be cast.");
      return;
    }
    let posterURL: string | undefined;
    try {
      posterURL = poster ? new URL(poster, location.href).href : undefined;
    } catch {
      posterURL = undefined;
    }
    castTicket.current = t;
    void castRef.current
      ?.cast({
        ...target,
        title: title ?? '',
        ...(posterURL ? { poster: posterURL } : {}),
        live: !!t.live,
      })
      .catch(() => {
        // The picker was dismissed, or no receiver answered.
        castTicket.current = null;
      });
  }, [title, poster, startMs, st.mode, showCastNotice]);

  const airplayPicker = useCallback(() => {
    // The new player draws on a canvas: there is no video to send.
    if (st.mode === 'webgpu') {
      showCastNotice('Switch Playback to Browser to use AirPlay.');
      return;
    }
    video.current?.webkitShowPlaybackTargetPicker?.();
  }, [st.mode, showCastNotice]);

  // The media session: the OS's media keys and the pop-out window's
  // controls, and enterpictureinpicture, by which Chromium lets a page pop
  // its video out on leaving the tab. A browser may not know an action.
  useEffect(() => {
    const ms = typeof navigator !== 'undefined' ? navigator.mediaSession : undefined;
    if (!ms) return;
    const handlers: [string, MediaSessionActionHandler][] = [
      ['play', () => ctl.current?.video.paused && ctl.current.togglePlay()],
      ['pause', () => ctl.current && !ctl.current.video.paused && ctl.current.togglePlay()],
      ['seekbackward', () => ctl.current && skipBy(ctl.current, -SKIP_BACK_MS)],
      ['seekforward', () => ctl.current && skipBy(ctl.current, SKIP_FORWARD_MS)],
      ['enterpictureinpicture', () => {
        const v = video.current;
        // The new player's windows open from the button only: opened as the
        // page hides, a frame it already asked for would never come.
        if (ctl.current?.state.mode !== 'webgpu' && videoPip(document, v) && !document.pictureInPictureElement) {
          void v!.requestPictureInPicture().catch(() => {});
        }
      }],
    ];
    const set: string[] = [];
    for (const [action, h] of handlers) {
      try {
        ms.setActionHandler(action as MediaSessionAction, (details) => {
          idleTimer.input(Date.now());
          h(details);
        });
        set.push(action);
      } catch {
        // Not an action this browser knows.
      }
    }
    return () => {
      for (const action of set) {
        try {
          ms.setActionHandler(action as MediaSessionAction, null);
        } catch {
          // As above.
        }
      }
    };
  }, [idleTimer]);

  useEffect(() => {
    const ms = typeof navigator !== 'undefined' ? navigator.mediaSession : undefined;
    if (!ms || typeof MediaMetadata === 'undefined' || !title) return;
    ms.metadata = new MediaMetadata({ title });
    return () => {
      ms.metadata = null;
    };
  }, [title]);

  const fullscreen = useCallback(() => {
    const el = box.current as FullscreenElement | null;
    const v = video.current as FullscreenVideo | null;
    if (document.fullscreenElement) {
      void document.exitFullscreen?.().catch(() => {});
    } else if (el?.requestFullscreen) {
      void el.requestFullscreen().catch(() => {});
    } else if (el?.webkitRequestFullscreen) {
      el.webkitRequestFullscreen();
    } else if (v?.webkitSupportsFullscreen && v.webkitEnterFullscreen) {
      // iPhone Safari has no element full screen; the video's own full screen
      // shows iOS's controls and hides Reeltinee's overlay.
      v.webkitEnterFullscreen();
    }
  }, []);

  /** Shows and keeps the video's volume; volumechange calls it too. */
  const syncVolume = useCallback(() => {
    const v = video.current;
    if (!v) return;
    setVolume(v.volume);
    setMuted(v.muted);
    if (v.volume > 0) saveVolume(v.volume);
  }, []);

  const changeVolume = useCallback((delta: number) => {
    const v = video.current;
    if (!v) return;
    v.muted = false;
    v.volume = Math.min(1, Math.max(0, Math.round((v.volume + delta) * 10) / 10));
    syncVolume();
  }, []);

  const toggleMute = useCallback(() => {
    const v = video.current;
    if (!v) return;
    // Unmuting at 0 would still be silent.
    if (v.muted && v.volume === 0) v.volume = 0.5;
    v.muted = !v.muted;
    syncVolume();
  }, []);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.altKey || e.ctrlKey || e.metaKey) return;
      if (searchOpenRef.current) return;
      const c = ctl.current;
      if (!c) return;
      const onButton = (e.target as HTMLElement | null)?.tagName === 'BUTTON';
      // The stall notice's buttons take the arrow keys and Back among
      // themselves, so a remote can reach each of them.
      const note = notice.current;
      if (note && e.target instanceof Node && note.contains(e.target)) {
        const btns = [...note.querySelectorAll('button')];
        const i = btns.indexOf(e.target as HTMLButtonElement);
        if (e.key.startsWith('Arrow') && i >= 0) {
          e.preventDefault();
          const d = e.key === 'ArrowLeft' || e.key === 'ArrowUp' ? -1 : 1;
          btns[(i + d + btns.length) % btns.length]?.focus();
          return;
        }
        if (KEY_BACK.has(e.key) || KEYCODE_BACK.has(e.keyCode)) {
          e.preventDefault();
          c.dismissStalls();
          box.current?.focus({ preventScroll: true });
          return;
        }
      }
      // The volume slider moves itself with the arrow keys.
      if (e.key.startsWith('Arrow') && (e.target as HTMLElement | null)?.dataset?.volume !== undefined) return;
      const step = stepRef.current;
      if (KEY_CH_UP.has(e.key) || KEY_CH_DOWN.has(e.key) || KEYCODE_CH_UP.has(e.keyCode) || KEYCODE_CH_DOWN.has(e.keyCode)) {
        if (!step) return;
        e.preventDefault();
        step(KEY_CH_UP.has(e.key) || KEYCODE_CH_UP.has(e.keyCode) ? 1 : -1);
        return;
      }
      switch (e.key) {
        case ' ':
          // A focused control acts on its own.
          if (onButton) return;
          c.togglePlay();
          break;
        case 'Enter':
          if (onButton) return;
          // OK on a remote skips the intro while the button shows (Space
          // still plays and pauses).
          if (undoRef.current) undo();
          else if (skipRef.current) skip();
          else if (upNextRef.current) nextRef.current?.();
          // With the stall notice up, OK goes into it (it takes no focus
          // by itself, so watching isn't interrupted).
          else if (c.state.stalling && notice.current) notice.current.querySelector('button')?.focus();
          else c.togglePlay();
          break;
        case 'MediaPlayPause':
          c.togglePlay();
          break;
        case 'MediaPlay':
          if (c.video.paused) c.togglePlay();
          break;
        case 'MediaPause':
          if (!c.video.paused) c.togglePlay();
          break;
        case 'ArrowLeft':
        case 'MediaRewind':
          skipBy(c, -SKIP_BACK_MS);
          break;
        case 'ArrowRight':
        case 'MediaFastForward':
          skipBy(c, SKIP_FORWARD_MS);
          break;
        case 'ArrowUp':
          changeVolume(0.1);
          break;
        case 'ArrowDown':
          changeVolume(-0.1);
          break;
        case 'm':
        case 'M':
        case 'AudioVolumeMute':
          toggleMute();
          break;
        case 'f':
        case 'F':
          fullscreen();
          break;
        case 'p':
        case 'P':
          pip();
          break;
        case 'c':
        case 'C':
        case 'Subtitle':
          setMenuToggle((n) => n + 1);
          break;
        default:
          if (KEY_BACK.has(e.key) || KEYCODE_BACK.has(e.keyCode)) {
            // Back dismisses the next-episode card first.
            if (upNextRef.current) dismissNext();
            else if (c.state.stalling) c.dismissStalls();
            else close();
            break;
          }
          return;
      }
      e.preventDefault();
      showControls();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [close, fullscreen, pip, changeVolume, toggleMute, showControls, skip, undo, dismissNext]);

  useEffect(() => {
    box.current?.focus({ preventScroll: true });
    showControls();
  }, []);

  const c = ctl.current;
  const dur = shownTicket?.duration_ms ?? 0;
  const pos = drag ?? c?.positionMs() ?? startMs;
  const ready = st.phase === 'ready' || st.phase === 'seeking';
  const fullscreenPossible = hasFullscreen(box.current, video.current);
  const webgpu = st.mode === 'webgpu';
  const pipPossible = !!pipOpen || pipRoute(webgpu, pipSupport(window, video.current)) !== null;
  const pipControls = pipOpen?.controls ?? null;
  // Paused by the viewer: a seek's hold (st.held) pauses the picture
  // behind the spinner, but the play button, the controls and Up next
  // treat it as playing.
  const viewPaused = paused && !st.held;
  const visible = shown || viewPaused || !ready || menuOpen || searchOpen;
  const at = c?.positionMs() ?? startMs;
  const skipping = ready ? skippable(st.ticket, at) : null;
  skipRef.current = skipping;
  // Auto-skip: playing into an intro skips it, with a notice that offers
  // Undo; seeking into one doesn't (autoSkipEntered). The notice waits
  // until the jump has landed past it: early in a conversion the target
  // may not be written yet, and a jump that fell short leaves the
  // intro to the Skip button, with no notice.
  useEffect(() => {
    const t = st.ticket;
    if (!t || st.phase !== 'ready') return;
    const prev = autoPrev.current?.ticket === t.id ? autoPrev.current.ms : null;
    autoPrev.current = { ticket: t.id, ms: at };
    const s = autoSkipEntered(t, prev, at, autoDone.current);
    if (!s) return;
    autoDone.current.add(s.start_ms);
    autoPrev.current = { ticket: t.id, ms: s.end_ms };
    const c = ctl.current;
    void c?.seekTo(s.end_ms).then((landed) => {
      if (landed && ctl.current === c && c.state.ticket?.id === t.id) setUndoSkip(s);
    });
  });
  useEffect(() => {
    if (!undoSkip) return;
    const id = setTimeout(() => setUndoSkip(null), UNDO_SKIP_MS);
    return () => clearTimeout(id);
  }, [undoSkip]);
  const nextAt = upNextAt(st.ticket);
  const ended = st.phase === 'ended';
  const upNext = (ready || ended) && !!next?.item && !upNextOff && (ended || (nextAt !== null && at >= nextAt)) ? next.item : null;
  upNextRef.current = !!upNext;
  const upNextShown = !!upNext;
  // The card counts down while the video plays, and plays the next at 0.
  useEffect(() => {
    if (!upNextShown) {
      setUpNextLeft(UP_NEXT_SECONDS);
      return;
    }
    if (viewPaused || !autoplay) return;
    const id = setInterval(() => setUpNextLeft((n) => n - 1), 1000);
    return () => clearInterval(id);
  }, [upNextShown, viewPaused, autoplay]);
  useEffect(() => {
    if (!watchPrompt && upNextShown && autoplay && upNextLeft <= 0) nextRef.current?.(true);
  }, [upNextShown, upNextLeft, autoplay, watchPrompt]);
  // Above the controls bar while it shows, near the bottom otherwise.
  const overlayPlace = visible
    ? { class: barHeight ? '' : 'bottom-36 sm:bottom-28', style: barHeight ? { bottom: barHeight + 'px' } : undefined }
    : { class: 'bottom-[max(1rem,env(safe-area-inset-bottom))]', style: undefined };
  const tk = lastTicket.current;
  const tracks = tk ? tk.tracks : null;
  const versions = tk && !tk.live ? tk.versions ?? [] : [];
  const offerNew = newAvailable;
  const pickable = !!tracks && (tracks.audio.length > 1 || tracks.subtitles.length > 0 || versions.length > 1);
  // The stall notice offers the versions not playing, a few at most:
  // the menu has the rest.
  const stalling = st.stalling && st.phase === 'ready';
  const others = versions.filter((v) => !v.selected);
  // The menu's Reeltinee Preferred: what the account's playback languages pick.
  const prefAudio = tracks ? preferredAudio(tracks.audio, prefs()) : undefined;
  // With subtitles "auto", whether they show depends on the audio playing.
  const prefSubtitle = tracks ? preferredSubtitle(tracks.subtitles, prefs(), tracks.audio.find((a) => a.selected) ?? prefAudio) : undefined;
  // Live: the window the stream keeps behind its edge, and where the picture is in it.
  const win = live && ready ? c?.liveWindow() ?? null : null;
  const liveAt = win ? liveDrag ?? win.at - win.start : 0;
  const behindMs = win ? Math.max(0, (win.end - win.start - liveAt) * 1000) : 0;
  const atEdge = !win || behindMs <= LIVE_EDGE_S * 1000;
  // The top: the title, and one line about it.
  const heading = live ? nowNext?.now?.title || nowNext?.channel.title || title : programme ? programme.title : title;
  const detailLine = live ? liveLine(nowNext) : programme
      ? [programme.subtitle, timeRange(Date.parse(programme.start), Date.parse(programme.stop))].filter(Boolean).join(' · ')
      : details;
  const remember = (next: Partial<TrackChoice>) => {
    choice.current = { ...choice.current, ...next };
    saveTrackChoice(item, choice.current);
  };

  return (
    <div
      ref={box}
      tabIndex={-1}
      class="fixed inset-0 fill-screen z-40 bg-black text-white"
      onMouseMove={showControls}
      role="region"
      aria-label={title ? `Player: ${title}` : 'Player'}
    >
      {watchPrompt && (
        <ChoiceDialog
          title="Are you still watching?"
          primary="Keep watching"
          secondary="Stop"
          onPrimary={keepWatching}
          onSecondary={close}
        >
          <p class="text-sm text-gray-300">Stopping in {watchLeft} seconds.</p>
        </ChoiceDialog>
      )}
      <video
        ref={video}
        {...subAttrs}
        class={'w-full h-full object-contain bg-black' + (webgpu ? ' invisible' : '')}
        playsInline
        preload="auto"
        onClick={() => {
          c?.togglePlay();
          showControls();
        }}
      />
      {/* The new player's picture; kept laid out (invisible, not hidden) so it can size itself as it starts.
          It is its own stacking context (isolate): whatever the engine stacks inside it stays under the
          title bar, notices and controls drawn after it. */}
      <div
        ref={surface}
        data-testid="new-player"
        class={'absolute inset-0 isolate bg-black' + (webgpu ? '' : ' invisible')}
        onClick={() => {
          c?.togglePlay();
          showControls();
        }}
      />
      {pipControls && (
        <div class="absolute inset-0 flex items-center justify-center px-6 pointer-events-none">
          <p class={TOAST + ' text-sm text-center'}>Playing in picture in picture</p>
        </div>
      )}
      {/* In the document route's window: a cue, and play and pause. */}
      {pipControls &&
        createPortal(
          <div class="group fixed inset-0 text-white" onClick={() => c?.togglePlay()}>
            {webgpu && st.subtitlePicture && (
              <PictureSubtitle cue={st.subtitlePicture} class="absolute inset-0 w-full h-full pointer-events-none" />
            )}
            {webgpu && st.subtitleText && (
              <p
                {...subAttrs}
                class="subtitle subtitle-small-window absolute inset-x-2 bottom-12 mx-auto w-fit px-2 py-0.5 rounded leading-snug text-center whitespace-pre-line pointer-events-none"
              >
                {st.subtitleText}
              </p>
            )}
            <button
              type="button"
              class={ICON_BTN_PRIMARY + ' absolute left-2 bottom-2 opacity-0 group-hover:opacity-100 focus-visible:opacity-100 transition-opacity'}
              onClick={(e) => {
                e.stopPropagation();
                c?.togglePlay();
              }}
              aria-label={viewPaused ? 'Play' : 'Pause'}
            >
              {viewPaused ? <PlayIcon class="w-5 h-5" /> : <PauseIcon class="w-5 h-5" />}
            </button>
          </div>,
          pipControls,
        )}

      {webgpu && st.subtitlePicture && !pipControls && (
        <PictureSubtitle cue={st.subtitlePicture} class="absolute inset-0 w-full h-full pointer-events-none" />
      )}
      {webgpu && st.subtitleText && !pipControls && (
        <div
          class={'absolute inset-x-0 flex justify-center px-6 pointer-events-none ' + (overlayPlace.class || '')}
          style={overlayPlace.style}
        >
          <p
            data-testid="new-player-subtitle"
            {...subAttrs}
            class="subtitle mb-4 px-3 py-1 rounded-lg leading-snug text-center whitespace-pre-line"
          >
            {st.subtitleText}
          </p>
        </div>
      )}

      {(st.notice || castNotice || (webgpu && st.tapForSound)) && (
        <div class="absolute inset-x-0 top-20 flex flex-col items-center gap-2 px-4 pointer-events-none">
          {(st.notice || castNotice) && (
            <div role="status" class={TOAST + ' text-sm text-center whitespace-pre-line break-words max-w-xl'}>
              <p>{st.notice || castNotice}</p>
              {st.notice && st.noticeDetail && (
                // The technical reason, for a screenshot or a bug report: a member reads the sentence above.
                <details data-testid="notice-details" class="pointer-events-auto mt-1 text-xs text-gray-400 text-left">
                  <summary class="cursor-pointer text-center">Details</summary>
                  <p class="mt-1 font-mono">{st.noticeDetail}</p>
                </details>
              )}
            </div>
          )}
          {webgpu && st.tapForSound && (
            <button
              type="button"
              data-testid="tap-for-sound"
              class={TOAST + ' pointer-events-auto text-sm flex items-center gap-2'}
              onClick={(e) => {
                e.stopPropagation();
                c?.startSound();
                showControls();
              }}
            >
              <VolumeIcon class="w-4 h-4" level="muted" /> Tap for sound
            </button>
          )}
        </div>
      )}

      {searchOpen && (
        <SubtitleSearch
          itemRef={item}
          language={subtitleLanguagesOf(prefs())[0] ?? 'eng'}
          client={client}
          onClose={() => {
            setSearchOpen(false);
            box.current?.focus({ preventScroll: true });
          }}
          onRestart={(language) => {
            setSearchOpen(false);
            box.current?.focus({ preventScroll: true });
            c?.restartWithSubtitles(language);
          }}
        />
      )}

      {casting.connected && (
        <div class="absolute inset-0 flex items-center justify-center pointer-events-none" role="status">
          <p class={TOAST + ' text-base'}>
            Playing on {casting.deviceName || 'Cast device'}
          </p>
        </div>
      )}

      {/* The last frame while the play reconnects by itself after the server lost it. */}
      <canvas
        ref={frame}
        data-testid="reconnect-frame"
        class={'absolute inset-0 w-full h-full object-contain bg-black pointer-events-none' + (st.reconnecting ? '' : ' hidden')}
      />
      {(st.reconnecting || st.phase === 'starting' || st.phase === 'seeking') && (
        <div class="absolute inset-0 flex items-center justify-center pointer-events-none" role="status">
          <p class={TOAST + ' text-base flex items-center gap-2'}>
            <span
              data-testid="loading-spinner"
              aria-hidden="true"
              class="inline-block w-4 h-4 rounded-full border-2 border-gray-400 border-t-transparent animate-spin motion-reduce:animate-none"
            />
            {st.reconnecting ? 'Reconnecting...' : st.channelBusy ? CHANNEL_BUSY : st.phase === 'starting' ? 'Starting...' : 'Seeking...'}
          </p>
        </div>
      )}

      {st.phase === 'parked' && (
        <div class="absolute inset-0 flex items-center justify-center pointer-events-none" role="status">
          <p class={TOAST + ' text-base'}>Paused. Press play to continue.</p>
        </div>
      )}

      {st.phase === 'error' && (
        <div class="absolute inset-0 flex items-center justify-center p-4">
          <div role="alert" class="max-w-md p-4 bg-red-950/90 border border-red-500/40 rounded-xl text-red-100 flex flex-col gap-3">
            <p>{st.error}</p>
            <div class="flex gap-2">
              {st.retryable && (
                <button type="button" class={BTN_PRIMARY} onClick={() => void c?.retry()} autofocus>
                  Try again
                </button>
              )}
              <button type="button" class={st.retryable ? TEXT_BTN : BTN_PRIMARY} onClick={close} autofocus={!st.retryable}>
                Close
              </button>
            </div>
          </div>
        </div>
      )}

      <div
        class={
          'absolute inset-x-0 top-0 z-10 pb-3 pt-[max(0.75rem,env(safe-area-inset-top))] ' + SAFE_X + ' flex items-start gap-3 bg-gradient-to-b from-black/80 to-transparent transition-opacity focus-within:opacity-100 ' +
          (visible ? 'opacity-100' : 'opacity-0')
        }
      >
        <button type="button" class={CTRL + ' flex-shrink-0'} onClick={close} aria-label="Close player" title="Back (Esc)">
          <BackIcon class={ICON} />
        </button>
        <div class="min-w-0 flex-1 pt-0.5">
          <h1 class="text-lg sm:text-[22px] font-semibold leading-tight truncate" data-testid="player-title">{heading}</h1>
          {(detailLine || programme || tk?.streamed || st.lowData) && (
            <p class="text-[13px] sm:text-sm text-gray-200 truncate" data-testid="detail-line">
              {programme && <Badge class="mr-2 text-[10px] font-bold tracking-widest">CATCH-UP</Badge>}
              {detailLine}
              {tk?.streamed && (
                <span
                  data-testid="streamed-badge"
                  class="inline-block ml-2 px-1.5 py-0.5 rounded bg-sky-500/20 text-sky-200 text-[11px] font-semibold uppercase tracking-wide align-middle"
                  title="A streamed copy, not your library's file"
                >
                  Streamed
                </span>
              )}
              {st.lowData && (
                <span
                  data-testid="low-data-badge"
                  class="inline-block ml-2 px-1.5 py-0.5 rounded bg-amber-500/20 text-amber-200 text-[11px] font-semibold uppercase tracking-wide align-middle"
                  title="Save data: up to 720p and about 4 Mbps"
                >
                  Save data
                </span>
              )}
            </p>
          )}
          {live && nowNext?.now && (
            <Allowed what="record">
              <RecordControls
                key={nowNext.now.start}
                class="mt-1"
                info={dvr}
                channel={item}
                recordable={nowNext.recordable}
                programme={nowNext.now}
                mark={markOf(recMarks, item, nowNext.now)}
                now={Date.now()}
                onChange={onMark}
                client={client}
              />
            </Allowed>
          )}
        </div>
      </div>

      <div
        ref={bar}
        class={
          'absolute inset-x-0 bottom-0 z-10 pt-3 ' + SAFE_X + ' pb-[max(0.75rem,env(safe-area-inset-bottom))] flex flex-col gap-1.5 bg-gradient-to-t from-black/85 to-transparent transition-opacity focus-within:opacity-100 ' +
          (visible ? 'opacity-100' : 'opacity-0')
        }
      >
        {live ? (
          <div class="flex flex-col gap-1">
            <input
              type="range"
              aria-label="Live position"
              class="range w-full"
              style={`--fill:${win ? Math.min(100, (liveAt / Math.max(1, win.end - win.start)) * 100) : 100}%`}
              min={0}
              max={win ? Math.max(1, Math.round(win.end - win.start)) : 1}
              step={1}
              value={win ? Math.round(liveAt) : 1}
              disabled={!win}
              aria-valuetext={atEdge ? 'Live' : `${clock(behindMs)} behind live`}
              onInput={(e) => setLiveDrag(Number((e.target as HTMLInputElement).value))}
              onChange={(e) => {
                setLiveDrag(null);
                if (win) c?.seekLive(win.start + Number((e.target as HTMLInputElement).value));
              }}
            />
            <div class="flex items-center justify-between gap-2 text-xs tabular-nums text-gray-200">
              <span aria-hidden="true">{win ? '−' + clock((win.end - win.start) * 1000) : ''}</span>
              <span class="flex items-center gap-2">
                {!atEdge && <span data-testid="live-behind" aria-hidden="true">−{clock(behindMs)}</span>}
                <span
                  data-testid="live-pill"
                  class={
                    'inline-flex items-center gap-1.5 px-2 py-0.5 rounded-md text-[11px] font-extrabold tracking-[.08em] ' +
                    (atEdge ? 'bg-live text-live-text' : 'bg-white/20 text-white')
                  }
                >
                  <span aria-hidden="true">●</span> LIVE
                </span>
              </span>
            </div>
          </div>
        ) : (
          <div class="relative flex flex-col gap-1">
            {peek && st.ticket?.trickplay && (
              <SeekPreview ticketId={st.ticket.id} trickplay={st.ticket.trickplay} ms={peek.ms} x={peek.x} barWidth={peek.w} />
            )}
            <input
              type="range"
              aria-label="Position"
              class="range w-full"
              onPointerMove={(e) => {
                const tp = st.ticket?.trickplay;
                const r = (e.currentTarget as HTMLElement).getBoundingClientRect();
                if (!tp || dur <= 0 || r.width <= 0) return;
                pointerOnBar.current = true;
                if (peekTimer.current) clearTimeout(peekTimer.current);
                const x = Math.min(Math.max(e.clientX - r.left, 0), r.width);
                setPeek({ ms: (x / r.width) * dur, x, w: r.width });
              }}
              onPointerLeave={() => {
                pointerOnBar.current = false;
                setPeek(null);
              }}
              style={`--fill:${dur > 0 ? Math.min(100, (pos / dur) * 100) : 0}%`}
              min={0}
              max={Math.max(1, Math.round(dur / 1000))}
              step={1}
              value={Math.round(pos / 1000)}
              disabled={!ready || dur <= 0}
              aria-valuetext={`${clock(pos)} of ${clock(dur)}`}
              onInput={(e) => {
                const input = e.target as HTMLInputElement;
                setDrag(Number(input.value) * 1000);
                if (st.ticket?.trickplay && dur > 0 && !pointerOnBar.current) {
                  // A key moved the slider: show where it is for a moment.
                  const w = input.getBoundingClientRect().width;
                  setPeek({ ms: Number(input.value) * 1000, x: (Number(input.value) * 1000 * w) / dur, w });
                  if (peekTimer.current) clearTimeout(peekTimer.current);
                  peekTimer.current = setTimeout(() => setPeek(null), 1500);
                }
              }}
              onChange={(e) => {
                setDrag(null);
                c?.seekTo(Number((e.target as HTMLInputElement).value) * 1000);
              }}
            />
            <div class="flex items-center justify-between text-xs tabular-nums text-gray-200" aria-hidden="true">
              <span data-testid="elapsed">{clock(pos)}</span>
              <span data-testid="remaining">−{clock(Math.max(0, dur - pos))}</span>
            </div>
          </div>
        )}
        <div class="flex flex-wrap items-center gap-1 sm:gap-2">
          <button
            type="button"
            class={ICON_BTN_PRIMARY}
            disabled={!ready && st.phase !== 'parked'}
            onClick={() => c?.togglePlay()}
            aria-label={viewPaused ? 'Play' : 'Pause'}
            title={viewPaused ? 'Play (Space)' : 'Pause (Space)'}
          >
            {viewPaused ? <PlayIcon class="w-5 h-5" /> : <PauseIcon class="w-5 h-5" />}
          </button>
          <button
            type="button"
            class={CTRL}
            disabled={live ? !win : !ready}
            onClick={() => c && skipBy(c, -SKIP_BACK_MS)}
            aria-label="Back 10 seconds"
            title="Back 10 seconds (←)"
          >
            <SkipBackIcon class="w-6 h-6" seconds={SKIP_BACK_MS / 1000} />
          </button>
          <button
            type="button"
            class={CTRL}
            disabled={live ? !win || atEdge : !ready}
            onClick={() => c && skipBy(c, SKIP_FORWARD_MS)}
            aria-label="Forward 30 seconds"
            title="Forward 30 seconds (→)"
          >
            <SkipForwardIcon class="w-6 h-6" seconds={SKIP_FORWARD_MS / 1000} />
          </button>
          {live && onChannelStep && (
            <>
              <button type="button" class={CTRL} onClick={() => onChannelStep(-1)} aria-label="Previous channel" title="Previous channel (Page Down)">
                <ChevronIcon class={ICON} />
              </button>
              <button type="button" class={CTRL} onClick={() => onChannelStep(1)} aria-label="Next channel" title="Next channel (Page Up)">
                <ChevronIcon class={ICON} up />
              </button>
            </>
          )}
          {live && win && !atEdge && (
            <button type="button" class={TEXT_BTN + ' !h-9 px-3 text-xs'} onClick={() => c?.seekLive(Infinity)} title="Jump to live">
              Jump to live
            </button>
          )}
          {live && nowNext?.now && canStartOver(nowNext.now, Date.now()) && (
            <button
              type="button"
              class={TEXT_BTN + ' !h-9 px-3 text-xs'}
              data-testid="start-over"
              onClick={() => void startOver(nowNext.now)}
              title="Play this program from its start"
            >
              ↺ Start over
            </button>
          )}
          {shownTicket?.start_over && (
            <button type="button" class={TEXT_BTN + ' !h-9 px-3 text-xs'} data-testid="go-live" onClick={() => void c?.goLive()} title="Back to the channel, live">
              Jump to live
            </button>
          )}
          <button
            type="button"
            class={CTRL}
            onClick={toggleMute}
            aria-label={muted ? 'Unmute' : 'Mute'}
            aria-pressed={muted}
            title={muted ? 'Unmute (m)' : 'Mute (m)'}
          >
            <VolumeIcon class={ICON} level={muted || volume === 0 ? 'muted' : volume < 0.5 ? 'low' : 'high'} />
          </button>
          {canSetVolume && (
            <input
              type="range"
              data-volume=""
              aria-label="Volume"
              title="Volume (↑ ↓)"
              class="range hidden sm:block w-24 flex-shrink-0 mr-1"
              style={`--fill:${muted ? 0 : Math.round(volume * 100)}%`}
              min={0}
              max={100}
              step={5}
              value={muted ? 0 : Math.round(volume * 100)}
              aria-valuetext={muted ? 'Muted' : `${Math.round(volume * 100)}%`}
              onInput={(e) => {
                const v = video.current;
                if (!v) return;
                const n = Number((e.target as HTMLInputElement).value) / 100;
                v.volume = n;
                v.muted = n === 0;
                syncVolume();
              }}
            />
          )}
          {!live && (
            <span class="hidden sm:inline text-sm tabular-nums text-gray-200 ml-1 whitespace-nowrap" data-testid="time">
              {clock(pos)} / {clock(dur)}
            </span>
          )}
          <span class="ml-auto flex items-center gap-1 sm:gap-2">
            <TrackMenu
              audio={tracks?.audio ?? []}
              subtitles={tracks?.subtitles ?? []}
              audioIndex={tracks?.audio.find((a) => a.selected)?.index ?? choice.current.audio}
              subtitleIndex={st.subtitle}
              disabled={!ready}
              buttonClass={CTRL}
              toggle={menuToggle}
              onOpenChange={setMenuOpen}
              onAudio={(i) => {
                c?.setAudio(i);
                remember({ ...(c ? c.choice() : { audio: i }), audioPicked: true });
              }}
              onSubtitle={(i) => {
                c?.setSubtitle(i);
                remember({ ...(c ? c.choice() : { subtitle: i }), subtitlePicked: true });
              }}
              subtitleTiming={
                c?.canOffsetSubtitle()
                  ? {
                      offset: subOffset,
                      onChange: (n) => {
                        const v = clampOffset(n);
                        c.setSubtitleOffset(v);
                        rememberOffset(item, v);
                        setSubOffset(v);
                      },
                    }
                  : undefined
              }
              onSearch={subtitleSearch && !casting.connected ? () => setSearchOpen(true) : undefined}
              preferred={
                tracks
                  ? {
                      audio: prefAudio,
                      subtitle: prefSubtitle,
                      audioOn: !choice.current.audioPicked,
                      subtitleOn: !choice.current.subtitlePicked,
                      onAudio: () => {
                        if (prefAudio) c?.setAudio(prefAudio.index);
                        remember({ ...(c ? c.choice() : {}), audioPicked: false });
                      },
                      onSubtitle: () => {
                        c?.setSubtitle(prefSubtitle ? prefSubtitle.index : null);
                        remember({ ...(c ? c.choice() : {}), subtitlePicked: false });
                      },
                    }
                  : undefined
              }
              versions={versions}
              {...((st.ticket ?? lastTicket.current)?.qualities?.length
                ? {
                    quality: {
                      height: qualityPick,
                      options: (st.ticket ?? lastTicket.current)!.qualities!,
                      onChange: (h: number) => {
                        // Kept as this device's limit; the account's own needs no copy.
                        setDeviceMaxHeight(h === prefs().max_height ? null : h);
                        setQualityPick(h);
                        c?.setMaxHeight(playMaxHeight());
                      },
                    },
                  }
                : {})}
              lowData={{
                setting: lowDataSet,
                on: lowDataNow,
                onChange: (v) => {
                  setLowDataSetting(v);
                  setLowDataSet(v);
                },
              }}
              playOn={
                casting.ready || airplayPossible
                  ? {
                      ...(casting.ready ? { cast: { connected: casting.connected, device: casting.deviceName, onPick: castMedia } } : {}),
                      ...(airplayPossible ? { airplay: { onPick: airplayPicker } } : {}),
                    }
                  : undefined
              }
              onVersion={(id) => {
                c?.setVersion(id);
                if (c) remember(c.choice());
              }}
              newPlayer={
                offerNew
                  ? {
                      on: newOn,
                      onChange: (on: boolean) => {
                        // Kept in this browser at once (the next start reads it
                        // there), and as the viewer's preference.
                        setNewPlayerWanted(on);
                        void savePrefs({ new_player: on });
                        // In this tap: the module is loaded, so its audio starts now.
                        if (on) {
                          prepareNewPlayer();
                          newPlayer.prime?.();
                        }
                        setNewOn(on);
                        c?.setNewPlayer(on);
                      },
                    }
                  : undefined
              }
            />
            {casting.ready && (
              <button
                type="button"
                class={CTRL + (casting.connected ? ' ring-2 ring-white' : '')}
                onClick={castMedia}
                aria-label="Cast"
                aria-pressed={casting.connected}
                title={casting.connected ? `Playing on ${casting.deviceName || 'Cast device'}` : casting.available ? 'Cast' : 'Cast (no device found yet)'}
              >
                <CastIcon class={ICON} />
              </button>
            )}
            {airplayPossible && (
              <button type="button" class={CTRL} onClick={airplayPicker} aria-label="AirPlay" title={airplay ? 'AirPlay' : 'AirPlay (no device found yet)'}>
                <AirPlayIcon class={ICON} />
              </button>
            )}
            {pipPossible && (
              <button type="button" class={CTRL} onClick={pip} aria-label="Picture in picture" title="Picture in picture (p)">
                <PipIcon class={ICON} />
              </button>
            )}
            {fullscreenPossible && (
              <button type="button" class={CTRL} onClick={fullscreen} aria-label="Full screen" title="Full screen (f)">
                <FullscreenIcon class={ICON} />
              </button>
            )}
          </span>
        </div>
        {st.phase !== 'error' && st.error && (
          <p role="alert" class="text-sm text-red-300">
            {st.error}
          </p>
        )}
      </div>

      <div
        class={
          'absolute right-3 sm:right-4 left-3 sm:left-auto flex flex-col items-end gap-2 pointer-events-none transition-[bottom] duration-200 ' +
          overlayPlace.class
        }
        style={overlayPlace.style}
      >
        {stalling && (
          <div
            ref={notice}
            role="region"
            aria-label="Playback keeps stopping"
            class={CARD}
          >
            <p class="text-sm leading-snug" aria-live="polite">
              {others.length > 0 ? 'This keeps stopping to load.' : 'Playback keeps stopping. The server or connection may be busy.'}
            </p>
            {others.length > 0 && <p class="text-xs text-gray-400">Another version may play more smoothly:</p>}
            <div class="flex flex-wrap gap-2">
              {others.slice(0, STALL_VERSIONS).map((v) => (
                <button
                  key={v.id}
                  type="button"
                  class={TEXT_BTN + ' !h-auto min-h-10 py-2 px-3 text-left text-xs leading-snug whitespace-normal max-w-full'}
                  onClick={() => {
                    if (!c) return;
                    c.setVersion(v.id);
                    remember(c.choice());
                    box.current?.focus({ preventScroll: true });
                  }}
                >
                  {v.label}
                </button>
              ))}
              {others.length > STALL_VERSIONS && pickable && (
                <button type="button" class={TEXT_BTN + ' px-3 text-xs'} onClick={() => setMenuToggle((n) => n + 1)}>
                  More versions…
                </button>
              )}
              <button
                type="button"
                class={TEXT_BTN + ' px-3 text-xs'}
                onClick={() => {
                  c?.dismissStalls();
                  box.current?.focus({ preventScroll: true });
                }}
                title="Don't mention it again while this plays (Back)"
              >
                Keep watching
              </button>
            </div>
          </div>
        )}
        {upNext && (
          <div
            role="region"
            aria-label="Next episode"
            class={CARD}
          >
            <p class="text-xs uppercase tracking-wide text-gray-400" aria-live="polite">
              Next episode{viewPaused || !autoplay ? '' : ` in ${upNextLeft} s`}
            </p>
            <p class="font-semibold leading-snug line-clamp-2">{episodeLabel(upNext, next?.season)}</p>
            <div class="flex gap-2">
              <button
                type="button"
                class={BTN_PRIMARY}
                onClick={() => playNext()}
                aria-label="▶ Play"
                title="Play the next episode (Enter)"
              >
                <PlayIcon />
                Play
              </button>
              <button type="button" class={TEXT_BTN} onClick={dismissNext} title="Keep watching (Back)">
                Cancel
              </button>
            </div>
          </div>
        )}
        {undoSkip && (
          <div
            role="status"
            class="pointer-events-auto flex items-center gap-3 h-11 pl-5 pr-1.5 rounded-full bg-ink/90 text-white border border-white/25 shadow-lg shadow-black/40"
          >
            <span>{SKIPPED_LABEL[undoSkip.type] ?? 'Skipped'}</span>
            <button
              type="button"
              class="btn h-8 px-4 rounded-full bg-white/15 hover:bg-white/25 text-white"
              onClick={() => {
                undo();
                showControls();
              }}
              title="Undo (Enter)"
            >
              Undo
            </button>
          </div>
        )}
        {skipping && !undoSkip && (
          <button
            type="button"
            class="btn pointer-events-auto h-11 px-5 rounded-full bg-ink/90 text-white border border-white/25 shadow-lg shadow-black/40"
            onClick={() => {
              skip();
              showControls();
            }}
            title={SKIP_LABEL[skipping.type] + ' (Enter)'}
          >
            {SKIP_LABEL[skipping.type]}
          </button>
        )}
      </div>
    </div>
  );
}
