import { act, cleanup, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Client } from '../api/client';
import { setFavorite } from '../api/playback';
import { clearCache, clientMemo, forgetLists, LatestSave, prefetchGet, useCursorList, useGet } from './hooks';

afterEach(cleanup);

function fakeClient(get: (path: string, opts?: { query?: Record<string, unknown> }) => Promise<unknown>): Client {
  return { get: vi.fn(get) } as unknown as Client;
}

function Shows({ client, path, fresh }: { client: Client; path: string; fresh?: boolean }) {
  const g = useGet<{ n: number }>(path, undefined, client, { fresh });
  return <p>{g.loading ? 'loading' : g.error ? 'error ' + g.error : 'n=' + g.data?.n}</p>;
}

describe('useGet', () => {
  it('shows a remembered answer at once and asks again', async () => {
    let n = 1;
    const client = fakeClient(() => Promise.resolve({ n: n++ }));
    const first = render(<Shows client={client} path="/home" />);
    expect(screen.getByText('loading')).toBeTruthy();
    await screen.findByText('n=1');
    first.unmount();

    render(<Shows client={client} path="/home" />);
    // No loading state the second time: the remembered answer, then the new one.
    expect(screen.getByText('n=1')).toBeTruthy();
    await screen.findByText('n=2');
    expect(client.get).toHaveBeenCalledTimes(2);
  });

  it('shares one request between components asking the same thing', async () => {
    const client = fakeClient(() => Promise.resolve({ n: 7 }));
    render(
      <>
        <Shows client={client} path="/genres" />
        <Shows client={client} path="/genres" />
      </>,
    );
    await waitFor(() => expect(screen.getAllByText('n=7')).toHaveLength(2));
    expect(client.get).toHaveBeenCalledTimes(1);
  });

  it('waits for the server when asked for a fresh answer', async () => {
    let n = 1;
    const client = fakeClient(() => Promise.resolve({ n: n++ }));
    render(<Shows client={client} path="/items/a" />).unmount();
    await waitFor(() => expect(client.get).toHaveBeenCalledTimes(1));
    await Promise.resolve();
    render(<Shows client={client} path="/items/a" fresh />);
    expect(screen.getByText('loading')).toBeTruthy();
    await screen.findByText('n=2');
  });

  it('remembers nothing of the admin pages, of a failure, or after clearCache', async () => {
    let n = 1;
    let fail = false;
    const client = fakeClient(() => (fail ? Promise.reject(new Error('gone')) : Promise.resolve({ n: n++ })));
    const admin = render(<Shows client={client} path="/admin/users" />);
    await screen.findByText('n=1');
    admin.unmount();
    const again = render(<Shows client={client} path="/admin/users" />);
    expect(screen.getByText('loading')).toBeTruthy();
    await screen.findByText('n=2');
    again.unmount();

    const home = render(<Shows client={client} path="/home" />);
    await screen.findByText('n=3');
    home.unmount();
    fail = true;
    const failed = render(<Shows client={client} path="/home" />);
    await screen.findByText('error gone');
    failed.unmount();
    fail = false;
    const after = render(<Shows client={client} path="/home" />);
    expect(screen.getByText('loading')).toBeTruthy();
    await screen.findByText('n=4');
    after.unmount();

    clearCache(client);
    render(<Shows client={client} path="/home" />);
    expect(screen.getByText('loading')).toBeTruthy();
  });
});

function List({ client }: { client: Client }) {
  const l = useCursorList('/movies', { sort: 'name' }, 2, client);
  return <p>{l.loading ? 'loading' : l.items.map((i) => i.ref).join(',') + (l.done ? ' done' : '')}</p>;
}

describe('clientMemo', () => {
  it("is one person's: clearCache drops it, and a map held across sign-out isn't the next person's", () => {
    const client = {} as Client;
    const held = clientMemo<string>(client, 'm');
    held.set('a', '1');
    expect(clientMemo<string>(client, 'm').get('a')).toBe('1');
    expect(clientMemo<string>(client, 'other').size).toBe(0);
    clearCache(client);
    held.set('b', '2');
    expect(clientMemo<string>(client, 'm').size).toBe(0);
  });
});

describe('useCursorList', () => {
  it('cancels pending channel pages when the filter changes and when the list closes', () => {
    const get = vi.fn((_path: string, _opts: { signal?: AbortSignal }) => new Promise(() => {}));
    const client = { get } as unknown as Client;
    function Channels({ category }: { category: string }) {
      useCursorList('/channels', { category }, 50, client);
      return null;
    }
    const view = render(<Channels category="first" />);
    view.rerender(<Channels category="second" />);
    expect(get.mock.calls[0]![1].signal?.aborted).toBe(true);
    expect(get.mock.calls[1]![1].signal?.aborted).toBe(false);
    act(() => view.unmount());
    expect(get.mock.calls[1]![1].signal?.aborted).toBe(true);
  });

  it('shows the same pages again without asking', async () => {
    const client = fakeClient(() => Promise.resolve({ items: [{ ref: 'a' }, { ref: 'b' }] }));
    const first = render(<List client={client} />);
    await screen.findByText('a,b done');
    first.unmount();
    render(<List client={client} />);
    expect(screen.getByText('a,b done')).toBeTruthy();
    expect(client.get).toHaveBeenCalledTimes(1);
  });

  it("doesn't keep a page that arrives after sign-out for the next viewer", async () => {
    let answer: (p: unknown) => void = () => {};
    const client = fakeClient(() => new Promise((r) => (answer = r)));
    const first = render(<List client={client} />);
    first.unmount();
    clearCache(client);
    answer({ items: [{ ref: 'theirs' }] });
    await Promise.resolve();
    (client.get as ReturnType<typeof vi.fn>).mockImplementation(() => Promise.resolve({ items: [{ ref: 'mine' }] }));
    render(<List client={client} />);
    await screen.findByText('mine done');
    expect(client.get).toHaveBeenCalledTimes(2);
  });

  it('asks again after a favorite changes, instead of showing the kept pages', async () => {
    let favs = [{ ref: 'a' }, { ref: 'b' }];
    const client = {
      get: vi.fn(() => Promise.resolve({ items: favs })),
      delete: vi.fn(() => Promise.resolve()),
    } as unknown as Client;
    function Favs() {
      const l = useCursorList('/favorites', { kind: 'movie' }, 60, client);
      return <p>{l.loading ? 'loading' : 'favs ' + l.items.map((i) => i.ref).join(',')}</p>;
    }
    const first = render(<Favs />);
    await screen.findByText('favs a,b');
    first.unmount();
    favs = [{ ref: 'b' }];
    await setFavorite('a', false, client);
    expect(client.delete).toHaveBeenCalledWith('/items/a/favorite');
    render(<Favs />);
    await screen.findByText('favs b');
    expect(client.get).toHaveBeenCalledTimes(2);
  });

  it('keeps the pages when the change fails', async () => {
    const client = {
      get: vi.fn(() => Promise.resolve({ items: [{ ref: 'a' }] })),
      put: vi.fn(() => Promise.reject(new Error('down'))),
    } as unknown as Client;
    function Favs() {
      const l = useCursorList('/favorites', {}, 60, client);
      return <p>{l.loading ? 'loading' : 'favs ' + l.items.map((i) => i.ref).join(',')}</p>;
    }
    const first = render(<Favs />);
    await screen.findByText('favs a');
    first.unmount();
    await expect(setFavorite('x', true, client)).rejects.toThrow('down');
    render(<Favs />);
    expect(screen.getByText('favs a')).toBeTruthy();
    expect(client.get).toHaveBeenCalledTimes(1);
  });
});

describe('forgetLists', () => {
  it("drops only the path's lists", async () => {
    const client = fakeClient(() => Promise.resolve({ items: [{ ref: 'a' }, { ref: 'b' }] }));
    const first = render(<List client={client} />);
    await screen.findByText('a,b done');
    first.unmount();
    forgetLists(client, '/favorites');
    render(<List client={client} />);
    expect(screen.getByText('a,b done')).toBeTruthy();
    expect(client.get).toHaveBeenCalledTimes(1);
  });
});

describe('LatestSave', () => {
  it('saves one value at a time, skips one back to what the server has, and answers a failure with the confirmed value', async () => {
    const sent: boolean[] = [];
    const answers: Array<(ok: boolean) => void> = [];
    const failed = vi.fn();
    const s = new LatestSave<boolean>(
      false,
      (v) => {
        sent.push(v);
        return new Promise<void>((resolve, reject) => answers.push((ok) => (ok ? resolve() : reject(new Error('Offline')))));
      },
      failed,
    );
    s.want(true);
    s.want(false);
    expect(sent).toEqual([true]);
    answers.shift()!(true);
    // Saved true, then false is wanted: it goes next.
    await vi.waitFor(() => expect(sent).toEqual([true, false]));
    s.want(true);
    answers.shift()!(false);
    await vi.waitFor(() => expect(failed).toHaveBeenCalledWith(true, expect.any(Error)));
    expect(sent).toEqual([true, false]);
    // Back at what the server has: nothing to send.
    s.want(true);
    await Promise.resolve();
    expect(sent).toEqual([true, false]);
  });
});

describe('prefetchGet', () => {
  it('fills the cache a page reads, which then shows it without asking again', async () => {
    let n = 1;
    const client = fakeClient(() => Promise.resolve({ n: n++ }));
    await expect(prefetchGet('/items/a', client)).resolves.toEqual({ n: 1 });
    // Already remembered: not asked for again.
    await prefetchGet('/items/a', client);
    expect(client.get).toHaveBeenCalledTimes(1);
    const page = render(<Shows client={client} path="/items/a" />);
    expect(screen.getByText('n=1')).toBeTruthy();
    await Promise.resolve();
    expect(client.get).toHaveBeenCalledTimes(1);
    page.unmount();
    // The prefetch counts once: the next visit asks again as usual.
    render(<Shows client={client} path="/items/a" />);
    await screen.findByText('n=2');
    expect(client.get).toHaveBeenCalledTimes(2);
  });

  it('joins a page still waiting for the prefetch', async () => {
    let answer: (v: unknown) => void = () => {};
    const client = fakeClient(() => new Promise((ok) => (answer = ok)));
    void prefetchGet('/items/b', client);
    render(<Shows client={client} path="/items/b" />);
    expect(screen.getByText('loading')).toBeTruthy();
    answer({ n: 3 });
    await screen.findByText('n=3');
    expect(client.get).toHaveBeenCalledTimes(1);
  });

  it('resolves undefined when the GET fails, and the page asks again', async () => {
    let fail = true;
    const client = fakeClient(() => (fail ? Promise.reject(new Error('gone')) : Promise.resolve({ n: 4 })));
    await expect(prefetchGet('/items/c', client)).resolves.toBeUndefined();
    fail = false;
    render(<Shows client={client} path="/items/c" />);
    await screen.findByText('n=4');
  });
});
