import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, describe, expect, it } from 'vitest';
import { json, routedFetch } from '../test/fakes';
import { markReadySeen, resetReady } from '../lib/ready';
import { SessionContext, type Session } from '../lib/session';
import { fullBleed, Shell } from './Shell';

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
  it('has a tab bar of Home, Live TV and Library, Library current on a title page', () => {
    renderShell('/movies/src:m1');
    const [top, tabs] = screen.getAllByRole('navigation', { name: 'Main' });
    expect(within(tabs!).getAllByRole('link').map((a) => a.textContent)).toEqual(['Home', 'Live TV', 'Library']);
    expect(within(tabs!).getByRole('link', { name: 'Library' }).getAttribute('aria-current')).toBe('page');
    expect(within(tabs!).getByRole('link', { name: 'Library' }).getAttribute('href')).toBe('/library');
    expect(within(top!).getByRole('link', { name: 'Home' }).getAttribute('href')).toBe('/');
    expect(within(top!).getByRole('link', { name: 'Live TV' }).getAttribute('href')).toBe('/channels');
    expect(within(top!).getByRole('link', { name: 'Settings' }).getAttribute('href')).toBe('/settings');
    expect(within(top!).getByRole('link', { name: 'Search' }).getAttribute('href')).toBe('/search');
    expect(screen.getByRole('main').textContent).toContain('page');
  });

  it('marks Home on home', () => {
    renderShell('/');
    const tabs = screen.getAllByRole('navigation', { name: 'Main' }).at(-1)!;
    expect(within(tabs).getByRole('link', { name: 'Home' }).getAttribute('aria-current')).toBe('page');
    expect(within(tabs).getByRole('link', { name: 'Library' }).getAttribute('aria-current')).toBeNull();
  });

  it('marks Live TV on the guide and draws the top bar solid above the page', () => {
    renderShell('/channels');
    const [top] = screen.getAllByRole('navigation', { name: 'Main' });
    expect(within(top!).getByRole('link', { name: 'Live TV' }).getAttribute('aria-current')).toBe('page');
    // Not full bleed: the bar sits before the main area, not inside it.
    expect(within(screen.getByRole('main')).queryByRole('navigation')).toBeNull();
  });

  it('keeps Sports inside Live TV on every screen size: no top-bar tab, Live TV current on /sports', () => {
    renderShell('/sports');
    const [top, tabs] = screen.getAllByRole('navigation', { name: 'Main' });
    expect(within(top!).queryByRole('link', { name: 'Sports' })).toBeNull();
    expect(within(top!).getByRole('link', { name: 'Live TV' }).getAttribute('aria-current')).toBe('page');
    expect(within(tabs!).getByRole('link', { name: 'Live TV' }).getAttribute('aria-current')).toBe('page');
  });

  it('lays the top bar over a full-bleed page and turns it solid on scrolling', () => {
    renderShell('/');
    const main = screen.getByRole('main');
    const bar = within(main).getByRole('navigation', { name: 'Main' }).closest('header')!;
    expect(bar.className).toContain('from-ink/70');
    main.scrollTop = 200;
    fireEvent.scroll(main);
    expect(bar.className).toContain('bg-ink/95');
  });

  it('starts the next full-bleed page clear after passing through a page without the overlay', () => {
    const r = renderShell('/');
    let main = screen.getByRole('main');
    main.scrollTop = 200;
    fireEvent.scroll(main);
    const wrap = (path: string) => (
      <SessionContext.Provider value={session}>
        <Shell path={path}>
          <p>page</p>
        </Shell>
      </SessionContext.Provider>
    );
    r.rerender(wrap('/channels'));
    main = screen.getByRole('main');
    main.scrollTop = 0;
    fireEvent.scroll(main);
    r.rerender(wrap('/library'));
    const bar = within(screen.getByRole('main')).getByRole('navigation', { name: 'Main' }).closest('header')!;
    expect(bar.className).toContain('from-ink/70');
  });

  it("gives Live TV, Recordings and Settings a phone's header: the wordmark, search and the avatar", () => {
    for (const path of ['/channels', '/recordings', '/settings/playback']) {
      renderShell(path);
      const main = screen.getByRole('main');
      // The phone's header sits above the main area, beside the (wide-screen) top bar.
      const homes = screen.getAllByRole('link', { name: 'Reeltinee, Home' }).filter((a) => !main.contains(a));
      expect(homes).toHaveLength(2);
      const settings = screen.getAllByRole('link', { name: 'Settings' });
      expect(settings).toHaveLength(2);
      expect(settings.every((a) => a.getAttribute('href') === '/settings')).toBe(true);
      expect(settings[0]!.getAttribute('aria-current')).toBe(path.startsWith('/settings') ? 'page' : null);
      expect(screen.getAllByRole('link', { name: 'Search' })).toHaveLength(2);
      act(() => cleanup());
    }
    // A title page has back and its title instead.
    renderShell('/movies/src:m1');
    expect(screen.getAllByRole('link', { name: 'Settings' })).toHaveLength(1);
  });

  it('knows which pages are full bleed', () => {
    expect(fullBleed('/')).toBe(true);
    expect(fullBleed('/library')).toBe(true);
    expect(fullBleed('/series/src:s1')).toBe(true);
    expect(fullBleed('/movies')).toBe(false);
    expect(fullBleed('/channels')).toBe(false);
  });
});

describe('Shell, Ready for you badge', () => {
  function withReady(path: string, unseen: number | null) {
    const f = routedFetch({
      'GET /api/v1/me/notifications': () => (unseen === null ? json(404, { error: { code: 'not_found' } }) : json(200, { unseen, items: [], push: false })),
      'POST /api/v1/me/notifications/seen': () => new Response(null, { status: 204 }),
    });
    render(
      <SessionContext.Provider value={session}>
        <Shell path={path} client={f.client}>
          <p>page</p>
        </Shell>
      </SessionContext.Provider>,
    );
    return f;
  }

  it('shows the unseen count on the Home tab away from Home, 9+ above nine, and clears when Home marks it seen', async () => {
    const f = withReady('/channels', 12);
    const tabs = () => screen.getAllByRole('navigation', { name: 'Main' }).at(-1)!;
    await waitFor(() => expect(within(tabs()).getByRole('link', { name: 'Home, 12 new for you' }).textContent).toContain('9+'));
    act(() => markReadySeen(f.client));
    await waitFor(() => expect(within(tabs()).getByRole('link', { name: 'Home' }).textContent).toBe('Home'));
    expect(f.calls.some((c) => c.method === 'POST' && c.url === '/api/v1/me/notifications/seen')).toBe(true);
  });

  it('draws no badge on Home itself, with nothing unseen, or with an older server', async () => {
    withReady('/', 3);
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.queryByRole('link', { name: /new for you/ })).toBeNull();
    cleanup();
    resetReady();
    withReady('/library', 0);
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.queryByRole('link', { name: /new for you/ })).toBeNull();
    cleanup();
    resetReady();
    const f = withReady('/library', null);
    await waitFor(() => expect(f.calls.length).toBe(1));
    expect(screen.queryByRole('link', { name: /new for you/ })).toBeNull();
  });
});
