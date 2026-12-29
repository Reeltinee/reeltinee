import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { json, routedFetch } from '../test/fakes';
import { markReadySeen, resetReady } from '../lib/ready';
import { SessionContext, type Session } from '../lib/session';
import { givePrefs } from '../test/prefs';
import { forgetPrefs } from '../lib/prefs';
import { clearCache } from '../lib/hooks';
import { api } from '../api/client';
import { HomePage } from '../pages/Home';
import * as router from '../lib/router';
import { Shell } from './Shell';
import { fixtures } from '../test/profiles';

afterEach(() => {
  act(() => cleanup());
  resetReady();
});

const session: Session = {
  server: null,
  me: { id: 'u1', username: 'ana', display_name: 'Ana', email: '', is_admin: false },
  setMe: () => {},
  signOut: async () => {},
};

function renderShell(path: string) {
  return render(
    <SessionContext.Provider value={session}>
      <Shell path={path}>
        <p>page</p>
      </Shell>
    </SessionContext.Provider>,
  );
}

describe('Shell', () => {
  it('keeps edits on Escape, dismisses an open filter and still backs out elsewhere', () => {
    const back = vi.spyOn(router, 'back').mockImplementation(() => {});
    try {
      const { container } = render(<Shell path="/settings">
        <input value="partial" /><textarea /><select /><input type="search" value="find" />
        <details open><summary>Filter</summary><button>Choice</button></details>
      </Shell>);
      for (const el of container.querySelectorAll('input,textarea,select,details button')) {
        fireEvent.keyDown(el, { key: 'Escape' });
      }
      expect(container.querySelector('details')!.open).toBe(false);
      expect(container.querySelector('input')!.value).toBe('partial');
      expect(back).not.toHaveBeenCalled();
      fireEvent.keyDown(screen.getByRole('main'), { key: 'Escape' });
      expect(back).toHaveBeenCalledOnce();
    } finally { back.mockRestore(); }
  });

  it('keeps each destination on the phone dock, including Search and Saved', () => {
    renderShell('/');
    const tabs = screen.getByRole('navigation', { name: 'Main' });
    expect(within(tabs).getAllByRole('link').map((a) => [a.textContent, a.getAttribute('href')])).toEqual([
      ['Home', '/'], ['Live TV', '/live'], ['Movies', '/movies'], ['Shows', '/series'], ['Saved', '/favorites'], ['Search', '/search'],
    ]);
    expect(screen.getByRole('link', { name: 'Settings' }).getAttribute('href')).toBe('/settings');
    expect(screen.getByRole('link', { name: 'Home' }).getAttribute('aria-current')).toBe('page');
    expect(screen.getByRole('main').textContent).toContain('page');
  });

  it.each([
    ['/movies/src:m1', 'Movies'], ['/series/src:s1', 'Shows'], ['/series', 'Shows'],
    ['/collections/src:bs1', 'Movies'], ['/favorites', 'Saved'], ['/channels', 'Live TV'],
    ['/sports', 'Live TV'], ['/recordings', 'Live TV'], ['/search', 'Search'],
  ])('keeps the parent selected at %s without a bar over the picture', (path, name) => {
    const { container } = renderShell(path);
    expect(container.querySelector('a[aria-current=page]')?.textContent).toBe(name);
    expect(container.querySelector('header')).toBeNull();
    expect(screen.queryByRole('link', { name: 'Sports' })).toBeNull();
  });

  it('keeps the wordmark and account tools on Home and Settings', () => {
    for (const path of ['/', '/settings', '/settings/live']) {
      renderShell(path);
      expect(screen.getByRole('link', { name: 'Reeltinee, Home' }).getAttribute('href')).toBe('/');
      expect(screen.getByRole('link', { name: 'Settings' }).getAttribute('href')).toBe('/settings');
      cleanup();
    }
  });
});

describe('Shell, Ready for you badge', () => {
  function withReady(path: string, unseen: number | null) {
    const f = routedFetch({
      'GET /api/v1/home': () => json(200, { rows: [{ id: 'ready_for_you', items: Array.from({ length: 12 }, (_, i) => ({
        ref: 'm' + i, title: 'Film ' + i, kind: 'movie', ready: { id: String(i) },
      })) }] }),
      'GET /api/v1/movies': () => json(200, { items: [{ ref: 'one', title: 'One', kind: 'movie' }] }),
      'GET /api/v1/series': () => json(200, { items: [] }),
      'GET /api/v1/channels': () => json(200, { items: [] }),
      'GET /api/v1/dvr': () => json(200, { enabled: false }),
      'GET /api/v1/library/landing': () => json(200, { collections: [], genres: [], decades: [] }),
      'GET /api/v1/me/notifications': () => (unseen === null ? json(404, { error: { code: 'not_found' } }) : json(200, { unseen, items: Array.from({ length: unseen }, (_, i) => ({ id: String(i), seen: false })), push: false })),
      'POST /api/v1/me/notifications/seen': () => new Response(null, { status: 204 }),
    });
    render(
      <SessionContext.Provider value={session}>
        <Shell path={path}>
          {path === '/' ? <HomePage client={f.client} /> : <p>page</p>}
        </Shell>
      </SessionContext.Provider>,
    );
    return f;
  }

  it.each(['/', '/search'])('keeps Saved on %s for an unstarted recording with Home rows hidden', async path => {
    const f = routedFetch({
      'GET /api/v1/home': () => json(200, { rows: [
        { id: 'recordings', items: [{ ref: 'done', kind: 'recording', title: 'News' }] },
      ] }),
      'GET /api/v1/*': () => json(200, { items: [] }),
    });
    await givePrefs({ home_rows: [{ id: 'continue_watching', hidden: true }, { id: 'ready_for_you', hidden: true }] });
    vi.stubGlobal('matchMedia', () => ({ matches: true }));
    vi.stubGlobal('fetch', f.fetch);
    clearCache(api);
    try {
      render(<Shell path={path}>{path === '/' ? <HomePage /> : <p>Search</p>}</Shell>);
      const dock = screen.getByRole('navigation', { name: 'Main' });
      await waitFor(() => expect(within(dock).getAllByRole('link').map(a => a.textContent)).toEqual(['Home', 'Saved', 'Search']));
      await waitFor(() => expect(f.calls.some(c => c.url.endsWith('/home'))).toBe(true));
      await act(async () => {});
      expect(within(dock).getByRole('link', { name: 'Saved' })).toBeTruthy();
      if (path === '/') expect(within(screen.getByRole('main')).getByRole('link', { name: 'Saved' })).toBeTruthy();
      expect(screen.queryByText(/Nothing to watch yet/)).toBeNull();
    } finally {
      cleanup();
      vi.unstubAllGlobals();
      forgetPrefs();
      clearCache(api);
    }
  });

  it('keeps only the dock destinations Home has tiles for', async () => {
    withReady('/', 0);
    const dock = screen.getByRole('navigation', { name: 'Main' });
    await waitFor(() => expect(within(dock).getAllByRole('link').map(a => a.textContent)).toEqual(['Home', 'Movies', 'Saved', 'Search']));
  });

  it('shows the unseen count on Suggestions, 9+ above nine, and clears when Suggestions marks it seen', async () => {
    const f = withReady('/', 15);
    expect((await screen.findByRole('link', { name: /Suggestions, 12 new for you/ })).textContent).toContain('9+');
    expect(f.calls.some((c) => c.method === 'POST')).toBe(false);
    act(() => markReadySeen(f.client));
    await waitFor(() => expect(screen.queryByRole('link', { name: /new for you/ })).toBeNull());
    expect(f.calls.some((c) => c.method === 'POST' && c.url === '/api/v1/me/notifications/seen')).toBe(true);
  });

  it('draws no badge on the dock, with nothing unseen, or with an older server', async () => {
    withReady('/movies', 3);
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.queryByRole('link', { name: /new for you/ })).toBeNull();
    cleanup();
    resetReady();
    withReady('/', 0);
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.queryByRole('link', { name: /new for you/ })).toBeNull();
    cleanup();
    resetReady();
    const f = withReady('/', null);
    await waitFor(() => expect(f.calls.filter((c) => c.url.endsWith('notifications')).length).toBe(1));
    expect(screen.queryByRole('link', { name: /new for you/ })).toBeNull();
  });
});

describe('Shell with profiles', () => {
  it('puts the active profile’s avatar and first name beside the gear, only with the capability', async () => {
    const on: Session = { ...session, server: fixtures.server(), me: fixtures.meGrownUp() };
    render(
      <SessionContext.Provider value={on}>
        <Shell path="/">
          <p>page</p>
        </Shell>
      </SessionContext.Provider>,
    );
    expect(screen.getAllByRole('button', { name: 'Sam, profile menu' })).toHaveLength(1);
    act(() => cleanup());
    render(
      <SessionContext.Provider value={{ ...on, server: fixtures.serverOff() }}>
        <Shell path="/">
          <p>page</p>
        </Shell>
      </SessionContext.Provider>,
    );
    expect(screen.queryByRole('button', { name: /profile menu/ })).toBeNull();
  });
});

it('handles Back on an unfocused guide and remote keys inside it without eating edits or repeats', () => {
  const back = vi.spyOn(router, 'back').mockImplementation(() => {});
  try {
    render(<Shell path="/channels"><input /><button>Now</button></Shell>);
    const now = screen.getByText('Now');
    fireEvent.keyDown(document.body, { key: 'Escape' });
    expect(back).toHaveBeenCalledOnce();
    expect(fireEvent.keyDown(now, { key: 'GoBack' })).toBe(false);
    fireEvent.keyDown(now, { keyCode: 10009 });
    fireEvent.keyDown(now, { key: 'GoBack', repeat: true });
    fireEvent.keyDown(screen.getByRole('textbox'), { key: 'Backspace' });
    expect(back).toHaveBeenCalledTimes(3);
  } finally { back.mockRestore(); }
});
