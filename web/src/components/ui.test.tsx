import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { SkeletonShelf } from './Shelf';
import { Artwork, ErrorBox, LiveTVTabs, PosterCard, tint } from './ui';

afterEach(() => act(() => cleanup()));

const source = { id: 'src', name: 'Home source', kind: 'fake' };

describe('PosterCard', () => {
  it('names an illustrated poster once, outside the picture, including episode numbers', () => {
    const title = 'An episode with a very long title that cannot fit on two lines';
    render(<PosterCard item={{ ref: 'ep', kind: 'episode', title, season: 3, number: 7, image: '/art', source }} />);
    const link = screen.getByRole('link', { name: 'S3 E7 · ' + title });
    expect(link.querySelector('img')!.alt).toBe('');
    expect(link.querySelector('.card-picture')?.nextElementSibling?.textContent).toBe('S3 E7 · ' + title);
    expect(link.textContent).toBe('S3 E7 · ' + title);
  });

  it('shows the title on a tinted card when there is no artwork', () => {
    render(<PosterCard item={{ ref: 'src:m1', kind: 'movie', title: 'No Art', source }} />);
    const link = screen.getByRole('link', { name: 'No Art' });
    expect(link.querySelector('img')).toBeNull();
    expect(link.getAttribute('href')).toBe('/movies/src:m1');
  });

  it('falls back to the title when the artwork fails to load', () => {
    render(<PosterCard item={{ ref: 'src:s1', kind: 'series', title: 'Broken Art', image: '/api/v1/images/x', source }} />);
    const link = screen.getByRole('link', { name: 'Broken Art' });
    fireEvent.error(link.querySelector('img')!);
    expect(link.querySelector('img')).toBeNull();
    expect(screen.getByText('Broken Art').className).not.toContain('sr-only');
  });
});

describe('tint', () => {
  it('is the same for a title every time', () => {
    expect(tint('The Martian')).toBe(tint('The Martian'));
    expect(tint('The Martian')).toMatch(/^hsl\(\d+ 32% 26%\)$/);
  });
});

describe('ErrorBox', () => {
  it('offers Try again when the caller can ask again', () => {
    let asked = 0;
    render(<ErrorBox retry={() => asked++}>It failed.</ErrorBox>);
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(asked).toBe(1);
  });
  it('has no button without a retry, and nothing at all without an error', () => {
    const { container } = render(
      <>
        <ErrorBox>It failed.</ErrorBox>
        <ErrorBox retry={() => {}}>{''}</ErrorBox>
      </>,
    );
    expect(screen.queryByRole('button')).toBeNull();
    expect(container.querySelectorAll('[role=alert]').length).toBe(1);
  });
});

describe('LiveTVTabs', () => {
  it('shows Sports beside Guide and Recordings on every screen size, even without recordings', () => {
    const { unmount } = render(<LiveTVTabs at="sports" recordings={false} />);
    const nav = screen.getByRole('navigation', { name: 'Live TV' });
    expect(nav.className).not.toContain('hidden');
    const sports = within(nav).getByRole('link', { name: 'Sports' });
    expect(sports.getAttribute('href')).toBe('/sports');
    expect(sports.getAttribute('aria-current')).toBe('page');
    expect(sports.className).not.toContain('hidden');
    unmount();
    render(<LiveTVTabs at="guide" />);
    expect(within(screen.getByRole('navigation', { name: 'Live TV' })).getAllByRole('link').map((a) => a.textContent)).toEqual([
      'Channels',
      'Guide',
      'Sports',
      'Recordings',
    ]);
  });
});

describe('Artwork', () => {
  it('stays hidden over the tint until the image has decoded, then fades in at a size near the box', async () => {
    const { container } = render(
      <span>
        <Artwork src="/api/v1/images/june" title="June" sizes="auto, 300px" />
      </span>,
    );
    const img = container.querySelector('img')!;
    expect(img.style.opacity).toBe('0');
    expect(img.getAttribute('sizes')).toBe('auto, 300px');
    expect(img.getAttribute('srcset')).toContain('/api/v1/images/june?w=320 320w');
    expect(container.querySelector('span[style*="background-color"]')).not.toBeNull();
    await act(async () => {
      fireEvent.load(img);
      await Promise.resolve();
    });
    expect(img.style.opacity).toBe('');
    expect(img.classList.contains('art-fade')).toBe(true);
    expect(container.querySelector('span[style*="background-color"]')).toBeNull();
  });

  it('shows an image already in the cache at once, with no fade', () => {
    const complete = vi.spyOn(HTMLImageElement.prototype, 'complete', 'get').mockReturnValue(true);
    const width = vi.spyOn(HTMLImageElement.prototype, 'naturalWidth', 'get').mockReturnValue(320);
    try {
      const { container } = render(
        <span>
          <Artwork src="/api/v1/images/sam" title="Sam" />
        </span>,
      );
      const img = container.querySelector('img')!;
      expect(img.style.opacity).toBe('');
      expect(img.classList.contains('art-fade')).toBe(false);
    } finally {
      complete.mockRestore();
      width.mockRestore();
    }
  });
});

describe('SkeletonShelf', () => {
  it("holds a wide row's cards and their two lines, shown late", () => {
    const { container } = render(<SkeletonShelf id="continue_watching" title="Continue watching" wide />);
    const card = container.querySelector('li')!;
    expect(card.querySelector('.skeleton.aspect-video')).not.toBeNull();
    expect(card.querySelectorAll(':scope > span')).toHaveLength(3);
  });
});
