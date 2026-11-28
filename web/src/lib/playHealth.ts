// How a play in the Reeltinee engine went, once it started: how long it played,
// how long its clock stood still while it should have moved, how often it
// went back to loading (a live rejoin, a file waiting for data), and how
// fast its clock ran against the wall clock (a decode that falls behind,
// as 4K HEVC did on an iPhone, runs it slow). The player feeds it from the
// poll that already watches the engine's clock, and sends its summary to
// the server once, when the engine stops (POST /player-plays): numbers
// and fixed words only, so the logs can count, per browser, how the engine
// plays where nobody is watching.

/** A stall counts once the clock has stood still this long while playing. */
export const STALL_MIN_MS = 1000;
/** A play shorter than this says little: no summary. */
export const PLAY_MIN_MS = 5000;
/** A clock jump larger than this (a seek, a live rejoin) is not playing time. */
const JUMP_S = 5;

/** How the engine's play ended. */
export type PlayEnd = 'stopped' | 'ended' | 'fallback' | 'failed';

/** What POST /player-plays takes. */
export interface PlaySummary {
  /** What the engine decoded: 'live', 'file' or 'catchup' (a program copied from a channel's archive). */
  decode: 'live' | 'file' | 'catchup';
  played_s: number;
  stalled_s: number;
  stalls: number;
  longest_stall_s: number;
  /** Times it went back to loading after it started. */
  loading: number;
  /** Media seconds per second played; under 1 is a decode that falls behind. */
  clock_rate: number;
  ended_by: PlayEnd;
  item?: string;
  ticket?: string;
}

export class PlayHealth {
  private playedMs = 0;
  private stalledMs = 0;
  private stalls = 0;
  private longestMs = 0;
  private loadings = 0;
  private mediaS = 0;
  private lastAt: number | null = null;
  private lastClock: number | null = null;
  private stallMs = 0; // the stall going on
  private reported = false;

  constructor(
    private readonly decode: 'live' | 'file' | 'catchup',
    private readonly now: () => number = Date.now,
  ) {}

  /**
   * One look at the engine: its clock, and whether it should be moving (it
   * says it plays, or is loading after it started, and the viewer hasn't
   * paused). Paused time counts for nothing.
   */
  tick(clock: number, shouldMove: boolean) {
    const at = this.now();
    const lastAt = this.lastAt;
    const lastClock = this.lastClock;
    this.lastAt = at;
    this.lastClock = Number.isFinite(clock) ? clock : null;
    if (lastAt === null || lastClock === null || this.lastClock === null || !shouldMove) {
      this.endStall();
      return;
    }
    const wall = Math.max(0, at - lastAt);
    const moved = this.lastClock - lastClock;
    if (Math.abs(moved) > JUMP_S) {
      this.endStall();
      return;
    }
    this.playedMs += wall;
    if (moved > 0) {
      this.mediaS += moved;
      this.endStall();
    } else {
      this.stallMs += wall;
    }
  }

  /** It went back to loading after it had started. */
  loading() {
    this.loadings++;
  }

  private endStall() {
    if (this.stallMs >= STALL_MIN_MS) {
      this.stalls++;
      this.stalledMs += this.stallMs;
      this.longestMs = Math.max(this.longestMs, this.stallMs);
    }
    this.stallMs = 0;
  }

  /** The summary to send, once: null after the first call or for a short play. */
  summary(endedBy: PlayEnd, about: { item?: string; ticket?: string } = {}): PlaySummary | null {
    if (this.reported) return null;
    this.reported = true;
    this.endStall();
    if (this.playedMs < PLAY_MIN_MS) return null;
    const played = this.playedMs / 1000;
    const moving = (this.playedMs - this.stalledMs) / 1000;
    return {
      decode: this.decode,
      played_s: round(played, 1),
      stalled_s: round(this.stalledMs / 1000, 1),
      stalls: this.stalls,
      longest_stall_s: round(this.longestMs / 1000, 1),
      loading: this.loadings,
      clock_rate: moving > 0 ? round(this.mediaS / moving, 3) : 0,
      ended_by: endedBy,
      ...(about.item ? { item: about.item } : {}),
      ...(about.ticket ? { ticket: about.ticket } : {}),
    };
  }
}

function round(n: number, places: number): number {
  const f = 10 ** places;
  return Math.round(n * f) / f;
}
