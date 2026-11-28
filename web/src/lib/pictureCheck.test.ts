import { describe, expect, it } from 'vitest';
import { classifyPixels, isZeroYuvGreen, judgePicture, PICTURE_CHECK_MIN_ADVANCE_S, PICTURE_CHECK_SAMPLES, type PictureSample } from './pictureCheck';

/** A 16x9 sample of one colour, or of colours from at(i). */
function pixels(at: (i: number) => [number, number, number, number]): Uint8ClampedArray {
  const px = new Uint8ClampedArray(16 * 9 * 4);
  for (let i = 0; i < 16 * 9; i++) px.set(at(i), i * 4);
  return px;
}
const solid = (r: number, g: number, b: number, a = 255) => pixels(() => [r, g, b, a]);

describe('the picture check', () => {
  it('tells a solid colour, a picture and a readback that read nothing', () => {
    expect(classifyPixels(solid(0, 135, 0))).toEqual({ kind: 'uniform', rgb: [0, 135, 0] });
    // Compression noise is still one colour.
    expect(classifyPixels(pixels((i) => [i % 2 ? 4 : 0, 130 + (i % 5), 2, 255]))).toMatchObject({ kind: 'uniform' });
    // A gradient or any detail is a picture.
    expect(classifyPixels(pixels((i) => [i, 255 - i, 40, 255]))).toEqual({ kind: 'picture' });
    // An empty readback (a WebGPU canvas copied after it was presented) is transparent: no verdict.
    expect(classifyPixels(solid(0, 0, 0, 0))).toEqual({ kind: 'unreadable' });
    expect(classifyPixels(pixels((i) => [0, 135, 0, i < 10 ? 0 : 255]))).toEqual({ kind: 'unreadable' });
    expect(classifyPixels(new Uint8ClampedArray(0))).toEqual({ kind: 'unreadable' });
  });

  it("knows zero YUV's green", () => {
    expect(isZeroYuvGreen([0, 135, 0])).toBe(true);
    expect(isZeroYuvGreen([0, 154, 0])).toBe(true);
    expect(isZeroYuvGreen([0, 0, 0])).toBe(false);
    expect(isZeroYuvGreen([120, 135, 120])).toBe(false);
  });

  const green: PictureSample = { kind: 'uniform', rgb: [0, 135, 0] };
  const black: PictureSample = { kind: 'uniform', rgb: [0, 0, 0] };
  const picture: PictureSample = { kind: 'picture' };
  const unreadable: PictureSample = { kind: 'unreadable' };
  const all = (s: PictureSample) => Array.from({ length: PICTURE_CHECK_SAMPLES }, () => s);

  it('fails a start whose picture stays solid green on every sample while its clock moves', () => {
    expect(judgePicture(all(green), 2.4)).toEqual({ verdict: 'failed', reason: 'the picture stayed solid green (an empty decode)' });
  });

  it('passes one that stays black or another solid colour: a broadcast can open on black or a slate', () => {
    expect(judgePicture(all(black), 2.4)).toEqual({ verdict: 'ok' });
    expect(judgePicture(all({ kind: 'uniform', rgb: [16, 16, 200] }), 2.4)).toEqual({ verdict: 'ok' });
  });

  it('waits for every sample, and passes as soon as one shows a picture', () => {
    expect(judgePicture([], 0)).toEqual({ verdict: 'pending' });
    expect(judgePicture(all(green).slice(1), 1.6)).toEqual({ verdict: 'pending' });
    expect(judgePicture([green, green, picture], 1.6)).toEqual({ verdict: 'ok' });
    // A fade from black: one sample with a picture is enough.
    expect(judgePicture([black, black, black, picture], 2.4)).toEqual({ verdict: 'ok' });
  });

  it("doesn't guess when it can't read the picture, or when the clock stood still", () => {
    expect(judgePicture([unreadable], 0)).toEqual({ verdict: 'ok' });
    expect(judgePicture([green, green, green, unreadable], 2.4)).toEqual({ verdict: 'ok' });
    // A solid picture that isn't moving is a stall, which the player's own watch handles.
    expect(judgePicture(all(green), PICTURE_CHECK_MIN_ADVANCE_S - 0.1)).toEqual({ verdict: 'ok' });
    expect(judgePicture(all(green), NaN)).toEqual({ verdict: 'ok' });
  });
});
