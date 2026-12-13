// A person's preferences (GET and PATCH /me/preferences), loaded once per
// signed-in session into one store, so the player, the guide and the home
// page read them without asking. The last known copy is kept in
// localStorage for the first paint; a server that can't answer (an older
// one has no such endpoint) leaves that copy, or the defaults, in force.
//
// A change shows at once and is saved behind it; one the server refuses
// is put back, and status says so.
//
// Two things here are this device's alone, kept in localStorage: its own
// quality limit (reeltinee.maxHeight), and whether data saver applies to it,
// which is worked out from what the browser says of the device.

import { useEffect, useState } from 'preact/hooks';
import { getPreferences, patchPreferences } from '../api/account';
import { api, type Client, errorMessage } from '../api/client';
import type { Preferences, PreferencesPatch } from '../api/types';
import { readGuideCategories } from './guideCategories';
import { DEFAULT_HOME_ROWS, readHomeRows } from './homeRows';
import { readFollowedTeams } from './sports';
import { newPlayerWanted, setNewPlayerWanted } from './webgpu';

export const DEFAULTS: Preferences = {
  audio_language: '',
  subtitles: 'off',
  subtitle_language: '',
  autoplay_next: true,
  auto_skip_intros: 'default',
  max_height: 0,
  data_saver: false,
  favorites_first: true,
  hidden_channels: [],
  guide_category: '',
  clock: '',
  start_page: 'home',
  new_player: true,
  home_rows: DEFAULT_HOME_ROWS,
  sports_teams: [],
  sports_hide_scores: false,
  first_run_done: false,
};

export const HEIGHTS = [1080, 720, 480];
/** What data saver plays at, at most. */
export const DATA_SAVER_HEIGHT = 480;

/** Where the last known preferences are kept, with whose they are. */
const CACHE_KEY = 'reeltinee.prefs';
/** This device's own quality limit: "0" for the best there is, or a height; absent to follow the account. */
export const DEVICE_HEIGHT_KEY = 'reeltinee.maxHeight';

export interface PrefsStatus {
  /** There is something to go by: the copy kept in this browser, or the server's answer (or its failure). */
  ready: boolean;
  /** The server has answered, or failed to: what is in force is as good as it gets. */
  loaded: boolean;
  /** Changes being saved. */
  saving: number;
  /** Counts the saves that succeeded, so a "Saved" note can show again. */
  saved: number;
  /** Why the last change wasn't kept. */
  error: string;
}

let current: Preferences = DEFAULTS;
let status: PrefsStatus = { ready: false, loaded: false, saving: 0, saved: 0, error: '' };
let owner = '';
const listeners = new Set<() => void>();

function emit() {
  for (const l of listeners) l();
}

function setStatus(p: Partial<PrefsStatus>) {
  status = { ...status, ...p };
}

/** The preferences in force now. */
export function prefs(): Preferences {
  return current;
}

export function prefsStatus(): PrefsStatus {
  return status;
}

function useStore<T>(read: () => T): T {
  const [v, setV] = useState(read);
  useEffect(() => {
    const on = () => setV(read());
    listeners.add(on);
    // A change between the first render and this effect.
    on();
    return () => {
      listeners.delete(on);
    };
  }, []);
  return v;
}

/** The preferences, for a component: it renders again when one changes. */
export function usePrefs(): Preferences {
  return useStore(prefs);
}

export function usePrefsStatus(): PrefsStatus {
  return useStore(prefsStatus);
}

const oneOf = <T,>(v: unknown, among: readonly T[], or: T): T => (among.includes(v as T) ? (v as T) : or);
const bool = (v: unknown, or: boolean) => (typeof v === 'boolean' ? v : or);
const str = (v: unknown) => (typeof v === 'string' ? v : '');
const strs = (v: unknown[]) => v.filter((x): x is string => typeof x === 'string' && x !== '');

/** A server's (or the cache's) answer as preferences: anything missing or unreadable is the default. */
export function readPrefs(v: unknown): Preferences {
  const o = (v && typeof v === 'object' ? v : {}) as Record<string, unknown>;
  return {
    audio_language: str(o.audio_language),
    subtitles: oneOf(o.subtitles, ['off', 'on', 'auto'] as const, DEFAULTS.subtitles),
    subtitle_language: str(o.subtitle_language),
    ...(Array.isArray(o.audio_languages) ? { audio_languages: strs(o.audio_languages) } : {}),
    ...(Array.isArray(o.subtitle_languages) ? { subtitle_languages: strs(o.subtitle_languages) } : {}),
    autoplay_next: bool(o.autoplay_next, DEFAULTS.autoplay_next),
    auto_skip_intros: oneOf(o.auto_skip_intros, ['default', 'on', 'off'] as const, DEFAULTS.auto_skip_intros),
    ...(typeof o.auto_skip_intros_default === 'boolean' ? { auto_skip_intros_default: o.auto_skip_intros_default } : {}),
    max_height: oneOf(o.max_height, [0, ...HEIGHTS], DEFAULTS.max_height),
    data_saver: bool(o.data_saver, DEFAULTS.data_saver),
    favorites_first: bool(o.favorites_first, DEFAULTS.favorites_first),
    hidden_channels: Array.isArray(o.hidden_channels) ? o.hidden_channels.filter((x): x is string => typeof x === 'string') : [],
    guide_category: str(o.guide_category),
    clock: oneOf(o.clock, ['', '12', '24'] as const, DEFAULTS.clock),
    start_page: oneOf(o.start_page, ['home', 'guide', 'movies', 'series'] as const, DEFAULTS.start_page),
    new_player: bool(o.new_player, DEFAULTS.new_player),
    home_rows: readHomeRows(o.home_rows),
    sports_teams: readFollowedTeams(o.sports_teams),
    sports_hide_scores: bool(o.sports_hide_scores, DEFAULTS.sports_hide_scores),
    first_run_done: bool(o.first_run_done, DEFAULTS.first_run_done),
    guide_categories: readGuideCategories(o.guide_categories),
  };
}

function cached(user: string): Preferences | null {
  try {
    const v = JSON.parse(localStorage.getItem(CACHE_KEY) ?? 'null') as { user?: unknown; prefs?: unknown } | null;
    return v && v.user === user ? readPrefs(v.prefs) : null;
  } catch {
    return null;
  }
}

function keep() {
  if (!owner) return;
  try {
    localStorage.setItem(CACHE_KEY, JSON.stringify({ user: owner, prefs: current }));
  } catch {
    // Not kept: the next start begins from the defaults.
  }
}

/**
 * Takes the server's answer. The player's start-up reads the new player's
 * switch from this browser before anything loads, so it is kept there too.
 */
function adopt(p: Preferences) {
  current = p;
  keep();
  if (newPlayerWanted() !== p.new_player) setNewPlayerWanted(p.new_player);
}

/**
 * Loads user's preferences: the copy kept here at once, then the server's.
 * It never fails; with no answer the copy (or the defaults) stays.
 */
export async function loadPrefs(user: string, client: Client = api): Promise<void> {
  owner = user;
  const kept = cached(user);
  current = kept ?? DEFAULTS;
  setStatus({ ready: !!kept, loaded: false, error: '' });
  emit();
  try {
    const p = readPrefs(await getPreferences(client));
    if (owner !== user) return;
    adopt(p);
  } catch {
    if (owner !== user) return;
    // An older server, or none in reach: what is here stands, and the new
    // player's switch is this browser's own (on, unless switched off here).
    current = { ...current, new_player: newPlayerWanted() };
  }
  setStatus({ ready: true, loaded: true });
  emit();
}

/** Signed out: the next person starts from their own. */
export function forgetPrefs() {
  owner = '';
  current = DEFAULTS;
  status = { ready: false, loaded: false, saving: 0, saved: 0, error: '' };
  emit();
}

// The PATCH last sent: the next waits for its answer, so the server takes
// changes in the order they were made, not the order they happen to arrive.
let sending: Promise<unknown> | null = null;

/**
 * Changes preferences: shown at once, then saved, one change after
 * another. Resolves whether the server kept them; if not, the keys go back
 * to what they were.
 */
export async function savePrefs(patch: Partial<Preferences>, client: Client = api): Promise<boolean> {
  const before = current;
  const next = { ...current, ...patch };
  current = next;
  if (patch.new_player !== undefined) setNewPlayerWanted(patch.new_player);
  setStatus({ saving: status.saving + 1, error: '' });
  emit();
  const user = owner;
  try {
    const send = () => patchPreferences(patch as PreferencesPatch, client);
    // Sent at once when nothing is on its way.
    const req = sending ? sending.then(send) : send();
    const done: Promise<unknown> = req.catch(() => {}).then(() => {
      if (sending === done) sending = null;
    });
    sending = done;
    const p = readPrefs(await req);
    if (owner !== user) return true;
    setStatus({ saving: status.saving - 1, saved: status.saved + 1 });
    // With another change still on its way, the server's answer is already old.
    if (status.saving === 0) adopt(p);
    else keep();
    emit();
    return true;
  } catch (e) {
    if (owner !== user) return false;
    const back: Record<string, unknown> = {};
    for (const k of Object.keys(patch) as (keyof Preferences)[]) {
      // Unless a later change has moved it on.
      if (current[k] === next[k]) back[k] = before[k];
    }
    current = { ...current, ...back };
    // The switch in this browser stays as set, so it still works with a server that keeps no preferences.
    setStatus({ saving: status.saving - 1, error: "Couldn't save that change. " + errorMessage(e) });
    emit();
    return false;
  }
}

/** The language subtitles are shown in when they are on: the one chosen, else the audio's, else English. */
export function subtitleLanguageOf(p: Pick<Preferences, 'audio_language' | 'subtitle_language'>): string {
  return p.subtitle_language || p.audio_language || 'eng';
}

/** Most languages a person keeps in each list. */
export const MAX_LANGUAGES = 4;

type LanguagePrefs = Pick<Preferences, 'audio_language' | 'subtitle_language' | 'audio_languages' | 'subtitle_languages'>;

/** Whether the server keeps ordered language lists (an older one has only the single languages). */
export function hasLanguageLists(p: Pick<Preferences, 'audio_languages'>): boolean {
  return Array.isArray(p.audio_languages);
}

/** The person's audio languages in order: the list, or the single language on an older server. */
export function audioLanguagesOf(p: LanguagePrefs): string[] {
  if (p.audio_languages) return p.audio_languages;
  return p.audio_language ? [p.audio_language] : [];
}

/**
 * The languages subtitles are looked for in, in order, when they show:
 * the subtitle languages, then the audio ones, else English. On an older
 * server, subtitleLanguageOf's one.
 */
export function subtitleLanguagesOf(p: LanguagePrefs): string[] {
  if (!p.audio_languages && !p.subtitle_languages) return [subtitleLanguageOf(p)];
  const out = [...(p.subtitle_languages ?? []), ...(p.audio_languages ?? [])].filter((l, i, all) => all.indexOf(l) === i);
  return out.length ? out : ['eng'];
}

/** The languages whose audio needs no subtitles with subtitles "auto": the audio languages, else the subtitle ones. */
export function ownLanguagesOf(p: LanguagePrefs): string[] {
  const audio = audioLanguagesOf(p);
  return audio.length ? audio : p.subtitle_languages ?? (p.subtitle_language ? [p.subtitle_language] : []);
}

// This device

/** This device's own quality limit: 0 for the best there is, a height, or null to follow the account. */
export function deviceMaxHeight(): number | null {
  try {
    const raw = localStorage.getItem(DEVICE_HEIGHT_KEY);
    if (raw === null || raw === '') return null;
    const n = Number(raw);
    return n === 0 || HEIGHTS.includes(n) ? n : null;
  } catch {
    return null;
  }
}

export function setDeviceMaxHeight(h: number | null) {
  try {
    if (h === null) localStorage.removeItem(DEVICE_HEIGHT_KEY);
    else localStorage.setItem(DEVICE_HEIGHT_KEY, String(h));
  } catch {
    // Not kept.
  }
}

/** What a browser says of the device it is on. */
export interface DeviceEnv {
  /** Its main pointer is a finger. */
  coarse: boolean;
  /** The shorter side of its screen, in CSS px. */
  width: number;
  /** The browser calls itself a mobile one. */
  uaMobile: boolean;
  /** navigator.connection, where the browser has it. */
  connection?: { type?: string; saveData?: boolean };
}

/** A phone's screen is narrower than this on its shorter side; a tablet's isn't. */
const PHONE_WIDTH = 600;

export function deviceEnv(): DeviceEnv {
  const nav = navigator as Navigator & {
    connection?: { type?: string; saveData?: boolean };
    userAgentData?: { mobile?: boolean };
  };
  let coarse = false;
  try {
    coarse = window.matchMedia?.('(pointer: coarse)').matches ?? false;
  } catch {
    // No media queries: not a touch device, as far as this can tell.
  }
  const sides = [window.screen?.width, window.screen?.height].filter((n): n is number => typeof n === 'number' && n > 0);
  return {
    coarse,
    width: sides.length ? Math.min(...sides) : window.innerWidth,
    uaMobile: nav.userAgentData?.mobile ?? /\bMobi|iPhone|iPod|Android.+Mobile/.test(nav.userAgent),
    ...(nav.connection ? { connection: { type: nav.connection.type, saveData: nav.connection.saveData } } : {}),
  };
}

/**
 * Whether data saver applies on a device: it looks like a phone (a touch
 * screen that is narrow, or a browser that says it is mobile) and, where
 * the browser tells of its connection, it is on mobile data or has asked
 * to save data. A browser that doesn't tell is taken at its looks.
 */
export function dataSaverApplies(env: DeviceEnv): boolean {
  const phone = (env.coarse && env.width < PHONE_WIDTH) || env.uaMobile;
  if (!phone) return false;
  const c = env.connection;
  if (!c || (c.type === undefined && c.saveData === undefined)) return true;
  return c.type === 'cellular' || c.saveData === true;
}

/**
 * The tallest picture to ask a play for, 0 for no limit: this device's own
 * limit if it has one, else the account's; then data saver's, where it
 * applies.
 */
export function effectiveMaxHeight(
  p: Pick<Preferences, 'max_height' | 'data_saver'>,
  device: number | null,
  env: DeviceEnv,
): number {
  const h = device ?? p.max_height;
  if (p.data_saver && dataSaverApplies(env)) return h === 0 ? DATA_SAVER_HEIGHT : Math.min(h, DATA_SAVER_HEIGHT);
  return h;
}

/** The height a play started now on this device asks for. */
export function playMaxHeight(): number {
  return effectiveMaxHeight(current, deviceMaxHeight(), deviceEnv());
}

// Channels

/** The channels a person hasn't hidden: a preference, not what they may see. */
export function shownChannels<T>(list: T[], refOf: (x: T) => string, hidden: string[] = current.hidden_channels): T[] {
  if (hidden.length === 0) return list;
  const out = new Set(hidden);
  return list.filter((x) => !out.has(refOf(x)));
}
