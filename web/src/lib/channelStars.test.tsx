import { act, renderHook, waitFor } from '@testing-library/preact';
import { describe, expect, it } from 'vitest';
import type { Item } from '../api/types';
import { json, noContent, routedFetch } from '../test/fakes';
import { useChannelStars } from './channelStars';

const source = { id: 'src', name: 'Tuner', kind: 'hdhr' };
const chan = (n: number): Item => ({ ref: `src:c${n}`, kind: 'channel', title: `Channel ${n}`, number: n, source });
const film: Item = { ref: 'src:m1', kind: 'movie', title: 'Film', source };

describe('useChannelStars', () => {
  it('reads every page before any star is known', async () => {
    let release = () => {};
    const held = new Promise<void>((ok) => (release = ok));
    const f = routedFetch({
      'GET /api/v1/favorites': async (c) => {
        if (!c.url.includes('cursor=')) return json(200, { items: [chan(1), film], next: '500' });
        await held;
        return json(200, { items: [chan(2)] });
      },
    });
    const { result } = renderHook(() => useChannelStars(f.client));
    await waitFor(() => expect(f.calls).toHaveLength(2));
    expect(f.calls[1]!.url).toBe('/api/v1/favorites?kind=channel&limit=500&cursor=500');
    expect(result.current.ready).toBe(false);
    expect(result.current.arranged).toBeNull();
    release();
    await waitFor(() => expect(result.current.ready).toBe(true));
    expect([...result.current.arranged!]).toEqual(['src:c1', 'src:c2']);
  });

  it('shows a star at once, and arranges by it only in a new view', async () => {
    const f = routedFetch({
      'GET /api/v1/favorites': () => json(200, { items: [chan(1)] }),
      'PUT /api/v1/items/*': () => noContent(),
      'DELETE /api/v1/items/*': () => noContent(),
    });
    const { result, rerender } = renderHook(({ view }) => useChannelStars(f.client, view), { initialProps: { view: '' } });
    await waitFor(() => expect(result.current.ready).toBe(true));
    act(() => result.current.star('src:c2', true, 'Channel 2'));
    act(() => result.current.star('src:c1', false, 'Channel 1'));
    expect([result.current.has('src:c1'), result.current.has('src:c2')]).toEqual([false, true]);
    expect([...result.current.arranged!]).toEqual(['src:c1']);
    await waitFor(() => expect(f.calls.map((c) => c.method)).toEqual(['GET', 'PUT', 'DELETE']));
    rerender({ view: 'news' });
    expect([...result.current.arranged!]).toEqual(['src:c2']);
  });

  it('puts the star back and names the channel when the save fails', async () => {
    const f = routedFetch({
      'GET /api/v1/favorites': () => json(200, { items: [] }),
      'PUT /api/v1/items/*': () => json(500, { error: { code: 'internal', message: 'internal error' } }),
    });
    const { result } = renderHook(() => useChannelStars(f.client));
    await waitFor(() => expect(result.current.ready).toBe(true));
    act(() => result.current.star('src:c2', true, 'Channel 2'));
    expect(result.current.has('src:c2')).toBe(true);
    await waitFor(() => expect(result.current.has('src:c2')).toBe(false));
    expect(result.current.saveError).toBe('The star for Channel 2 was not saved. Something went wrong on the server. Try again in a moment.');
  });

  it('says when the favorites cannot be read, and asks again', async () => {
    let down = true;
    const f = routedFetch({
      'GET /api/v1/favorites': () => (down ? json(500, { error: { code: 'internal', message: 'internal error' } }) : json(200, { items: [chan(1)] })),
    });
    const { result } = renderHook(() => useChannelStars(f.client));
    await waitFor(() => expect(result.current.loadError).not.toBe(''));
    expect(result.current.ready).toBe(false);
    down = false;
    act(() => result.current.retry());
    await waitFor(() => expect(result.current.ready).toBe(true));
    expect(result.current.loadError).toBe('');
    expect(result.current.has('src:c1')).toBe(true);
  });

  it('says when reading them again fails, and keeps the ones remembered', async () => {
    let down = false;
    const f = routedFetch({
      'GET /api/v1/favorites': () => (down ? json(500, { error: { code: 'internal', message: 'internal error' } }) : json(200, { items: [chan(1)] })),
    });
    const before = renderHook(() => useChannelStars(f.client));
    await waitFor(() => expect(before.result.current.ready).toBe(true));
    before.unmount();
    down = true;
    const { result } = renderHook(() => useChannelStars(f.client));
    expect(result.current.has('src:c1')).toBe(true);
    await waitFor(() => expect(result.current.loadError).not.toBe(''));
    expect(result.current.has('src:c1')).toBe(true);
    down = false;
    act(() => result.current.retry());
    await waitFor(() => expect(result.current.loadError).toBe(''));
  });
});
