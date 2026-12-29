import { describe, expect, it } from 'vitest';
import { DEFAULT_HOME_ROWS, homeRowIds, homeRowLabel, homeRowOrder, moveHomeRow, readHomeRows } from './homeRows';

describe('home rows', () => {
  it('reads the default list when the server sends none', () => {
    expect(readHomeRows(undefined)).toEqual(DEFAULT_HOME_ROWS);
    expect(readHomeRows('x')).toEqual(DEFAULT_HOME_ROWS);
  });

  it('keeps rows it does not know, in place, and drops repeats and unreadable entries', () => {
    const got = readHomeRows([{ id: 'favorites', hidden: true }, { id: 'from_the_future', hidden: true }, { id: 'favorites' }, null, { id: 7 }, { id: '' }, { id: 'new_films' }]);
    expect(got).toEqual([
      { id: 'favorites', hidden: true },
      { id: 'from_the_future', hidden: true },
      { id: 'new_films', hidden: false },
    ]);
    expect(homeRowIds(got)).toEqual(['new_films']);
    expect(homeRowIds(readHomeRows([{ id: 'trending_movies' }, { id: 'new_films' }]))).toEqual(['trending_movies', 'new_films']);
  });

  it('lists the visible rows in order', () => {
    expect(homeRowIds([{ id: 'new_films', hidden: false }, { id: 'favorites', hidden: true }, { id: 'top_rated', hidden: false }])).toEqual(['new_films', 'top_rated']);
  });

  it('moves a row, and stops at the ends', () => {
    const ids = (r: { id: string }[]) => r.map((x) => x.id);
    expect(ids(moveHomeRow(DEFAULT_HOME_ROWS, 2, -1)).slice(0, 3)).toEqual(['ready_for_you', 'favorites', 'continue_watching']);
    const future = [{ id: 'a_future_row', hidden: false }, { id: 'ready_for_you', hidden: false }, { id: 'later_row', hidden: false }, { id: 'new_films', hidden: false }];
    expect(ids(moveHomeRow(future, 1, 1))).toEqual(['a_future_row', 'new_films', 'later_row', 'ready_for_you']);
    expect(moveHomeRow(future, 1, -1)).toEqual(future);
    expect(moveHomeRow(DEFAULT_HOME_ROWS, 0, -1)).toEqual(DEFAULT_HOME_ROWS);
    expect(moveHomeRow(DEFAULT_HOME_ROWS, DEFAULT_HOME_ROWS.length - 1, 1)).toEqual(DEFAULT_HOME_ROWS);
  });

  it("ends the default list with Today's pick, has Because you watched after the new rows, named for Settings", () => {
    expect(DEFAULT_HOME_ROWS.at(-1)).toEqual({ id: 'todays_pick', hidden: false });
    expect(DEFAULT_HOME_ROWS.slice(6, 9).map((r) => r.id)).toEqual(['new_films', 'new_episodes', 'because_you_watched']);
    expect(homeRowLabel('featured_lists')).toBe('Featured lists');
    expect(homeRowLabel('collections')).toBe('Collections');
    expect(homeRowLabel('todays_pick')).toBe("Today's pick");
    expect(homeRowLabel('because_you_watched')).toBe('Because you watched');
    expect(readHomeRows([{ id: 'because_you_watched', hidden: true }, { id: 'ready_for_you' }])).toEqual([
      { id: 'because_you_watched', hidden: true },
      { id: 'ready_for_you', hidden: false },
    ]);
  });

  it("shows Because you watched and Today's pick last when an older server never lists them, unless every listed row is hidden", () => {
    expect(homeRowOrder([{ id: 'ready_for_you', hidden: false }, { id: 'new_films', hidden: true }])).toEqual(['ready_for_you', 'because_you_watched', 'todays_pick']);
    expect(homeRowOrder([{ id: 'because_you_watched', hidden: true }, { id: 'ready_for_you', hidden: false }])).toEqual(['ready_for_you', 'todays_pick']);
    expect(homeRowOrder([{ id: 'because_you_watched', hidden: false }, { id: 'todays_pick', hidden: true }, { id: 'ready_for_you', hidden: false }])).toEqual(['because_you_watched', 'ready_for_you']);
    expect(homeRowOrder([{ id: 'ready_for_you', hidden: true }])).toEqual([]);
  });
});
