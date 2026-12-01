import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  heightRawLimit,
  LOW_DATA_BITRATE,
  LOW_DATA_HEIGHT,
  lowDataAuto,
  lowDataOn,
  lowDataProfile,
  lowDataRawLimit,
  lowDataSetting,
  onConnectionChange,
  setLowDataSetting,
} from './lowData';
import { deviceEnv } from './prefs';

/** Gives navigator a connection (the Network Information API) for a test. */
function withConnection(c: (EventTarget & { type?: string; saveData?: boolean }) | undefined) {
  Object.defineProperty(navigator, 'connection', { value: c, configurable: true });
}

afterEach(() => {
  localStorage.clear();
  withConnection(undefined);
  vi.restoreAllMocks();
});

describe('low data mode', () => {
  it('is Auto until set, kept per device, and Auto when storage fails', () => {
    expect(lowDataSetting()).toBe('auto');
    setLowDataSetting('on');
    expect(localStorage.getItem('reeltinee.lowData')).toBe('on');
    expect(lowDataSetting()).toBe('on');
    setLowDataSetting('off');
    expect(lowDataSetting()).toBe('off');
    setLowDataSetting('auto');
    expect(localStorage.getItem('reeltinee.lowData')).toBeNull();
    localStorage.setItem('reeltinee.lowData', 'sometimes');
    expect(lowDataSetting()).toBe('auto');
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('blocked');
    });
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('blocked');
    });
    expect(lowDataSetting()).toBe('auto');
    expect(() => setLowDataSetting('on')).not.toThrow();
  });

  it("turns Auto on on mobile data or when the browser asks to save data, and takes a browser that doesn't say as off", () => {
    const conn = (o: { type?: string; saveData?: boolean }) => Object.assign(new EventTarget(), o);
    withConnection(conn({ type: 'cellular' }));
    expect(lowDataAuto(deviceEnv())).toBe(true);
    expect(lowDataOn('auto', deviceEnv())).toBe(true);
    expect(lowDataOn('off', deviceEnv())).toBe(false);
    withConnection(conn({ type: 'wifi', saveData: true }));
    expect(lowDataOn('auto', deviceEnv())).toBe(true);
    withConnection(conn({ type: 'wifi', saveData: false }));
    expect(lowDataOn('auto', deviceEnv())).toBe(false);
    expect(lowDataOn('on', deviceEnv())).toBe(true);
    // Safari and Firefox have no navigator.connection.
    withConnection(undefined);
    expect(lowDataOn('auto', deviceEnv())).toBe(false);
  });

  it('hears a change of connection, for the next play', () => {
    const c = Object.assign(new EventTarget(), { type: 'wifi' });
    withConnection(c);
    const fn = vi.fn();
    const stop = onConnectionChange(fn);
    c.type = 'cellular';
    c.dispatchEvent(new Event('change'));
    expect(fn).toHaveBeenCalledTimes(1);
    expect(lowDataOn('auto', deviceEnv())).toBe(true);
    stop();
    c.dispatchEvent(new Event('change'));
    expect(fn).toHaveBeenCalledTimes(1);
    withConnection(undefined);
    expect(() => onConnectionChange(fn)()).not.toThrow();
  });

  it('caps a profile and the new player, keeping what is lower', () => {
    expect(LOW_DATA_HEIGHT).toBe(720);
    expect(LOW_DATA_BITRATE).toBe(4_000_000);
    const p = { name: 'x', containers: ['mp4'], video: [], audio: [], hls: false, fmp4: false };
    expect(lowDataProfile(p)).toEqual({ ...p, max_height: 720, max_bitrate: 4_000_000 });
    expect(lowDataProfile({ ...p, max_height: 480, max_bitrate: 2_000_000 })).toMatchObject({ max_height: 480, max_bitrate: 2_000_000 });
    expect(lowDataProfile({ ...p, max_height: 2160, max_bitrate: 80_000_000 })).toMatchObject({ max_height: 720, max_bitrate: 4_000_000 });
    expect(lowDataProfile('safari')).toBe('safari');
    expect(lowDataRawLimit(null)).toEqual({ max_height: 720, max_bitrate: 4_000_000 });
    expect(lowDataRawLimit({ max_pixel_rate: 1, max_height: 480 })).toEqual({ max_pixel_rate: 1, max_height: 480, max_bitrate: 4_000_000 });
  });
});

describe('heightRawLimit', () => {
  it('holds the engine\'s limit to the Quality pick, keeping a lower cap and the other fields', () => {
    expect(heightRawLimit(null, undefined)).toBeNull();
    expect(heightRawLimit({ max_pixel_rate: 1000 }, 0)).toEqual({ max_pixel_rate: 1000 });
    expect(heightRawLimit(null, 720)).toEqual({ max_height: 720 });
    expect(heightRawLimit({ max_pixel_rate: 1000, max_height: 1080 }, 720)).toEqual({ max_pixel_rate: 1000, max_height: 720 });
    expect(heightRawLimit({ max_height: 480 }, 720)).toEqual({ max_height: 480 });
  });
});
