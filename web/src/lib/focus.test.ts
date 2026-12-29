import { expect, it, vi } from 'vitest';
import { installFocus } from './focus';

it('measures once per scroll frame and keeps the focused button’s radius', () => {
  vi.useFakeTimers();
  const button = document.createElement('button');
  document.body.append(button);
  const rect = vi.spyOn(button, 'getBoundingClientRect').mockReturnValue(new DOMRect(20, 10, 90, 44));
  const style = vi.spyOn(window, 'getComputedStyle');
  try {
    installFocus();
    button.focus();
    expect(document.querySelector<HTMLElement>('.focus-line')?.hidden).toBe(false);
    rect.mockClear();
    style.mockClear();
    for (let i = 0; i < 30; i++) button.dispatchEvent(new Event('scroll'));
    expect(rect).not.toHaveBeenCalled();
    vi.advanceTimersByTime(17);
    expect(rect).toHaveBeenCalledOnce();
    expect(style).not.toHaveBeenCalled();
    const other = document.createElement('button');
    document.body.append(other);
    vi.spyOn(other, 'getBoundingClientRect').mockReturnValue(new DOMRect(100, 80, 170, 54));
    other.focus();
    const ring = document.querySelector<HTMLElement>('.focus-line')!;
    const start = ring.style.transform;
    expect(ring.style.width).toBe('170px');
    vi.advanceTimersByTime(64);
    expect(ring.style.transform).not.toBe(start);
    expect(ring.style.width).toBe('170px');
    expect(ring.style.height).toBe('54px');
    expect(ring.style.left).toBe('');
    expect(ring.style.top).toBe('');
    other.remove();
  } finally {
    button.remove();
    vi.restoreAllMocks();
    vi.useRealTimers();
  }
});
