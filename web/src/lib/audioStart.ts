// The new player's sound must never hold up its picture. The engine plays
// through one shared AudioContext and waits for its resume() before it
// starts playback, giving up after a bounded 5 s ("Prewarmed AudioContext
// resume exceeded its bounded timeout"). An iPhone in silent mode or at
// volume zero can leave that resume pending, so the start failed even
// though the picture was ready.
//
// The engine is a prebuilt module (webgpu/), and it creates its context
// with whatever AudioContext the page has when it does. So before the
// engine loads, guardAudioResume puts a subclass in its place whose
// resume() settles within RESUME_GRACE_MS: at once when the context runs,
// or when the browser's own resume does, or else after the grace with the
// context still waiting. The engine then plays its picture; the browser's
// resume goes on, and is asked again in each tap (resumeAudio), so the
// sound comes in when the context runs. audioWaiting says whether it still
// waits, for the page's "Tap for sound", and onAudioRunning tells when it
// starts.

/** How long resume() may keep the engine waiting for a context that isn't running yet. */
export const RESUME_GRACE_MS = 1500;

const GUARDED = Symbol.for('reeltinee.audioResumeGuard');

type AudioContextClass = typeof AudioContext;
type AudioHost = { AudioContext?: AudioContextClass; webkitAudioContext?: AudioContextClass };

/** The contexts made since the guard went on, until they close. */
const contexts = new Set<AudioContext>();
const runningListeners = new Set<() => void>();

/**
 * resume() for a context that may not run yet: the browser's own promise
 * when the context already runs, else whichever comes first of it and the
 * grace. A rejection after the grace has nobody waiting, and is dropped.
 */
export function boundedResume(ctx: Pick<AudioContext, 'state'>, resumed: Promise<void>, graceMs = RESUME_GRACE_MS): Promise<void> {
  if (ctx.state === 'running') return resumed;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const grace = new Promise<void>((resolve) => {
    timer = setTimeout(resolve, graceMs);
  });
  const own = resumed.finally(() => clearTimeout(timer));
  own.catch(() => {});
  return Promise.race([own, grace]);
}

function track(ctx: AudioContext) {
  contexts.add(ctx);
  ctx.addEventListener?.('statechange', () => {
    if (ctx.state === 'closed') contexts.delete(ctx);
    else if (ctx.state === 'running') for (const l of [...runningListeners]) l();
  });
}

/**
 * Replaces host's AudioContext (and webkitAudioContext) with one whose
 * resume() is bounded (boundedResume); once per host. Contexts made before
 * keep the browser's.
 */
export function guardAudioResume(host: AudioHost = globalThis as AudioHost, graceMs = RESUME_GRACE_MS) {
  for (const key of ['AudioContext', 'webkitAudioContext'] as const) {
    const Native = host[key];
    if (typeof Native !== 'function' || (Native as unknown as Record<symbol, boolean>)[GUARDED]) continue;
    class Guarded extends Native {
      constructor(...args: ConstructorParameters<AudioContextClass>) {
        super(...args);
        track(this);
      }
      override resume(): Promise<void> {
        return boundedResume(this, super.resume(), graceMs);
      }
    }
    Object.defineProperty(Guarded, GUARDED, { value: true });
    host[key] = Guarded;
  }
}

/** Whether the new player's sound waits: a context is open and none of them runs. */
export function audioWaiting(): boolean {
  let open = false;
  for (const c of contexts) {
    if (c.state === 'closed') continue;
    if (c.state === 'running') return false;
    open = true;
  }
  return open;
}

/** Asks each open context to run again; call it in a tap's handler, where a browser lets it. */
export function resumeAudio() {
  for (const c of contexts) {
    if (c.state === 'running' || c.state === 'closed') continue;
    try {
      c.resume().catch(() => {});
    } catch {
      // Asked again on the next tap.
    }
  }
}

/** Calls l each time a context starts running; returns the unsubscribe. */
export function onAudioRunning(l: () => void): () => void {
  runningListeners.add(l);
  return () => runningListeners.delete(l);
}

/**
 * Asks Safari to treat the page's audio as playback, as it does a video's,
 * so the ring/silent switch doesn't hold it back (navigator.audioSession,
 * Safari 16.4 and later). Elsewhere it does nothing.
 */
export function preferPlaybackAudio(nav: Navigator = navigator) {
  try {
    const session = (nav as { audioSession?: { type: string } }).audioSession;
    if (session && session.type === 'auto') session.type = 'playback';
  } catch {
    // Left as it was.
  }
}

/** For tests: forgets the contexts and listeners. */
export function resetAudioStart() {
  contexts.clear();
  runningListeners.clear();
}
