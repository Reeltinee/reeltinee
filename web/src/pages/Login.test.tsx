import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '../api/client';
import type { ServerInfo } from '../api/types';
import { SessionContext } from '../lib/session';
import { Login } from './Login';
import { AXE_TIMEOUT, expectAccessible } from '../test/axe';

function renderLogin(sign_in: string[], next = '/movies', oidc_name?: string) {
  const server: ServerInfo = { name: 'Reeltinee', version: 'dev', api_version: '1', sign_in, oidc_name };
  const setMe = vi.fn();
  render(
    <SessionContext.Provider value={{ server, me: null, setMe, signOut: async () => {} }}>
      <Login next={next} />
    </SessionContext.Provider>,
  );
  return { setMe };
}

afterEach(() => {
  act(() => cleanup());
  vi.restoreAllMocks();
});

describe('Login', () => {
  it('offers the provider only when the server does, by its name', () => {
    renderLogin(['password', 'pairing']);
    expect(screen.queryByText(/^Sign in with/)).toBeNull();
    act(() => cleanup());
    renderLogin(['password', 'oidc'], '/series', 'Pocket ID');
    const a = screen.getByText('Sign in with Pocket ID') as HTMLAnchorElement;
    expect(a.getAttribute('href')).toContain('/api/v1/auth/oidc/start?return_to=%2Fseries');
    act(() => cleanup());
    renderLogin(['oidc']);
    expect(screen.getByText('Sign in with SSO')).toBeTruthy();
  });

  it('has no accessibility violations axe can find, with a password and a provider', async () => {
    renderLogin(['password', 'oidc'], '/movies', 'Pocket ID');
    await expectAccessible();
  }, AXE_TIMEOUT);

  it('shows the wrong-password message', async () => {
    const { ApiError } = await import('../api/client');
    vi.spyOn(api, 'login').mockRejectedValue(new ApiError(401, 'invalid_credentials', 'wrong username or password'));
    renderLogin(['password']);
    fireEvent.input(screen.getByLabelText('Username'), { target: { value: 'admin' } });
    fireEvent.input(screen.getByLabelText('Password'), { target: { value: 'nope' } });
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }));
    await waitFor(() => expect(screen.getByRole('alert').textContent).toBe('Invalid username or password'));
  });

  it('signs in and moves on', async () => {
    const me = { id: 'u', username: 'admin', display_name: '', email: '', is_admin: true };
    vi.spyOn(api, 'login').mockResolvedValue(me);
    const { setMe } = renderLogin(['password'], '/movies');
    fireEvent.input(screen.getByLabelText('Username'), { target: { value: 'admin' } });
    fireEvent.input(screen.getByLabelText('Password'), { target: { value: 'secret123' } });
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }));
    await waitFor(() => expect(setMe).toHaveBeenCalledWith(me));
    expect(window.location.pathname).toBe('/movies');
  });
});
