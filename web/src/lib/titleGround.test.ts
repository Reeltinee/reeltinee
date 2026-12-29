import { expect, it } from 'vitest';
import { titleGround } from './titleGround';
import tokens from '../brand/reeltinee.json';

it('keeps dark artwork and ignores transparent pixels', () => {
  expect(titleGround(new Uint8ClampedArray([30, 50, 60, 255, 255, 255, 255, 0]), '#FFFFFF')).toBe('rgb(30 50 60)');
  expect(titleGround(new Uint8ClampedArray(4), '#FFFFFF')).toBeUndefined();
});

it('darkens even white until every palette has 7:1 contrast', () => {
  const linear = (n: number) => ((n / 255 + .055) / 1.055) ** 2.4;
  for (const { text } of Object.values(tokens.themes)) {
    const value = titleGround(new Uint8ClampedArray(4).fill(255), text)!;
    const bg = linear(Number(value.match(/\d+/)![0]));
    const fg = [.2126, .7152, .0722].reduce((sum, w, i) => sum + w * linear(parseInt(text.slice(i * 2 + 1, i * 2 + 3), 16)), 0);
    expect((fg + .05) / (bg + .05)).toBeGreaterThanOrEqual(7);
  }
});
