// The new player's picture check. A start whose clock moves can still
// show nothing: on some GPUs (the Dia browser, a 1080i MPEG-2 channel) the
// decode comes out empty and the picture is solid green, the colour of
// zero YUV (Y = U = V = 0, about rgb(0, 135, 0)), while the sound plays.
// So for the first seconds after it starts the page reads back a tiny
// downscaled copy of the picture a few times (PICTURE_CHECK_SAMPLES, one
// every PICTURE_CHECK_INTERVAL_MS) and then stops. A picture that is one
// solid zero-YUV green on every sample, while its clock keeps moving, is
// a failed start: the page falls back to the usual player.
//
// judgePicture decides from the samples and is pure; samplePicture reads
// one from the page.

/** How many samples the check takes, at most. */
export const PICTURE_CHECK_SAMPLES = 4;
/** The time between two samples: the samples span about 2.4 s. */
export const PICTURE_CHECK_INTERVAL_MS = 800;
/** How far the player's clock must move over the samples for a solid picture to count: frames kept arriving. */
export const PICTURE_CHECK_MIN_ADVANCE_S = 1.5;

/** The largest spread of a colour channel across a sample that still counts as one colour (compression noise, dither). */
const UNIFORM_SPREAD = 12;
/** A pixel this transparent was not read: an empty readback. */
const UNREAD_ALPHA = 8;

/** What one sample shows. */
export type PictureSample =
  | { kind: 'unreadable' }
  | { kind: 'uniform'; rgb: [number, number, number] }
  | { kind: 'picture' };

/** Classifies a readback's RGBA pixels. */
export function classifyPixels(px: ArrayLike<number>): PictureSample {
  const n = Math.floor(px.length / 4);
  let read = 0;
  const min = [255, 255, 255];
  const max = [0, 0, 0];
  const sum = [0, 0, 0];
  for (let i = 0; i < n; i++) {
    if (px[i * 4 + 3]! < UNREAD_ALPHA) continue;
    read++;
    for (let c = 0; c < 3; c++) {
      const v = px[i * 4 + c]!;
      if (v < min[c]!) min[c] = v;
      if (v > max[c]!) max[c] = v;
      sum[c]! += v;
    }
  }
  // Nothing read, or only part of it: the readback didn't work here.
  if (read === 0 || read < n) return { kind: 'unreadable' };
  for (let c = 0; c < 3; c++) if (max[c]! - min[c]! > UNIFORM_SPREAD) return { kind: 'picture' };
  return { kind: 'uniform', rgb: [Math.round(sum[0]! / read), Math.round(sum[1]! / read), Math.round(sum[2]! / read)] };
}

/** Whether a colour is the green of zero YUV, as BT.601 or BT.709 turns it into RGB. */
export function isZeroYuvGreen([r, g, b]: [number, number, number]): boolean {
  return r <= 30 && b <= 30 && g >= 100 && g <= 175;
}

export type PictureVerdict = { verdict: 'pending' } | { verdict: 'ok' } | { verdict: 'failed'; reason: string };

/**
 * Decides from the samples so far, and from how far the player's clock
 * moved over them (seconds), whether the picture is there:
 * - 'ok' as soon as one sample shows a picture, or one can't be read (the
 *   check can't tell, and doesn't guess);
 * - 'failed' when PICTURE_CHECK_SAMPLES samples all showed the solid
 *   green of zero YUV while the clock moved at least
 *   PICTURE_CHECK_MIN_ADVANCE_S (another solid colour, such as black, is
 *   'ok');
 * - 'ok' when they did but the clock didn't move (a stall, which the
 *   player's own stall watch handles);
 * - 'pending' until then.
 */
export function judgePicture(samples: readonly PictureSample[], clockAdvanceS: number): PictureVerdict {
  if (samples.some((s) => s.kind !== 'uniform')) return { verdict: 'ok' };
  if (samples.length < PICTURE_CHECK_SAMPLES) return { verdict: 'pending' };
  if (!(clockAdvanceS >= PICTURE_CHECK_MIN_ADVANCE_S)) return { verdict: 'ok' };
  const rgbs = samples.map((s) => (s as { rgb: [number, number, number] }).rgb);
  if (rgbs.every(isZeroYuvGreen)) return { verdict: 'failed', reason: 'the picture stayed solid green (an empty decode)' };
  // Any other solid colour is taken as the channel's own: a broadcast often
  // opens on black or a slate for seconds, and falling back on it would
  // send good starts to the usual player.
  return { verdict: 'ok' };
}

// Reading a sample. The player draws on a WebGPU canvas, whose picture a
// 2D canvas can copy only while the frame that drew it is current: after
// the browser presents it, a copy comes back empty. So a sample is taken
// in a microtask after the player next asks the canvas for its texture,
// which it does as it draws each frame; that is the only time the page
// touches the player's drawing. A canvas that isn't WebGPU's is copied at
// once.

/** The size of a sample, in pixels. */
const SAMPLE_W = 16;
const SAMPLE_H = 9;
/** How long a sample waits for the player to draw. */
const SAMPLE_WAIT_MS = 1000;

type Waiter = { box: HTMLElement; done: (px: Uint8ClampedArray | null) => void };
const waiters = new Set<Waiter>();
let hooked = false;
let scratch: CanvasRenderingContext2D | null | undefined;

/** Copies the middle of a canvas (clear of any bars and corner logos), downscaled. */
function readCanvas(canvas: HTMLCanvasElement): Uint8ClampedArray | null {
  try {
    if (scratch === undefined) {
      const c = document.createElement('canvas');
      c.width = SAMPLE_W;
      c.height = SAMPLE_H;
      scratch = c.getContext('2d', { willReadFrequently: true });
    }
    if (!scratch || !canvas.width || !canvas.height) return null;
    const { width: w, height: h } = canvas;
    scratch.clearRect(0, 0, SAMPLE_W, SAMPLE_H);
    scratch.drawImage(canvas, w / 4, h / 4, w / 2, h / 2, 0, 0, SAMPLE_W, SAMPLE_H);
    return scratch.getImageData(0, 0, SAMPLE_W, SAMPLE_H).data;
  } catch {
    return null;
  }
}

/** Watches WebGPU canvases asking for their texture, once per page. */
function hookWebGpuCanvas() {
  if (hooked) return;
  hooked = true;
  const proto = (globalThis as { GPUCanvasContext?: { prototype: { getCurrentTexture?: unknown } } }).GPUCanvasContext?.prototype;
  if (!proto || typeof proto.getCurrentTexture !== 'function') return;
  const native = proto.getCurrentTexture as (this: { canvas: unknown }) => unknown;
  proto.getCurrentTexture = function (this: { canvas: unknown }) {
    const texture = native.call(this);
    if (waiters.size > 0) {
      const canvas = this.canvas;
      for (const w of waiters) {
        if (!(canvas instanceof HTMLCanvasElement) || !w.box.contains(canvas)) continue;
        // Read once this frame's drawing is done: its commands go in the same task.
        queueMicrotask(() => {
          const px = readCanvas(canvas);
          // An empty copy waits for the next frame.
          if (!waiters.has(w) || !px || classifyPixels(px).kind === 'unreadable') return;
          waiters.delete(w);
          w.done(px);
        });
      }
    }
    return texture;
  };
}

/** The biggest canvas in the box. */
function biggestCanvas(box: HTMLElement): HTMLCanvasElement | null {
  let best: HTMLCanvasElement | null = null;
  for (const c of box.querySelectorAll('canvas')) if (!best || c.width * c.height > best.width * best.height) best = c;
  return best;
}

/**
 * Reads a small downscaled copy of the new player's picture in box, as
 * RGBA pixels; null when there is no canvas or it can't be read.
 */
export function samplePicture(box: HTMLElement): Promise<Uint8ClampedArray | null> {
  const canvas = biggestCanvas(box);
  if (!canvas) return Promise.resolve(null);
  // A 2D canvas can be copied at any time.
  const now = readCanvas(canvas);
  if (now && classifyPixels(now).kind !== 'unreadable') return Promise.resolve(now);
  hookWebGpuCanvas();
  return new Promise((resolve) => {
    const w: Waiter = { box, done: (px) => resolve(px) };
    waiters.add(w);
    setTimeout(() => {
      if (!waiters.delete(w)) return;
      resolve(null);
    }, SAMPLE_WAIT_MS);
  });
}
