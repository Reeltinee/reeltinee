// A person's order of the guide's channel categories and which they hid
// (guide_categories in GET /me/preferences, server 1.17.1 and later). The
// server applies it to GET /categories, so the guide only keeps the order it
// is given; ?all=true lists every category, with hidden, for the editor.
//
// With nothing saved the web app lists categories by name, as it always has,
// and the editor starts from that order, so the first change keeps it.

import type { Category, CategoryPref } from '../api/types';

/** A server's (or the cache's) guide_categories, or undefined for a server without them. */
export function readGuideCategories(v: unknown): CategoryPref[] | undefined {
  if (!Array.isArray(v)) return undefined;
  const seen = new Set<string>();
  const out: CategoryPref[] = [];
  for (const r of v as unknown[]) {
    const o = (r && typeof r === 'object' ? r : {}) as { id?: unknown; hidden?: unknown };
    if (typeof o.id !== 'string' || !o.id || seen.has(o.id)) continue;
    seen.add(o.id);
    out.push({ id: o.id, hidden: o.hidden === true });
  }
  return out;
}

/** The categories as the guide lists them: the server's order once the person chose one, by name otherwise. */
export function arrangeGuideCategories(cats: readonly Category[], saved: readonly CategoryPref[] | undefined, label: (c: Category) => string): Category[] {
  if (saved && saved.length > 0) return [...cats];
  return [...cats].sort((a, b) => label(a).localeCompare(label(b)));
}

/** A row of the editor: a category and whether the person hid it. */
export interface CategoryRow {
  cat: Category;
  hidden: boolean;
}

/** GET /categories?all=true's answer as the editor's rows, in the order the guide uses. */
export function editorRows(all: readonly Category[], saved: readonly CategoryPref[] | undefined, label: (c: Category) => string): CategoryRow[] {
  return arrangeGuideCategories(all, saved, label).map((cat) => ({ cat, hidden: cat.hidden === true }));
}

/** Rows i moved to place to (clamped), the rest in order. */
export function moveCategory(rows: readonly CategoryRow[], i: number, to: number): CategoryRow[] {
  const out = [...rows];
  if (i < 0 || i >= rows.length) return out;
  const j = Math.max(0, Math.min(rows.length - 1, to));
  const [row] = out.splice(i, 1);
  out.splice(j, 0, row!);
  return out;
}

/** The rows as the preference saves them. */
export function categoryPrefs(rows: readonly CategoryRow[]): CategoryPref[] {
  return rows.map((r) => ({ id: r.cat.id, hidden: r.hidden }));
}

/** The guide's category of the moment, or "" (all channels) once the list is in and doesn't have it: a hidden or gone one. */
export function shownCategory(category: string, cats: readonly Category[], loaded: boolean): string {
  if (!category || !loaded) return category;
  return cats.some((c) => c.id === category) ? category : '';
}

/** Set as the guide opens the editor, so coming back puts the focus on its link. */
export const EDIT_RETURN_KEY = 'reeltinee.editCategoriesReturn';
