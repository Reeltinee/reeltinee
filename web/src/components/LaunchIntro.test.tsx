import { act, cleanup, fireEvent, render, screen } from '@testing-library/preact';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { R_BULBS, R_PATH } from '../brand/launchArt';
import { INTRO_MAX_MS, INTRO_MIN_MS, markIntroReady, resetIntro } from '../lib/intro';
import { LaunchIntro, OPEN_MS, showtimeLayout } from './LaunchIntro';

beforeEach(() => {
  vi.useFakeTimers();
  resetIntro();
});
afterEach(() => {
  act(() => cleanup());
  vi.useRealTimers();
  localStorage.clear();
});

const inside = (r: { x: number; y: number; w: number; h: number }, w: number, h: number) =>
  r.x >= 0 && r.y >= 0 && r.x + r.w <= w && r.y + r.h <= h;

describe('showtimeLayout', () => {
  it.each([
    [390, 844],
    [1440, 900],
    [1920, 1080],
    [3440, 1440],
  ])('keeps the logo above the screen and both on a %ix%i display', (w, h) => {
    const l = showtimeLayout(w, h);
    expect(inside(l.logo, w, h)).toBe(true);
    expect(inside(l.screen, w, h)).toBe(true);
    expect(l.logo.y + l.logo.h).toBeLessThanOrEqual(l.screen.y);
    expect(l.screen.y + l.screen.h).toBeLessThan(l.horizon);
    expect(Math.round(l.screen.w / l.screen.h * 9)).toBe(16);
    // Grown from its center by `open`, the screen covers the display.
    const cx = l.screen.x + l.screen.w / 2;
    const cy = l.screen.y + l.screen.h / 2;
    expect(cx - (l.screen.w / 2) * l.open).toBeLessThanOrEqual(0);
    expect(cx + (l.screen.w / 2) * l.open).toBeGreaterThanOrEqual(w);
    expect(cy - (l.screen.h / 2) * l.open).toBeLessThanOrEqual(0);
    expect(cy + (l.screen.h / 2) * l.open).toBeGreaterThanOrEqual(h);
  });

  it('puts the horizon at 80% in portrait and 78% wide, with the logo at most 440 and 820 wide', () => {
    const p = showtimeLayout(390, 844);
    expect(p.horizon).toBeCloseTo(844 * 0.8);
    expect(p.logo.w).toBeCloseTo(390 * 0.8);
    expect(showtimeLayout(1200, 2400).logo.w).toBe(440);
    const l = showtimeLayout(1920, 1080);
    expect(l.horizon).toBeCloseTo(1080 * 0.78);
    expect(showtimeLayout(3840, 2160).logo.w).toBe(820);
  });
});

describe('LaunchIntro', () => {
  it('draws one image named Reeltinee with a single marquee R', () => {
    render(<LaunchIntro onDone={() => {}} />);
    const intro = screen.getByRole('img', { name: 'Reeltinee' });
    expect([...intro.querySelectorAll('path')].filter((p) => p.getAttribute('d') === R_PATH && !p.classList.contains('st-r-glow'))).toHaveLength(1);
    expect(intro.querySelectorAll('.st-bulb')).toHaveLength(R_BULBS.length);
  });

  it('opens once the logo is lit and the page is ready, then ends', () => {
    const done = vi.fn();
    render(<LaunchIntro onDone={done} />);
    act(() => markIntroReady());
    expect(screen.getByTestId('launch-intro').className).toContain('showtime-on');
    act(() => void vi.advanceTimersByTime(INTRO_MIN_MS));
    expect(screen.getByTestId('launch-intro').className).toContain('showtime-open');
    act(() => void vi.advanceTimersByTime(OPEN_MS));
    expect(done).toHaveBeenCalledOnce();
  });

  it('holds while the page loads, and gives way after the longest wait', () => {
    const done = vi.fn();
    render(<LaunchIntro onDone={done} />);
    act(() => void vi.advanceTimersByTime(INTRO_MAX_MS - 1));
    expect(screen.getByTestId('launch-intro').className).toContain('showtime-on');
    act(() => void vi.advanceTimersByTime(1));
    expect(screen.getByTestId('launch-intro').className).toContain('showtime-open');
    act(() => void vi.advanceTimersByTime(OPEN_MS));
    expect(done).toHaveBeenCalledOnce();
  });

  it('skips on a click or a key, with a short fade', () => {
    const done = vi.fn();
    render(<LaunchIntro onDone={done} />);
    fireEvent.click(screen.getByTestId('launch-intro'));
    expect(screen.getByTestId('launch-intro').className).toContain('showtime-skip');
    act(() => void vi.advanceTimersByTime(250));
    expect(done).toHaveBeenCalledOnce();

    cleanup();
    const done2 = vi.fn();
    render(<LaunchIntro onDone={done2} />);
    fireEvent.keyDown(window, { key: 'Enter' });
    act(() => void vi.advanceTimersByTime(250));
    expect(done2).toHaveBeenCalledOnce();
  });

  it('draws the Sunset scene for a device on Sunset Matinee', () => {
    localStorage.setItem('reeltinee.theme', 'sunsetMatinee');
    render(<LaunchIntro onDone={() => {}} />);
    const face = [...screen.getByTestId('launch-intro').querySelectorAll('path')].find((p) => p.getAttribute('d') === R_PATH && !p.classList.contains('st-r-glow'));
    expect(face!.getAttribute('fill')).toBe('#C54E30');
  });
});
