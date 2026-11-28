// The Server tab's endpoints of /api/v1/admin: how the server is deployed
// and its playback limits (GET /admin/server, PUT /admin/settings/playback)
// and the plays under way (server/internal/api/playback.go).

import { api, type Client } from './client';
import type { AdminServer, AdminSession, AdminSessions, PlaybackSettingsPatch, PlaybackSettingsState } from './types';

export function getAdminServer(c: Client = api, signal?: AbortSignal): Promise<AdminServer> {
  return c.get<AdminServer>('/admin/server', { signal });
}

/** Changes playback limits: only the keys given, null to go back to the deployment's value. */
export function putPlaybackSettings(patch: PlaybackSettingsPatch, c: Client = api): Promise<PlaybackSettingsState> {
  return c.put<PlaybackSettingsState>('/admin/settings/playback', patch);
}

/** GET /admin/sessions: the plays under way, oldest first. */
export async function getAdminSessions(c: Client = api, signal?: AbortSignal): Promise<AdminSession[]> {
  const r = await c.get<AdminSessions>('/admin/sessions', { signal });
  return r.sessions ?? [];
}

/** Stops a play: DELETE /admin/sessions/{id}. */
export function stopAdminSession(id: string, c: Client = api): Promise<void> {
  return c.delete<void>('/admin/sessions/' + encodeURIComponent(id));
}
