import { describe, expect, it, vi } from 'vitest';
import { cueKey, cueText, parseVtt, parseVttFrom, pictureCue } from './vtt';

describe('parseVtt', () => {
  it('reads cues, skipping notes, styles and settings', () => {
    const text =
      '﻿WEBVTT\n\nNOTE made by FFmpeg\n\nSTYLE\n::cue { color: lime }\n\n' +
      '00:01.000 --> 00:02.500\nHello\n\n' +
      'id-2\n01:00:03.250 --> 01:00:04.000 align:start line:90%\n<i>Two</i>\nlines\n\n';
    expect(parseVtt(text)).toEqual([
      { start: 1, end: 2.5, text: 'Hello' },
      { start: 3603.25, end: 3604, text: '<i>Two</i>\nlines' },
    ]);
  });

  it('leaves a cue cut off at the end of a growing file for the next read', () => {
    expect(parseVtt('WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nDone\n\n00:00:03.000 --> 00:00:04.000\nHal')).toEqual([
      { start: 1, end: 2, text: 'Done' },
    ]);
    expect(parseVtt('WEBVTT\r\n\r\n00:00:01.000 --> 00:00:02.000\r\nCRLF\r\n\r\n')).toEqual([{ start: 1, end: 2, text: 'CRLF' }]);
  });

  it('reads nothing from what is not WebVTT', () => {
    expect(parseVtt('')).toEqual([]);
    expect(parseVtt('1\n00:00:01,000 --> 00:00:02,000\nSRT\n\n')).toEqual([]);
  });
});

describe('cueText', () => {
  it('drops tags and reads escapes', () => {
    expect(cueText('<v Ann><i>Hi</i> &lt;there&gt; &amp; <c.yellow>you</c></v>')).toBe('Hi <there> & you');
    expect(cueText('plain\nline')).toBe('plain\nline');
  });
});

describe('parseVttFrom', () => {
  it('reads a growing file a part at a time, each cue once', () => {
    const file = 'WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nOne\n\n00:00:03.000 --> 00:00:04.000\nTwo\n\n00:00:05.000 --> 00:00:06.000\nThree\n\n';
    const seen: string[] = [];
    let next = 0;
    // As it arrives, a few bytes at a time.
    for (let n = 1; n <= file.length; n += 7) {
      const r = parseVttFrom(file.slice(0, n), next);
      next = r.next;
      seen.push(...r.cues.map((c) => c.text));
    }
    const r = parseVttFrom(file, next);
    seen.push(...r.cues.map((c) => c.text));
    expect(seen).toEqual(['One', 'Two', 'Three']);
    expect(r.next).toBe(file.length);
    expect(parseVttFrom(file, file.length)).toEqual({ cues: [], next: file.length });
  });

  it('looks for the end of a block only in what is new, a blank line across the old end included', () => {
    // A megabyte of picture cue already read: the next read must not search it again.
    const big = 'WEBVTT\n\n00:00:01.000 --> 00:00:02.000\n' + 'x'.repeat(1 << 20) + '\n\n';
    const first = parseVttFrom(big);
    expect(first.next).toBe(big.length);
    const spy = vi.spyOn(String.prototype, 'indexOf');
    const last = vi.spyOn(String.prototype, 'lastIndexOf');
    try {
      const grown = big + '00:00:03.000 --> 00:00:04.000\r\nTwo\r\n\r\n';
      expect(parseVttFrom(grown, first.next).cues).toEqual([{ start: 3, end: 4, text: 'Two' }]);
      const starts = spy.mock.calls.filter((c) => c[0] === '\n\n' || c[0] === '\r\n\r\n').map((c) => c[1] as number);
      expect(starts.length).toBeGreaterThan(0);
      expect(Math.min(...starts)).toBeGreaterThanOrEqual(first.next - 3);
      expect(last).not.toHaveBeenCalled();
    } finally {
      spy.mockRestore();
      last.mockRestore();
    }
    // A blank line whose first newline was in the last read still ends the block.
    const part = 'WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nOne\n';
    expect(parseVttFrom(part, 0)).toEqual({ cues: [], next: 8 });
    expect(parseVttFrom(part + '\n', 8).cues).toEqual([{ start: 1, end: 2, text: 'One' }]);
  });

  it('reads CRLF, and nothing from what is not WebVTT', () => {
    expect(parseVttFrom('WEBVTT\r\n\r\n00:00:01.000 --> 00:00:02.000\r\nCRLF\r\n\r\n').cues).toEqual([{ start: 1, end: 2, text: 'CRLF' }]);
    expect(parseVttFrom('1\n00:00:01,000 --> 00:00:02,000\nSRT\n\n')).toEqual({ cues: [], next: 0 });
    expect(parseVttFrom('WEBVTT')).toEqual({ cues: [], next: 0 });
  });
});

describe('pictureCue', () => {
  const cue = { x: 1, y: 2, width: 3, height: 4, canvas_width: 720, canvas_height: 480, aspect: 16 / 9, src: 'data:image/png;base64,AA==' };

  it('reads a picture cue', () => {
    expect(pictureCue(JSON.stringify(cue))).toEqual(cue);
  });

  it('refuses anything else', () => {
    for (const bad of [
      'Hello',
      '"text"',
      'null',
      JSON.stringify({ ...cue, src: 'javascript:alert(1)' }),
      JSON.stringify({ ...cue, src: 'https://example.com/a.png' }),
      JSON.stringify({ ...cue, x: '1' }),
      JSON.stringify({ ...cue, canvas_width: 0 }),
      JSON.stringify({ ...cue, aspect: -1 }),
    ]) {
      expect(pictureCue(bad)).toBeNull();
    }
  });
});

describe('cueKey', () => {
  const png = (body: string) => 'data:image/png;base64,' + body;
  const pic = (src: string) => ({ x: 1, y: 2, width: 3, height: 4, canvas_width: 10, canvas_height: 10, aspect: 1.78, src });

  it('keys a text cue by its times and text', () => {
    expect(cueKey({ start: 1, end: 2, text: 'Hi' })).toBe('1|2|Hi');
  });

  it("keys a picture cue without its PNG, and tells two pictures apart", () => {
    const big = 'A'.repeat(200_000);
    const p = pic(png(big));
    const c = { start: 1, end: 2, text: JSON.stringify(p) };
    const k = cueKey(c, p);
    expect(k.length).toBeLessThan(100);
    expect(k).not.toContain(big.slice(0, 50));
    expect(cueKey(c, pic(png(big)))).toBe(k);
    expect(cueKey(c, pic(png(big.slice(1) + 'B')))).not.toBe(k);
    expect(cueKey({ ...c, end: 3 }, p)).not.toBe(k);
  });
});
