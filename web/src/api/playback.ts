// The playback endpoints of /api/v1 (server/internal/api/playback.go) and
// the item marks and home rows that go with them (state.go).

import { forgetGets, forgetLists } from '../lib/hooks';
import type { PlaySummary } from '../lib/playHealth';
import { api, type Client } from './client';
import type { Home, KeepState, NextEpisode, OnScreen, PlayRequest, SeekResult, Ticket } from './types';

const ticketPath = (id: string) => '/playback/' + encodeURIComponent(id);
const itemPath = (ref: string) => '/items/' + encodeURIComponent(ref);

/** The web app's version for play requests: the server's, which serves it (set at start-up). */
let webVersion = '';

export function setWebVersion(v: string) {
  webVersion = v;
}

/** Opens an item for playing: POST /playback. It says the web app asks, for the server's usage counts. */
export function startPlayback(req: PlayRequest, c: Client = api, signal?: AbortSignal): Promise<Ticket> {
  const body: PlayRequest = { client: 'web', ...req };
  if (webVersion && !body.app_version) body.app_version = webVersion;
  return c.post<Ticket>('/playback', body, { signal });
}

/**
 * Moves a remux or transcode session to an item position. A direct play
 * seeks in the file itself and needn't call this.
 */
export function seekPlayback(id: string, positionMs: number, c: Client = api): Promise<SeekResult> {
  return c.post<SeekResult>(ticketPath(id) + '/seek', { position_ms: Math.max(0, Math.round(positionMs)) });
}

/** Reports the position; it also keeps the ticket alive. */
export function reportProgress(id: string, positionMs: number, paused: boolean, c: Client = api): Promise<void> {
  return c.post<void>(ticketPath(id) + '/progress', { position_ms: Math.max(0, Math.round(positionMs)), paused });
}

/** What a player report is about, beside its reason. */
export interface PlayerReportAbout {
  /** Which player failed: 'new' (the default) or 'usual' (the browser's video, natively or through hls.js). */
  player?: 'new' | 'usual';
  item?: string;
  ticket?: string;
}

/**
 * Tells the server why a player gave up, in full: the notice on screen
 * shows only its ends, and a phone has no console to read. The reason
 * should carry no URL (a signed one is its ticket's credential); the
 * server takes any out again.
 */
export function reportPlayerFailure(reason: string, c: Client = api, about: PlayerReportAbout = {}): Promise<void> {
  return c.post<void>('/player-reports', {
    reason: reason.slice(0, 500_000),
    ...(about.player ? { player: about.player } : {}),
    ...(about.item ? { item: about.item } : {}),
    ...(about.ticket ? { ticket: about.ticket } : {}),
  });
}

/** A new-player fallback, as POST /player-fallbacks takes it. */
export interface PlayerFallback {
  /** A code: unsupported, start_failed, start_timeout, kept_loading, stopped_playing, failed, picture. */
  reason: string;
  /** The player's words, short and without URLs. */
  detail?: string;
  item?: string;
  ticket?: string;
  /** What the new player was decoding: 'file' or 'live'. */
  decode?: string;
  at_start?: boolean;
}

/** Tells the server the new player gave way to the usual player, for its logs. */
export function reportPlayerFallback(fb: PlayerFallback, c: Client = api): Promise<void> {
  return c.post<void>('/player-fallbacks', fb);
}

/**
 * Tells the server how a play in the Reeltinee engine went (playHealth.ts), for
 * its logs. keepalive, as it is often sent while the page closes.
 */
export function reportPlayerPlay(sum: PlaySummary, c: Client = api): Promise<void> {
  return c.post<void>('/player-plays', sum, { keepalive: true, noAuthRetry: true });
}

/**
 * Ends a ticket, recording its last position if given. keepalive lets it
 * finish while the page goes away (sendBeacon can't: it only POSTs, with
 * no CSRF header).
 */
export function stopPlayback(id: string, positionMs?: number, c: Client = api, keepalive = false): Promise<void> {
  const body = positionMs === undefined ? undefined : { position_ms: Math.max(0, Math.round(positionMs)) };
  return c.delete<void>(ticketPath(id), { body, keepalive, noAuthRetry: keepalive });
}

/** Who is on screen, and when, in what the ticket plays: GET /playback/{id}/on-screen. Both lists are empty when unknown. */
export function getOnScreen(id: string, c: Client = api, signal?: AbortSignal): Promise<OnScreen> {
  return c.get<OnScreen>(ticketPath(id) + '/on-screen', { signal });
}

/** The episode to play after an episode, if there is one: GET /items/{ref}/next. */
export function getNextEpisode(ref: string, c: Client = api, signal?: AbortSignal): Promise<NextEpisode> {
  return c.get<NextEpisode>(itemPath(ref) + '/next', { signal });
}

/** Marks an item played or not. Unmarking at Jellyfin or Emby is a 501 for now. */
export function setPlayed(ref: string, played: boolean, c: Client = api): Promise<void> {
  return played ? c.put<void>(itemPath(ref) + '/played') : c.delete<void>(itemPath(ref) + '/played');
}

/**
 * Adds or removes a favorite. Once the server has it, the remembered
 * favorites (the Favorites grids, the landing's count) are forgotten, so
 * going back to them shows the change.
 */
export async function setFavorite(ref: string, favorite: boolean, c: Client = api): Promise<void> {
  await (favorite ? c.put<void>(itemPath(ref) + '/favorite') : c.delete<void>(itemPath(ref) + '/favorite'));
  forgetLists(c, '/favorites');
  forgetGets(c, '/favorites');
  forgetGets(c, '/library/landing');
}

/** GET /items/{ref}/keep: where a streamed title stands for keeping in the library. */
export function getKeep(ref: string, c: Client = api, signal?: AbortSignal): Promise<KeepState> {
  return c.get<KeepState>(itemPath(ref) + '/keep', { signal });
}

/** POST /items/{ref}/keep: asks for a streamed title to be kept in the library, as the user. */
export function requestKeep(ref: string, c: Client = api): Promise<KeepState> {
  return c.post<KeepState>(itemPath(ref) + '/keep');
}

/** GET /home: continue_watching, favorites, recently_added. */
export function getHome(c: Client = api, signal?: AbortSignal): Promise<Home> {
  return c.get<Home>('/home', { signal });
}
