// The device profile a play request sends: the server's built-in one for
// this browser, corrected by what the browser says it plays.
//
// The server chooses a version and decides what to convert from the
// profile, so a wrong one costs the viewer: a codec listed that the
// device doesn't play is a play that fails (the player then asks for
// another version or a conversion), one left out is only a conversion.
// The measuring leans that way: a codec the built-in profile lists stays
// unless the browser says no to it, and one it doesn't list is added
// only on a plain yes.
//
// What is asked depends on how HLS plays here (see player.ts): Safari
// plays it itself, so the video element answers (canPlayType); elsewhere
// hls.js feeds Media Source Extensions, so MediaSource answers
// (isTypeSupported). Media Capabilities, where the browser has it, may
// turn a yes into a no, never the other way round, except a "maybe".
//
// Not measured:
//   - H.264 and AAC, which every conversion is made of: they are asked
//     about only to tell whether the answers can be trusted at all. A
//     browser that says no to them gets the built-in profile by name, as
//     does one with nothing to ask.
//   - The picture height: the viewer's quality preference sets it.
//   - Dolby Vision: the server sends a copied HEVC stream as plain hvc1
//     with no Dolby Vision configuration, so a profile 5 stream would
//     show in the wrong colours on a device that was told it could have
//     it. It stays tone-mapped until the server can send it properly.

import type { AudioSupport, DeviceProfile, ProfileName, RawLimit, VideoSupport } from '../api/types';

/**
 * Whether this is WebKit on a phone or tablet: Safari, or any browser, on
 * an iPhone, iPod or iPad. An iPad asks for desktop pages by default and
 * says it is a Mac, but a Mac has no touch screen.
 */
export function mobileWebKit(ua = navigator.userAgent, touchPoints = navigator.maxTouchPoints ?? 0): boolean {
  if (/\b(iPhone|iPod|iPad)\b/.test(ua)) return true;
  return /\bMacintosh\b/.test(ua) && /AppleWebKit\//.test(ua) && !/(Chrome|Chromium|Edg|Firefox)\//.test(ua) && touchPoints > 1;
}

/**
 * The most pixels a second the new player's own decode keeps up with on
 * mobile WebKit: 1080p at 60 frames a second. Its custom decode of a
 * 4K HEVC Main 10 HDR file on an iPhone (about 199 million pixels a
 * second at 24 fps) fell behind the playback clock within seconds, every
 * time, while the phone plays the same picture converted.
 */
export const MOBILE_RAW_PIXEL_RATE = 1920 * 1080 * 60;

/**
 * What the new player's decoder keeps up with on this device, sent with a
 * raw play request: the server plays a film or episode past it the usual
 * way instead of from its file. Measured by device class, as the decode
 * speed itself can only be known by trying (and failing); null where
 * nothing limits it.
 */
export function rawDecodeLimit(ua?: string, touchPoints?: number): RawLimit | null {
  return mobileWebKit(ua, touchPoints) ? { max_pixel_rate: MOBILE_RAW_PIXEL_RATE } : null;
}

/** The server's built-in device profile for this browser. */
export function browserProfile(ua = navigator.userAgent): ProfileName {
  if (/Edg\//.test(ua)) return 'edge';
  if (/(Chrome|Chromium|CriOS)\//.test(ua)) return 'chrome';
  if (/Safari\//.test(ua) && /Version\//.test(ua)) return 'safari';
  return 'default';
}

/**
 * The server's built-in profiles (server/internal/playback/profile.go),
 * which must stay the same as these.
 */
export const BUILTIN: Record<Exclude<ProfileName, 'edge'>, DeviceProfile> = {
  chrome: {
    name: 'chrome',
    containers: ['mp4', 'webm'],
    video: [
      { codec: 'h264', max_level: 52 },
      { codec: 'vp9', max_bit_depth: 8 },
      { codec: 'av1', max_bit_depth: 10 },
    ],
    audio: [
      { codec: 'aac', max_channels: 6 },
      { codec: 'mp3', max_channels: 2 },
      { codec: 'opus', max_channels: 6 },
      { codec: 'flac', max_channels: 6 },
    ],
    hls: true,
    fmp4: true,
  },
  safari: {
    name: 'safari',
    containers: ['mp4', 'mov', 'hls'],
    video: [
      { codec: 'h264', max_level: 52 },
      { codec: 'hevc', max_level: 51, max_bit_depth: 10, hdr: ['hdr10', 'hlg'] },
    ],
    audio: [
      { codec: 'aac', max_channels: 6 },
      { codec: 'ac3', max_channels: 6 },
      { codec: 'eac3', max_channels: 8 },
      { codec: 'mp3', max_channels: 2 },
      { codec: 'alac', max_channels: 8 },
      { codec: 'flac', max_channels: 8 },
    ],
    hls: true,
    fmp4: true,
  },
  default: {
    name: 'default',
    containers: ['mp4'],
    video: [{ codec: 'h264', max_level: 41 }],
    audio: [{ codec: 'aac', max_channels: 2 }],
    hls: true,
    fmp4: true,
    max_height: 1080,
  },
};

/** What the browser has to ask; each is absent where the browser lacks it. */
export interface Probes {
  /** The video element's canPlayType. */
  canPlayType?: (type: string) => string;
  /** MediaSource.isTypeSupported (ManagedMediaSource's on an iPhone). */
  isTypeSupported?: (type: string) => boolean;
  /** navigator.mediaCapabilities.decodingInfo. */
  decodingInfo?: (config: MediaDecodingConfiguration) => Promise<{ supported: boolean }>;
  /** Whether a media query matches. */
  matchMedia?: (query: string) => boolean;
}

/** An answer: undefined when the browser can't say, or says "maybe". */
type Answer = boolean | undefined;

const H264 = 'avc1.640028';
const AAC = 'mp4a.40.2';

/** HEVC Main and Main 10 at level 5.1; AV1 (Main, level 5.0) and VP9 (profiles 0 and 2, level 5.1) are asked about at 8 and 10 bits likewise. */
const HEVC_8 = 'hvc1.1.6.L153.B0';
const HEVC_10 = 'hvc1.2.4.L153.B0';

interface VideoTest {
  /** The entry when the profile doesn't list the codec; max_bit_depth and hdr are measured. */
  entry: VideoSupport;
  bits8: string;
  bits10: string;
  /** Whether to add it where the browser plays HLS itself: canPlayType speaks of files, and Apple's HLS takes fewer codecs than its files. */
  nativeHls: boolean;
}

const VIDEO_TESTS: VideoTest[] = [
  { entry: { codec: 'hevc', max_level: 51 }, bits8: HEVC_8, bits10: HEVC_10, nativeHls: true },
  { entry: { codec: 'av1' }, bits8: 'av01.0.12M.08', bits10: 'av01.0.12M.10', nativeHls: true },
  { entry: { codec: 'vp9' }, bits8: 'vp09.00.51.08', bits10: 'vp09.02.51.10', nativeHls: false },
];

interface AudioTest {
  /** The entry when the profile doesn't list the codec. */
  entry: AudioSupport;
  /** Its names in an MP4 codecs parameter: any one will do. */
  types: string[];
}

const AUDIO_TESTS: AudioTest[] = [
  { entry: { codec: 'ac3', max_channels: 6 }, types: ['ac-3'] },
  { entry: { codec: 'eac3', max_channels: 6 }, types: ['ec-3'] },
  { entry: { codec: 'opus', max_channels: 6 }, types: ['opus'] },
  { entry: { codec: 'flac', max_channels: 6 }, types: ['flac'] },
  { entry: { codec: 'mp3', max_channels: 2 }, types: ['mp3', 'mp4a.6B', 'mp4a.69'] },
];

/** The picture Media Capabilities is asked about: 1080p at a film's rate. */
const ASKED = { width: 1920, height: 1080, bitrate: 10_000_000, framerate: 24 };

/**
 * The profile to send for the browser whose built-in profile is base:
 * that profile corrected by probes' answers and named "<base>
 * (measured)", or base itself when there is nothing to ask or the
 * answers can't be trusted.
 */
export async function buildProfile(base: ProfileName, probes: Probes): Promise<DeviceProfile | ProfileName> {
  try {
    const native = base === 'safari';
    const builtin = BUILTIN[base === 'edge' ? 'chrome' : base];
    const ask = native ? askElement(probes.canPlayType) : askSource(probes.isTypeSupported);
    if (!ask) return base;
    if (ask(`video/mp4; codecs="${H264}"`) !== true || ask(`audio/mp4; codecs="${AAC}"`) !== true) return base;

    /** Whether a video codec plays: Media Capabilities may say no after a yes, and settles a "maybe". */
    const video = async (codec: string, hdr?: 'pq' | 'hlg'): Promise<Answer> => {
      const contentType = `video/mp4; codecs="${codec}"`;
      const a = ask(contentType);
      if (a === false) return false;
      const d = await decodes(probes, { ...ASKED, contentType, ...hdrConfig(hdr) }, native);
      return d ?? a;
    };

    const p: DeviceProfile = {
      ...builtin,
      name: `${base} (measured)`,
      containers: [...builtin.containers],
      video: [],
      audio: [],
    };
    const hdrScreen = matches(probes, '(dynamic-range: high)');
    for (const listed of builtin.video) {
      const t = VIDEO_TESTS.find((x) => x.entry.codec === listed.codec);
      if (!t) {
        p.video.push({ ...listed });
        continue;
      }
      if ((await video(t.bits8)) === false) continue;
      const v: VideoSupport = { ...listed };
      delete v.hdr;
      const ten = (listed.max_bit_depth ?? 8) >= 10 ? await video(t.bits10) : false;
      if (ten === false) {
        if ((listed.max_bit_depth ?? 8) >= 10) v.max_bit_depth = 8;
      } else if (listed.hdr) {
        // HDR stays unless the screen or the decoder says no to it.
        const kinds: string[] = [];
        for (const kind of listed.hdr) {
          if (hdrScreen !== false && (await video(t.bits10, kind === 'hlg' ? 'hlg' : 'pq')) !== false) kinds.push(kind);
        }
        if (kinds.length) v.hdr = kinds;
      }
      p.video.push(v);
    }
    for (const t of VIDEO_TESTS) {
      if (builtin.video.some((x) => x.codec === t.entry.codec) || (native && !t.nativeHls)) continue;
      if ((await video(t.bits8)) !== true) continue;
      const v: VideoSupport = { ...t.entry };
      if ((await video(t.bits10)) === true) {
        v.max_bit_depth = 10;
        // HDR only for HEVC, on a screen that shows it.
        if (t.entry.codec === 'hevc' && hdrScreen === true) {
          const kinds: string[] = [];
          if ((await video(t.bits10, 'pq')) === true) kinds.push('hdr10');
          if ((await video(t.bits10, 'hlg')) === true) kinds.push('hlg');
          if (kinds.length) v.hdr = kinds;
        }
      }
      p.video.push(v);
    }

    const audio = (t: AudioTest): Answer => {
      const answers = t.types.map((x) => ask(`audio/mp4; codecs="${x}"`));
      if (answers.includes(true)) return true;
      return answers.every((x) => x === false) ? false : undefined;
    };
    for (const listed of builtin.audio) {
      const t = AUDIO_TESTS.find((x) => x.entry.codec === listed.codec);
      if (!t || audio(t) !== false) p.audio.push({ ...listed });
    }
    // Media Source says what hls.js can feed it; a file's codecs say
    // nothing of what Apple's HLS takes, so nothing is added there.
    for (const t of native ? [] : AUDIO_TESTS) {
      if (!builtin.audio.some((x) => x.codec === t.entry.codec) && audio(t) === true) p.audio.push({ ...t.entry });
    }
    return p;
  } catch {
    return base;
  }
}

/** canPlayType as an answer: "probably" is yes, "maybe" no answer. */
function askElement(canPlayType: Probes['canPlayType']): ((type: string) => Answer) | null {
  if (!canPlayType) return null;
  return (type) => {
    const a = canPlayType(type);
    return a === 'probably' ? true : a === '' ? false : undefined;
  };
}

function askSource(isTypeSupported: Probes['isTypeSupported']): ((type: string) => Answer) | null {
  if (!isTypeSupported) return null;
  return (type) => isTypeSupported(type) === true;
}

/** The HDR a decoder is asked about: HDR10 is PQ with static metadata, HLG has none. */
function hdrConfig(hdr?: 'pq' | 'hlg'): Partial<VideoConfiguration> {
  if (!hdr) return {};
  return { colorGamut: 'rec2020', transferFunction: hdr, ...(hdr === 'pq' ? { hdrMetadataType: 'smpteSt2086' as const } : {}) };
}

/** Media Capabilities' answer; none where the browser lacks it or refuses the question. */
async function decodes(probes: Probes, video: VideoConfiguration, file: boolean): Promise<Answer> {
  if (!probes.decodingInfo) return undefined;
  try {
    return (await probes.decodingInfo({ type: file ? 'file' : 'media-source', video })).supported === true;
  } catch {
    return undefined;
  }
}

function matches(probes: Probes, query: string): Answer {
  try {
    return probes.matchMedia?.(query);
  } catch {
    return undefined;
  }
}

/** How long Media Capabilities may take over one question before it counts as no answer. */
const DECODING_INFO_MS = 1000;

/** This browser's probes. */
export function browserProbes(): Probes {
  const probes: Probes = {};
  if (typeof document !== 'undefined') {
    const v = document.createElement('video');
    if (typeof v.canPlayType === 'function') probes.canPlayType = (type) => v.canPlayType(type);
  }
  const w = globalThis as { MediaSource?: typeof MediaSource; ManagedMediaSource?: typeof MediaSource };
  const ms = w.MediaSource ?? w.ManagedMediaSource;
  if (typeof ms?.isTypeSupported === 'function') probes.isTypeSupported = (type) => ms.isTypeSupported(type);
  const mc = typeof navigator !== 'undefined' ? navigator.mediaCapabilities : undefined;
  if (typeof mc?.decodingInfo === 'function') {
    probes.decodingInfo = (config) =>
      new Promise((resolve, reject) => {
        const timer = setTimeout(() => reject(new Error('no answer')), DECODING_INFO_MS);
        mc.decodingInfo(config)
          .then(resolve, reject)
          .finally(() => clearTimeout(timer));
      });
  }
  if (typeof matchMedia === 'function') probes.matchMedia = (query) => matchMedia(query).matches;
  return probes;
}

let measured: Promise<DeviceProfile | ProfileName> | null = null;

/** This device's profile, measured once for the page's life; the built-in profile's name where it can't be. */
export function measureProfile(): Promise<DeviceProfile | ProfileName> {
  measured ??= (async () => {
    const base = browserProfile();
    try {
      return await buildProfile(base, browserProbes());
    } catch {
      return base;
    }
  })();
  return measured;
}
