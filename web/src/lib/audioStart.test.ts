import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { audioWaiting, boundedResume, guardAudioResume, onAudioRunning, preferPlaybackAudio, RESUME_GRACE_MS, resetAudioStart, resumeAudio } from './audioStart';

/** An AudioContext whose resume() stays pending until the test lets it run, as a muted iPhone's did. */
class FakeAudioContext extends EventTarget {
  static all: FakeAudioContext[] = [];
  state: AudioContextState = 'suspended';
  resumes = 0;
  private pending: (() => void)[] = [];
  constructor(readonly options?: AudioContextOptions) {
    super();
    FakeAudioContext.all.push(this);
  }
  resume(): Promise<void> {
    this.resumes++;
    if (this.state === 'running') return Promise.resolve();
    return new Promise((r) => this.pending.push(r));
  }
  /** The browser lets it run. */
  run() {
    this.state = 'running';
    for (const r of this.pending.splice(0)) r();
    this.dispatchEvent(new Event('statechange'));
  }
  close() {
    this.state = 'closed';
    this.dispatchEvent(new Event('statechange'));
  }
}

describe('the new player audio start', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    FakeAudioContext.all = [];
  });
  afterEach(() => {
    vi.useRealTimers();
    resetAudioStart();
  });

  it("settles a resume that stays pending after the grace, so it can't hold up the picture", async () => {
    const ctx = { state: 'suspended' as AudioContextState };
    let settled = false;
    void boundedResume(ctx, new Promise(() => {})).then(() => (settled = true));
    await vi.advanceTimersByTimeAsync(RESUME_GRACE_MS - 1);
    expect(settled).toBe(false);
    await vi.advanceTimersByTimeAsync(1);
    expect(settled).toBe(true);
  });

  it("answers with the browser's own resume when it comes first, or when the context already runs", async () => {
    const rejected = Promise.reject(new Error('closed'));
    await expect(boundedResume({ state: 'suspended' }, rejected)).rejects.toThrow('closed');
    const own = Promise.resolve();
    expect(boundedResume({ state: 'running' }, own)).toBe(own);
    // A rejection after the grace has nobody waiting: it is not unhandled.
    let reject!: (e: Error) => void;
    const late = boundedResume({ state: 'suspended' }, new Promise((_, r) => (reject = r)));
    await vi.advanceTimersByTimeAsync(RESUME_GRACE_MS);
    await expect(late).resolves.toBeUndefined();
    reject(new Error('too late'));
  });

  it("guards the engine's AudioContext, which plays when it runs and says meanwhile that it waits", async () => {
    const host = { AudioContext: FakeAudioContext as unknown as typeof AudioContext };
    guardAudioResume(host);
    const Guarded = host.AudioContext;
    expect(Guarded).not.toBe(FakeAudioContext);
    // Once only.
    guardAudioResume(host);
    expect(host.AudioContext).toBe(Guarded);
    expect(audioWaiting()).toBe(false);

    // The engine makes its context as it does, and waits on resume() as it starts.
    const ctx = new Guarded({ latencyHint: 'playback', sampleRate: 48000 });
    const fake = FakeAudioContext.all[0]!;
    expect(fake.options).toEqual({ latencyHint: 'playback', sampleRate: 48000 });
    expect(ctx).toBeInstanceOf(FakeAudioContext);
    let started = false;
    void ctx.resume().then(() => (started = true));
    await vi.advanceTimersByTimeAsync(RESUME_GRACE_MS);
    // It went on without sound: the picture isn't held up.
    expect(started).toBe(true);
    expect(audioWaiting()).toBe(true);

    // Each tap asks again; the sound comes in when the browser lets it.
    const running = vi.fn();
    const off = onAudioRunning(running);
    resumeAudio();
    expect(fake.resumes).toBe(2);
    fake.run();
    expect(running).toHaveBeenCalledTimes(1);
    expect(audioWaiting()).toBe(false);
    resumeAudio();
    expect(fake.resumes).toBe(2);
    off();
    fake.close();
    expect(audioWaiting()).toBe(false);
  });

  it('asks Safari to play the audio as playback, past the silent switch', () => {
    const session = { type: 'auto' };
    preferPlaybackAudio({ audioSession: session } as unknown as Navigator);
    expect(session.type).toBe('playback');
    // A choice already made is kept; a browser without it is left alone.
    session.type = 'ambient';
    preferPlaybackAudio({ audioSession: session } as unknown as Navigator);
    expect(session.type).toBe('ambient');
    expect(() => preferPlaybackAudio({} as Navigator)).not.toThrow();
  });
});
