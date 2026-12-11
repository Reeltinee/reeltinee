import { afterEach, describe, expect, it, vi } from 'vitest';
import { DEFAULT_SUBTITLE_STYLE, parseSubtitleStyle, setSubtitleStyle, subtitleAttrs, subtitleStyle } from './subtitleStyle';

afterEach(() => {
  vi.restoreAllMocks();
  localStorage.clear();
});

describe('subtitle style', () => {
  it('is Medium on a translucent box when never set', () => {
    expect(subtitleStyle()).toEqual({ size: 'medium', background: 'translucent' });
    expect(DEFAULT_SUBTITLE_STYLE).toEqual({ size: 'medium', background: 'translucent' });
  });

  it('reads what was kept, and takes the default for a part it cannot read', () => {
    expect(parseSubtitleStyle('{"size":"large","background":"shadow"}')).toEqual({ size: 'large', background: 'shadow' });
    expect(parseSubtitleStyle('{"size":"huge","background":"solid"}')).toEqual({ size: 'medium', background: 'solid' });
    expect(parseSubtitleStyle('{"size":"small"}')).toEqual({ size: 'small', background: 'translucent' });
    for (const raw of ['not json', 'null', '"large"', '42', '[]', '', null]) expect(parseSubtitleStyle(raw)).toEqual(DEFAULT_SUBTITLE_STYLE);
  });

  it('keeps a change in this browser, and forgets the default', () => {
    setSubtitleStyle({ size: 'xlarge', background: 'solid' });
    expect(localStorage.getItem('reeltinee.subtitleStyle')).toBe('{"size":"xlarge","background":"solid"}');
    expect(subtitleStyle()).toEqual({ size: 'xlarge', background: 'solid' });
    setSubtitleStyle(DEFAULT_SUBTITLE_STYLE);
    expect(localStorage.getItem('reeltinee.subtitleStyle')).toBeNull();
  });

  it("goes on with the default when storage can't be read or written", () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('denied');
    });
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('denied');
    });
    expect(subtitleStyle()).toEqual(DEFAULT_SUBTITLE_STYLE);
    expect(() => setSubtitleStyle({ size: 'small', background: 'shadow' })).not.toThrow();
  });

  it('gives the attributes the stylesheet reads', () => {
    expect(subtitleAttrs({ size: 'large', background: 'shadow' })).toEqual({ 'data-sub-size': 'large', 'data-sub-bg': 'shadow' });
  });
});
