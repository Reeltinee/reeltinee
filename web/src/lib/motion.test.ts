import { afterEach, expect, it, vi } from 'vitest';
import { fly, grow, measured, spring } from './motion';

afterEach(() => { vi.unstubAllGlobals(); vi.useRealTimers(); });
const box = { left: 20, top: 30, width: 130, height: 180 };

it('can reverse mid-flight and only finishes the latest request', () => {
  vi.useFakeTimers();
  const done = vi.fn();
  const s = spring(0, .45, () => {});
  s.to(1, done);
  vi.advanceTimersByTime(110);
  const at = s.value;
  expect(at).toBeGreaterThan(0);
  expect(at).toBeLessThan(1);
  s.to(0);
  expect(s.value).toBe(at);
  vi.runAllTimers();
  expect(done).not.toHaveBeenCalled();
  expect(s.value).toBe(0);
});

it('grows from the actual edges and clears the clip at rest', () => {
  const el = document.createElement('div');
  grow(el, box, .5);
  expect(el.style.clipPath).toContain('inset(15px');
  grow(el, box, 1);
  expect(el.style.clipPath).toBe('');
});

it('never paints an unmeasured card and always draws the reduced-motion destination', () => {
  const el = document.createElement('div');
  fly(el, box, measured(el), 0);
  expect(el.style.visibility).toBe('hidden');
  vi.stubGlobal('matchMedia', () => ({ matches: true }));
  const s = spring(1, .45, (p) => fly(el, box, { ...box, left: 120 }, p));
  s.to(1);
  expect(el.style.visibility).toBe('');
  expect(el.style.transform).toBe('');
  grow(el, box, .5);
  expect(el.style.clipPath).toBe('');
  expect(el.style.opacity).toBe('0.5');
});

it('scales a place name evenly as its bounding box changes shape', () => {
  const el = document.createElement('h1');
  fly(el, box, { ...box, width: 260, height: 60 }, .5, true);
  expect(el.style.transform).toMatch(/scale\(2(?:,\s*2)?\)/);
});
