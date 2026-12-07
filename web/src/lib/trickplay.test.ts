import { describe, expect, it } from 'vitest';
import type { Trickplay } from '../api/types';
import { previewLeft, sheetsNear, sheetURL, thumbIndex, thumbPlace } from './trickplay';

// 25 thumbnails of 320x180, one every 10 s, 4 across and 3 down: 12 to a sheet, 3 sheets.
const t: Trickplay = { width: 320, height: 180, tile_width: 4, tile_height: 3, count: 25, interval_ms: 10_000, sheets: 3 };

describe('thumbIndex', () => {
  it('takes the thumbnail at or before the time', () => {
    expect(thumbIndex(0, t)).toBe(0);
    expect(thumbIndex(9_999, t)).toBe(0);
    expect(thumbIndex(10_000, t)).toBe(1);
    expect(thumbIndex(125_000, t)).toBe(12);
  });
  it('stays on the first and last thumbnail', () => {
    expect(thumbIndex(-5_000, t)).toBe(0);
    expect(thumbIndex(10_000_000, t)).toBe(24);
    expect(thumbIndex(NaN, t)).toBe(0);
  });
  it('copes with a description that has no thumbnails', () => {
    expect(thumbIndex(5_000, { ...t, count: 0 })).toBe(0);
    expect(thumbIndex(5_000, { ...t, interval_ms: 0 })).toBe(0);
  });
});

describe('thumbPlace', () => {
  it('puts the first thumbnail at the sheet corner', () => {
    expect(thumbPlace(0, t)).toEqual({ index: 0, sheet: 0, x: 0, y: 0 });
  });
  it('walks across a row, then down', () => {
    expect(thumbPlace(30_000, t)).toEqual({ index: 3, sheet: 0, x: 960, y: 0 });
    expect(thumbPlace(40_000, t)).toEqual({ index: 4, sheet: 0, x: 0, y: 180 });
    expect(thumbPlace(110_000, t)).toEqual({ index: 11, sheet: 0, x: 960, y: 360 });
  });
  it('starts the next sheet over at its corner', () => {
    expect(thumbPlace(120_000, t)).toEqual({ index: 12, sheet: 1, x: 0, y: 0 });
    expect(thumbPlace(170_000, t)).toEqual({ index: 17, sheet: 1, x: 320, y: 180 });
  });
  it('finds the last thumbnail on the short last sheet', () => {
    expect(thumbPlace(9_999_999, t)).toEqual({ index: 24, sheet: 2, x: 0, y: 0 });
  });
});

describe('sheetsNear', () => {
  it('is the sheet and its neighbors that exist', () => {
    expect(sheetsNear(1, t).sort()).toEqual([0, 1, 2]);
    expect(sheetsNear(0, t).sort()).toEqual([0, 1]);
    expect(sheetsNear(2, t).sort()).toEqual([1, 2]);
  });
  it('puts the sheet itself first', () => {
    expect(sheetsNear(1, t)[0]).toBe(1);
  });
});

describe('previewLeft', () => {
  it('centers on the pointer', () => {
    expect(previewLeft(500, 1000, 200)).toBe(400);
  });
  it('stays inside the bar', () => {
    expect(previewLeft(10, 1000, 200)).toBe(0);
    expect(previewLeft(995, 1000, 200)).toBe(800);
    expect(previewLeft(50, 100, 200)).toBe(0);
  });
});

describe('sheetURL', () => {
  it('names the ticket and the sheet', () => {
    expect(sheetURL('abc', 2)).toBe('/api/v1/playback/abc/trickplay/2.jpg');
  });
});
