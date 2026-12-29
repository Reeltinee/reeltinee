// Artwork at about the size it is shown. The server scales an image to
// ?w= (rounded up to one of its steps) when its source can; a srcset of
// those steps lets the browser pick the smallest that covers the box at
// the screen's pixel density, so a 160 pixel poster no longer downloads
// and decodes a 400 pixel one, nor a wide card a full backdrop.

/** The server's width steps (server/internal/api/images.go imageWidths). */
export const IMAGE_WIDTHS = [160, 240, 320, 480, 640, 960, 1280];

/** What the browser takes the image as it came to be, past the last step: a backdrop's usual width. */
const FULL_WIDTH = 1920;

/** Images this server sends, which take ?w=; any other URL is left alone. */
function scalable(src: string): boolean {
  return src.startsWith('/api/v1/images/');
}

/** src asked for at most width pixels wide; src itself when it isn't the server's. */
export function sizedImage(src: string, width: number): string {
  if (!scalable(src)) return src;
  return src + (src.includes('?') ? '&' : '?') + 'w=' + width;
}

/** The srcset for src: every step, then src as it is; undefined when src isn't the server's. */
export function imageSrcSet(src: string | undefined): string | undefined {
  if (!src || !scalable(src)) return undefined;
  return IMAGE_WIDTHS.map((w) => `${sizedImage(src, w)} ${w}w`)
    .concat(`${src} ${FULL_WIDTH}w`)
    .join(', ');
}

/**
 * The srcset and sizes attributes for an <img> of src shown sizes wide (a
 * sizes attribute: "100vw", "(min-width: 640px) 160px, 112px"). Lazy images
 * may lead with "auto", which browsers that support it take from the
 * laid-out box and the rest skip. Spread it before src: an <img> starts
 * loading as soon as src is set, before any attribute after it.
 */
export function imageSizes(src: string | undefined, sizes: string): { srcset?: string; sizes?: string } {
  const srcset = imageSrcSet(src);
  return srcset ? { srcset, sizes } : {};
}

// Keep prefetch and the displayed artwork on the same width step.
export const TITLE_SIZES = '(max-width: 767px) 34vw, 38vw';
export const COLLECTION_SIZES = '(max-width: 767px) 100vw, 19vw';

/**
 * Fetches and decodes src as an <img> shown sizes wide would, so the page
 * that shows it next finds it ready. Errors are ignored: the page asks again.
 */
export function decodeImage(src: string, sizes: string): Promise<void> {
  if (typeof Image === 'undefined') return Promise.resolve();
  const img = new Image();
  const set = imageSizes(src, sizes);
  if (set.srcset) {
    img.sizes = set.sizes!;
    img.srcset = set.srcset;
  }
  img.src = src;
  return (img.decode ? img.decode() : Promise.resolve()).catch(() => undefined);
}
