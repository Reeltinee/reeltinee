// Picture in picture. The usual player's <video> pops out as it is. The
// new player draws into a WebGPU canvas, so it has two routes of its own:
//
// - 'document': Document Picture-in-Picture (Chromium 116 and later). The
//   new player's stage moves into the pop-out window, which is an ordinary
//   page, so it keeps a play/pause button and the subtitles.
// - 'stream': the canvas as a stream (canvas.captureStream()) in a hidden,
//   muted <video> that pops out; the new player's sound keeps playing from
//   the page. The pop-out window's own controls work through the media
//   session and the hidden video's play and pause.
//
// The new player stops drawing while the page is hidden, and the browser
// stops a hidden page's animation frames, so a pop-out window would freeze
// on its last frame as soon as the viewer switched tab. While a new-player
// window is open, keepDrawing makes the page read as visible (its picture
// is on screen, in the window) and runs the page's animation frames from
// the pop-out window (document route) or from a timer while the page is
// hidden (stream route).
//
// Safari on iPhone and iPad: there is no Document Picture-in-Picture, and
// a canvas stream in a video may pop out on iOS 18 and later in Safari
// itself (WebKit bug 268732), never in a web app added to the Home Screen
// (WebKit bug 280627), where the stream route is not offered. Leaving
// Safari suspends the page, so the window holds its last frame there.

/** How the player pops out: its own video, or the new player's routes. */
export type PipRoute = 'video' | 'document' | 'stream';

/** What this browser offers. */
export interface PipSupport {
  /** The standard element API on the player's video. */
  video: boolean;
  /** Document Picture-in-Picture. */
  document: boolean;
  /** A canvas stream in a video that pops out. */
  stream: boolean;
}

/** The route for the player now playing, or null to offer no button. */
export function pipRoute(newPlayer: boolean, s: PipSupport): PipRoute | null {
  if (!newPlayer) return s.video ? 'video' : null;
  if (s.document) return 'document';
  if (s.stream) return 'stream';
  return null;
}

interface DocumentPip {
  requestWindow(options?: { width?: number; height?: number }): Promise<Window>;
  readonly window?: Window | null;
}

type PipWindow = Window & {
  documentPictureInPicture?: DocumentPip;
  navigator: Navigator & { standalone?: boolean };
  HTMLCanvasElement?: typeof HTMLCanvasElement;
  HTMLVideoElement?: typeof HTMLVideoElement;
};

/** Whether the browser offers picture in picture for v. */
export function videoPip(doc: Document, v: HTMLVideoElement | null): boolean {
  return !!v && doc.pictureInPictureEnabled === true && typeof v.requestPictureInPicture === 'function' && !v.disablePictureInPicture;
}

/** What win offers, v being the player's own video. */
export function pipSupport(win: Window, v: HTMLVideoElement | null): PipSupport {
  const w = win as PipWindow;
  const doc = w.document;
  // navigator.standalone is iOS's own: true in a Home Screen web app.
  const homeScreenApp = w.navigator?.standalone === true;
  return {
    video: videoPip(doc, v),
    document: typeof w.documentPictureInPicture?.requestWindow === 'function',
    stream:
      !homeScreenApp &&
      doc.pictureInPictureEnabled === true &&
      typeof w.HTMLCanvasElement?.prototype.captureStream === 'function' &&
      typeof w.HTMLVideoElement?.prototype.requestPictureInPicture === 'function',
  };
}

/** The pop-out window's size for a picture of w × h, within 480 × 480. */
export function pipWindowSize(w: number, h: number): { width: number; height: number } {
  if (!(w > 0) || !(h > 0)) return { width: 480, height: 270 };
  const k = Math.min(480 / w, 480 / h);
  return { width: Math.round(w * k), height: Math.round(h * k) };
}

// keepDrawing.

interface Pending {
  cb: FrameRequestCallback;
  stop: () => void;
}

interface Drawing {
  /** The pop-out window to take frames from, or null for the timer while hidden. */
  active: { frames: Window | null } | null;
  pending: Map<number, Pending>;
  next: number;
  realRaf: (cb: FrameRequestCallback) => number;
  realCancel: (id: number) => void;
  /** Ours, in the window's place. */
  raf: (cb: FrameRequestCallback) => number;
}

const drawings = new WeakMap<Window, Drawing>();
/** How long a frame asked for just as the page hides waits for the browser's. */
const FRAME_GRACE_MS = 100;
const FRAME_MS = 16;

/** Whether win's page is really hidden, whatever keepDrawing says. */
function reallyHidden(win: Window): boolean {
  const get = Object.getOwnPropertyDescriptor((win as unknown as { Document: typeof Document }).Document.prototype, 'visibilityState')?.get;
  return (get ? get.call(win.document) : win.document.visibilityState) === 'hidden';
}

// Frames asked for while a window is open get ids below zero, which no
// browser hands out, and stay ours until they run or are cancelled, also
// after the window closes: the new player asks for each frame after the
// last, and one lost with a closed window would stop it for good.
function drawing(win: Window): Drawing {
  const d = drawings.get(win);
  // Unless something has put its own in place since.
  if (d && win.requestAnimationFrame === d.raf) return d;
  const realRaf = win.requestAnimationFrame.bind(win);
  const realCancel = win.cancelAnimationFrame.bind(win);
  const raf = (cb: FrameRequestCallback) => {
    if (!nd.active) return realRaf(cb);
    const id = -++nd.next;
    nd.pending.set(id, { cb, stop: () => {} });
    schedule(win, nd, id);
    return id;
  };
  const nd: Drawing = { active: null, pending: new Map(), next: 0, realRaf, realCancel, raf };
  win.requestAnimationFrame = raf;
  win.cancelAnimationFrame = (id: number) => {
    const p = nd.pending.get(id);
    if (!p) return realCancel(id);
    nd.pending.delete(id);
    p.stop();
  };
  drawings.set(win, nd);
  return nd;
}

/** Asks for frame id the way the page can get one now. */
function schedule(win: Window, d: Drawing, id: number) {
  const p = d.pending.get(id);
  if (!p) return;
  const run = () => {
    if (d.pending.get(id) !== p) return;
    d.pending.delete(id);
    p.stop();
    p.cb(win.performance.now());
  };
  const frames = d.active?.frames;
  if (frames && !frames.closed) {
    const h = frames.requestAnimationFrame(run);
    p.stop = () => frames.cancelAnimationFrame(h);
  } else if (!d.active) {
    const h = d.realRaf(run);
    p.stop = () => d.realCancel(h);
  } else if (reallyHidden(win)) {
    const t = setTimeout(run, FRAME_MS);
    p.stop = () => clearTimeout(t);
  } else {
    // Visible now, but it may hide before the frame comes.
    const h = d.realRaf(run);
    const t = setTimeout(run, FRAME_GRACE_MS);
    p.stop = () => {
      d.realCancel(h);
      clearTimeout(t);
    };
  }
}

/**
 * While a new-player window is open: win's page reads as visible and gets
 * its animation frames from frames (the document route's window) or, while
 * the page is hidden, from a timer. The returned function undoes it.
 */
export function keepDrawing(win: Window, frames: Window | null): () => void {
  const d = drawing(win);
  const doc = win.document;
  d.active = { frames };
  Object.defineProperty(doc, 'visibilityState', { configurable: true, get: () => 'visible' });
  Object.defineProperty(doc, 'hidden', { configurable: true, get: () => false });
  let done = false;
  return () => {
    if (done) return;
    done = true;
    d.active = null;
    // Own properties over the prototype's getters: deleting them restores those.
    delete (doc as unknown as Record<string, unknown>).visibilityState;
    delete (doc as unknown as Record<string, unknown>).hidden;
    // Frames still waiting go back to the browser's, which come when the page shows.
    for (const [id, p] of d.pending) {
      p.stop();
      schedule(win, d, id);
    }
    // The page may have hidden meanwhile: the new player then stops drawing.
    if (reallyHidden(win)) doc.dispatchEvent(new Event('visibilitychange'));
  };
}

// The routes.

/** An open new-player window. */
export interface PipSession {
  route: 'document' | 'stream';
  /** The document route's window. */
  window: Window | null;
  /** In the document route's window, over the picture: for its controls. */
  controls: HTMLElement | null;
  /** The stream route's hidden video. */
  video: HTMLVideoElement | null;
  /** Closes the window; onEnd follows. */
  exit: () => void;
}

/** Copies doc's styles into the pop-out window's document. */
function copyStyles(from: Document, to: Document) {
  for (const sheet of Array.from(from.styleSheets)) {
    const owner = sheet.ownerNode;
    if (owner instanceof Element && owner.tagName === 'LINK' && sheet.href) {
      const l = to.createElement('link');
      l.rel = 'stylesheet';
      l.href = sheet.href;
      to.head.appendChild(l);
      continue;
    }
    try {
      const s = to.createElement('style');
      s.textContent = Array.from(sheet.cssRules, (r) => r.cssText).join('\n');
      to.head.appendChild(s);
    } catch {
      // A sheet from elsewhere that can't be read.
    }
  }
}

/**
 * The document route: stage (the new player's own element, which nothing
 * but it draws in) moves into a pop-out window of size, and back into its
 * place when the window closes, after which onEnd runs.
 */
export async function openDocumentPip(
  win: Window,
  stage: HTMLElement,
  size: { width: number; height: number },
  onEnd: () => void,
): Promise<PipSession> {
  const dpip = (win as PipWindow).documentPictureInPicture;
  if (!dpip) throw new Error('no Document Picture-in-Picture');
  const pw = await dpip.requestWindow(size);
  const home = stage.parentNode;
  const after = stage.nextSibling;
  copyStyles(win.document, pw.document);
  pw.document.title = win.document.title;
  pw.document.body.style.cssText = 'margin:0;background:#000;overflow:hidden';
  pw.document.body.appendChild(stage);
  const controls = pw.document.createElement('div');
  pw.document.body.appendChild(controls);
  // The new player hears of size changes through class and style changes
  // on its element's ancestors, stage among them.
  let n = 0;
  const relayout = () => stage.style.setProperty('--pip-layout', String(++n));
  relayout();
  pw.addEventListener('resize', relayout);
  const undo = keepDrawing(win, pw);
  let ended = false;
  const end = () => {
    if (ended) return;
    ended = true;
    undo();
    if (home && home.isConnected) home.insertBefore(stage, after && after.parentNode === home ? after : null);
    relayout();
    onEnd();
  };
  pw.addEventListener('pagehide', end);
  return {
    route: 'document',
    window: pw,
    controls,
    video: null,
    exit: () => {
      end();
      pw.close();
    },
  };
}

type CaptureCanvas = HTMLCanvasElement & { captureStream?: (frameRate?: number) => MediaStream };

/** The new player's canvas in stage, if it has drawn one. */
export function engineCanvas(stage: HTMLElement | null): HTMLCanvasElement | null {
  const all = stage?.querySelectorAll<HTMLCanvasElement>('canvas.webgpuPlayerCanvas');
  return all && all.length ? all[all.length - 1]! : null;
}

/**
 * The stream route: the canvas in stage, as a stream in a hidden muted
 * video that pops out. A new canvas (the new player restarting) takes over
 * the stream. onPlay follows the window's own play and pause; onEnd runs
 * once the window closes.
 */
export async function openStreamPip(
  win: Window,
  stage: HTMLElement,
  onPlay: (playing: boolean) => void,
  onEnd: () => void,
): Promise<PipSession> {
  const doc = win.document;
  let canvas = engineCanvas(stage) as CaptureCanvas | null;
  const stream = canvas?.captureStream?.();
  if (!canvas || !stream || stream.getVideoTracks().length === 0) throw new Error('the canvas gives no stream');
  const v = doc.createElement('video');
  v.muted = true;
  v.playsInline = true;
  v.setAttribute('aria-hidden', 'true');
  // On the page, where Safari wants it, but out of sight.
  v.style.cssText = 'position:fixed;right:0;bottom:0;width:1px;height:1px;opacity:0;pointer-events:none';
  v.srcObject = stream;
  doc.body.appendChild(v);
  const watch = new MutationObserver(() => {
    const c = engineCanvas(stage) as CaptureCanvas | null;
    if (!c || c === canvas) return;
    const s = c.captureStream?.();
    if (!s || s.getVideoTracks().length === 0) return;
    canvas = c;
    const old = v.srcObject as MediaStream | null;
    v.srcObject = s;
    old?.getTracks().forEach((t) => t.stop());
    void v.play().catch(() => {});
  });
  watch.observe(stage, { childList: true, subtree: true });
  let undo: (() => void) | null = null;
  let ended = false;
  // The window's own play and pause act on the hidden video; onPlay is
  // told the state to be in, so following the player (syncStreamVideo)
  // echoes nothing.
  const onVideoPlay = () => onPlay(true);
  const onVideoPause = () => !ended && onPlay(false);
  const end = () => {
    if (ended) return;
    ended = true;
    undo?.();
    watch.disconnect();
    v.removeEventListener('play', onVideoPlay);
    v.removeEventListener('pause', onVideoPause);
    (v.srcObject as MediaStream | null)?.getTracks().forEach((t) => t.stop());
    v.srcObject = null;
    v.remove();
    onEnd();
  };
  v.addEventListener('leavepictureinpicture', end);
  try {
    // Asked for at once, inside the tap.
    void v.play().catch(() => {});
    if (v.readyState < 1) {
      await new Promise<void>((resolve, reject) => {
        v.addEventListener('loadedmetadata', () => resolve(), { once: true });
        v.addEventListener('error', () => reject(new Error('the stream did not start')), { once: true });
      });
    }
    await v.requestPictureInPicture();
  } catch (e) {
    end();
    throw e;
  }
  undo = keepDrawing(win, null);
  v.addEventListener('play', onVideoPlay);
  v.addEventListener('pause', onVideoPause);
  return {
    route: 'stream',
    window: null,
    controls: null,
    video: v,
    exit: () => {
      if (doc.pictureInPictureElement === v) void doc.exitPictureInPicture().catch(end);
      else end();
    },
  };
}

/** Keeps the stream route's hidden video playing or paused with the player. */
export function syncStreamVideo(s: PipSession | null, paused: boolean) {
  const v = s?.video;
  if (!v || v.paused === paused) return;
  if (paused) v.pause();
  else void v.play().catch(() => {});
}
