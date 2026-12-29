// Profiles on the web (server/docs/profiles.md): whether the server has
// them switched on, whose data a page shows, when "Who's watching?" is asked,
// and telling this browser's other tabs about a switch.
//
// Everything here is behind the server's `profiles` capability: without it
// the app keeps one person per sign-in, and nothing shows.

import type { Me, Profile, ServerInfo } from '../api/types';
import avatars from '../brand/avatars.json';

/** Whether the server has profiles switched on. A capability the app doesn't know is ignored. */
export function profilesOn(server: Pick<ServerInfo, 'capabilities'> | null | undefined): boolean {
  return !!server?.capabilities?.includes('profiles');
}

/**
 * Whose data the app is showing: the active profile with profiles on, or
 * the login without. Every per-person cache (preferences, recent channels,
 * the server's remembered answers) is keyed by it.
 */
export function personKey(me: Pick<Me, 'id' | 'profile'> | null | undefined): string {
  if (!me) return '';
  return me.profile ? 'profile:' + me.profile.id : me.id;
}

/** The active profile is a kids profile (with profiles on). */
export function onKidsProfile(me: Pick<Me, 'profile'> | null | undefined): boolean {
  return me?.profile?.kind === 'kids';
}

/** Admin pages follow the active session. Only legacy servers use the login flag. */
export function canAdmin(me: Pick<Me, 'permissions' | 'profile' | 'is_admin'> | null | undefined): boolean {
  return me?.permissions?.admin ?? (!me?.profile && !!me?.is_admin);
}

/** May this session add, change and remove profiles: a grown-up's. */
export function canManageProfiles(me: Pick<Me, 'profile' | 'permissions'> | null | undefined): boolean {
  return !!me?.profile && (me.permissions?.manage_profiles ?? me.profile.kind === 'grown_up');
}

/**
 * What a session may do, from /me's permissions. A server without profiles
 * doesn't say, and the server's own answers (a title's `keep`, the DVR's
 * settings) decide as before.
 */
export function allowed(me: Pick<Me, 'permissions'> | null | undefined, what: 'record' | 'keep' | 'report_problems'): boolean {
  return me?.permissions ? me.permissions[what] : true;
}

/** The first name on a profile: what the header shows beside the avatar. */
export function firstName(name: string): string {
  return name.trim().split(/\s+/)[0] ?? '';
}

// Avatars: a preset drawn on the profile's color, or the name's first letter on it.

export const AVATARS: readonly string[] = avatars.avatars;
export const COLORS: Readonly<Record<string, string>> = avatars.colors;
export const COLOR_IDS = Object.keys(avatars.colors);
export const INITIALS_TEXT = avatars.initials_text;

/** The color's value; an unknown color (a newer server's) is gray. */
export function colorValue(color: string | null | undefined): string {
  return (color && COLORS[color]) || COLORS.gray!;
}

/** The preset's artwork, or null to draw initials (none, or one this app doesn't have yet). */
export function avatarSrc(avatar: string | null | undefined): string | null {
  return avatar && AVATARS.includes(avatar) ? `/avatars/${avatar}.svg` : null;
}

/** The letter drawn for initials. */
export function initial(name: string): string {
  const c = [...name.trim()][0];
  return c ? c.toLocaleUpperCase() : '?';
}

// "Who's watching?"

/** A pick made in this tab: the picker isn't asked again until the browser session ends. */
const PICKED_KEY = 'reeltinee.profilePicked';
/** This device's choice to ask again after a long time away (off by default). */
export const ASK_AFTER_IDLE_KEY = 'reeltinee.askWhoAfterIdle';
/** When this browser was last used, for asking again after idle. */
const LAST_ACTIVE_KEY = 'reeltinee.lastActive';
/** About 4 hours away asks again, when the device wants that. */
export const IDLE_ASK_MS = 4 * 60 * 60 * 1000;

function read(store: () => Storage, key: string): string | null {
  try {
    return store().getItem(key);
  } catch {
    return null;
  }
}

function write(store: () => Storage, key: string, v: string | null): void {
  try {
    if (v === null) store().removeItem(key);
    else store().setItem(key, v);
  } catch {
    // Storage off: the picker asks each time.
  }
}

const session = () => sessionStorage;
const local = () => localStorage;

/** Remembers that someone chose who's watching in this tab. */
export function notePicked(profileId: string, sessionId = ''): void {
  write(session, PICKED_KEY, sessionId ? sessionId + '/' + profileId : profileId);
  noteActive();
}

export function forgetPicked(): void {
  write(session, PICKED_KEY, null);
}

export function askAfterIdle(): boolean {
  return read(local, ASK_AFTER_IDLE_KEY) === '1';
}

export function setAskAfterIdle(on: boolean): void {
  write(local, ASK_AFTER_IDLE_KEY, on ? '1' : null);
}

export function noteActive(now = Date.now()): void {
  write(local, LAST_ACTIVE_KEY, String(now));
}

/**
 * Whether to show "Who's watching?": with more than one profile to choose
 * from, once in each browser session (a new tab of the same session keeps
 * the pick), and again after about 4 hours away when this device asks for it.
 */
export function wantsPicker(profiles: readonly Profile[], now = Date.now(), active?: string, sessionId?: string): boolean {
  if (profiles.length < 2) return false;
  const picked = read(session, PICKED_KEY);
  if (!picked || (active && picked !== (sessionId ? sessionId + '/' + active : active))) return true;
  return idleExpired(now);
}

export function idleExpired(now = Date.now()): boolean {
  if (!askAfterIdle()) return false;
  const last = Number(read(local, LAST_ACTIVE_KEY) ?? '0');
  return last > 0 && now - last >= IDLE_ASK_MS;
}

/**
 * Which PIN choosing `to` asks for first, before the server is asked, as
 * the contract's switch rules say: the target grown-up's own PIN; else, to
 * leave a kids profile, any grown-up's (not between kids profiles on a TV
 * with a kids grant); else none. The server has the last word: a refusal
 * with pin_required or grown_up_pin_required asks again.
 */
export function pinFor(from: Profile | undefined, to: Profile, kidsGrant = false): 'profile' | 'grown_up' | null {
  if (to.kind === 'grown_up' && to.pin_set) return 'profile';
  if (from?.kind === 'kids' && from.id !== to.id && !(kidsGrant && to.kind === 'kids')) return 'grown_up';
  return null;
}

// Telling the other tabs

const CHANNEL = 'reeltinee.profile';
/** The storage event's key, for a browser without BroadcastChannel. */
const SWITCHED_KEY = 'reeltinee.profileSwitched';

export interface SwitchNews {
  /** The profile the browser's session is on now. */
  profileId: string;
  /** Who sent it, so a tab ignores its own news. */
  from: string;
}

const tabId = Math.random().toString(36).slice(2);

/** Tells this browser's other tabs the session moved to another profile: the cookies are shared, so they must follow. */
export function announceSwitch(profileId: string): void {
  const news: SwitchNews = { profileId, from: tabId };
  try {
    if (typeof BroadcastChannel !== 'undefined') {
      const ch = new BroadcastChannel(CHANNEL);
      ch.postMessage(news);
      ch.close();
      return;
    }
  } catch {
    // Fall through to storage.
  }
  write(local, SWITCHED_KEY, JSON.stringify({ ...news, at: Date.now() }));
}

/** Calls on(profileId) when another tab switched profiles. Returns the unsubscribe. */
export function onSwitchElsewhere(on: (profileId: string) => void): () => void {
  const take = (v: unknown) => {
    const n = v as Partial<SwitchNews> | null;
    if (n && typeof n.profileId === 'string' && n.from !== tabId) on(n.profileId);
  };
  if (typeof BroadcastChannel !== 'undefined') {
    const ch = new BroadcastChannel(CHANNEL);
    ch.onmessage = (e: MessageEvent) => take(e.data);
    return () => ch.close();
  }
  const onStorage = (e: StorageEvent) => {
    if (e.key !== SWITCHED_KEY || !e.newValue) return;
    try {
      take(JSON.parse(e.newValue));
    } catch {
      // Not ours.
    }
  };
  window.addEventListener('storage', onStorage);
  return () => window.removeEventListener('storage', onStorage);
}
