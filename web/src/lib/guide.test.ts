import { beforeEach, describe, expect, it } from 'vitest';
import type { Programme } from '../api/types';
import {
  anchorOf,
  arrangeChannels,
  blockAt,
  canShift,
  catchupPlayHref,
  channelOrder,
  floorHalfHour,
  guidePlayHref,
  guideWindow,
  HALF_HOUR,
  halfHourMarks,
  HOUR,
  isAiring,
  isCatchup,
  layoutRow,
  MINUTE,
  nowLeft,
  REACH_MS,
  setChannelOrder,
  stepChannel,
  WINDOW_MS,
} from './guide';

const T0 = Date.parse('2026-11-06T09:00:00Z');
const at = (min: number) => new Date(T0 + min * MINUTE).toISOString();
const prog = (startMin: number, stopMin: number, title = 'P'): Programme => ({ start: at(startMin), stop: at(stopMin), title });
/** 1 px a minute. */
const PX = 1 / MINUTE;

describe('guide window', () => {
  it('starts half an hour before the current half hour and lasts 7 hours', () => {
    const now = T0 + 47 * MINUTE; // 09:47
    expect(floorHalfHour(now)).toBe(T0 + 30 * MINUTE);
    const w = guideWindow(now);
    expect(w.from).toBe(T0); // 09:00
    expect(w.to - w.from).toBe(WINDOW_MS);
    expect(guideWindow(now, 3 * HOUR).from).toBe(T0 + 3 * HOUR);
  });

  it('stays within the 7 days the server serves', () => {
    const now = T0;
    const far = guideWindow(now, 30 * 24 * HOUR);
    expect(far.to).toBeLessThanOrEqual(now + REACH_MS);
    const back = guideWindow(now, -30 * 24 * HOUR);
    expect(back.from).toBeGreaterThanOrEqual(now - REACH_MS);
    expect(canShift(now, 3 * HOUR)).toBe(true);
    expect(canShift(now, 7 * 24 * HOUR)).toBe(false);
    expect(canShift(now, -7 * 24 * HOUR)).toBe(false);
  });
});

describe('layoutRow', () => {
  it('places blocks by time', () => {
    const b = layoutRow([prog(0, 30), prog(30, 90)], T0, T0 + 7 * 60 * MINUTE, PX);
    expect(b.map((x) => [x.left, x.width])).toEqual([
      [0, 30],
      [30, 60],
    ]);
    expect(b[1]).toMatchObject({ index: 1, clippedStart: false, clippedEnd: false });
  });

  it('clips at the window edges and drops what is outside', () => {
    const from = T0;
    const to = T0 + 120 * MINUTE;
    const b = layoutRow([prog(-60, -30), prog(-20, 40), prog(40, 100), prog(100, 200), prog(120, 150)], from, to, PX);
    expect(b.map((x) => x.index)).toEqual([1, 2, 3]);
    expect(b[0]).toMatchObject({ left: 0, width: 40, clippedStart: true, clippedEnd: false });
    expect(b[2]).toMatchObject({ left: 100, width: 20, clippedStart: false, clippedEnd: true });
    // The block keeps the program's own times.
    expect(b[0]!.start).toBe(T0 - 20 * MINUTE);
  });

  it('skips bad times and cuts overlaps', () => {
    const b = layoutRow(
      [prog(0, 60), prog(30, 90), { start: 'nope', stop: at(10), title: 'x' }, prog(95, 95)],
      T0,
      T0 + 2 * HOUR,
      PX,
    );
    expect(b.map((x) => [x.index, x.left, x.width])).toEqual([
      [0, 0, 60],
      [1, 60, 30],
    ]);
  });

  it('scales by px per ms', () => {
    const b = layoutRow([prog(30, 60)], T0, T0 + HOUR, 6 / MINUTE);
    expect(b[0]).toMatchObject({ left: 180, width: 180 });
  });
});

describe('marks and now', () => {
  it('marks each half hour in the window', () => {
    const m = halfHourMarks(T0 + 10 * MINUTE, T0 + 100 * MINUTE, PX);
    expect(m).toEqual([
      { t: T0 + 30 * MINUTE, left: 20 },
      { t: T0 + 60 * MINUTE, left: 50 },
      { t: T0 + 90 * MINUTE, left: 80 },
    ]);
    expect(halfHourMarks(T0, T0 + WINDOW_MS, PX)).toHaveLength(WINDOW_MS / HALF_HOUR);
  });

  it('puts the now line in the window, or nowhere', () => {
    expect(nowLeft(T0 + 45 * MINUTE, T0, T0 + HOUR, PX)).toBe(45);
    expect(nowLeft(T0 - 1, T0, T0 + HOUR, PX)).toBeNull();
    expect(nowLeft(T0 + HOUR, T0, T0 + HOUR, PX)).toBeNull();
  });

  it('knows what is airing', () => {
    const b = { start: T0, stop: T0 + HOUR };
    expect(isAiring(b, T0)).toBe(true);
    expect(isAiring(b, T0 + HOUR)).toBe(false);
  });
});

describe('moving between rows', () => {
  const row = layoutRow([prog(0, 30), prog(30, 60), prog(90, 120)], T0, T0 + 3 * HOUR, PX);

  it('picks the block at the time, else the nearest, else the channel', () => {
    expect(blockAt(row, T0 + 40 * MINUTE)).toBe(1);
    expect(blockAt(row, T0 + 30 * MINUTE)).toBe(1);
    expect(blockAt(row, T0 + 85 * MINUTE)).toBe(2); // in the gap, nearer the third
    expect(blockAt(row, T0 + 62 * MINUTE)).toBe(1);
    expect(blockAt(row, T0 + 5 * HOUR)).toBe(2);
    expect(blockAt([], T0)).toBe(-1);
  });

  it("anchors on a block's start within the window", () => {
    const clipped = layoutRow([prog(-30, 30)], T0, T0 + HOUR, PX);
    expect(anchorOf(clipped[0]!, T0)).toBe(T0);
    expect(anchorOf(row[2]!, T0)).toBe(T0 + 90 * MINUTE);
  });
});

describe('channel order', () => {
  beforeEach(() => sessionStorage.clear());

  it('steps along the order, wrapping round', () => {
    const refs = ['a', 'b', 'c'];
    expect(stepChannel('b', 1, refs)).toBe('c');
    expect(stepChannel('b', -1, refs)).toBe('a');
    expect(stepChannel('c', 1, refs)).toBe('a');
    expect(stepChannel('a', -1, refs)).toBe('c');
    expect(stepChannel('x', 1, refs)).toBeNull();
    expect(stepChannel('a', 1, ['a'])).toBeNull();
  });

  it('keeps the order the guide set', () => {
    setChannelOrder(['s:1', 's:2']);
    expect(channelOrder()).toEqual(['s:1', 's:2']);
    expect(JSON.parse(sessionStorage.getItem('reeltinee:guide-order')!)).toEqual(['s:1', 's:2']);
    expect(stepChannel('s:1', 1)).toBe('s:2');
  });

  it('opens the player at the live edge, marked as from the guide', () => {
    expect(guidePlayHref('src:c 1')).toBe('/play/src%3Ac%201?start=0&from=guide');
  });
});

describe('catch-up', () => {
  it('plays only ended programmes the guide marks', () => {
    const now = T0 + 60 * MINUTE;
    const past = { ...prog(0, 30), catchup: true };
    expect(isCatchup(past, { stop: T0 + 30 * MINUTE }, now)).toBe(true);
    // Not marked: outside the archive, or a channel without one.
    expect(isCatchup(prog(0, 30), { stop: T0 + 30 * MINUTE }, now)).toBe(false);
    // Marked when the guide was read, but not ended yet (or still on).
    expect(isCatchup({ ...prog(30, 90), catchup: true }, { stop: T0 + 90 * MINUTE }, now)).toBe(false);
  });

  it('opens the player on the programme, from its start, not as from the guide', () => {
    expect(catchupPlayHref('src:c 1', prog(0, 30))).toBe(
      '/play/src%3Ac%201?start=0&catchup=2026-11-06T09%3A00%3A00.000Z&stop=2026-11-06T09%3A30%3A00.000Z',
    );
  });
});

describe('arranging channels', () => {
  const ch = (ref: string) => ({ channel: { ref } });
  const list = [ch('a'), ch('b'), ch('c'), ch('d')];
  const refs = (l: { channel: { ref: string } }[]) => l.map((c) => c.channel.ref).join('');

  it('leaves out hidden channels', () => {
    expect(arrangeChannels(list, [])).toBe(list);
    expect(refs(arrangeChannels(list, ['b', 'gone']))).toBe('acd');
  });
  it('puts favorites first, each group in its own order', () => {
    expect(refs(arrangeChannels(list, [], new Set(['d', 'b'])))).toBe('bdac');
    expect(refs(arrangeChannels(list, ['b'], new Set(['d', 'b'])))).toBe('dac');
    // Not wanted, or none of them here: as it came.
    expect(arrangeChannels(list, [], null)).toBe(list);
    expect(arrangeChannels(list, [], new Set(['zz']))).toBe(list);
  });
});
