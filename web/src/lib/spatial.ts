// Arrow-key focus for pages laid out as rows of cards (the Watch page, a
// title page). Tab order runs along each row to its end, which is no way
// to browse with a TV remote; here Left and Right move along a row and Up
// and Down to the nearest card of the row above or below.

export type Dir = 'left' | 'right' | 'up' | 'down';

export interface Box {
  left: number;
  top: number;
  right: number;
  bottom: number;
}

const DIRS: Record<string, Dir> = { ArrowLeft: 'left', ArrowRight: 'right', ArrowUp: 'up', ArrowDown: 'down' };

const cx = (b: Box) => (b.left + b.right) / 2;
const cy = (b: Box) => (b.top + b.bottom) / 2;

/**
 * The index of the box to move to from `from`, or -1. Sideways stays in
 * from's row (boxes it overlaps vertically), taking the nearest. Up and
 * down take the nearest row in that direction, then the box in it nearest
 * from's centre, so moving down and up again comes back to a card above.
 */
export function pick(from: Box, boxes: Box[], dir: Dir): number {
  let best = -1;
  let bestScore = Infinity;
  if (dir === 'left' || dir === 'right') {
    boxes.forEach((b, i) => {
      if (b.top >= from.bottom || b.bottom <= from.top) return;
      const d = dir === 'right' ? b.left - from.left : from.left - b.left;
      if (d <= 0 || d >= bestScore) return;
      best = i;
      bestScore = d;
    });
    return best;
  }
  const gap = (b: Box) => (dir === 'down' ? b.top - from.bottom : from.top - b.bottom);
  const beyond = (b: Box) => (dir === 'down' ? cy(b) > cy(from) : cy(b) < cy(from)) && gap(b) > -(from.bottom - from.top) / 2;
  let nearest = Infinity;
  for (const b of boxes) if (beyond(b)) nearest = Math.min(nearest, Math.max(0, gap(b)));
  if (nearest === Infinity) return -1;
  boxes.forEach((b, i) => {
    // A row is the boxes whose near edge is within a few pixels of the nearest one.
    if (!beyond(b) || Math.max(0, gap(b)) > nearest + 24) return;
    const d = Math.abs(cx(b) - cx(from));
    if (d < bestScore) {
      best = i;
      bestScore = d;
    }
  });
  return best;
}

/**
 * The [data-nav] elements in root that focus may move to from `at`: laid
 * out, and not inside an inert subtree. The Home hero keeps its hidden
 * carousel slides laid out (stacked under the current one) but inert, and
 * focus() on a button in one does nothing, so they must not be picked.
 */
export function candidates(root: ParentNode, at: Element): HTMLElement[] {
  return [...root.querySelectorAll<HTMLElement>('[data-nav]')].filter(
    (el) => el !== at && el.getClientRects().length > 0 && !el.closest('[inert]'),
  );
}

/**
 * A keydown handler for a container: an arrow key on one of its
 * [data-nav] elements moves focus to another. Keys in form fields are
 * left alone, as is a key with nowhere to go (the page scrolls instead).
 */
export function arrowNav(e: KeyboardEvent): void {
  const dir = DIRS[e.key];
  if (!dir || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
  const root = e.currentTarget as HTMLElement | null;
  const at = e.target as HTMLElement | null;
  if (!root || !at || !at.matches('[data-nav]')) return;
  const els = candidates(root, at);
  const i = pick(at.getBoundingClientRect(), els.map((el) => el.getBoundingClientRect()), dir);
  if (i < 0) return;
  e.preventDefault();
  const to = els[i]!;
  to.focus({ preventScroll: true });
  to.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
}
