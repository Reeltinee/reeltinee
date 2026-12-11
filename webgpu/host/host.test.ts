// The Reeltinee engine's host modules that need no engine: its caption
// timeline and its audio probe. The engine checkout the host is built from
// has no tests for Reeltinee's own files; the web app's vitest runs these:
//   cd web && npx vitest run --root ../webgpu/host --environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { probeHEAAC } from './AudioSupport';
import { CAPTION_HISTORY_MICROSECONDS, createCaptionTimeline } from './CaptionTimeline';
import { createLiveWindow, LIVE_WINDOW_START_GUARD_SECONDS, parseLivePlaylist } from './LiveWindow';

const S = 1_000_000;

describe('webgpu host: caption timeline', () => {
  function timeline() {
    let now = 0;
    const shown: string[] = [];
    const t = createCaptionTimeline(() => now, (text) => shown.push(text), 60_000);
    const at = (seconds: number) => {
      now = seconds * S;
      t.tick();
      return shown.at(-1) ?? '';
    };
    return { t, at, shown };
  }

  it('lets old events go on a channel that never stops captioning, keeping the one that says what showed at the cutoff', () => {
    const { t, at } = timeline();
    // A caption change every second for ten minutes.
    t.add({ events: Array.from({ length: 600 }, (_, i) => ({ text: `c${i}`, timeMicroseconds: i * S })), fromMicroseconds: 0 });
    expect(at(600)).toBe('c599');
    const cutoff = 600 - CAPTION_HISTORY_MICROSECONDS / S;
    // Within the history: still there, the baseline at the cutoff included.
    expect(at(cutoff + 10.5)).toBe(`c${cutoff + 10}`);
    expect(at(cutoff + 0.5)).toBe(`c${cutoff}`);
    // Before it: gone (a seek back there reads them again).
    expect(at(100.5)).toBe('');
    t.stop();
  });

  it('keeps a caption shown for longer than the history, and replaces what a new scan covers', () => {
    const { t, at } = timeline();
    t.add({ events: [{ text: 'long', timeMicroseconds: 0 }], fromMicroseconds: 0 });
    expect(at(1000)).toBe('long');
    expect(at(1001)).toBe('long');
    t.add({ events: [{ text: 'new', timeMicroseconds: 900 * S }], fromMicroseconds: 900 * S });
    expect(at(1002)).toBe('new');
    t.stop();
  });

  it('shows nothing once cleared, as for a seek, until the new scan says what shows', () => {
    const { t, at } = timeline();
    t.add({ events: [{ text: 'old', timeMicroseconds: 0 }], fromMicroseconds: 0 });
    expect(at(5)).toBe('old');
    t.clear();
    expect(at(50)).toBe('');
    t.add({ events: [{ text: '', timeMicroseconds: 50 * S }], fromMicroseconds: 50 * S });
    expect(at(51)).toBe('');
    t.stop();
  });
});

describe('webgpu host: HE-AAC probe', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('gives up at its deadline when a capability query never answers', async () => {
    vi.stubGlobal('EncodedAudioChunk', class {});
    vi.stubGlobal('AudioDecoder', { isConfigSupported: () => new Promise(() => {}) });
    expect(await probeHEAAC(20)).toBe(false);
  });

  it('closes the decoder it opened when the decode never ends', async () => {
    const close = vi.fn();
    class StalledDecoder {
      state = 'configured';
      static isConfigSupported = async () => ({ supported: true });
      configure() {}
      decode() {}
      flush() {
        return new Promise(() => {});
      }
      close() {
        close();
        this.state = 'closed';
      }
    }
    vi.stubGlobal('EncodedAudioChunk', class {});
    vi.stubGlobal('AudioDecoder', StalledDecoder);
    expect(await probeHEAAC(20)).toBe(false);
    expect(close).toHaveBeenCalledTimes(1);
  });

  it('says yes when the decoder gives SBR and PS output', async () => {
    class Decoder {
      state = 'configured';
      static isConfigSupported = async () => ({ supported: true });
      constructor(private readonly init: { output: (d: unknown) => void }) {}
      configure() {}
      decode() {
        this.init.output({ sampleRate: 48_000, numberOfChannels: 2, numberOfFrames: 2048, close() {} });
      }
      async flush() {}
      close() {
        this.state = 'closed';
      }
    }
    vi.stubGlobal('EncodedAudioChunk', class {});
    vi.stubGlobal('AudioDecoder', Decoder);
    expect(await probeHEAAC(1000)).toBe(true);
  });
});

describe('webgpu host: live window', () => {
  // A raw playlist as the server's FFmpeg writes it: one-second segments, the last few listed.
  function playlist(sequence: number, count: number, duration = 1) {
    const lines = ['#EXTM3U', '#EXT-X-VERSION:3', '#EXT-X-TARGETDURATION:1', `#EXT-X-MEDIA-SEQUENCE:${sequence}`];
    for (let i = 0; i < count; i++) lines.push(`#EXTINF:${duration.toFixed(6)},`, `r1_raw${sequence + i}.ts`);
    return parseLivePlaylist(lines.join('\n') + '\n');
  }

  it('reads the sequence, durations and end of a playlist', () => {
    const p = playlist(40, 3);
    expect(p).toEqual({ sequence: 40, durations: [1, 1, 1], targetDuration: 1, ended: false });
    expect(parseLivePlaylist('#EXTM3U\n#EXTINF:2.5,\na.ts\n#EXT-X-ENDLIST\n').ended).toBe(true);
  });

  it('is nothing before the first read', () => {
    expect(createLiveWindow().get(0, 6)).toBeNull();
  });

  it('places the first read at the clock\'s origin and follows the playlist as it slides', () => {
    const w = createLiveWindow();
    w.read(playlist(100, 120), 0);
    expect(w.get(0, 6)).toEqual({ start: LIVE_WINDOW_START_GUARD_SECONDS, end: 114 });
    // Ten seconds on, ten newer segments and ten older ones gone: the window moves with the clock.
    w.read(playlist(110, 120), 10_000);
    expect(w.get(10_000, 6)).toEqual({ start: 10 + LIVE_WINDOW_START_GUARD_SECONDS, end: 124 });
  });

  it('moves the edge on between reads, for a few target durations', () => {
    const w = createLiveWindow();
    w.read(playlist(0, 120), 0);
    expect(w.get(2_000, 0)!.end).toBe(122);
    // A playlist that can't be read for a long while: the edge waits for it.
    expect(w.get(60_000, 0)!.end).toBe(126);
  });

  it('adds up segments of other lengths', () => {
    const w = createLiveWindow();
    w.read(playlist(0, 10, 2), 0);
    w.read(playlist(2, 10, 2), 4_000);
    // Segment 2 starts at 4 s; segment 11 ends at 24 s.
    expect(w.get(4_000, 0)).toEqual({ start: 4 + LIVE_WINDOW_START_GUARD_SECONDS, end: 24 });
  });

  it('says where each segment starts, and whether any segment of the first read is still listed', () => {
    const w = createLiveWindow();
    expect(w.firstReadListed()).toBe(false);
    w.read(playlist(100, 120), 0);
    expect(w.startOf(100)).toBe(0);
    expect(w.startOf(150)).toBe(50);
    expect(w.startOf(99)).toBeNull();
    // The window slides: segments of the first read are still listed until the server drops its newest, 219.
    w.read(playlist(219, 120), 119_000);
    expect(w.firstReadListed()).toBe(true);
    expect(w.startOf(300)).toBe(200);
    w.read(playlist(220, 120), 120_000);
    expect(w.firstReadListed()).toBe(false);
  });

  it('ignores a read it can\'t place (a gap longer than the playlist), keeping the last window', () => {
    const w = createLiveWindow();
    w.read(playlist(0, 10), 0);
    w.read(playlist(500, 10), 1_000);
    expect(w.get(1_000, 0)).toEqual({ start: 8, end: 11 });
  });
});
