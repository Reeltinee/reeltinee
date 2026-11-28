// The launch intro (components/LaunchIntro.tsx): when it plays, and when
// the app is ready for it to end. It plays once a browser session, on a
// fresh load into the app, never on the sign-in page or straight into a
// player. It never adds waiting: it ends as soon as the page under it is
// ready, after INTRO_MIN_MS at least.

const KEY = 'reeltinee.introShown';
/** The least the intro shows for: until the logo is lit and the screen on. */
export const INTRO_MIN_MS = 950;
/** The most it waits for the page; after that the page shows its own loading or error state. */
export const INTRO_MAX_MS = 6_000;

type Store = Pick<Storage, 'getItem' | 'setItem'>;

function session(): Store | null {
  try {
    return window.sessionStorage;
  } catch {
    return null;
  }
}

/** Whether a load at path plays the intro: not on sign-in or a player, and once a session. */
export function introWanted(path: string, store: Store | null = session()): boolean {
  if (path === '/login' || path.startsWith('/play/')) return false;
  try {
    return store?.getItem(KEY) !== '1';
  } catch {
    // Unreadable storage: this load plays it, as a first one would.
    return true;
  }
}

/** Notes that the intro played this session. */
export function noteIntroShown(store: Store | null = session()): void {
  try {
    store?.setItem(KEY, '1');
  } catch {
    // Private mode or full: the next load plays it again.
  }
}

let ready = false;
const waiting = new Set<() => void>();

/** The page under the intro is ready (Home's first data has settled, or another page has opened). */
export function markIntroReady(): void {
  if (ready) return;
  ready = true;
  for (const f of [...waiting]) f();
  waiting.clear();
}

/** Calls f once the page is ready (at once if it is); returns a function that stops waiting. */
export function whenIntroReady(f: () => void): () => void {
  if (ready) {
    f();
    return () => {};
  }
  waiting.add(f);
  return () => waiting.delete(f);
}

/** For tests: back to not ready. */
export function resetIntro(): void {
  ready = false;
  waiting.clear();
}
