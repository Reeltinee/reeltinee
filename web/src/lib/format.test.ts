import { describe, expect, it } from 'vitest';
import { ago, bytes, comingLabel, episodeCode, rating, ratingLabels, runtime, span, timeLeft, timeOfDay, when, youtubeID } from './format';

describe('format', () => {
  it('rounds live time up and omits zero minutes on whole hours', () => {
    const left = (ms: number) => timeLeft(new Date(ms).toISOString(), 0);
    expect(left(1)).toBe('1 min left');
    expect(left(3599999)).toBe('1 h left');
    expect(left(3600001)).toBe('1 h 1 min left');
    expect(span(60001, true)).toBe('2m');
  });

  it('comingLabel: the day a title comes out, if it is yet to', () => {
    const now = new Date(2026, 10, 18, 23, 30); // Nov 18, 2026, late evening
    expect(comingLabel({ released: '2026-12-12' }, now)).toBe('Dec 12');
    expect(comingLabel({ released: '2026-11-19', year: 2026 }, now)).toBe('Nov 19');
    expect(comingLabel({ released: '2027-01-03', year: 2027 }, now)).toBe('Jan 3, 2027');
    // Out today or before: nothing, whatever the year says.
    expect(comingLabel({ released: '2026-11-18' }, now)).toBe('');
    expect(comingLabel({ released: '1995-12-15', year: 2027 }, now)).toBe('');
    // No day: a year after this one.
    expect(comingLabel({ year: 2027 }, now)).toBe('2027');
    expect(comingLabel({ year: 2026 }, now)).toBe('');
    expect(comingLabel({}, now)).toBe('');
    expect(comingLabel({ released: 'soon', year: 2028 }, now)).toBe('2028');
  });

  it('ratingLabels', () => {
    expect(ratingLabels(undefined)).toEqual([]);
    expect(ratingLabels({ imdb: 7.8, rt_critic: 92, rt_audience: 85, tmdb: 7 }).map((l) => l.label)).toEqual([
      'IMDb 7.8',
      'RT 92%',
      'Audience 85%',
      'TMDb 7.0',
    ]);
    expect(ratingLabels({ rt_critic: 92 })[0]!.name).toBe('Rotten Tomatoes critics 92%');
  });

  it('youtubeID', () => {
    expect(youtubeID('https://www.youtube.com/watch?v=dQw4w9WgXcQ')).toBe('dQw4w9WgXcQ');
    expect(youtubeID('https://www.youtube.com/watch?v=bad')).toBe('');
    expect(youtubeID('https://youtube.com.evil.test/watch?v=dQw4w9WgXcQ')).toBe('');
    expect(youtubeID('http://www.youtube.com/watch?v=dQw4w9WgXcQ')).toBe('');
    expect(youtubeID('not a url')).toBe('');
    expect(youtubeID(undefined)).toBe('');
  });

  it('runtime', () => {
    expect(runtime(undefined)).toBe('');
    expect(runtime(47 * 60)).toBe('47m');
    expect(runtime(112 * 60)).toBe('1h 52m');
    expect(runtime(7200)).toBe('2h');
  });
  it('rating', () => {
    expect(rating(7.25)).toBe('7.3');
    expect(rating(8)).toBe('8');
    expect(rating(0)).toBe('');
  });
  it('span', () => {
    expect(span(6_300_000)).toBe('1h 45m');
    expect(span(724_000)).toBe('12m');
    expect(span(7_200_000)).toBe('2h');
    expect(span(45_000)).toBe('45s');
    expect(span(0)).toBe('0s');
    expect(span(724_000, true)).toBe('13m');
    expect(span(0, true)).toBe('1m');
    expect(span(8_640_000, true)).toBe('2h 24m');
  });
  it('episodeCode', () => {
    expect(episodeCode(1, 2)).toBe('S01E02');
    expect(episodeCode(undefined, 2)).toBe('');
  });
  it('writes times in the 12- or 24-hour clock asked for', () => {
    const t = new Date(2026, 10, 6, 19, 5).getTime();
    expect(timeOfDay(t, '24')).toMatch(/^19[:.]05$/);
    expect(timeOfDay(t, '12')).toMatch(/^7[:.]05\s?(PM|pm|p\.m\.)$/i);
    expect(timeOfDay(new Date(2026, 10, 6, 0, 30).getTime(), '24')).toMatch(/^0?0[:.]30$/);
    // The device's own way: one or the other.
    expect(timeOfDay(t, '')).toMatch(/^(19|7)[:.]05/);
    const iso = new Date(t).toISOString();
    expect(when(iso, '24')).toContain('19:05');
    expect(when(iso, '12')).toMatch(/7:05/);
    expect(when(undefined)).toBe('');
  });
  it('ago', () => {
    const now = 1_000_000_000;
    expect(ago(now - 20_000, now)).toBe('just now');
    expect(ago(now - 60_000, now)).toBe('1 minute ago');
    expect(ago(now - 3 * 3_600_000, now)).toBe('3 hours ago');
    expect(ago(now - 3 * 86_400_000, now)).toBe('3 days ago');
  });
  it('bytes', () => {
    expect(bytes(512)).toBe('512 bytes');
    expect(bytes(512 * 1024 * 1024)).toBe('512 MB');
    expect(bytes(1.5 * 1024 ** 3)).toBe('1.5 GB');
  });
});
