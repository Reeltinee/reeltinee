import { afterEach, describe, expect, it, vi } from 'vitest';
import { introWanted, markIntroReady, noteIntroShown, resetIntro, whenIntroReady } from './intro';

afterEach(() => {
  sessionStorage.clear();
  resetIntro();
});

describe('the launch intro', () => {
  it('plays once a session, not on sign-in or straight into a player', () => {
    expect(introWanted('/')).toBe(true);
    expect(introWanted('/channels')).toBe(true);
    expect(introWanted('/login')).toBe(false);
    expect(introWanted('/play/src%3Ac1')).toBe(false);
    noteIntroShown();
    expect(introWanted('/')).toBe(false);
  });

  it('plays when storage is unreadable, and noting it then is harmless', () => {
    const broken = {
      getItem: () => {
        throw new Error('denied');
      },
      setItem: () => {
        throw new Error('denied');
      },
    };
    expect(introWanted('/', broken)).toBe(true);
    expect(() => noteIntroShown(broken)).not.toThrow();
    expect(introWanted('/', null)).toBe(true);
  });

  it('tells waiters once when the page is ready, and later ones at once', () => {
    const a = vi.fn();
    const b = vi.fn();
    const stop = whenIntroReady(b);
    whenIntroReady(a);
    stop();
    markIntroReady();
    markIntroReady();
    expect(a).toHaveBeenCalledTimes(1);
    expect(b).not.toHaveBeenCalled();
    const c = vi.fn();
    whenIntroReady(c);
    expect(c).toHaveBeenCalledTimes(1);
  });
});
