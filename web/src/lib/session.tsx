// Who is signed in, and what the server offers before sign-in.

import { createContext } from 'preact';
import { useContext } from 'preact/hooks';
import { api } from '../api/client';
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
