import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/preact';
import { afterEach, describe, expect, it } from 'vitest';
import { ErrorBox, LiveTVTabs, PosterCard, tint } from './ui';

afterEach(() => act(() => cleanup()));

const source = { id: 'src', name: 'Home source', kind: 'fake' };

describe('PosterCard', () => {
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
      'Guide',
      'Recordings',
      'Sports',
    ]);
  });
});
