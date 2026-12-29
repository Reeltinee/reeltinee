import { describe, expect, it } from 'vitest';
import { IMAGE_WIDTHS, imageSizes, imageSrcSet, sizedImage } from './images';

describe('images', () => {
  it('asks the server for a width, keeping a query the path has', () => {
    expect(sizedImage('/api/v1/images/abc', 320)).toBe('/api/v1/images/abc?w=320');
    expect(sizedImage('/api/v1/images/abc?bd=1', 160)).toBe('/api/v1/images/abc?bd=1&w=160');
    expect(sizedImage('https://example.org/logo.png', 160)).toBe('https://example.org/logo.png');
  });

  it("lists every step and the image as it is, for the server's images only", () => {
    const set = imageSrcSet('/api/v1/images/abc')!.split(', ');
    expect(set).toHaveLength(IMAGE_WIDTHS.length + 1);
    expect(set[0]).toBe('/api/v1/images/abc?w=160 160w');
    expect(set.at(-1)).toBe('/api/v1/images/abc 1920w');
    expect(imageSrcSet('/brand/logo.svg')).toBeUndefined();
    expect(imageSrcSet(undefined)).toBeUndefined();
    expect(imageSizes('/brand/logo.svg', '100vw')).toEqual({});
    expect(imageSizes('/api/v1/images/abc', '100vw').sizes).toBe('100vw');
  });
});
