import { describe, expect, it } from 'vitest';
import { WATCH_AUTOPLAY_LIMIT, WATCH_COUNTDOWN_MS, WATCH_IDLE_MS, WatchIdle } from './watchIdle';

describe('WatchIdle', () => {
  it.each([true, false])('counts from the last input (live = %s)', (live) => {
    const timer = new WatchIdle(0);
    timer.input(WATCH_IDLE_MS - 1);
    const due = 2 * WATCH_IDLE_MS - 1;
    expect(timer.countdown(due - 1, live)).toBeNull();
    expect(timer.countdown(due, live)).toBe(60);
    expect(timer.countdown(due + WATCH_COUNTDOWN_MS - 1, live)).toBe(1);
    expect(timer.countdown(due + WATCH_COUNTDOWN_MS, live)).toBe(0);
  });

  it('counts consecutive automatic episodes and resets on input or acknowledgment', () => {
    const timer = new WatchIdle(0);
    timer.autoplay();
    timer.input(1);
    for (let i = 1; i < WATCH_AUTOPLAY_LIMIT; i++) timer.autoplay();
    expect(timer.countdown(2, false)).toBeNull();
    timer.autoplay();
    expect(timer.countdown(3, true)).toBeNull();
    expect(timer.countdown(3, false)).toBe(60);
    timer.keepWatching(4);
    expect(timer.countdown(4 + WATCH_COUNTDOWN_MS, false)).toBeNull();
  });
});
