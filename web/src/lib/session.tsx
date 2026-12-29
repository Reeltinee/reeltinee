// Who is signed in, and what the server offers before sign-in.

import { createContext } from 'preact';
import { useContext } from 'preact/hooks';
import { api, ApiError } from '../api/client';
import type { Me, ServerInfo } from '../api/types';

export interface Session {
  server: ServerInfo | null;
  me: Me | null;
  setMe: (me: Me | null) => void;
  /** Signs out; on a kids profile with profiles on, a grown-up's PIN is needed (it throws without it). */
  signOut: (next?: string, grownUpPin?: string) => Promise<void>;
  /** Switches the browser's session to another profile (profiles capability): throws when a PIN is missing or wrong. */
  switchProfile?: (profileId: string, pin?: string) => Promise<void>;
  /** Opens "Who's watching?". */
  pickProfile?: () => void;
}

export const SessionContext = createContext<Session>({
  server: null,
  me: null,
  setMe: () => {},
  signOut: async () => {},
  switchProfile: async () => {},
  pickProfile: () => {},
});

export function useSession(): Session {
  return useContext(SessionContext);
}

/** What the server calls its OIDC provider (REELTINEE_OIDC_NAME). */
export function oidcName(server: ServerInfo | null): string {
  return server?.oidc_name || 'SSO';
}

/**
 * Thrown by restoreSession when the server can't say whether anyone is
 * signed in (out of reach, restarting, a 5xx): not the same as signed out,
 * so the app keeps its page and tries again instead of opening Login.
 */
export class ServerUnavailable extends Error {
  constructor() {
    super("Reeltinee's server isn't answering right now.");
    this.name = 'ServerUnavailable';
  }
}

/** How long restoreSession waits before each new try of a refresh that failed on the way, in ms. */
export const RESTORE_RETRY_MS = [1_000, 2_000, 4_000];

const sleep = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));

/** A failure that says nothing about the session: no answer, or a 5xx. */
function unavailable(e: unknown): boolean {
  return !(e instanceof ApiError) || e.status >= 500;
}

/**
 * Restores a browser session at start-up: a refresh (the access cookie may
 * have expired while the app was closed, and it schedules the next
 * refresh) and /me. The two go out together, as the access cookie is
 * usually still good; /me is asked again after the refresh when it wasn't.
 * Resolves null when nobody is signed in: only when the server says so (a
 * 4xx). A refresh that fails on the way is tried again a few times
 * (RESTORE_RETRY_MS); then, as when /me can't be had, it throws
 * ServerUnavailable.
 */
export async function restoreSession(): Promise<Me | null> {
  // A sign-out the server never heard of ends there first: the refresh cookie would reopen it.
  if (logoutPending()) {
    await logoutFromServer();
    return null;
  }
  let early = api.get<Me>('/me', { noAuthRetry: true }).catch(() => null);
  let refreshed = await api.refresh();
  if (!refreshed && api.switchedAway) {
    // Another tab switched profiles meanwhile: signed in still, with its cookies.
    early = Promise.resolve(null);
    refreshed = await api.refresh();
  }
  for (const ms of RESTORE_RETRY_MS) {
    if (refreshed || !api.refreshUnavailable) break;
    await sleep(ms);
    refreshed = await api.refresh();
  }
  if (!refreshed) {
    if (api.refreshUnavailable) throw new ServerUnavailable();
    return null;
  }
  const me = await early;
  if (me) return me;
  try {
    return await api.get<Me>('/me', { noAuthRetry: true });
  } catch (e) {
    if (unavailable(e)) throw new ServerUnavailable();
    return null;
  }
}

/** The sign-in page's URL, coming back to `next` afterwards. */
export function loginURL(next: string): string {
  return next && next !== '/' ? '/login?next=' + encodeURIComponent(next) : '/login';
}

const LOGOUT_PENDING = 'reeltinee.logoutPending';

function logoutPending(): boolean {
  try {
    return localStorage.getItem(LOGOUT_PENDING) === '1';
  } catch {
    return false;
  }
}

function setLogoutPending(on: boolean): void {
  try {
    if (on) localStorage.setItem(LOGOUT_PENDING, '1');
    else localStorage.removeItem(LOGOUT_PENDING);
  } catch {
    // Storage off: nothing to remember it in.
  }
}

/**
 * Ends the browser's session on the server. If the server didn't answer (offline, restarting),
 * the HttpOnly refresh cookie is still good, so the next start-up asks again before restoring
 * anything. A 4xx answer means the session is already over.
 */
export async function logoutFromServer(grownUpPin?: string): Promise<void> {
  try {
    await api.logout(grownUpPin);
    setLogoutPending(false);
  } catch (e) {
    // A kids profile's sign-out without a grown-up's PIN: still signed in, so say why.
    if (e instanceof ApiError && LOGOUT_PIN_CODES.has(e.code)) throw e;
    setLogoutPending(!(e instanceof ApiError && e.status >= 400 && e.status < 500));
  }
}

/** Refusals of a sign-out that leave the session as it was (server/docs/profiles.md, "The kids lock"). */
const LOGOUT_PIN_CODES = new Set(['grown_up_pin_required', 'wrong_pin', 'rate_limited']);
