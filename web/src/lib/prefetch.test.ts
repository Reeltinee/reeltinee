import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Client } from '../api/client';
import { clearCache } from './hooks';
import { HOVER_MS, installTitlePrefetch, prefetchAllowed, prefetchTitle, resetPrefetch, titleRequests } from './prefetch';

function fakeClient(): Client {
  return { get: vi.fn((path: string) => Promise.resolve(path.startsWith('/items/') ? { ref: 'x', title: 'Ada', backdrop: '/api/v1/images/bd' } : { items: [] })) } as unknown as Client;
}

let client: Client;
beforeEach(() => {
  resetPrefetch();
  client = fakeClient();
  localStorage.removeItem('reeltinee.lowData');
});
afterEach(() => {
  clearCache(client);
  vi.useRealTimers();
  document.body.innerHTML = '';
});

describe('titleRequests', () => {
  it("names the GETs each title page makes first, and nothing for other pages", () => {
    expect(titleRequests('/movies/m%201')).toEqual({ details: '/items/m%201', more: [] });
    expect(titleRequests('/series/s1')).toEqual({ details: '/items/s1', more: ['/series/s1/seasons'] });
    expect(titleRequests('/collections/c1')).toEqual({ details: '/collections/c1', more: [] });
    expect(titleRequests('/movies')).toBeNull();
    expect(titleRequests('/play/m1')).toBeNull();
    expect(titleRequests('/movies/%E0%A4%A')).toBeNull();
  });
});

describe('prefetchTitle', () => {
  it('fetches a page once, and at most two a second', () => {
    expect(prefetchTitle('/series/s1', client, 1000)).toBe(true);
    expect(client.get).toHaveBeenCalledTimes(2);
    expect(prefetchTitle('/movies/m1', client, 1100)).toBe(true);
    expect(prefetchTitle('/movies/m2', client, 1200)).toBe(false);
    expect(prefetchTitle('/movies/m2', client, 2150)).toBe(true);
    expect(client.get).toHaveBeenCalledTimes(4);
  });

  it('holds back on a connection to spare', () => {
    expect(prefetchAllowed({ saveData: true })).toBe(false);
    expect(prefetchAllowed({ effectiveType: 'slow-2g' })).toBe(false);
    expect(prefetchAllowed({ effectiveType: '2g' })).toBe(false);
    expect(prefetchAllowed({ effectiveType: '4g' })).toBe(true);
    localStorage.setItem('reeltinee.lowData', 'on');
    expect(prefetchAllowed({ effectiveType: '4g' })).toBe(false);
  });
});

describe('installTitlePrefetch', () => {
  function link(href: string): HTMLAnchorElement {
    const a = document.createElement('a');
    a.href = href;
    a.innerHTML = '<span>Poster</span>';
    document.body.append(a);
    return a;
  }

  it('prefetches after the pointer rests on a title link, not when it moves on first', () => {
    vi.useFakeTimers();
    const stop = installTitlePrefetch(document, client);
    const a = link('/movies/m1');
    const b = link('/movies/m2');
    a.firstChild!.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
    vi.advanceTimersByTime(HOVER_MS - 20);
    a.dispatchEvent(new MouseEvent('mouseout', { bubbles: true, relatedTarget: b }));
    vi.advanceTimersByTime(100);
    expect(client.get).not.toHaveBeenCalled();
    b.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
    // Moving within the link keeps the timer.
    b.dispatchEvent(new MouseEvent('mouseout', { bubbles: true, relatedTarget: b.firstChild }));
    vi.advanceTimersByTime(HOVER_MS);
    expect(client.get).toHaveBeenCalledWith('/items/m2', { query: undefined });
    stop();
  });

  it('prefetches at once on keyboard focus, and ignores other links', () => {
    const stop = installTitlePrefetch(document, client);
    link('/movies').dispatchEvent(new FocusEvent('focusin', { bubbles: true }));
    expect(client.get).not.toHaveBeenCalled();
    link('/collections/c1').dispatchEvent(new FocusEvent('focusin', { bubbles: true }));
    expect(client.get).toHaveBeenCalledWith('/collections/c1', { query: undefined });
    stop();
  });
});
