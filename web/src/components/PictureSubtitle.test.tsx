import { act, cleanup, render, screen } from '@testing-library/preact';
import { afterEach, describe, expect, it } from 'vitest';
import { PictureSubtitle } from './PictureSubtitle';

afterEach(() => act(() => cleanup()));

describe('PictureSubtitle', () => {
  it("fits the canvas to the video's display aspect and places the image on it", () => {
    // A 16:9 DVD: its 720x480 canvas is stretched over a picture 853.3 units wide.
    render(
      <PictureSubtitle
        cue={{ x: 60, y: 400, width: 600, height: 40, canvas_width: 720, canvas_height: 480, aspect: 16 / 9, src: 'data:image/png;base64,AA==' }}
        class="absolute inset-0"
      />,
    );
    const outer = screen.getByTestId('new-player-picture-subtitle');
    expect(outer.getAttribute('viewBox')).toBe(`0 0 ${480 * (16 / 9)} 480`);
    expect(outer.getAttribute('preserveAspectRatio')).toBe('xMidYMid meet');
    const inner = outer.querySelector('svg')!;
    expect(inner.getAttribute('viewBox')).toBe('0 0 720 480');
    expect(inner.getAttribute('preserveAspectRatio')).toBe('none');
    const img = inner.querySelector('image')!;
    expect([img.getAttribute('href'), img.getAttribute('x'), img.getAttribute('y'), img.getAttribute('width'), img.getAttribute('height')]).toEqual([
      'data:image/png;base64,AA==',
      '60',
      '400',
      '600',
      '40',
    ]);
  });
});
