// Switching profiles in two steps (server/docs/profiles.md, "Switching in
// two steps"), so that a lost answer neither signs the browser out nor
// leaves one profile's screen on another's session.
//
// The switch is written down in this browser before it is confirmed and
// until its outcome has been shown, so a reload or another tab settles it
// instead of guessing. From the confirm to the outcome nothing of either
// profile shows, and no tab refreshes: a refresh answered late would put the
// old cookies back.

import { ApiError, type Client } from '../api/client';
import { cancelSwitch, confirmSwitch } from '../api/profiles';
import type { Me, Profile } from '../api/types';

export type Who = Pick<Profile, 'id' | 'name' | 'kind' | 'pin_set'>;

/** A switch this browser hasn't finished. */
export interface PendingSwitch {
  token: string;
  from: Who;
  to: Who;
  /** When its confirm was first sent. */
  at: number;
  /** "gate": it has happened, and whoever is here now must show a PIN first. */
  phase: 'confirming' | 'gate';
  /** For the way back from a gate: the kids profile the gate stood for. Staying on `from` needs its PIN still. */
  undoing?: Who;
}

const KEY = 'reeltinee.switching';
const MINE_KEY = 'reeltinee.switchingHere';

/** How long a confirm is repeated before the person is asked what to do. */
export const CONFIRM_FOR_MS = 20_000;
/** How long one request may take. */
const REQUEST_MS = 8_000;
/** How long other tabs leave a switch to the tab that is making it. */
export const LEAVE_ALONE_MS = CONFIRM_FOR_MS + REQUEST_MS + 2_000;
const RETRY_MS = [500, 1_000, 2_000, 4_000];

/** The switch this page is making, should sessionStorage not say. */
let here = '';

export function pendingSwitch(): PendingSwitch | null {
  try {
    const p = JSON.parse(localStorage.getItem(KEY) ?? 'null') as PendingSwitch | null;
    return p?.token && p.from && p.to ? p : null;
  } catch {
    return null;
  }
}

/**
 * Writes p down for the next start and the other tabs. False when the
 * browser wouldn't keep it (its storage is full or off): what was there
 * stays, and a switch must not be confirmed.
 */
export function rememberSwitch(p: PendingSwitch): boolean {
  const text = JSON.stringify(p);
  try {
    localStorage.setItem(KEY, text);
    if (localStorage.getItem(KEY) !== text) return false;
  } catch {
    return false;
  }
  here = p.token;
  try {
    sessionStorage.setItem(MINE_KEY, p.token);
  } catch {
    // This page still knows; after a reload it waits as another tab would.
  }
  return true;
}

/** Forgets switch token, unless the browser has begun another since. */
export function forgetSwitch(token: string): void {
  if (pendingSwitch()?.token !== token) return;
  try {
    localStorage.removeItem(KEY);
    sessionStorage.removeItem(MINE_KEY);
  } catch {
    // Read a moment ago, so it can be removed.
  }
}

function mine(p: PendingSwitch): boolean {
  if (here === p.token) return true;
  try {
    return sessionStorage.getItem(MINE_KEY) === p.token;
  } catch {
    return true;
  }
}

/** Whether another tab is making a switch right now. */
export function switchingElsewhere(now = Date.now()): boolean {
  const p = pendingSwitch();
  return !!p && p.phase === 'confirming' && !mine(p) && now - p.at < LEAVE_ALONE_MS && now >= p.at;
}

const wait = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));

/** Waits while another tab is making a switch. */
export async function switchSettledElsewhere(sleep = wait): Promise<void> {
  while (switchingElsewhere()) await sleep(250);
}

/**
 * Which PIN someone must show who may not be the one that switched: they
 * came back to a "Try again", or restarted the app. The new profile's own,
 * or, as the kids lock asks, a grown-up's to get from a kids profile to a
 * grown-up's that has none.
 */
export function gateFor(from: Who, to: Who): 'profile' | 'grown_up' | null {
  if (to.kind !== 'grown_up') return null;
  return to.pin_set ? 'profile' : from.kind === 'kids' ? 'grown_up' : null;
}

/**
 * The gate when the browser stayed where it was: the one that p was the way
 * back from, or, `late`, the old profile's own PIN: p may have been handing
 * the screen to someone else.
 */
export function gateToStay(p: PendingSwitch, me: Me | null, late: boolean): PendingSwitch | null {
  const on = me?.profile;
  if (!on || on.id !== p.from.id || !(p.undoing || (late && gateFor(on, on)))) return null;
  return { token: p.token, at: p.at, from: p.undoing ?? on, to: on, phase: 'gate' };
}

export type Outcome =
  /** The browser's session, on whichever profile it is. late: ask gateFor before showing it. */
  | { me: Me; late: boolean; why?: ApiError }
  /** Nobody is signed in anymore. */
  | { me: null };

export interface SettleOptions {
  client: Client;
  /** Asked when the server can't be reached: send it again, or stay on the old profile. */
  ask: () => Promise<'again' | 'stay'>;
  sleep?: (ms: number) => Promise<void>;
  now?: () => number;
}

/** An outcome this long after the attempt began is late even if nobody was asked: the device slept meanwhile. */
const LATE_AFTER_MS = 30_000;

/** Whether whoever is here now may not be who began something at `began`. A clock set back tells nothing, so it counts too. */
export function tooLate(began: number, now = Date.now()): boolean {
  return now - began > LATE_AFTER_MS || now < began;
}

/** What a confirm can be refused with that settles the switch. */
const FINAL = new Set(['switch_not_found', 'switch_expired', 'switch_changed', 'switch_committed', 'profiles_off']);

/** Failures that say nothing about the switch: no answer, or a 5xx. */
function lost(e: unknown): boolean {
  return !(e instanceof ApiError) || e.status >= 500 || e.status === 429;
}

/**
 * Finds out what becomes of p: confirms it (or cancels it, for `first`
 * "cancel"), and again while answers are lost, and returns only once the
 * server has said. A 401, or the old session still answering, decides
 * nothing: a confirm sent earlier may still arrive, so the old profile comes
 * back only after the server says that the switch can't happen.
 */
export async function settleSwitch(p: PendingSwitch, first: 'confirm' | 'cancel', o: SettleOptions): Promise<Outcome> {
  const { client, ask, sleep = wait, now = Date.now } = o;
  let step = first;
  let asked = first === 'cancel';
  /** Whoever is here may not be the one who switched. Counted from the attempt, so waiting for other tabs counts too. */
  const late = () => asked || tooLate(p.at, now());
  let why: ApiError | undefined;
  /** Confirmed once more after the server said that it had happened: once each time someone is asked, so that this ends. */
  let collected = false;
  /** Sends one until it is answered, for `ms`; undefined when it never was. */
  async function insist<T>(ms: number, send: (signal: AbortSignal) => Promise<T>): Promise<{ got: T } | { refused: ApiError } | undefined> {
    const until = now() + ms;
    for (let i = 0; ; i++) {
      try {
        return { got: await send(AbortSignal.timeout(REQUEST_MS)) };
      } catch (e) {
        if (!lost(e)) return { refused: e as ApiError };
      }
      const pause = RETRY_MS[Math.min(i, RETRY_MS.length - 1)]!;
      if (now() + pause >= until) return undefined;
      await sleep(pause);
    }
  }
  for (;;) {
    let known = false; // the server has said it did happen, or can't
    if (step === 'confirm') {
      const r = await insist(CONFIRM_FOR_MS, (signal) => confirmSwitch(p.token, client, signal));
      if (r && 'got' in r) {
        if (r.got.user) return { me: r.got.user, late: late() };
        known = true;
      } else if (r) {
        if (r.refused.code !== 'switch_committed') why = r.refused;
        // Not a word on the switch itself: only canceling settles that one.
        if (!FINAL.has(r.refused.code)) {
          step = 'cancel';
          continue;
        }
        known = true;
      }
    } else {
      const r = await insist(CONFIRM_FOR_MS / 2, (signal) => cancelSwitch(p.token, client, signal));
      if (r && 'got' in r) {
        if (r.got === 'committed' && !collected) {
          // Its cookies may never have arrived, and a refusal before this may have been a proxy's.
          collected = true;
          why = new ApiError(409, 'switch_committed', 'that switch is done');
          step = 'confirm';
          continue;
        }
        known = r.got === 'canceled' || r.got === 'unknown' || r.got === 'committed';
      } else if (r?.refused.code === 'profiles_off') known = true;
      // Any other refusal (a proxy's 403, say) isn't the server's word on it.
    }
    if (known) {
      const r = await insist(CONFIRM_FOR_MS / 2, () => whoNow(client));
      if (r && 'got' in r) return r.got ? { me: r.got, late: late(), ...(why ? { why } : {}) } : { me: null };
    }
    asked = true;
    why = undefined;
    collected = false;
    step = (await ask()) === 'again' ? 'confirm' : 'cancel';
  }
}

/** Who the browser's session is, refreshing it if need be; null when it is over. */
async function whoNow(client: Client): Promise<Me | null> {
  const get = () => client.get<Me>('/me', { noAuthRetry: true, signal: AbortSignal.timeout(REQUEST_MS) });
  try {
    return await get();
  } catch (e) {
    if (!(e instanceof ApiError) || e.status !== 401) throw e;
  }
  if (await client.refresh(true)) return get();
  if (client.refreshUnavailable) throw new ApiError(503, 'http_503', 'The server is not answering.');
  return null;
}

// The other tabs

const CHANNEL = 'reeltinee.switching';
/** How long a tab has to say that a refresh of its is on the way, and for that to end. */
const SPEAK_UP_MS = 200;
const DRAIN_MS = REQUEST_MS;

type Word = { say: 'hold' | 'busy' | 'ready' | 'free'; from: string };
const tab = Math.random().toString(36).slice(2);

function open(): BroadcastChannel | null {
  try {
    return typeof BroadcastChannel === 'undefined' ? null : new BroadcastChannel(CHANNEL);
  } catch {
    return null;
  }
}

/**
 * Asks this browser's other tabs to cover themselves and start no refresh,
 * and waits for those already on their way, this page's too. False when one
 * doesn't end: its answer could still put the old cookies back, so nothing
 * may be confirmed. A tab that is asleep answers nothing; pendingSwitch
 * stops it when it wakes.
 */
export async function holdOtherTabs(client: Client, sleep = wait): Promise<boolean> {
  const ch = open();
  const busy = new Set<string>();
  if (ch) {
    ch.onmessage = (e: MessageEvent<Word>) => {
      if (e.data?.say === 'busy') busy.add(e.data.from);
      if (e.data?.say === 'ready') busy.delete(e.data.from);
    };
    ch.postMessage({ say: 'hold', from: tab } satisfies Word);
    await sleep(SPEAK_UP_MS);
  }
  for (let waited = 0; (busy.size || client.refreshingNow) && waited < DRAIN_MS; waited += 100) await sleep(100);
  ch?.close();
  return !busy.size && !client.refreshingNow;
}

/** Tells the other tabs that the browser stays on the profile it was on. */
export function freeOtherTabs(): void {
  const ch = open();
  ch?.postMessage({ say: 'free', from: tab } satisfies Word);
  ch?.close();
}

/** In every tab: cover(true) while another tab switches, cover(false) when it didn't. Returns the unsubscribe. */
export function onHeld(client: Client, cover: (on: boolean) => void): () => void {
  const ch = open();
  if (!ch) return () => {};
  ch.onmessage = (e: MessageEvent<Word>) => {
    if (e.data?.from === tab) return;
    if (e.data?.say === 'free') cover(false);
    if (e.data?.say !== 'hold') return;
    cover(true);
    if (!client.refreshingNow) return;
    ch.postMessage({ say: 'busy', from: tab } satisfies Word);
    void client.refreshDone().then(() => ch.postMessage({ say: 'ready', from: tab } satisfies Word));
  };
  return () => ch.close();
}

/**
 * The same from the record itself, for a tab that slept through the words
 * or a browser without them: another tab is switching, waits at a gate, or
 * is done. Returns the unsubscribe.
 */
export function onSwitchRecord(tell: (what: 'switching' | 'gate' | 'over') => void): () => void {
  const look = () => {
    const p = pendingSwitch();
    if (p && !mine(p)) tell(p.phase === 'gate' ? 'gate' : 'switching');
  };
  const stored = (e: StorageEvent) => {
    if (e.key !== KEY && e.key !== null) return;
    if (pendingSwitch()) look();
    else tell('over');
  };
  const shown = () => {
    if (document.visibilityState === 'visible') look();
  };
  window.addEventListener('storage', stored);
  window.addEventListener('pageshow', look);
  document.addEventListener('visibilitychange', shown);
  return () => {
    window.removeEventListener('storage', stored);
    window.removeEventListener('pageshow', look);
    document.removeEventListener('visibilitychange', shown);
  };
}
