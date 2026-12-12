import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { useState } from 'preact/hooks';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '../../api/client';
import type { Device, Me } from '../../api/types';
import { SessionContext } from '../../lib/session';
import { json, noContent, routedFetch } from '../../test/fakes';
import { AccountSection, newPasswordProblem, passwordError, pinError } from './Account';
import { AXE_TIMEOUT, expectAccessible } from '../../test/axe';
import { fixtures } from '../../test/profiles';

const device = (over: Partial<Device>): Device => ({
  id: 'd1',
  name: 'Chrome (web)',
  kind: 'web',
  method: 'password',
  created_at: '2026-11-01T10:00:00Z',
  last_seen_at: '2026-11-08T20:17:00Z',
  expires_at: '2026-12-01T10:00:00Z',
  current: false,
  ...over,
});
const DEVICES = [device({ id: 'd1', current: true }), device({ id: 'd2', name: 'Living room TV', kind: 'tv', method: 'pairing' })];
const ME: Me = { id: 'u1', username: 'ann', display_name: 'Ann B', email: '', is_admin: false, groups: ['family'], has_password: true };

function setup(me: Me = ME, password: () => Response = () => noContent(), pin: () => Response = () => noContent()) {
  const f = routedFetch({
    'GET /api/v1/me': () => json(200, { ...me, has_password: true }),
    'PUT /api/v1/me/pin': pin,
    'GET /api/v1/me/devices': () => json(200, { items: DEVICES }),
    'DELETE /api/v1/me/devices/*': () => noContent(),
    'POST /api/v1/me/password': password,
  });
  const signOut = vi.fn(async () => {});
  function Harness() {
    const [who, setWho] = useState<Me | null>(me);
    return (
      <SessionContext.Provider value={{ server: null, me: who, setMe: setWho, signOut }}>
        <AccountSection client={f.client} />
      </SessionContext.Provider>
    );
  }
  render(<Harness />);
  return { f, signOut };
}

function fill(current: string, next: string, again = next) {
  fireEvent.input(screen.getByLabelText('Current password'), { target: { value: current } });
  fireEvent.input(screen.getByLabelText(/^New password(?! again)/), { target: { value: next } });
  fireEvent.input(screen.getByLabelText('New password again'), { target: { value: again } });
  fireEvent.click(screen.getByRole('button', { name: 'Change password' }));
}

afterEach(() => {
  act(() => cleanup());
  vi.restoreAllMocks();
});

describe('Settings, Account, TV profile PIN', () => {
  it('is left out by a server that does not know PINs, and for a kids profile', async () => {
    setup();
    await screen.findByRole('list', { name: 'Your devices' });
    expect(screen.queryByRole('heading', { name: 'TV profile PIN' })).toBeNull();
    act(() => cleanup());
    setup({ ...ME, pin_set: false, kids: true });
    await screen.findByRole('list', { name: 'Your devices' });
    expect(screen.queryByRole('heading', { name: 'TV profile PIN' })).toBeNull();
  });

  it('sets a PIN, checking it is 4 digits first', async () => {
    const { f } = setup({ ...ME, pin_set: false });
    const input = screen.getByLabelText('PIN') as HTMLInputElement;
    fireEvent.input(input, { target: { value: '12a' } });
    expect(input.value).toBe('12');
    fireEvent.click(screen.getByRole('button', { name: 'Set PIN' }));
    await waitFor(() => expect(screen.getByRole('alert').textContent).toBe('A PIN is 4 digits.'));
    expect(f.calls.some((c) => c.method === 'PUT')).toBe(false);
    fireEvent.input(input, { target: { value: '2468' } });
    fireEvent.click(screen.getByRole('button', { name: 'Set PIN' }));
    await waitFor(() => expect(screen.getByRole('status').textContent).toContain('PIN saved'));
    expect(f.calls.find((c) => c.method === 'PUT')).toMatchObject({ url: '/api/v1/me/pin', body: { pin: '2468' } });
    // Now there is one to change or turn off.
    expect(screen.getByRole('button', { name: 'Change PIN' })).toBeTruthy();
    expect(screen.getByLabelText('New PIN')).toBeTruthy();
  });

  it('turns a PIN off without the current one', async () => {
    const { f } = setup({ ...ME, pin_set: true });
    expect(screen.getByText(/Forgot it\?/)).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Turn off PIN' }));
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('PIN turned off.'));
    expect(f.calls.find((c) => c.method === 'PUT')).toMatchObject({ url: '/api/v1/me/pin', body: { pin: null } });
    expect(screen.queryByRole('button', { name: 'Turn off PIN' })).toBeNull();
  });

  it('says in plain words why a PIN was refused', async () => {
    setup({ ...ME, pin_set: false }, undefined, () => json(429, { error: { code: 'rate_limited', message: 'x' } }));
    fireEvent.input(screen.getByLabelText('PIN'), { target: { value: '2468' } });
    fireEvent.click(screen.getByRole('button', { name: 'Set PIN' }));
    await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('Too many tries'));
    expect(pinError(new ApiError(403, 'kids_no_pin', 'x'))).toContain('kids profile');
    expect(pinError(new TypeError('offline'))).toContain('could not be reached');
  });
});

describe('Settings, Account', () => {
  it('shows who is signed in, and signs out', async () => {
    const { signOut } = setup();
    const facts = document.getElementById('account')!;
    expect(facts.textContent).toContain('ann');
    expect(facts.textContent).toContain('Ann B');
    expect(facts.textContent).toContain('family');
    expect(facts.textContent).toContain('User');
    fireEvent.click(within(facts).getByRole('button', { name: 'Sign out' }));
    expect(signOut).toHaveBeenCalled();
  });

  it('has no accessibility violations axe can find', async () => {
    setup();
    await screen.findByText('Living room TV');
    await expectAccessible();
  }, AXE_TIMEOUT);

  it('has no password form for an account without a password here', async () => {
    setup({ ...ME, has_password: false });
    await screen.findByRole('list', { name: 'Your devices' });
    expect(screen.queryByRole('button', { name: 'Change password' })).toBeNull();
  });

  it('asks the server whether there is a password when signing in did not say', async () => {
    const { f } = setup({ ...ME, has_password: undefined });
    expect(screen.queryByRole('button', { name: 'Change password' })).toBeNull();
    await screen.findByRole('button', { name: 'Change password' });
    expect(f.calls.some((c) => c.method === 'GET' && c.url === '/api/v1/me')).toBe(true);
  });

  it('checks a new password before sending it', async () => {
    const { f } = setup();
    fill('old password', 'short');
    await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('at least 8 characters'));
    fill('old password', 'new password 1', 'new password 2');
    await waitFor(() => expect(screen.getByRole('alert').textContent).toContain("don't match"));
    expect(f.calls.some((c) => c.method === 'POST')).toBe(false);
    expect(newPasswordProblem('same password', 'same password', 'same password')).toContain('different');
    expect(newPasswordProblem('a', 'x'.repeat(1025), 'x'.repeat(1025))).toContain('too long');
    expect(newPasswordProblem('old password', 'new password', 'new password')).toBe('');
  });

  it('changes the password, and loads the devices again', async () => {
    const { f } = setup();
    await screen.findByRole('list', { name: 'Your devices' });
    fill('old password', 'new password 1');
    await waitFor(() => expect(screen.getByRole('status').textContent).toContain('Password changed'));
    expect(f.calls.find((c) => c.method === 'POST')).toMatchObject({
      url: '/api/v1/me/password',
      body: { current_password: 'old password', new_password: 'new password 1' },
    });
    expect((screen.getByLabelText('Current password') as HTMLInputElement).value).toBe('');
    await waitFor(() => expect(f.calls.filter((c) => c.url === '/api/v1/me/devices')).toHaveLength(2));
  });

  it('says in plain words why a change was refused', async () => {
    setup(ME, () => json(401, { error: { code: 'invalid_credentials', message: 'invalid credentials' } }));
    fill('wrong password', 'new password 1');
    await waitFor(() => expect(screen.getByRole('alert').textContent).toBe("That isn't your current password. Check it and try again."));
    expect(passwordError(new ApiError(409, 'conflict', 'x'))).toContain('changed somewhere else');
    expect(passwordError(new ApiError(429, 'rate_limited', 'x'))).toContain('Too many tries');
    expect(passwordError(new ApiError(503, 'busy', 'x'))).toContain('busy');
    expect(passwordError(new ApiError(500, 'internal', 'it broke'))).toBe('it broke');
    expect(passwordError(new TypeError('failed to fetch'))).toContain('could not be reached');
  });

  it('lists devices and signs one out; this one signs out here', async () => {
    const { f, signOut } = setup();
    const list = await screen.findByRole('list', { name: 'Your devices' });
    const rows = within(list).getAllByRole('listitem');
    expect(rows[0]!.textContent).toContain('this device');
    expect(rows[0]!.textContent).toContain('in use now');
    expect(rows[1]!.textContent).toContain('TV · paired with a code · last used');
    fireEvent.click(screen.getByRole('button', { name: 'Sign out Living room TV' }));
    await waitFor(() => expect(within(list).getAllByRole('listitem')).toHaveLength(1));
    expect(f.calls.at(-1)).toMatchObject({ method: 'DELETE', url: '/api/v1/me/devices/d2' });
    fireEvent.click(screen.getByRole('button', { name: 'Sign out Chrome (web) (this device)' }));
    await waitFor(() => expect(signOut).toHaveBeenCalled());
    expect(f.calls.filter((c) => c.method === 'DELETE')).toHaveLength(1);
    expect(screen.getByRole('link', { name: 'Pair a TV' }).getAttribute('href')).toBe('/pair');
  });
});

describe('AccountSection with profiles', () => {
  it('asks a kids profile for a grown-up’s PIN before signing out, and sends it', async () => {
    const signOut = vi.fn(async (_next?: string, pin?: string) => {
      if (pin !== '4821') throw new ApiError(403, 'wrong_pin', 'wrong PIN');
    });
    const f = routedFetch({ 'GET /api/v1/me/devices': () => json(200, { items: DEVICES }) });
    render(
      <SessionContext.Provider value={{ server: fixtures.server(), me: { ...fixtures.meKids(), has_password: false }, setMe: () => {}, signOut }}>
        <AccountSection client={f.client} />
      </SessionContext.Provider>,
    );
    expect(screen.getByText('Mia')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }));
    expect(signOut).not.toHaveBeenCalled();
    fireEvent.input(screen.getByLabelText('PIN'), { target: { value: '1234' } });
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
    expect(await screen.findByText("That PIN isn't right. Try again.")).toBeTruthy();
    fireEvent.input(screen.getByLabelText('PIN'), { target: { value: '4821' } });
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
    await waitFor(() => expect(signOut).toHaveBeenLastCalledWith(undefined, '4821'));
    // A kids profile has no PIN of its own to set.
    expect(screen.queryByRole('form', { name: /PIN/ })).toBeNull();
  });

  it('calls a grown-up’s PIN a profile PIN', async () => {
    const f = routedFetch({ 'GET /api/v1/me/devices': () => json(200, { items: DEVICES }) });
    render(
      <SessionContext.Provider value={{ server: fixtures.server(), me: fixtures.meGrownUp(), setMe: () => {}, signOut: async () => {} }}>
        <AccountSection client={f.client} />
      </SessionContext.Provider>,
    );
    expect(screen.getByRole('heading', { name: 'Profile PIN' })).toBeTruthy();
    expect(screen.getByText('Sam')).toBeTruthy();
  });
});
