import { act, cleanup, fireEvent, render, screen } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '../api/client';
import { MovieDetail } from '../pages/Detail';

afterEach(() => {
  act(() => cleanup());
  vi.restoreAllMocks();
});

const source = { id: 'src', name: 'Streams', kind: 'aiostreams' };
const film = (keep: boolean) => ({ ref: 'src:f1', kind: 'movie', title: 'A Film', source, keep });

/** Answers api.get by path (an Error is thrown); anything else is an empty list. */
function answer(routes: Record<string, unknown>) {
  return vi.spyOn(api, 'get').mockImplementation(async (path: string) => {
    if (path in routes) {
      const v = routes[path];
      if (v instanceof Error) throw v;
      return v;
    }
    return { items: [] };
  });
}

describe('Keep in the library', () => {
  it('asks once and shows the request', async () => {
    answer({ '/items/src%3Af1': film(true), '/items/src%3Af1/keep': { state: 'none' } });
    const post = vi.spyOn(api, 'post').mockResolvedValue({ state: 'requested' });
    render(<MovieDetail ref_="src:f1" />);

    fireEvent.click(await screen.findByRole('button', { name: 'Keep in the library' }));
    expect(await screen.findByText('Requested')).toBeTruthy();
    expect(post).toHaveBeenCalledWith('/items/src%3Af1/keep');
    expect(screen.queryByRole('button', { name: 'Keep in the library' })).toBeNull();
  });

  it('says when it waits for a release', async () => {
    answer({ '/items/src%3Af1': film(true), '/items/src%3Af1/keep': { state: 'waiting', release: '2099-01-12' } });
    render(<MovieDetail ref_="src:f1" />);
    expect(await screen.findByText('Waiting for a release')).toBeTruthy();
    expect(screen.getByText('Requested. A copy is expected Jan 12, 2099.')).toBeTruthy();
  });

  it('says when it is in the library', async () => {
    answer({ '/items/src%3Af1': film(true), '/items/src%3Af1/keep': { state: 'available' } });
    render(<MovieDetail ref_="src:f1" />);
    expect(await screen.findByText('In the library')).toBeTruthy();
    expect(screen.queryByRole('button', { name: /Keep/ })).toBeNull();
  });

  it('is absent unless the details offer it', async () => {
    // Another title: the page keeps details it has fetched.
    const get = answer({ '/items/src%3Af2': { ...film(false), ref: 'src:f2' } });
    render(<MovieDetail ref_="src:f2" />);
    await screen.findByRole('button', { name: /Favorite/ });
    expect(get.mock.calls.some(([p]) => String(p).endsWith('/keep'))).toBe(false);
  });

  it('tells a member without an account, and a spent limit', async () => {
    answer({
      '/items/src%3Af1': film(true),
      '/items/src%3Af1/keep': new ApiError(403, 'keep_no_account', 'no'),
    });
    render(<MovieDetail ref_="src:f1" />);
    expect(await screen.findByText("Requests aren't set up for your account yet.")).toBeTruthy();
    act(() => cleanup());

    answer({ '/items/src%3Af1': film(true), '/items/src%3Af1/keep': { state: 'none' } });
    vi.spyOn(api, 'post').mockRejectedValue(new ApiError(429, 'keep_quota', 'limit'));
    render(<MovieDetail ref_="src:f1" />);
    fireEvent.click(await screen.findByRole('button', { name: 'Keep in the library' }));
    expect((await screen.findByRole('alert')).textContent).toContain('request limit');
  });

  it('stays out of the way when requests are down', async () => {
    answer({ '/items/src%3Af1': film(true), '/items/src%3Af1/keep': new ApiError(502, 'keep_unavailable', 'down') });
    render(<MovieDetail ref_="src:f1" />);
    await screen.findByRole('button', { name: /Favorite/ });
    expect(screen.queryByLabelText('Keep in the library')).toBeNull();
  });
});
