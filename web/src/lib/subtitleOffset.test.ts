import { describe, expect, it } from 'vitest';
import { clampOffset, formatOffset, recalledOffset, rememberOffset, stepOffset } from './subtitleOffset';
import { shiftCue } from './vtt';

describe('shiftCue', () => {
  const cue = { start: 10.2, end: 12.5, text: 'Hi' };

  it('moves a cue later or earlier, in whole milliseconds', () => {
    expect(shiftCue(cue, 0.1)).toEqual({ start: 10.3, end: 12.6, text: 'Hi' });
    expect(shiftCue(cue, -1.5)).toEqual({ start: 8.7, end: 11, text: 'Hi' });
    expect(shiftCue(cue, 0)).toEqual(cue);
  });

  it('starts a cue that would begin before the video at 0 and drops one that is over', () => {
    expect(shiftCue(cue, -11)).toEqual({ start: 0, end: 1.5, text: 'Hi' });
    expect(shiftCue(cue, -12.5)).toBeNull();
    expect(shiftCue(cue, -20)).toBeNull();
  });

  it('keeps what else the cue carries', () => {
    const picture = { ...cue, picture: { x: 1 } };
    expect(shiftCue(picture, 1)?.picture).toEqual({ x: 1 });
  });
});

describe('subtitle offset steps', () => {
  it('goes in 0.1 s steps without drifting, within +-10 s', () => {
    let n = 0;
    for (let i = 0; i < 30; i++) n = stepOffset(n, 1);
    expect(n).toBe(3);
    expect(stepOffset(0.3, -1)).toBe(0.2);
    expect(stepOffset(10, 1)).toBe(10);
    expect(stepOffset(-10, -1)).toBe(-10);
    expect(clampOffset(99)).toBe(10);
    expect(clampOffset(-99)).toBe(-10);
    expect(clampOffset(0.04)).toBe(0);
    expect(Object.is(clampOffset(-0.04), 0)).toBe(true);
    expect(clampOffset(NaN)).toBe(0);
  });

  it('formats for people', () => {
    expect(formatOffset(0)).toBe('0.0 s');
    expect(formatOffset(1.5)).toBe('+1.5 s');
    expect(formatOffset(-0.3)).toBe('-0.3 s');
  });

  it('remembers the last setting for each item, and forgets a reset', () => {
    expect(recalledOffset('a')).toBe(0);
    rememberOffset('a', 1.2);
    rememberOffset('b', -3);
    expect(recalledOffset('a')).toBe(1.2);
    expect(recalledOffset('b')).toBe(-3);
    rememberOffset('a', 0);
    expect(recalledOffset('a')).toBe(0);
  });
});
