import { act, cleanup, render, screen } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Trickplay } from '../api/types';
import { SeekPreview } from './SeekPreview';

afterEach(() => act(() => cleanup()));

const t: Trickplay = { width: 320, height: 180, tile_width: 4, tile_height: 3, count: 25, interval_ms: 10_000, sheets: 3 };

describe('SeekPreview', () => {
  it('crops the cell for the time out of its sheet and says the time', () => {
    const srcs: string[] = [];
    vi.stubGlobal(
      'Image',
      class {
        set src(v: string) {
          srcs.push(v);
        }
      },
    );
    // 170 s: thumbnail 17, the second sheet's cell at column 1, row 1; shown at 176/320 of its size.
    render(<SeekPreview ticketId="tk1" trickplay={t} ms={170_000} x={500} barWidth={1000} />);
    const thumb = screen.getByTestId('seek-thumb');
    expect(thumb.style.backgroundImage).toContain('/api/v1/playback/tk1/trickplay/1.jpg');
    expect(thumb.style.width).toBe('176px');
    expect(thumb.style.height).toBe('99px');
    expect(thumb.style.backgroundSize).toBe('704px 297px');
    expect(thumb.style.backgroundPosition).toBe('-176px -99px');
    expect(screen.getByTestId('seek-preview').textContent).toBe('2:50');
    expect(screen.getByTestId('seek-preview').getAttribute('aria-hidden')).toBe('true');
    // Only the sheets near the pointer are asked for.
    expect(srcs.sort()).toEqual([
      '/api/v1/playback/tk1/trickplay/0.jpg',
      '/api/v1/playback/tk1/trickplay/1.jpg',
      '/api/v1/playback/tk1/trickplay/2.jpg',
    ]);
    vi.unstubAllGlobals();
  });

  it('asks for the sheets at the start of the bar and no others', () => {
    const srcs: string[] = [];
    vi.stubGlobal(
      'Image',
      class {
        set src(v: string) {
          srcs.push(v);
        }
      },
    );
    const four: Trickplay = { ...t, count: 40, sheets: 4 };
    render(<SeekPreview ticketId="tk2" trickplay={four} ms={0} x={0} barWidth={1000} />);
    expect(srcs.sort()).toEqual(['/api/v1/playback/tk2/trickplay/0.jpg', '/api/v1/playback/tk2/trickplay/1.jpg']);
    expect(screen.getByTestId('seek-preview').style.left).toBe('0px');
    vi.unstubAllGlobals();
  });
});
