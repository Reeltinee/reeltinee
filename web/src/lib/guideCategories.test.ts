import { describe, expect, it } from 'vitest';
import type { Category } from '../api/types';
import { arrangeGuideCategories, categoryPrefs, editorRows, moveCategory, readGuideCategories, shownCategory } from './guideCategories';

const source = { id: 'src', name: 'Tuner', kind: 'hdhr' };
const cat = (id: string, name: string, hidden?: boolean): Category => ({ id, kind: 'channel', name, items: 1, source, hidden });
const label = (c: Category) => c.name;

describe('guide categories', () => {
  it('reads the preference, or undefined from an older server', () => {
    expect(readGuideCategories(undefined)).toBeUndefined();
    expect(readGuideCategories('x')).toBeUndefined();
    expect(readGuideCategories([{ id: 'a', hidden: true }, { id: 'a' }, { id: '' }, 3, { id: 'b' }])).toEqual([
      { id: 'a', hidden: true },
      { id: 'b', hidden: false },
    ]);
  });

  it('sorts by name until the person chose an order', () => {
    const cats = [cat('z', 'Zoo'), cat('n', 'News')];
    expect(arrangeGuideCategories(cats, undefined, label).map((c) => c.id)).toEqual(['n', 'z']);
    expect(arrangeGuideCategories(cats, [], label).map((c) => c.id)).toEqual(['n', 'z']);
    expect(arrangeGuideCategories(cats, [{ id: 'z', hidden: false }], label).map((c) => c.id)).toEqual(['z', 'n']);
  });

  it('moves rows and saves them as the preference', () => {
    const rows = editorRows([cat('a', 'A'), cat('b', 'B', true), cat('c', 'C')], [{ id: 'a', hidden: false }], label);
    expect(categoryPrefs(moveCategory(rows, 2, 0))).toEqual([
      { id: 'c', hidden: false },
      { id: 'a', hidden: false },
      { id: 'b', hidden: true },
    ]);
    expect(moveCategory(rows, 0, -1).map((r) => r.cat.id)).toEqual(['a', 'b', 'c']);
    expect(moveCategory(rows, 0, 9).map((r) => r.cat.id)).toEqual(['b', 'c', 'a']);
  });

  it('falls back to all channels for a hidden or gone category once the list is in', () => {
    const cats = [cat('a', 'A')];
    expect(shownCategory('b', cats, false)).toBe('b');
    expect(shownCategory('b', cats, true)).toBe('');
    expect(shownCategory('a', cats, true)).toBe('a');
    expect(shownCategory('', cats, true)).toBe('');
  });
});
