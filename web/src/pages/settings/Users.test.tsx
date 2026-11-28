import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { useState } from 'preact/hooks';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '../../api/client';
import type { AdminUser } from '../../api/types';
import { SessionContext } from '../../lib/session';
import { user } from '../../test/users';
import { UsersSection } from './Users';

function Harness({ initial, meId }: { initial: AdminUser[]; meId: string }) {
  const [users, setUsers] = useState(initial);
  return <UsersSection users={users} setUsers={(f) => setUsers(f)} meId={meId} loading={false} error={null} />;
}

function renderUsers(initial: AdminUser[], meId = 'root') {
  const me = { id: meId, username: 'root', display_name: '', email: '', is_admin: true };
  render(
    <SessionContext.Provider value={{ server: null, me, setMe: () => {}, signOut: async () => {} }}>
      <Harness initial={initial} meId={meId} />
    </SessionContext.Provider>,
  );
}

const root = user({ id: 'root', username: 'root', admin: true, admin_flag: true, sign_in: { password: true, oidc: false, devices: 1 } });
const ann = user({
  id: 'ann',
  username: 'ann',
  display_name: 'Ann B',
  sign_in: { password: false, oidc: true, devices: 2 },
  groups: [{ id: 'g1', name: 'family', admin: false }],
});

function row(name: string): HTMLElement {
  return screen.getByText(name, { selector: 'span.font-medium' }).closest('details') as HTMLElement;
}

afterEach(() => {
  act(() => cleanup());
  vi.restoreAllMocks();
});

describe('Users', () => {
  it('lists users with status, sign-in and groups', () => {
    renderUsers([ann, root]);
    const a = row('ann');
    expect(a.textContent).toContain('Ann B');
    expect(a.textContent).toContain('SSO · 2 devices');
    expect(within(a).getByRole('list', { name: "ann's groups" }).textContent).toContain('family');
    const r = row('root');
    expect(r.textContent).toContain('you');
    expect(r.textContent).toContain('admin');
    // No disabling or deleting yourself.
    expect(within(r).queryByRole('button', { name: 'Disable' })).toBeNull();
    expect(within(r).queryByRole('button', { name: 'Delete' })).toBeNull();
  });

  it('creates a local user', async () => {
    const created = user({ id: 'bob', username: 'bob', admin: true, admin_flag: true });
    const post = vi.spyOn(api, 'post').mockResolvedValue(created);
    renderUsers([root]);
    fireEvent.input(screen.getByLabelText(/^Username/), { target: { value: 'bob' } });
    fireEvent.input(screen.getByLabelText(/^Password/), { target: { value: 'short' } });
    fireEvent.click(screen.getByRole('button', { name: 'Add user' }));
    await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('at least 8'));
    expect(post).not.toHaveBeenCalled();
    fireEvent.input(screen.getByLabelText(/^Password/), { target: { value: 'long enough pw' } });
    fireEvent.click(screen.getByLabelText(/^Admin/));
    fireEvent.click(screen.getByRole('button', { name: 'Add user' }));
    await waitFor(() => expect(row('bob')).toBeTruthy());
    expect(post).toHaveBeenCalledWith('/admin/users', { username: 'bob', password: 'long enough pw', admin: true });
  });

  it('shows the server refusing a taken name', async () => {
    vi.spyOn(api, 'post').mockRejectedValue(new ApiError(409, 'username_taken', 'another user has that username'));
    renderUsers([root]);
    fireEvent.input(screen.getByLabelText(/^Username/), { target: { value: 'root' } });
    fireEvent.input(screen.getByLabelText(/^Password/), { target: { value: 'long enough pw' } });
    fireEvent.click(screen.getByRole('button', { name: 'Add user' }));
    await waitFor(() => expect(screen.getByRole('alert').textContent).toBe('another user has that username'));
  });

  it('disables and enables', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true);
    const patch = vi
      .spyOn(api, 'patch')
      .mockResolvedValueOnce({ ...ann, disabled: true, sign_in: { ...ann.sign_in, devices: 0 } })
      .mockResolvedValueOnce({ ...ann, disabled: false, sign_in: { ...ann.sign_in, devices: 0 } });
    renderUsers([ann, root]);
    fireEvent.click(within(row('ann')).getByRole('button', { name: 'Disable' }));
    await waitFor(() => expect(row('ann').textContent).toContain('disabled'));
    expect(patch).toHaveBeenLastCalledWith('/admin/users/ann', { disabled: true });
    fireEvent.click(within(row('ann')).getByRole('button', { name: 'Enable' }));
    await waitFor(() => expect(within(row('ann')).getByRole('button', { name: 'Disable' })).toBeTruthy());
    expect(patch).toHaveBeenLastCalledWith('/admin/users/ann', { disabled: false });
  });

  it('resets a password', async () => {
    const patch = vi.spyOn(api, 'patch').mockResolvedValue({ ...ann, sign_in: { ...ann.sign_in, password: true, devices: 0 } });
    renderUsers([ann]);
    const r = row('ann');
    fireEvent.input(within(r).getByLabelText('Set a password'), { target: { value: 'new password!' } });
    fireEvent.click(within(r).getByRole('button', { name: 'Set' }));
    await waitFor(() => expect(within(row('ann')).getByRole('status').textContent).toContain('signed out'));
    expect(patch).toHaveBeenCalledWith('/admin/users/ann', { password: 'new password!' });
    expect((within(row('ann')).getByLabelText('Reset password') as HTMLInputElement).value).toBe('');
  });

  it('saves a display name and email', async () => {
    const bob = user({ id: 'bob', username: 'bob', display_name: 'Bob', email: 'bob@example.org' });
    const patch = vi.spyOn(api, 'patch').mockResolvedValue({ ...bob, display_name: 'Bob Q', email: 'bob@example.net' });
    renderUsers([bob]);
    fireEvent.input(within(row('bob')).getByLabelText('Display name'), { target: { value: ' Bob Q ' } });
    fireEvent.input(within(row('bob')).getByLabelText('Email'), { target: { value: 'bob@example.net' } });
    fireEvent.click(within(row('bob')).getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(within(row('bob')).getByRole('status').textContent).toBe('Saved.'));
    expect(patch).toHaveBeenCalledWith('/admin/users/bob', { display_name: 'Bob Q', email: 'bob@example.net' });
  });

  it('rejects a bad email and shows the server error', async () => {
    const bob = user({ id: 'bob', username: 'bob' });
    const patch = vi.spyOn(api, 'patch').mockRejectedValue(new ApiError(400, 'bad_request', 'email must be like name@example.com'));
    renderUsers([bob]);
    fireEvent.input(within(row('bob')).getByLabelText('Email'), { target: { value: 'nope' } });
    fireEvent.click(within(row('bob')).getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(within(row('bob')).getByRole('alert').textContent).toContain('name@example.com'));
    expect(patch).not.toHaveBeenCalled();
    fireEvent.input(within(row('bob')).getByLabelText('Email'), { target: { value: 'ok@example.com' } });
    fireEvent.click(within(row('bob')).getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(within(row('bob')).getByRole('alert').textContent).toContain('email must be like'));
  });

  it('shows the profile read-only for an OIDC user', () => {
    renderUsers([ann]);
    const r = row('ann');
    expect((within(r).getByLabelText('Display name') as HTMLInputElement).readOnly).toBe(true);
    expect((within(r).getByLabelText('Email') as HTMLInputElement).readOnly).toBe(true);
    expect(r.textContent).toContain('Managed by the sign-in provider');
    expect(within(r).queryByRole('button', { name: 'Save' })).toBeNull();
  });

  it('shows the last-admin refusal', async () => {
    vi.spyOn(api, 'patch').mockRejectedValue(new ApiError(409, 'last_admin', 'this is the last enabled admin; make another admin first'));
    renderUsers([root]);
    fireEvent.click(within(row('root')).getByRole('button', { name: 'Remove admin' }));
    await waitFor(() => expect(within(row('root')).getByRole('alert').textContent).toContain('last enabled admin'));
  });

  it('deletes only when confirmed', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false);
    const del = vi.spyOn(api, 'delete').mockResolvedValue(undefined);
    renderUsers([ann, root]);
    fireEvent.click(within(row('ann')).getByRole('button', { name: 'Delete' }));
    expect(del).not.toHaveBeenCalled();
    confirm.mockReturnValue(true);
    fireEvent.click(within(row('ann')).getByRole('button', { name: 'Delete' }));
    await waitFor(() => expect(screen.queryByText('ann', { selector: 'span.font-medium' })).toBeNull());
    expect(del).toHaveBeenCalledWith('/admin/users/ann');
  });
});
