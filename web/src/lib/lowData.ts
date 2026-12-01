// Low data mode: this device's own setting, Off, Auto or On,
// kept in localStorage (reeltinee.lowData; Auto when unset or unreadable).
// Auto is on where the browser says it is on mobile data
// (navigator.connection.type 'cellular') or has asked to save data
// (navigator.connection.saveData); a browser that doesn't say (Safari,
// Firefox) takes Auto as Off. A play started while it is on asks the
// server for at most LOW_DATA_HEIGHT and LOW_DATA_BITRATE (max_height,
// the profile's max_bitrate and low_data), and the new player doesn't
// decode a file over that cap (raw_limit). The server applies the cap to
// low_data itself, so a client that sends a profile name is held to it
// too. A change of connection applies to the next play, not the one
// playing.
//
// It is apart from the account's data saver (prefs.ts), which lowers
// phones to 480p; whichever is lower applies.

import type { DeviceProfile, ProfileName, RawLimit } from '../api/types';
import type { DeviceEnv } from './prefs';

export type LowDataSetting = 'off' | 'auto' | 'on';

export const LOW_DATA_SETTINGS: LowDataSetting[] = ['off', 'auto', 'on'];

/** The tallest picture a low data play asks for. */
export const LOW_DATA_HEIGHT = 720;
/** The highest bitrate, in bits a second, a low data play asks for. */
export const LOW_DATA_BITRATE = 4_000_000;

const KEY = 'reeltinee.lowData';

/** This device's setting: Auto when it was never set or can't be read. */
export function lowDataSetting(): LowDataSetting {
  try {
    const v = localStorage.getItem(KEY);
    return v === 'off' || v === 'on' ? v : 'auto';
  } catch {
    return 'auto';
  }
}

export function setLowDataSetting(v: LowDataSetting) {
  try {
    if (v === 'auto') localStorage.removeItem(KEY);
    else localStorage.setItem(KEY, v);
  } catch {
    // Not kept: this page goes on with it.
  }
}

/** Whether Auto turns low data mode on: mobile data, or the browser asked to save data. */
export function lowDataAuto(env: Pick<DeviceEnv, 'connection'>): boolean {
  const c = env.connection;
  return c?.type === 'cellular' || c?.saveData === true;
}

/** Whether low data mode is on, by setting s on a device env. */
export function lowDataOn(s: LowDataSetting, env: Pick<DeviceEnv, 'connection'>): boolean {
  return s === 'on' || (s === 'auto' && lowDataAuto(env));
}

/** The tallest picture to ask for with low data mode on: maxHeight (0 for none) held to the cap. */
export function lowDataHeight(maxHeight: number | undefined): number {
  return maxHeight && maxHeight < LOW_DATA_HEIGHT ? maxHeight : LOW_DATA_HEIGHT;
}

/** profile held to the cap; a profile name is left as it is (the server caps it on low_data). */
export function lowDataProfile(profile: DeviceProfile | ProfileName): DeviceProfile | ProfileName {
  if (typeof profile === 'string') return profile;
  const maxHeight = lowDataHeight(profile.max_height);
  const maxBitrate = profile.max_bitrate && profile.max_bitrate < LOW_DATA_BITRATE ? profile.max_bitrate : LOW_DATA_BITRATE;
  return { ...profile, max_height: maxHeight, max_bitrate: maxBitrate };
}

/** lim (none if null) with the cap: the new player decodes no file over it. */
export function lowDataRawLimit(lim: RawLimit | null): RawLimit {
  const out: RawLimit = { ...(lim ?? {}) };
  out.max_height = lowDataHeight(out.max_height);
  out.max_bitrate = out.max_bitrate && out.max_bitrate < LOW_DATA_BITRATE ? out.max_bitrate : LOW_DATA_BITRATE;
  return out;
}

/**
 * lim (none if null) held to maxHeight as well, the viewer's Quality pick:
 * the new player decodes no file taller, which the server then plays the
 * usual way, converted down. lim as it is without a pick.
 */
export function heightRawLimit(lim: RawLimit | null, maxHeight: number | undefined): RawLimit | null {
  if (!maxHeight) return lim;
  const out: RawLimit = { ...(lim ?? {}) };
  out.max_height = out.max_height && out.max_height < maxHeight ? out.max_height : maxHeight;
  return out;
}

/**
 * Calls fn when the browser's connection changes (navigator.connection's
 * change event), where it has one; returns what stops it.
 */
export function onConnectionChange(fn: () => void): () => void {
  const c = (navigator as Navigator & { connection?: EventTarget }).connection;
  if (!c || typeof c.addEventListener !== 'function') return () => {};
  c.addEventListener('change', fn);
  return () => c.removeEventListener('change', fn);
}
