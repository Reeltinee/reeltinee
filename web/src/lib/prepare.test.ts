import { afterEach, describe, expect, it, vi } from 'vitest';
import { PREPARED_MS, preparePlay, resetPrepared } from './prepare';
import type { Client } from '../api/client';

vi.mock('./deviceProfile', () => ({ measureProfile: () => Promise.resolve('chrome') }));

function client() {
  const post = vi.fn((_path: string, _body?: unknown) => Promise.resolve({ prepared: true }));
  return { c: { post } as unknown as Client, post };
}

describe('preparePlay', () => {
  afterEach(() => resetPrepared());

  it('asks the server once per item while the prepare stands', async () => {
    const { c, post } = client();
    expect(preparePlay('a', c, 1000)).toBe(true);
    expect(preparePlay('a', c, 5000)).toBe(false);
    await vi.waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect(post.mock.calls[0]?.[0]).toBe('/playback/prepare');
    expect(post.mock.calls[0]?.[1]).toMatchObject({ item: 'a', start_ms: 0, profile: 'chrome', client: 'web' });
    expect(preparePlay('a', c, 1000 + PREPARED_MS)).toBe(true);
  });

  it('starts at most two a second', () => {
    const { c } = client();
    expect(preparePlay('a', c, 0)).toBe(true);
    expect(preparePlay('b', c, 100)).toBe(true);
    expect(preparePlay('c', c, 200)).toBe(false);
    expect(preparePlay('c', c, 1100)).toBe(true);
  });

  it('sends nothing on data saver', () => {
    const { c, post } = client();
    Object.defineProperty(navigator, 'connection', { value: { saveData: true }, configurable: true });
    try {
      expect(preparePlay('a', c, 0)).toBe(false);
      expect(post).not.toHaveBeenCalled();
    } finally {
      Object.defineProperty(navigator, 'connection', { value: undefined, configurable: true });
    }
  });
});
