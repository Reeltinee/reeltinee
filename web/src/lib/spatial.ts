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
 * from's center, so moving down and up again comes back to a card above.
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

// Uniform grids have one focusable card per cell, either directly or in
// a list item. Never measure the whole scrollback on a remote key repeat.
const grids = '.poster-grid,.channel-list';
function columns(grid: Element) {
  const tracks = getComputedStyle(grid).gridTemplateColumns;
  // The player stacks channels in a single flex column.
  return !tracks || tracks === 'none' ? 1 : tracks.split(' ').length;
}

function gridStep(at: Element, dir: Dir) {
  const grid = at.closest(grids);
  if (!grid || !at.matches('a.card')) return;
  const cell = at.parentElement === grid ? at : at.parentElement;
  if (!cell || cell.parentElement !== grid) return;
  let i = 0, hi = grid.childElementCount - 1;
  while (i < hi) {
    const mid = Math.floor((i + hi) / 2);
    if (grid.children[mid]!.compareDocumentPosition(cell) & Node.DOCUMENT_POSITION_FOLLOWING) i = mid + 1;
    else hi = mid;
  }
  const n = columns(grid);
  const col = i % n;
  const end = grid.childElementCount - 1;
  const next = dir === 'up' ? i - n
    : dir === 'down' ? (i - col + n <= end ? Math.min(i + n, end) : -1)
    : dir === 'right' ? (col + 1 < n ? i + 1 : -1)
    : col ? i - 1 : -1;
  const target = grid.children[next];
  return target instanceof HTMLAnchorElement ? target : target?.querySelector<HTMLElement>('a.card');
}

// Entering a grid from a fixed toolbar or dock can start halfway down
// the loaded pages. Find the adjacent rows by height, even for variable
// channel names. On exit gridStep already ruled out the entire source grid.
function nearby(root: ParentNode, at: Element, selector: string) {
  if (!root.querySelector(grids)) return [...root.querySelectorAll<HTMLElement>(selector)];
  const found: HTMLElement[] = [];
  const initial = at === document.body || at.id === 'main';
  const y = initial ? -Infinity : cy(at.getBoundingClientRect());
  function visit(el: Element) {
    if (el.matches('[inert]')) return;
    if (el instanceof HTMLElement && el.matches(selector)) found.push(el);
    if (!el.matches(grids)) {
      for (const child of el.children) visit(child);
      return;
    }
    if (el.contains(at)) return;
    const cells = el.children;
    const n = columns(el);
    let lo = 0, hi = Math.ceil(cells.length / n);
    while (!initial && lo < hi) {
      const mid = Math.floor((lo + hi) / 2);
      if (cy(cells[mid * n]!.getBoundingClientRect()) < y) lo = mid + 1;
      else hi = mid;
    }
    for (let i = Math.max(0, lo - 2) * n; i < Math.min(cells.length, (lo + 2) * n); i++) visit(cells[i]!);
  }
  for (const child of root.children) visit(child);
  return found;
}

/**
 * The [data-nav] elements in root that focus may move to from `at`: laid
 * out, and not inside an inert subtree: focus() on a button in one does
 * nothing, so they must not be picked.
 */
export function candidates(root: ParentNode, at: Element): HTMLElement[] {
  return nearby(root, at, '[data-nav]').filter(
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
  const neighbor = gridStep(at, dir);
  if (neighbor) return move(e, neighbor);
  const els = candidates(root, at);
  const i = pick(at.getBoundingClientRect(), els.map((el) => el.getBoundingClientRect()), dir);
  if (i < 0) return;
  move(e, els[i]!);
}

function move(e: KeyboardEvent, to: HTMLElement) {
  e.preventDefault();
  to.focus({ preventScroll: true });
  to.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
}

const controls = 'a[href],button,input,select,textarea,summary,[tabindex]';

export function remoteKeys(e: KeyboardEvent) {
  const dir = DIRS[e.key];
  const at = document.activeElement;
  if (!dir || e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey || !at) return;
  if (at.closest('.channel-trouble')) return;
  if (at.closest('.watch-player') && !at.closest('button,.watch-list,[role=dialog],[role=menu]')) return;
  if (at.matches('textarea,[contenteditable=true]')) return;
  if (at.matches('select,input[type=range]') && (dir === 'left' || dir === 'right')) return;
  // A select opens with Enter. Vertical arrows leave the field for the next row.
  const tile = at.matches('[data-tile]');
  if (at.matches('input:not([type=checkbox],[type=radio])') && (dir === 'left' || dir === 'right')) return;
  const root = at.closest('dialog,[role=dialog],[role=menu]') ?? document;
  const neighbor = gridStep(at, dir);
  if (neighbor) return move(e, neighbor);
  const els = nearby(root, at, controls).filter((el) =>
    el !== at && !(tile && el.closest('.live-places')) && el.tabIndex >= 0 && !el.matches(':disabled,.skip-link') && el.getClientRects().length &&
    !el.closest('[inert],[aria-hidden=true]') && getComputedStyle(el).visibility !== 'hidden');
  const initial = at === document.body || at.id === 'main';
  const next = initial ? els.find((el) => el.matches('[data-tile],.card,[data-first]')) ?? els[0]
    : els[pick(at.getBoundingClientRect(), els.map((el) => el.getBoundingClientRect()), dir)];
  if (next) move(e, next);
}
