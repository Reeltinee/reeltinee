import { describe, expect, it, vi } from 'vitest';
import type { DeviceProfile } from '../api/types';
import { BUILTIN, buildProfile, MOBILE_RAW_PIXEL_RATE, mobileWebKit, rawDecodeLimit, type Probes } from './deviceProfile';

/** What a codecs parameter says, e.g. 'hvc1.2.4.L153.B0' of 'video/mp4; codecs="hvc1.2.4.L153.B0"'. */
const codecOf = (type: string) => /codecs="([^"]+)"/.exec(type)?.[1] ?? '';

/** A browser that plays HLS itself: its video element says "probably" to these codecs. */
function element(codecs: string[], over: Partial<Probes> = {}): Probes {
  return { canPlayType: (type) => (codecs.includes(codecOf(type)) ? 'probably' : ''), ...over };
}

/** A browser that plays HLS through Media Source: it takes these codecs. */
function mediaSource(codecs: string[], over: Partial<Probes> = {}): Probes {
  return { isTypeSupported: (type) => codecs.includes(codecOf(type)), ...over };
}

const H264 = 'avc1.640028';
const AAC = 'mp4a.40.2';
const HEVC = 'hvc1.1.6.L153.B0';
const HEVC10 = 'hvc1.2.4.L153.B0';
const IPHONE = [H264, AAC, HEVC, HEVC10, 'ac-3', 'ec-3', 'flac', 'mp4a.6B'];
const CHROME = [H264, AAC, 'vp09.00.51.08', 'vp09.02.51.10', 'av01.0.12M.08', 'av01.0.12M.10', 'mp3', 'opus', 'flac'];
const hdrScreen = (on: boolean) => ({ matchMedia: (q: string) => q === '(dynamic-range: high)' && on });

describe('buildProfile', () => {
  it("keeps Safari's built-in profile on a device that plays all of it on an HDR screen", async () => {
    const p = await buildProfile('safari', element(IPHONE, hdrScreen(true)));
    expect(p).toEqual({ ...BUILTIN.safari, name: 'safari (measured)' });
  });

  it('leaves HDR out on a screen that does not show it', async () => {
    const p = await buildProfile('safari', element(IPHONE, hdrScreen(false)));
    expect(p).toEqual({
      ...BUILTIN.safari,
      name: 'safari (measured)',
      video: [
        { codec: 'h264', max_level: 52 },
        { codec: 'hevc', max_level: 51, max_bit_depth: 10 },
      ],
    });
  });

  it('leaves out what Safari says no to: 10-bit HEVC with its HDR, HEVC, audio codecs', async () => {
    const no10 = await buildProfile('safari', element(IPHONE.filter((c) => c !== HEVC10), hdrScreen(true)));
    expect((no10 as DeviceProfile).video).toEqual([{ codec: 'h264', max_level: 52 }, { codec: 'hevc', max_level: 51, max_bit_depth: 8 }]);

    const old = await buildProfile('safari', element([H264, AAC, 'flac'], hdrScreen(true)));
    expect(old).toMatchObject({
      video: [{ codec: 'h264', max_level: 52 }],
      // ALAC isn't asked about, so it stays; the channel counts are the built-in's.
      audio: [
        { codec: 'aac', max_channels: 6 },
        { codec: 'alac', max_channels: 8 },
        { codec: 'flac', max_channels: 8 },
      ],
    });
  });

  it('adds AV1 to Safari on a plain yes, and nothing its HLS may not take', async () => {
    const p = await buildProfile('safari', element([...IPHONE, 'av01.0.12M.08', 'av01.0.12M.10', 'vp09.00.51.08', 'opus'], hdrScreen(true)));
    expect(p).toMatchObject({
      video: [...BUILTIN.safari.video, { codec: 'av1', max_bit_depth: 10 }],
      audio: BUILTIN.safari.audio,
    });
    // "maybe" keeps what the profile lists and adds nothing.
    const maybe: Probes = { canPlayType: (type) => ([H264, AAC].includes(codecOf(type)) ? 'probably' : 'maybe') };
    expect(await buildProfile('safari', maybe)).toEqual({ ...BUILTIN.safari, name: 'safari (measured)' });
  });

  it("keeps Chrome's built-in profile where Media Source takes all of it and no HEVC", async () => {
    const p = await buildProfile('chrome', mediaSource(CHROME, hdrScreen(true)));
    expect(p).toEqual({ ...BUILTIN.chrome, name: 'chrome (measured)' });
    expect(await buildProfile('edge', mediaSource(CHROME))).toEqual({ ...BUILTIN.chrome, name: 'edge (measured)' });
  });

  it('adds HEVC and Dolby audio to Chrome where Media Source takes them, with HDR only on an HDR screen', async () => {
    const codecs = [...CHROME, HEVC, HEVC10, 'ac-3', 'ec-3'];
    const hdr = await buildProfile('chrome', mediaSource(codecs, hdrScreen(true)));
    expect(hdr).toMatchObject({
      video: [...BUILTIN.chrome.video, { codec: 'hevc', max_level: 51, max_bit_depth: 10, hdr: ['hdr10', 'hlg'] }],
      audio: [...BUILTIN.chrome.audio, { codec: 'ac3', max_channels: 6 }, { codec: 'eac3', max_channels: 6 }],
    });
    const sdr = await buildProfile('chrome', mediaSource(codecs, hdrScreen(false)));
    expect((sdr as DeviceProfile).video).toEqual([...BUILTIN.chrome.video, { codec: 'hevc', max_level: 51, max_bit_depth: 10 }]);
    // No way to ask about the screen: no HDR.
    expect(await buildProfile('chrome', mediaSource(codecs))).toMatchObject({
      video: [...BUILTIN.chrome.video, { codec: 'hevc', max_level: 51, max_bit_depth: 10 }],
    });
    const eight = await buildProfile('chrome', mediaSource(codecs.filter((c) => c !== HEVC10), hdrScreen(true)));
    expect((eight as DeviceProfile).video).toEqual([...BUILTIN.chrome.video, { codec: 'hevc', max_level: 51 }]);
  });

  it('leaves out what Chrome says no to', async () => {
    const p = await buildProfile('chrome', mediaSource([H264, AAC, 'vp09.00.51.08', 'av01.0.12M.08', 'opus']));
    expect(p).toMatchObject({
      video: [
        { codec: 'h264', max_level: 52 },
        { codec: 'vp9', max_bit_depth: 8 },
        { codec: 'av1', max_bit_depth: 8 },
      ],
      audio: [
        { codec: 'aac', max_channels: 6 },
        { codec: 'opus', max_channels: 6 },
      ],
    });
  });

  it('lets Media Capabilities say no after a yes, per codec and per HDR kind', async () => {
    const decodingInfo = vi.fn(async (c: MediaDecodingConfiguration) => ({
      supported: !c.video!.contentType.includes('av01') && c.video!.transferFunction !== 'hlg',
    }));
    const p = await buildProfile('chrome', mediaSource([...CHROME, HEVC, HEVC10], { ...hdrScreen(true), decodingInfo }));
    expect(p).toMatchObject({
      video: [
        { codec: 'h264', max_level: 52 },
        { codec: 'vp9', max_bit_depth: 8 },
        { codec: 'hevc', max_level: 51, max_bit_depth: 10, hdr: ['hdr10'] },
      ],
    });
    expect(decodingInfo.mock.calls[0]![0]).toMatchObject({ type: 'media-source', video: { width: 1920, height: 1080 } });
    expect(decodingInfo.mock.calls.some(([c]) => c.video!.transferFunction === 'pq' && c.video!.hdrMetadataType === 'smpteSt2086')).toBe(true);

    // Safari is asked about files, and one that refuses the question is no answer.
    const throwing = vi.fn(async (c: MediaDecodingConfiguration) => {
      if (c.video!.transferFunction) throw new TypeError('unknown key');
      return { supported: true };
    });
    const s = await buildProfile('safari', element(IPHONE, { ...hdrScreen(true), decodingInfo: throwing }));
    expect(s).toEqual({ ...BUILTIN.safari, name: 'safari (measured)' });
    expect(throwing.mock.calls[0]![0]).toMatchObject({ type: 'file' });
  });

  it("keeps the default profile's limits for another browser", async () => {
    const p = await buildProfile('default', mediaSource([H264, AAC, 'opus', 'av01.0.12M.08']));
    expect(p).toEqual({
      ...BUILTIN.default,
      name: 'default (measured)',
      video: [{ codec: 'h264', max_level: 41 }, { codec: 'av1' }],
      audio: [
        { codec: 'aac', max_channels: 2 },
        { codec: 'opus', max_channels: 6 },
      ],
    });
  });

  it("answers with the built-in profile's name when there is nothing to ask or the answers can't be trusted", async () => {
    expect(await buildProfile('safari', {})).toBe('safari');
    expect(await buildProfile('chrome', {})).toBe('chrome');
    // Safari is asked through its video element, the others through Media Source.
    expect(await buildProfile('chrome', element(IPHONE))).toBe('chrome');
    expect(await buildProfile('safari', mediaSource(CHROME))).toBe('safari');
    // A page that plays nothing (a test page's canPlayType says '' to all).
    expect(await buildProfile('safari', element([]))).toBe('safari');
    expect(await buildProfile('default', mediaSource([H264]))).toBe('default');
    const throws: Probes = {
      isTypeSupported: () => {
        throw new Error('no');
      },
    };
    expect(await buildProfile('edge', throws)).toBe('edge');
  });
});

describe('the new player decode limit', () => {
  const IPHONE = 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.6.1 Mobile/15E148 Safari/604.1';
  const IPAD_DESKTOP = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.6 Safari/605.1.15';
  const CHROME_IOS = 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/140.0 Mobile/15E148 Safari/604.1';
  const CHROME_MAC = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0 Safari/537.36';

  it('knows mobile WebKit: any browser on an iPhone or iPad, and an iPad that says it is a Mac', () => {
    expect(mobileWebKit(IPHONE, 5)).toBe(true);
    expect(mobileWebKit(CHROME_IOS, 5)).toBe(true);
    expect(mobileWebKit(IPAD_DESKTOP, 5)).toBe(true);
    // A Mac has no touch screen.
    expect(mobileWebKit(IPAD_DESKTOP, 0)).toBe(false);
    expect(mobileWebKit(CHROME_MAC, 0)).toBe(false);
  });

  it('limits mobile WebKit to 1080p60 a second, which a 4K film at 24 fps is past', () => {
    expect(rawDecodeLimit(IPHONE, 5)).toEqual({ max_pixel_rate: MOBILE_RAW_PIXEL_RATE });
    expect(MOBILE_RAW_PIXEL_RATE).toBeLessThan(3840 * 2160 * 24);
    expect(MOBILE_RAW_PIXEL_RATE).toBeGreaterThanOrEqual(1920 * 1080 * 30);
    expect(rawDecodeLimit(CHROME_MAC, 0)).toBeNull();
  });

  it('leaves desktops unlimited, so a 4K HDR10 HEVC film plays in the engine there and not on an iPad', () => {
    const edgeWindows = 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0 Safari/537.36 Edg/142.0';
    const safariMac = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.1 Safari/605.1.15';
    expect(rawDecodeLimit(edgeWindows, 0)).toBeNull();
    expect(rawDecodeLimit(safariMac, 0)).toBeNull();
    // The same Safari with touch points is an iPad, where 4K is past the limit and plays in the browser's player.
    expect(rawDecodeLimit(safariMac, 5)!.max_pixel_rate).toBeLessThan(3840 * 2160 * 24);
  });
});
