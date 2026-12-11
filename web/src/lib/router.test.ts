import { describe, expect, it } from 'vitest';
import { match, navigate, rememberScroll, safeNext, scrollAfter } from './router';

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

describe('scrollAfter', () => {
  it('scrolls for a new page or a pushed query, back to the place remembered after Back, and not for a replaced query', async () => {
    navigate('/library?show=movies');
    rememberScroll(700);
    navigate('/library?show=series');
    expect(scrollAfter('/library', 'show=movies', '/library', 'show=series')).toBe(0);
    const back = new Promise((r) => window.addEventListener('popstate', r, { once: true }));
    window.history.back();
    await back;
    expect(scrollAfter('/library', 'show=series', '/library', 'show=movies')).toBe(700);
    navigate('/library?show=movies&genre=Drama', { replace: true });
    expect(scrollAfter('/library', 'show=movies', '/library', 'show=movies&genre=Drama')).toBeNull();
    navigate('/movies', { replace: true });
    expect(scrollAfter('/library', 'show=movies&genre=Drama', '/movies', '')).toBe(0);
    expect(scrollAfter('/movies', '', '/movies', '')).toBeNull();
    navigate('/movies?genre=Drama#match');
    expect(scrollAfter('/movies', '', '/movies', 'genre=Drama')).toBeNull();
  });
});
