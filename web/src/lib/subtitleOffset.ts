// Subtitle timing in the player: seconds the subtitle shows later (positive)
// or earlier (negative) than its file says, from -10 to +10 in steps of 0.1.
// It is per playback and client-side: the server keeps nothing. The last
// setting for an item is remembered for this page's session only, so a
// restart of the same item (another version, a retry) keeps it.

export const OFFSET_LIMIT = 10;
export const OFFSET_STEP = 0.1;

/** n within the limits, in whole steps (0.1 s), so repeated presses don't drift. */
export function clampOffset(n: number): number {
  if (!Number.isFinite(n)) return 0;
  const steps = Math.round(n / OFFSET_STEP);
  const limit = Math.round(OFFSET_LIMIT / OFFSET_STEP);
  return Math.max(-limit, Math.min(limit, steps)) / 10 || 0;
}

/** The offset one step (+1 or -1) from cur. */
export function stepOffset(cur: number, dir: 1 | -1): number {
  return clampOffset(Math.round(cur / OFFSET_STEP) * OFFSET_STEP + dir * OFFSET_STEP);
}

/** "+1.5 s", "-0.3 s" or "0.0 s". */
export function formatOffset(n: number): string {
  const v = clampOffset(n);
  return (v > 0 ? '+' : v < 0 ? '-' : '') + Math.abs(v).toFixed(1) + ' s';
}

const remembered = new Map<string, number>();

/** The last subtitle timing set for the item in this session, 0 if none. */
export function recalledOffset(item: string): number {
  return remembered.get(item) ?? 0;
}

export function rememberOffset(item: string, n: number): void {
  const v = clampOffset(n);
  if (v === 0) remembered.delete(item);
  else remembered.set(item, v);
}
