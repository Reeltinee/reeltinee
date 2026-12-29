import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Me } from '../api/types';
import { forgetPrefs } from '../lib/prefs';
import { SessionContext } from '../lib/session';
import { HomePage } from '../pages/Home';
import { json, routedFetch } from '../test/fakes';
import { givePrefs } from '../test/prefs';
import { wantsFirstRun } from './FirstRun';

afterEach(() => {
  act(() => cleanup());
  forgetPrefs();
  vi.restoreAllMocks();
  localStorage.clear();
});

const source = { id: 'src', name: 'TV', kind: 'fake' };
const channel = (ref: string, title: string) => ({ ref, kind: 'channel', title, source });
const ME: Me = { id: 'u1', username: 'ann', display_name: 'Ann', email: '', is_admin: false, new_member: true };

function routes(homeRows: unknown[] = [], prefsStatus = 200) {
  return routedFetch({
    'GET /api/v1/home': () => json(200, { rows: homeRows }),
    'GET /api/v1/guide': () =>
      json(200, {
        from: '',
        to: '',
        channels: [
          { channel: channel('src:c1', 'CBS'), programmes: [] },
          { channel: channel('src:c2', 'ABC'), programmes: [] },
          { channel: channel('src:c3', 'PBS Kids'), programmes: [] },
        ],
      }),
    'GET /api/v1/channels/*': () => json(404, { error: 'not found' }),
    'PUT /api/v1/items/*': () => new Response(null, { status: 204 }),
    'PATCH /api/v1/me/preferences': (c) => (prefsStatus === 200 ? json(200, c.body) : json(prefsStatus, { error: { code: 'internal', message: 'internal error' } })),
  });
}

function renderHome(f: ReturnType<typeof routes>, me: Me = ME) {
  return render(
    <SessionContext.Provider value={{ server: null, me, setMe: () => {}, signOut: async () => {} }}>
      <HomePage client={f.client} />
    </SessionContext.Provider>,
  );
}

describe('first run', () => {
  it('is offered once preferences load, to a new member with no favorite channels who has not done it, never to a kids profile', () => {
    const fresh = { new_member: true };
    expect(wantsFirstRun({ first_run_done: false }, true, fresh, 0)).toBe(true);
    expect(wantsFirstRun({ first_run_done: false }, false, fresh, 0)).toBe(false);
    expect(wantsFirstRun({ first_run_done: true }, true, fresh, 0)).toBe(false);
    expect(wantsFirstRun({ first_run_done: false }, true, { new_member: true, kids: true }, 0)).toBe(false);
    expect(wantsFirstRun({ first_run_done: false }, true, fresh, 2)).toBe(false);
    // Someone who has watched before the release isn't welcomed as new.
    expect(wantsFirstRun({ first_run_done: false }, true, {}, 0)).toBe(false);
    expect(wantsFirstRun({ first_run_done: false }, true, null, 0)).toBe(false);
  });

  it('searches beyond the guide cursor and keeps picks from both lists', async () => {
    await givePrefs();
    const f = routedFetch({
      'GET /api/v1/home': () => json(200, { rows: [] }),
      'GET /api/v1/guide': () => json(200, { channels: [{ channel: channel('first', 'News') }], next: '500' }),
      'GET /api/v1/search': () => json(200, { items: [channel('later', 'Sports')] }),
    });
    renderHome(f);
    fireEvent.click(await screen.findByRole('checkbox', { name: 'News' }));
    const input = screen.getByRole('searchbox', { name: 'Find a channel' });
    fireEvent.input(input, { target: { value: 'Sports' } });
    fireEvent.click(await screen.findByRole('checkbox', { name: 'Sports' }));
    expect(f.calls.find(c => c.url.includes('/search?'))?.url).toContain('q=Sports&kinds=channel');
    fireEvent.input(input, { target: { value: '' } });
    screen.getByText('2 channels picked');
    expect((screen.getByRole('checkbox', { name: 'News' }) as HTMLInputElement).checked).toBe(true);
  });

  it('starts at the heading, and Back on a later step goes back a step, not out', async () => {
    await givePrefs();
    const f = routes();
    renderHome(f);
    const welcome = await screen.findByRole('heading', { name: 'Welcome to Reeltinee' });
    await waitFor(() => expect(document.activeElement).toBe(welcome));
    await screen.findByRole('checkbox', { name: 'CBS' });
    fireEvent.click(screen.getByRole('checkbox', { name: 'CBS' }));
    fireEvent.click(screen.getByRole('button', { name: 'Next' }));
    const subs = await screen.findByRole('heading', { name: 'Subtitles' });
    fireEvent(subs.closest('dialog')!, new Event('cancel', { cancelable: true }));
    await screen.findByRole('heading', { name: 'Welcome to Reeltinee' });
    expect((screen.getByRole('checkbox', { name: 'CBS' }) as HTMLInputElement).checked).toBe(true);
    expect(f.calls.some((c) => c.method === 'PATCH')).toBe(false);
  });

  it("stays open saying so when the save fails", async () => {
    await givePrefs();
    const f = routes([], 500);
    renderHome(f);
    fireEvent.click(await screen.findByRole('button', { name: 'Skip setup' }));
    expect((await screen.findByRole('alert')).textContent).toContain("didn't save");
    expect(screen.getByRole('heading', { name: 'Welcome to Reeltinee' })).not.toBeNull();
  });

  it('picks favorite channels and a subtitle language, then marks it done', async () => {
    await givePrefs();
    const f = routes();
    renderHome(f);

    await screen.findByRole('heading', { name: 'Welcome to Reeltinee' });
    await screen.findByRole('checkbox', { name: 'CBS' });
    const find = screen.getByRole('searchbox', { name: 'Find a channel' });
    fireEvent.input(find, { target: { value: 'bs' } });
    expect(screen.queryByRole('checkbox', { name: 'PBS Kids' })).not.toBeNull();
    expect(screen.queryByRole('checkbox', { name: 'ABC' })).toBeNull();
    fireEvent.click(screen.getByRole('checkbox', { name: 'CBS' }));
    fireEvent.input(find, { target: { value: '' } });
    fireEvent.click(screen.getByRole('checkbox', { name: 'ABC' }));
    screen.getByText('2 channels picked');
    fireEvent.click(screen.getByRole('button', { name: 'Next' }));

    await screen.findByRole('heading', { name: 'Subtitles' });
    fireEvent.change(screen.getByRole('combobox', { name: 'Subtitle language' }), { target: { value: 'spa' } });
    fireEvent.click(screen.getByRole('button', { name: 'Next' }));

    await screen.findByRole('heading', { name: "You're all set" });
    fireEvent.click(screen.getByRole('button', { name: 'Start watching' }));

    await waitFor(() => expect(screen.queryByRole('heading', { name: "You're all set" })).toBeNull());
    const puts = f.calls.filter((c) => c.method === 'PUT').map((c) => decodeURIComponent(c.url));
    expect(puts.sort()).toEqual(['/api/v1/items/src:c1/favorite', '/api/v1/items/src:c2/favorite']);
    const patch = f.calls.find((c) => c.method === 'PATCH');
    expect(patch?.body).toEqual({ subtitles: 'on', subtitle_language: 'spa', first_run_done: true });
  });

  it('skipping marks it done and changes nothing else', async () => {
    await givePrefs();
    const f = routes();
    renderHome(f);
    fireEvent.click(await screen.findByRole('button', { name: 'Skip setup' }));
    await waitFor(() => expect(screen.queryByRole('heading', { name: 'Welcome to Reeltinee' })).toBeNull());
    expect(f.calls.filter((c) => c.method === 'PUT')).toEqual([]);
    expect(f.calls.find((c) => c.method === 'PATCH')?.body).toEqual({ first_run_done: true });
  });

  it('is not offered once done, or to someone who already has favorite channels', async () => {
    await givePrefs({ first_run_done: true });
    const f = routes();
    renderHome(f);
    await waitFor(() => expect(f.calls.some((c) => c.url.startsWith('/api/v1/home'))).toBe(true));
    expect(screen.queryByRole('heading', { name: 'Welcome to Reeltinee' })).toBeNull();
    act(() => cleanup());

    await givePrefs();
    const g = routes([{ id: 'favorites', title: 'Favorites', items: [channel('src:c1', 'CBS')] }]);
    renderHome(g);
    await waitFor(() => expect(g.calls.some((c) => c.url.startsWith('/api/v1/home'))).toBe(true));
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.queryByRole('heading', { name: 'Welcome to Reeltinee' })).toBeNull();
    expect(g.calls.some((c) => c.url.startsWith('/api/v1/guide'))).toBe(false);
  });
});

describe('library notice', () => {
  it("tells a member whose library isn't linked, and an admin where to link it", async () => {
    await givePrefs({ first_run_done: true });
    renderHome(routes(), { ...ME, library: 'not_connected' });
    const notice = await screen.findByText("Your library isn't connected yet");
    expect(notice.closest('[role=status]')?.textContent).toContain("once your server's admin links your account");
    act(() => cleanup());

    renderHome(routes(), { ...ME, is_admin: true, library: 'not_connected' });
    expect((await screen.findByRole('link', { name: 'Settings → Sources' })).getAttribute('href')).toBe('/settings/sources');
    act(() => cleanup());

    renderHome(routes(), { ...ME, library: 'connected' });
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.queryByText("Your library isn't connected yet")).toBeNull();
  });
});
