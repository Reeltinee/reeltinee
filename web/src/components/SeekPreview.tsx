import { useEffect } from 'preact/hooks';
import type { Trickplay } from '../api/types';
import { clock } from '../lib/format';
import { previewLeft, sheetsNear, sheetURL, thumbPlace } from '../lib/trickplay';

/** The preview's thumbnail is shown no wider than this, in CSS pixels. */
const MAX_WIDTH = 176;

/** Sheets asked for already: the browser keeps them, so each is asked for once. */
const asked = new Set<string>();

/**
 * The picture and time above the seek bar where the pointer is (or a key
 * moved the slider to): the sheet that holds the thumbnail for ms, as a
 * CSS background moved to its cell. Only the sheet there and the ones
 * either side of it are fetched, as the pointer comes near. It is hidden
 * from assistive technology: the slider's own value text says the time.
 *
 * x is the pointer's place across the bar, in pixels; the preview keeps
 * inside a bar barWidth wide.
 */
export function SeekPreview(p: { ticketId: string; trickplay: Trickplay; ms: number; x: number; barWidth: number }) {
  const { trickplay: t } = p;
  const place = thumbPlace(p.ms, t);
  const scale = Math.min(1, MAX_WIDTH / t.width);
  const w = Math.round(t.width * scale);
  const h = Math.round(t.height * scale);
  useEffect(() => {
    for (const s of sheetsNear(place.sheet, t)) {
      const url = sheetURL(p.ticketId, s);
      if (asked.has(url)) continue;
      asked.add(url);
      new Image().src = url;
    }
  }, [p.ticketId, t, place.sheet]);
  return (
    <div
      data-testid="seek-preview"
      aria-hidden="true"
      class="pointer-events-none absolute bottom-full mb-2 flex flex-col items-center gap-1"
      style={`left:${previewLeft(p.x, p.barWidth, w)}px;width:${w}px`}
    >
      <div
        data-testid="seek-thumb"
        class="rounded-md bg-black/80 shadow-lg ring-1 ring-white/20"
        style={
          `width:${w}px;height:${h}px;background-image:url(${sheetURL(p.ticketId, place.sheet)});` +
          `background-size:${t.tile_width * t.width * scale}px ${t.tile_height * t.height * scale}px;` +
          `background-position:${-place.x * scale}px ${-place.y * scale}px;background-repeat:no-repeat`
        }
      />
      <span class="rounded bg-black/70 px-1.5 text-xs tabular-nums text-white">{clock(p.ms)}</span>
    </div>
  );
}
