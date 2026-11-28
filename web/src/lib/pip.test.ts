import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { engineCanvas, keepDrawing, openDocumentPip, pipRoute, pipSupport, pipWindowSize, type PipSupport } from './pip';

const none: PipSupport = { video: false, document: false, stream: false };

describe('pipRoute', () => {
  it('pops the usual player out through its own video, or not at all', () => {
    expect(pipRoute(false, { ...none, video: true })).toBe('video');
    expect(pipRoute(false, { ...none, document: true, stream: true })).toBeNull();
  });

  it('prefers Document Picture-in-Picture for the new player, then the canvas stream', () => {
    expect(pipRoute(true, { video: true, document: true, stream: true })).toBe('document');
    expect(pipRoute(true, { video: true, document: false, stream: true })).toBe('stream');
    // Its own video has no picture to pop out.
    expect(pipRoute(true, { ...none, video: true })).toBeNull();
    expect(pipRoute(true, none)).toBeNull();
  });
});

/** A window-like object with what pipSupport reads. */
function fakeWin(o: { dpip?: boolean; elementPip?: boolean; capture?: boolean; request?: boolean; standalone?: boolean }) {
  return {
    document: { pictureInPictureEnabled: o.elementPip ?? false },
    navigator: o.standalone === undefined ? {} : { standalone: o.standalone },
    HTMLCanvasElement: { prototype: o.capture ? { captureStream: () => null } : {} },
    HTMLVideoElement: { prototype: o.request ? { requestPictureInPicture: () => null } : {} },
    ...(o.dpip ? { documentPictureInPicture: { requestWindow: () => null } } : {}),
  } as unknown as Window;
}

describe('pipSupport', () => {
  it('finds Document Picture-in-Picture (Chromium)', () => {
    expect(pipSupport(fakeWin({ dpip: true }), null)).toEqual({ video: false, document: true, stream: false });
  });

  it('offers the stream route with element picture in picture and canvas capture (Safari, Chromium)', () => {
    expect(pipSupport(fakeWin({ elementPip: true, capture: true, request: true }), null).stream).toBe(true);
    expect(pipSupport(fakeWin({ elementPip: true, capture: false, request: true }), null).stream).toBe(false);
    expect(pipSupport(fakeWin({ elementPip: false, capture: true, request: true }), null).stream).toBe(false);
    // Firefox: capture, but no element picture in picture for pages.
    expect(pipSupport(fakeWin({ capture: true }), null).stream).toBe(false);
  });

  it('offers no stream route in a Home Screen web app on iOS, where media never pops out', () => {
    expect(pipSupport(fakeWin({ elementPip: true, capture: true, request: true, standalone: true }), null).stream).toBe(false);
    expect(pipSupport(fakeWin({ elementPip: true, capture: true, request: true, standalone: false }), null).stream).toBe(true);
  });

  it("checks the player's own video for the usual route", () => {
    const v = { requestPictureInPicture: () => null, disablePictureInPicture: false } as unknown as HTMLVideoElement;
    expect(pipSupport(fakeWin({ elementPip: true }), v).video).toBe(true);
    expect(pipSupport(fakeWin({ elementPip: false }), v).video).toBe(false);
    expect(pipSupport(fakeWin({ elementPip: true }), { ...v, disablePictureInPicture: true } as HTMLVideoElement).video).toBe(false);
  });
});

describe('pipWindowSize', () => {
  it('fits the picture within 480 × 480', () => {
    expect(pipWindowSize(1920, 1080)).toEqual({ width: 480, height: 270 });
    expect(pipWindowSize(1080, 1920)).toEqual({ width: 270, height: 480 });
    expect(pipWindowSize(0, 0)).toEqual({ width: 480, height: 270 });
  });
});

describe('engineCanvas', () => {
  it("finds the new player's canvas, the latest when it restarted", () => {
    const stage = document.createElement('div');
    expect(engineCanvas(stage)).toBeNull();
    const a = document.createElement('canvas');
    a.className = 'webgpuPlayerCanvas';
    const b = a.cloneNode() as HTMLCanvasElement;
    stage.append(document.createElement('canvas'), a, b);
    expect(engineCanvas(stage)).toBe(b);
  });
});

/** A pop-out window whose animation frames run when told. */
function framesWin() {
  const queue = new Map<number, FrameRequestCallback>();
  let n = 0;
  const t = new EventTarget();
  const doc = document.implementation.createHTMLDocument('pip');
  const w = {
    document: doc,
    closed: false,
    requestAnimationFrame: (cb: FrameRequestCallback) => {
      queue.set(++n, cb);
      return n;
    },
    cancelAnimationFrame: (id: number) => queue.delete(id),
    addEventListener: t.addEventListener.bind(t),
    dispatchEvent: t.dispatchEvent.bind(t),
    close: vi.fn(() => {
      w.closed = true;
      t.dispatchEvent(new Event('pagehide'));
    }),
    run: () => {
      const cbs = [...queue.values()];
      queue.clear();
      cbs.forEach((cb) => cb(0));
    },
    queued: () => queue.size,
  };
  return w;
}

describe('keepDrawing', () => {
  let hidden = false;
  beforeEach(() => {
    hidden = false;
    vi.useFakeTimers();
    vi.spyOn(Document.prototype, 'visibilityState', 'get').mockImplementation(() => (hidden ? 'hidden' : 'visible'));
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('reads as visible while the window is open, and tells the page when it is really hidden on closing', () => {
    const seen: string[] = [];
    const f = () => seen.push(document.visibilityState);
    document.addEventListener('visibilitychange', f);
    const undo = keepDrawing(window, null);
    hidden = true;
    expect(document.visibilityState).toBe('visible');
    expect(document.hidden).toBe(false);
    undo();
    expect(document.visibilityState).toBe('hidden');
    expect(seen).toEqual(['hidden']);
    document.removeEventListener('visibilitychange', f);
  });

  it("takes the page's frames from the pop-out window, and gives the browser back any still waiting", () => {
    const pw = framesWin();
    const undo = keepDrawing(window, pw as unknown as Window);
    const cb = vi.fn();
    const id = window.requestAnimationFrame(cb);
    expect(id).toBeLessThan(0);
    pw.run();
    expect(cb).toHaveBeenCalledTimes(1);
    // One asked for and not yet run when the window closes.
    const cb2 = vi.fn();
    window.requestAnimationFrame(cb2);
    undo();
    expect(pw.queued()).toBe(0);
    pw.run();
    expect(cb2).not.toHaveBeenCalled();
    // jsdom runs animation frames on a timer.
    vi.advanceTimersByTime(50);
    expect(cb2).toHaveBeenCalledTimes(1);
  });

  it('cancels a frame it holds', () => {
    const pw = framesWin();
    const undo = keepDrawing(window, pw as unknown as Window);
    const cb = vi.fn();
    window.cancelAnimationFrame(window.requestAnimationFrame(cb));
    pw.run();
    undo();
    vi.advanceTimersByTime(50);
    expect(cb).not.toHaveBeenCalled();
  });

  it('draws from a timer while the page is hidden, for the stream route', () => {
    const undo = keepDrawing(window, null);
    hidden = true;
    const cb = vi.fn();
    window.requestAnimationFrame(cb);
    vi.advanceTimersByTime(20);
    expect(cb).toHaveBeenCalledTimes(1);
    undo();
  });
});

describe('openDocumentPip', () => {
  it('moves the stage into the window with the styles, and back into its place when the window closes', async () => {
    const pw = framesWin();
    const requestWindow = vi.fn(async () => pw as unknown as Window);
    const win = window as Window & { documentPictureInPicture?: unknown };
    win.documentPictureInPicture = { requestWindow };
    const style = document.createElement('style');
    style.textContent = '.pip-test { color: red; }';
    document.head.appendChild(style);
    const box = document.createElement('div');
    const stage = document.createElement('div');
    const after = document.createElement('p');
    box.append(stage, after);
    document.body.appendChild(box);
    const onEnd = vi.fn();
    try {
      const s = await openDocumentPip(window, stage, { width: 480, height: 270 }, onEnd);
      expect(requestWindow).toHaveBeenCalledWith({ width: 480, height: 270 });
      expect(stage.ownerDocument).toBe(pw.document);
      expect(stage.parentNode).toBe(pw.document.body);
      expect(s.controls!.parentNode).toBe(pw.document.body);
      expect(pw.document.head.textContent).toContain('.pip-test');
      expect(document.visibilityState).toBe('visible');
      s.exit();
      expect(pw.close).toHaveBeenCalled();
      expect(stage.parentNode).toBe(box);
      expect(stage.nextSibling).toBe(after);
      expect(onEnd).toHaveBeenCalledTimes(1);
    } finally {
      delete win.documentPictureInPicture;
      box.remove();
      style.remove();
    }
  });
});
