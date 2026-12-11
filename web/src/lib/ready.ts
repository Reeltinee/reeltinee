// "Ready for you" (GET /me/notifications): what became ready for the person
// since they last looked, which the Home tab shows as a badge. Home marks it
// seen when it opens; the items themselves are Home's ready_for_you row.
//
// One count for the whole app, asked again every few minutes and whenever
// the tab comes back into view. An older server without the endpoint (404)
// is a count of zero, never asked again.

import { useEffect, useState } from 'preact/hooks';
import { api, type Client } from '../api/client';
import type { Notifications } from '../api/types';

/** How often the count is asked again while the app is open. */
export const READY_POLL_MS = 3 * 60_000;

let unseen = 0;
let unsupported = false;
let inFlight: Promise<void> | null = null;
const listeners = new Set<() => void>();

function set(n: number) {
  if (n === unseen) return;
  unseen = n;
  for (const l of listeners) l();
}

/** Asks the server for the count now. */
export function refreshReady(client: Client = api): Promise<void> {
  if (unsupported) return Promise.resolve();
  if (inFlight) return inFlight;
  inFlight = client
    .get<Notifications>('/me/notifications')
    .then((n) => set(Math.max(0, n.unseen | 0)))
    .catch((e: unknown) => {
      if ((e as { status?: number }).status === 404) unsupported = true;
    })
    .finally(() => {
      inFlight = null;
    });
  return inFlight;
}

/** Home opened: everything is seen. */
export function markReadySeen(client: Client = api): void {
  if (unsupported) return;
  set(0);
  client.post('/me/notifications/seen').catch(() => {});
}

/** Takes an item off the row for good. */
export function dismissReady(id: string, client: Client = api): Promise<void> {
  return client.delete(`/me/notifications/${encodeURIComponent(id)}`);
}

/** The unseen count, kept fresh while a component using it is mounted. */
export function useReadyCount(client: Client = api): number {
  const [n, setN] = useState(unseen);
  useEffect(() => {
    const on = () => setN(unseen);
    listeners.add(on);
    on();
    void refreshReady(client);
    const timer = setInterval(() => void refreshReady(client), READY_POLL_MS);
    const visible = () => {
      if (document.visibilityState === 'visible') void refreshReady(client);
    };
    document.addEventListener('visibilitychange', visible);
    return () => {
      listeners.delete(on);
      clearInterval(timer);
      document.removeEventListener('visibilitychange', visible);
    };
  }, [client]);
  return n;
}

/** Tests: forget everything. */
export function resetReady(): void {
  unseen = 0;
  unsupported = false;
  inFlight = null;
}
