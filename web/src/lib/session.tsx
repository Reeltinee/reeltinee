// Who is signed in, and what the server offers before sign-in.

import { createContext } from 'preact';
import { useContext } from 'preact/hooks';
import { api, ApiError } from '../api/client';
import type { Me, ServerInfo } from '../api/types';

export interface Session {
  server: ServerInfo | null;
  me: Me | null;
  setMe: (me: Me | null) => void;
  signOut: (next?: string) => Promise<void>;
}

export const SessionContext = createContext<Session>({
  server: null,
  me: null,
  setMe: () => {},
  signOut: async () => {},
});

export function useSession(): Session {
  return useContext(SessionContext);
}

/** What the server calls its OIDC provider (REELTINEE_OIDC_NAME). */
export function oidcName(server: ServerInfo | null): string {
  return server?.oidc_name || 'SSO';
}

/**
 * Restores a browser session at start-up: a refresh (the access cookie may
 * have expired while the app was closed, and it schedules the next
 * refresh) and /me. The two go out together, as the access cookie is
 * usually still good; /me is asked again after the refresh when it wasn't.
 * Resolves null when nobody is signed in.
 */
export async function restoreSession(): Promise<Me | null> {
  // A sign-out the server never heard of ends there first: the refresh cookie would reopen it.
  if (logoutPending()) {
    await logoutFromServer();
    return null;
  }
  const early = api.get<Me>('/me', { noAuthRetry: true }).catch(() => null);
  const refreshed = await api.refresh();
  if (!refreshed) return null;
  const me = await early;
  if (me) return me;
  try {
    return await api.get<Me>('/me', { noAuthRetry: true });
  } catch {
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
export async function logoutFromServer(): Promise<void> {
  try {
    await api.logout();
    setLogoutPending(false);
  } catch (e) {
    setLogoutPending(!(e instanceof ApiError && e.status >= 400 && e.status < 500));
  }
}
