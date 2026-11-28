import { describe, expect, it } from 'vitest';
import { cueText, parseVtt } from './vtt';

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
