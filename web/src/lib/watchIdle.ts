import { useEffect, useState } from 'preact/hooks';

export const WATCH_IDLE_MS = 4 * 60 * 60_000;
export const WATCH_AUTOPLAY_LIMIT = 3;
export const WATCH_COUNTDOWN_MS = 60_000;

export class WatchIdle {
  private lastInput: number;
  private episodes = 0;
  private stopAt: number | null = null;

  constructor(now = Date.now()) {
    this.lastInput = now;
  }

  input(now: number) {
    this.lastInput = now;
    this.episodes = 0;
  }

  autoplay() {
    this.episodes++;
  }

  keepWatching(now: number) {
    this.stopAt = null;
    this.input(now);
  }

  countdown(now: number, live: boolean): number | null {
    if (this.stopAt === null && (now - this.lastInput >= WATCH_IDLE_MS || (!live && this.episodes >= WATCH_AUTOPLAY_LIMIT))) {
      this.stopAt = now + WATCH_COUNTDOWN_MS;
    }
    return this.stopAt === null ? null : Math.max(0, Math.ceil((this.stopAt - now) / 1000));
  }
}

const INPUT_EVENTS = ['keydown', 'pointermove', 'pointerdown', 'touchstart', 'wheel', 'click'] as const;

export function useWatchIdle(timer: WatchIdle, enabled: boolean, live: boolean, pipWindow?: Window) {
  const [left, setLeft] = useState<number | null>(null);
  useEffect(() => {
    const input = () => timer.input(Date.now());
    const targets = pipWindow ? [window, pipWindow] : [window];
    for (const target of targets) {
      for (const event of INPUT_EVENTS) target.addEventListener(event, input, { capture: true, passive: true });
    }
    return () => {
      for (const target of targets) {
        for (const event of INPUT_EVENTS) target.removeEventListener(event, input, true);
      }
    };
  }, [timer, pipWindow]);
  useEffect(() => {
    if (!enabled) return;
    const check = () => setLeft(timer.countdown(Date.now(), live));
    check();
    const interval = setInterval(check, 1000);
    return () => clearInterval(interval);
  }, [enabled, live, timer]);
  return [left, () => {
    timer.keepWatching(Date.now());
    setLeft(null);
  }] as const;
}
