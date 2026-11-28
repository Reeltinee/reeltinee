import { describe, expect, it } from 'vitest';
import { match, safeNext } from './router';

describe('match', () => {
  it('matches literal segments and parameters', () => {
    expect(match('/movies/:ref', '/movies/abc_-1')).toEqual({ ref: 'abc_-1' });
    expect(match('/movies/:ref', '/movies')).toBeNull();
    expect(match('/movies/:ref', '/series/abc')).toBeNull();
    expect(match('/settings', '/settings/')).toEqual({});
  });
  it('rejects malformed escapes', () => {
    expect(match('/movies/:ref', '/movies/%E0%A4%A')).toBeNull();
  });
});

describe('safeNext', () => {
  it('keeps local paths only', () => {
    expect(safeNext('/movies?sort=added')).toBe('/movies?sort=added');
    expect(safeNext('//evil.example')).toBe('/');
    expect(safeNext('/\\evil.example')).toBe('/');
    expect(safeNext('https://evil.example')).toBe('/');
    expect(safeNext(null)).toBe('/');
  });
});
