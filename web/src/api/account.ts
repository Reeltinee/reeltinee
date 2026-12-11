// A person's own account under /api/v1/me: their preferences, their
// password and the devices they are signed in on (server/internal/auth,
// server/internal/api).

import { api, type Client } from './client';
import type { Device, DeviceList, Preferences, PreferencesPatch } from './types';

/** GET /me/preferences: every key, those never set at their defaults. */
export function getPreferences(c: Client = api, signal?: AbortSignal): Promise<Preferences> {
  return c.get<Preferences>('/me/preferences', { signal });
}

/** PATCH /me/preferences with the keys to change (null resets one); answers the whole object. */
export function patchPreferences(patch: PreferencesPatch, c: Client = api): Promise<Preferences> {
  return c.patch<Preferences>('/me/preferences', patch);
}

/** POST /me/password. It signs the person's other devices out. */
export function changePassword(current: string, next: string, c: Client = api): Promise<void> {
  return c.post<void>('/me/password', { current_password: current, new_password: next });
}

/** GET /me/devices: where the person is signed in, most recently seen first. */
export async function getDevices(c: Client = api, signal?: AbortSignal): Promise<Device[]> {
  const r = await c.get<DeviceList>('/me/devices', { signal });
  return r.items ?? [];
}

/** Signs a device out: DELETE /me/devices/{id}. */
export function removeDevice(id: string, c: Client = api): Promise<void> {
  return c.delete<void>('/me/devices/' + encodeURIComponent(id));
}

/**
 * PUT /me/pin: sets the PIN a shared TV asks for before switching to this
 * person, or turns it off (null). Signed in here (not on a paired TV), the
 * current PIN isn't needed: this is where a forgotten one is reset.
 */
export function setPin(pin: string | null, c: Client = api): Promise<void> {
  return c.put<void>('/me/pin', { pin });
}
