import { describe, expect, it } from 'vitest';
import type { Programme } from '../api/types';
import { applyChange, expiresLabel, markOf, NO_CHANGES, recordableAt, upcoming } from './dvr';

const p = (over: Partial<Programme> = {}): Programme => ({
  start: '2026-11-17T20:00:00Z',
  stop: '2026-11-17T21:00:00Z',
  title: 'Evening News',
  ...over,
});

describe('markOf', () => {
  it("is the guide's mark until changed here", () => {
    expect(markOf(NO_CHANGES, 'ch', p())).toBeUndefined();
    expect(markOf(NO_CHANGES, 'ch', p({ recording: { id: 'r1', state: 'scheduled' } }))).toEqual({ id: 'r1', state: 'scheduled' });
  });

  it('follows a recording scheduled or canceled here, by channel and start', () => {
    let c = applyChange(NO_CHANGES, { kind: 'airing', channel: 'ch', start: '2026-11-17T20:00:00.000Z', mark: { id: 'r2', state: 'scheduled' } });
    expect(markOf(c, 'ch', p())).toEqual({ id: 'r2', state: 'scheduled' });
    expect(markOf(c, 'other', p())).toBeUndefined();
    c = applyChange(c, { kind: 'airing', channel: 'ch', start: p().start, mark: null });
    expect(markOf(c, 'ch', p({ recording: { id: 'r2', state: 'scheduled' } }))).toBeUndefined();
  });

  it('marks every airing of a series rule made here, and unmarks the scheduled ones when it stops', () => {
    let c = applyChange(NO_CHANGES, { kind: 'series', channel: 'ch', title: 'evening news', id: 's1' });
    expect(markOf(c, 'ch', p({ start: '2026-11-18T20:00:00Z' }))).toEqual({ state: 'series', series: 's1' });
    expect(markOf(c, 'ch', p({ title: 'Weather' }))).toBeUndefined();
    c = applyChange(c, { kind: 'series', channel: 'ch', title: 'Evening News', id: null });
    expect(markOf(c, 'ch', p({ recording: { state: 'series', series: 's1' } }))).toBeUndefined();
    expect(markOf(c, 'ch', p({ recording: { id: 'r1', state: 'scheduled', series: 's1' } }))).toBeUndefined();
    expect(markOf(c, 'ch', p({ recording: { id: 'r0', state: 'completed', series: 's1' } }))).toEqual({ id: 'r0', state: 'completed' });
  });
});

describe('words', () => {
  const now = Date.parse('2026-11-17T12:00:00Z');
  it('says how long until retention deletes a recording', () => {
    expect(expiresLabel(null, now)).toBe('');
    expect(expiresLabel('2026-11-17T12:30:00Z', now)).toBe('Deletes soon');
    expect(expiresLabel('2026-11-17T13:01:00Z', now)).toBe('Deletes in 1 hour');
    expect(expiresLabel('2026-11-17T17:00:00Z', now)).toBe('Deletes in 5 hours');
    expect(expiresLabel('2026-12-01T12:00:00Z', now)).toBe('Deletes in 14 days');
  });

  it('records only what has not ended', () => {
    expect(recordableAt(p(), Date.parse('2026-11-17T20:30:00Z'))).toBe(true);
    expect(recordableAt(p(), Date.parse('2026-11-17T21:00:00Z'))).toBe(false);
    expect(upcoming({ state: 'recording' })).toBe(true);
    expect(upcoming({ state: 'series' })).toBe(true);
    expect(upcoming({ state: 'completed' })).toBe(false);
    expect(upcoming(undefined)).toBe(false);
  });
});
