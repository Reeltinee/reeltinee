// The Reeltinee engine's host modules that need no engine: its caption
// timeline and its audio probe. The engine checkout the host is built from
// has no tests for Reeltinee's own files; the web app's vitest runs these:
//   cd web && npx vitest run --root ../webgpu/host --environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { probeHEAAC } from './AudioSupport';
import { CAPTION_HISTORY_MICROSECONDS, createCaptionTimeline } from './CaptionTimeline';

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
