import type { Trickplay } from '../api/types';

// The seek bar's preview thumbnails (a ticket's trickplay): the server
// cuts the item into one small picture every interval_ms and lays them,
// in order, on sheets of tile_width by tile_height pictures. These work
// out which sheet and which cell a time is on, and where the preview
// goes; the picture itself is the sheet as a CSS background, moved so the
// cell shows.

export type ThumbPlace = {
  /** Which thumbnail, counting from 0. */
  index: number;
  /** The sheet that holds it, counting from 0. */
  sheet: number;
  /** Where its cell starts on the sheet, in thumbnail pixels. */
  x: number;
  y: number;
};

/** The thumbnail for item time ms: the one at or before it, kept to the first and last. */
export function thumbIndex(ms: number, t: Trickplay): number {
  if (!(t.interval_ms > 0) || !(t.count > 0)) return 0;
  const n = Math.floor((Number.isFinite(ms) ? ms : 0) / t.interval_ms);
  return Math.min(Math.max(n, 0), t.count - 1);
}

/** Where item time ms is: its sheet, and the cell's offset on it. */
export function thumbPlace(ms: number, t: Trickplay): ThumbPlace {
  const index = thumbIndex(ms, t);
  const per = t.tile_width * t.tile_height;
  const sheet = Math.floor(index / per);
  const cell = index % per;
  return { index, sheet, x: (cell % t.tile_width) * t.width, y: Math.floor(cell / t.tile_width) * t.height };
}

/** The sheets worth having ready for a pointer at sheet: it, and each side's neighbor, within the sheets there are. */
export function sheetsNear(sheet: number, t: Trickplay): number[] {
  return [sheet, sheet + 1, sheet - 1].filter((s) => s >= 0 && s < t.sheets);
}

/** The preview's left edge, in pixels, centered on the pointer's x but kept inside a bar barWidth wide. */
export function previewLeft(x: number, barWidth: number, previewWidth: number): number {
  const max = Math.max(0, barWidth - previewWidth);
  return Math.min(Math.max(x - previewWidth / 2, 0), max);
}

/** The server's URL for a sheet of a playback session. */
export function sheetURL(ticketId: string, sheet: number): string {
  return `/api/v1/playback/${encodeURIComponent(ticketId)}/trickplay/${sheet}.jpg`;
}
