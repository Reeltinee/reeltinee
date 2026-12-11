// The offline downloads' admin endpoints of /api/v1
// (server/internal/api/downloads.go). Members save titles from the iPhone
// and iPad app; the web app only sets who may and how.

import { api, type Client } from './client';

export interface DownloadSettings {
  /** The server's switch: off, nothing is saved and every device's copies are revoked at its next sync. */
  enabled: boolean;
  /** The tallest copy a member may save: 720 or 1080. */
  max_height: number;
  /** Days the server keeps a ready copy for devices to fetch. */
  keep_days: number;
}

export type DownloadSettingsPatch = { [K in keyof DownloadSettings]?: DownloadSettings[K] | null };

export interface DownloadSettingsState {
  settings: DownloadSettings;
  defaults: DownloadSettings;
  overridden: (keyof DownloadSettings)[];
  /** False when the server can't make copies (no FFmpeg). */
  available: boolean;
  storage?: 's3' | 'filesystem';
  downloads: number;
  bytes: number;
}

export interface DownloadUser {
  id: string;
  username: string;
  display_name: string;
  admin: boolean;
  may_download: boolean;
  downloads: number;
}

export function getDownloadSettings(c: Client = api, signal?: AbortSignal): Promise<DownloadSettingsState> {
  return c.get<DownloadSettingsState>('/admin/settings/downloads', { signal });
}

/** Changes download settings: only the keys given, null to go back to the deployment's value. */
export function putDownloadSettings(patch: DownloadSettingsPatch, c: Client = api): Promise<DownloadSettingsState> {
  return c.put<DownloadSettingsState>('/admin/settings/downloads', patch);
}

/** GET /admin/downloads/users: each member and whether they may save for offline. */
export async function listDownloadUsers(c: Client = api, signal?: AbortSignal): Promise<DownloadUser[]> {
  const r = await c.get<{ users: DownloadUser[] }>('/admin/downloads/users', { signal });
  return r.users ?? [];
}

export function putDownloadUser(id: string, mayDownload: boolean, c: Client = api): Promise<void> {
  return c.put<void>('/admin/downloads/users/' + encodeURIComponent(id), { may_download: mayDownload });
}
