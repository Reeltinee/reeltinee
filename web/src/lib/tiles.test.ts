import { expect, it } from 'vitest';
import { tileRows } from './tiles';

const all = { recordings: false, live: true, movies: true, shows: true, resume: true, suggestions: true };
it('redistributes both rows when a source or a shelf is missing', () => {
  const bottom = ['movies', 'shows', 'saved', 'search'];
  expect(tileRows(all)).toEqual([['live', 'continue', 'suggestions'], bottom]);
  expect(tileRows({ ...all, live: false })).toEqual([['continue', 'suggestions'], bottom]);
  expect(tileRows({ ...all, movies: false, shows: false })).toEqual([['live', 'continue'], ['saved', 'search']]);
  expect(tileRows({ ...all, resume: false })).toEqual([['live', 'suggestions'], bottom]);
  expect(tileRows({ ...all, suggestions: false, shows: false })).toEqual([['live', 'continue'], ['movies', 'saved', 'search']]);
  expect(tileRows({ ...all, live: false, movies: false, shows: false })).toEqual([['continue'], ['saved', 'search']]);
  expect(tileRows({ ...all, live: false, movies: false, shows: false, resume: false })).toEqual([['search']]);
});
