// Movies and Shows (/movies, /series): which query is a kind's landing,
// shared by the page (pages/Library.tsx) and the shell, which draws the
// landing full bleed and the grid inside its margins.

/** The query keys that make /movies or /series a grid (or the favorites) rather than the landing. */
const GRID_KEYS = ['genre', 'decade', 'unwatched', 'sort', 'category', 'favorites'];

/** Whether /movies or /series with this query is the kind's landing: no filter, no favorites. */
export function isLanding(query: URLSearchParams): boolean {
  return !GRID_KEYS.some((k) => query.get(k));
}
