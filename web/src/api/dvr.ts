// The DVR endpoints of /api/v1 (server/internal/api/dvr.go and
// dvr_settings.go): recording guide programs through a source's recorder
// (Dispatcharr), the recordings and series rules, and the admin settings.

import { api, type Client } from './client';
import type {
  DVRInfo,
  DVRSettingsPatch,
  DVRSettingsState,
  DVRUser,
  Recording,
  RecordingSeries,
  ScheduleRequest,
  ScheduleResult,
} from './types';

const enc = encodeURIComponent;

/** GET /dvr: whether the DVR is on and what the caller may do. */
export function getDVR(c: Client = api, signal?: AbortSignal): Promise<DVRInfo> {
  return c.get<DVRInfo>('/dvr', { signal });
}

/**
 * GET /recordings: the recordings the caller sees, scheduled ones first; state "scheduled" or "finished" narrows it.
 * stored asks for what the server has now, without its syncing with the recorders first (a player's quick look).
 */
export async function listRecordings(state?: 'scheduled' | 'finished', c: Client = api, signal?: AbortSignal, stored = false): Promise<Recording[]> {
  const r = await c.get<{ recordings: Recording[] }>('/recordings', { signal, query: { state, stored: stored ? 1 : undefined } });
  return r.recordings ?? [];
}

/** POST /recordings: records one airing, or (series) every airing of the program on the channel. */
export function scheduleRecording(req: ScheduleRequest, c: Client = api): Promise<ScheduleResult> {
  return c.post<ScheduleResult>('/recordings', req);
}

/** A cancellation must never turn into deleting a file if the airing starts while the question is open. */
export function deleteRecording(id: string, state: Recording['state'], c: Client = api): Promise<void> {
  const query = state === 'scheduled' ? { only: 'scheduled' } : undefined;
  return c.delete<void>('/recordings/' + enc(id), { query });
}

/** POST /recordings/{id}/stop: ends a recording under way and keeps what was recorded (when DVRInfo.stop). */
export function stopRecording(id: string, c: Client = api): Promise<Recording> {
  return c.post<Recording>('/recordings/' + enc(id) + '/stop', {});
}

/** GET /recording-series: the series rules the caller sees. */
export async function listSeries(c: Client = api, signal?: AbortSignal): Promise<RecordingSeries[]> {
  const r = await c.get<{ series: RecordingSeries[] }>('/recording-series', { signal });
  return r.series ?? [];
}

/** DELETE /recording-series/{id}: stops a series rule and cancels its scheduled airings; finished ones stay. */
export function deleteSeries(id: string, c: Client = api): Promise<void> {
  return c.delete<void>('/recording-series/' + enc(id));
}

export function getDVRSettings(c: Client = api, signal?: AbortSignal): Promise<DVRSettingsState> {
  return c.get<DVRSettingsState>('/admin/settings/dvr', { signal });
}

/** Changes DVR settings: only the keys given, null to go back to the deployment's value. */
export function putDVRSettings(patch: DVRSettingsPatch, c: Client = api): Promise<DVRSettingsState> {
  return c.put<DVRSettingsState>('/admin/settings/dvr', patch);
}

/** GET /admin/dvr/users: who may record when the setting is per_user. */
export async function listDVRUsers(c: Client = api, signal?: AbortSignal): Promise<DVRUser[]> {
  const r = await c.get<{ users: DVRUser[] }>('/admin/dvr/users', { signal });
  return r.users ?? [];
}

export function putDVRUser(id: string, mayRecord: boolean, c: Client = api): Promise<void> {
  return c.put<void>('/admin/dvr/users/' + enc(id), { may_record: mayRecord });
}
