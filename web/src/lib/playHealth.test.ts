import { describe, expect, it } from 'vitest';
import { PLAY_MIN_MS, PlayHealth } from './playHealth';

/** A health watcher on a clock the test moves. */
function watcher(decode: 'live' | 'file' = 'live') {
  let t = 0;
  const h = new PlayHealth(decode, () => t);
  let clock = 100;
  /** n half-second polls, the media clock moving by rate × 0.5 s each. */
  const run = (n: number, rate = 1, shouldMove = true) => {
    for (let i = 0; i < n; i++) {
      t += 500;
      clock += 0.5 * rate;
      h.tick(clock, shouldMove);
    }
  };
  h.tick(clock, true);
  return { h, run, jump: (s: number) => (clock += s) };
}

describe('PlayHealth', () => {
  it('counts a smooth play', () => {
    const { h, run } = watcher();
    run(40);
    expect(h.summary('stopped', { item: 'i', ticket: 't' })).toEqual({
      decode: 'live', played_s: 20, stalled_s: 0, stalls: 0, longest_stall_s: 0, loading: 0,
      clock_rate: 1, ended_by: 'stopped', item: 'i', ticket: 't',
    });
  });

  it('counts stalls of a second or more, not shorter ones', () => {
    const { h, run } = watcher('file');
    run(20);
    run(1, 0); // half a second: not a stall
    run(20);
    run(6, 0); // three seconds
    run(20);
    const s = h.summary('ended')!;
    expect(s.stalls).toBe(1);
    expect(s.stalled_s).toBe(3);
    expect(s.longest_stall_s).toBe(3);
    expect(s.played_s).toBe(33.5);
    // The half second that stood still is played time without media.
    expect(s.clock_rate).toBeCloseTo(0.984, 3);
  });

  it('sees a decode that falls behind', () => {
    const { h, run } = watcher('file');
    run(40, 0.8);
    expect(h.summary('fallback')!.clock_rate).toBe(0.8);
  });

  it('leaves out paused time and clock jumps', () => {
    const { h, run, jump } = watcher();
    run(20);
    run(20, 0, false); // paused
    jump(60); // a seek
    run(20);
    const s = h.summary('stopped')!;
    expect(s.played_s).toBe(19.5);
    expect(s.stalls).toBe(0);
  });

  it('counts a stall still going on when it ends', () => {
    const { h, run } = watcher();
    run(20);
    run(4, 0);
    h.loading();
    expect(h.summary('fallback')).toMatchObject({ stalls: 1, stalled_s: 2, loading: 1, ended_by: 'fallback' });
  });

  it('sends nothing for a short play, and only once', () => {
    const short = watcher();
    short.run(PLAY_MIN_MS / 500 - 2);
    expect(short.h.summary('stopped')).toBeNull();
    const { h, run } = watcher();
    run(20);
    expect(h.summary('stopped')).not.toBeNull();
    expect(h.summary('stopped')).toBeNull();
  });
});
