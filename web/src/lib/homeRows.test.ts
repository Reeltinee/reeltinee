import { describe, expect, it } from 'vitest';
import { DEFAULT_HOME_ROWS, homeRowIds, moveHomeRow, readHomeRows } from './homeRows';

describe('home rows', () => {
  it('reads the default list when the server sends none', () => {
    expect(readHomeRows(undefined)).toEqual(DEFAULT_HOME_ROWS);
    expect(readHomeRows('x')).toEqual(DEFAULT_HOME_ROWS);
  });

  it('drops rows it does not know, repeats and unreadable entries', () => {
    const got = readHomeRows([{ id: 'favorites', hidden: true }, { id: 'from_the_future' }, { id: 'favorites' }, null, { id: 7 }, { id: 'new_films' }]);
    expect(got).toEqual([
      { id: 'favorites', hidden: true },
      { id: 'new_films', hidden: false },
    ]);
  });

  it('lists the visible rows in order', () => {
    expect(homeRowIds([{ id: 'new_films', hidden: false }, { id: 'favorites', hidden: true }, { id: 'top_rated', hidden: false }])).toEqual(['new_films', 'top_rated']);
  });

  it('moves a row, and stops at the ends', () => {
    const ids = (r: { id: string }[]) => r.map((x) => x.id);
    expect(ids(moveHomeRow(DEFAULT_HOME_ROWS, 1, -1)).slice(0, 2)).toEqual(['unfinished_series', 'continue_watching']);
    expect(moveHomeRow(DEFAULT_HOME_ROWS, 0, -1)).toEqual(DEFAULT_HOME_ROWS);
    expect(moveHomeRow(DEFAULT_HOME_ROWS, 6, 1)).toEqual(DEFAULT_HOME_ROWS);
  });
});
