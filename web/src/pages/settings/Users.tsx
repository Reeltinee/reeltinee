// Admin: the users, their status and sign-in methods; local accounts made,
// disabled, given a new password or deleted here. Group membership is
// shown here and changed on the Groups page. Styled after the Groups page.

import { useState } from 'preact/hooks';
import { api } from '../../api/client';
import type { AdminUser } from '../../api/types';
import {
  Badge,
  BTN_DANGER,
  BTN_PRIMARY,
  BTN_SECONDARY,
  BTN_SMALL,
  CHECKBOX,
  Field,
  INPUT,
  ROW,
  ROW_BODY,
  ROW_SUMMARY,
  SecretInput,
  SECTION,
  SECTION_TITLE,
} from '../../components/ui';
import { when } from '../../lib/format';
import { Link } from '../../lib/router';
import { oidcName, useSession } from '../../lib/session';
import { AdminError } from './common';
import { adminSource, describeSignIn, passwordProblem, profileChanges, profileProblem, upsertUser, usernameProblem } from './users';

export function UsersSection({
  users,
  setUsers,
  meId,
  loading,
  error,
}: {
  users: AdminUser[];
  setUsers: (f: (u: AdminUser[]) => AdminUser[]) => void;
  meId: string;
  loading: boolean;
  error: unknown;
}) {
  const provider = oidcName(useSession().server);
  return (
    <div id="users" class={SECTION}>
      <h2 class={SECTION_TITLE}>Users</h2>
      <p class="text-sm text-gray-400 mb-3">
        People sign in with {provider}, a password made here, or by pairing a TV. Group membership (and so what each person sees) is set on the{' '}
        <Link href="/settings/groups" class="underline underline-offset-2 hover:text-white">
          Groups
        </Link>{' '}
        page.
      </p>
      <AdminError err={error} />
      {loading && users.length === 0 && (
        <p class="text-sm text-gray-400 mb-3" role="status">
          Loading users...
        </p>
      )}
      <ul class="space-y-2">
        {users.map((u) => (
          <li key={u.id}>
            <UserRow
              user={u}
              self={u.id === meId}
              onChange={(n) => setUsers((us) => upsertUser(us, n))}
              onDelete={() => setUsers((us) => us.filter((x) => x.id !== u.id))}
            />
          </li>
        ))}
        <li>
          <AddUser onAdded={(u) => setUsers((us) => upsertUser(us, u))} />
        </li>
      </ul>
    </div>
  );
}

function UserRow({ user: u, self, onChange, onDelete }: { user: AdminUser; self: boolean; onChange: (u: AdminUser) => void; onDelete: () => void }) {
  const provider = oidcName(useSession().server);
  const [password, setPassword] = useState('');
  const [displayName, setDisplayName] = useState(u.display_name);
  const [email, setEmail] = useState(u.email);
  const [err, setErr] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState('');
  const id = 'u-' + u.id;

  async function act(fn: () => Promise<void>) {
    setBusy(true);
    setErr(null);
    setNotice('');
    try {
      await fn();
    } catch (e) {
      setErr(e);
    } finally {
      setBusy(false);
    }
  }
  const patch = (body: Record<string, unknown>, done: string, after?: () => void) =>
    act(async () => {
      onChange(await api.patch<AdminUser>(`/admin/users/${encodeURIComponent(u.id)}`, body));
      setNotice(done);
      after?.();
    });

  return (
    <details class={ROW}>
      <summary class={ROW_SUMMARY + ' flex-wrap'}>
        <div class="min-w-0">
          <span class={'font-medium' + (u.disabled ? ' text-gray-400 line-through' : '')}>{u.username}</span>
          {u.display_name && <span class="ml-2 text-sm text-gray-400">{u.display_name}</span>}
          {self && <Badge class="ml-2">you</Badge>}
          {u.admin && (
            <Badge class="ml-2 !bg-white/85 !text-ink" title={adminSource(u)}>
              admin
            </Badge>
          )}
          {u.disabled && (
            <Badge tone="red" class="ml-2">
              disabled
            </Badge>
          )}
          <div class="text-sm text-gray-400 truncate">
            {describeSignIn(u, provider)}
            {u.last_seen_at ? ` · last seen ${when(u.last_seen_at)}` : ''}
          </div>
        </div>
        <span class="text-gray-500 text-xs group-open:hidden flex-shrink-0">Expand</span>
      </summary>
      <div class={ROW_BODY + ' space-y-4'}>
        <AdminError err={err} />
        {notice && (
          <p class="text-sm text-green-300" role="status">
            {notice}
          </p>
        )}
        <dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-sm">
          <dt class="text-gray-400">Created</dt>
          <dd>{when(u.created_at)}</dd>
          <dt class="text-gray-400">Groups</dt>
          <dd>
            {u.groups.length === 0 ? (
              <span class="text-gray-400">None</span>
            ) : (
              <ul class="flex flex-wrap gap-2" aria-label={`${u.username}'s groups`}>
                {u.groups.map((g) => (
                  <li key={g.id} class="badge bg-white/12 text-gray-200">
                    {g.name}
                    {g.admin ? ' (admin)' : ''}
                  </li>
                ))}
              </ul>
            )}
          </dd>
        </dl>

        <form
          class="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            const p = profileProblem(displayName, email);
            if (p) {
              setErr(new Error(p));
              return;
            }
            const changes = profileChanges(u, displayName, email);
            if (Object.keys(changes).length === 0) return;
            void patch(changes, 'Saved.', () => {
              setDisplayName(changes.display_name ?? displayName.trim());
              setEmail(changes.email ?? email.trim());
            });
          }}
        >
          <div class="grid grid-cols-[repeat(auto-fit,minmax(min(100%,10rem),1fr))] gap-3">
            <Field label="Display name" htmlFor={id + '-name'}>
              <input
                id={id + '-name'}
                value={displayName}
                maxLength={128}
                readOnly={u.sign_in.oidc}
                autocomplete="off"
                onInput={(e) => setDisplayName((e.target as HTMLInputElement).value)}
                class={INPUT}
              />
            </Field>
            <Field label="Email" htmlFor={id + '-email'}>
              <input
                id={id + '-email'}
                inputMode="email"
                value={email}
                readOnly={u.sign_in.oidc}
                autocomplete="off"
                onInput={(e) => setEmail((e.target as HTMLInputElement).value)}
                class={INPUT}
              />
            </Field>
          </div>
          {u.sign_in.oidc ? (
            <p class="text-xs text-gray-400">Managed by the sign-in provider</p>
          ) : (
            <div class="flex justify-end">
              <button type="submit" class={BTN_PRIMARY} disabled={busy}>
                Save
              </button>
            </div>
          )}
        </form>

        <form
          class="flex gap-2 items-end"
          onSubmit={(e) => {
            e.preventDefault();
            const p = passwordProblem(password);
            if (p) {
              setErr(new Error(p));
              return;
            }
            void patch({ password }, self ? 'Password changed. Your other devices were signed out.' : 'Password set. Their devices were signed out.', () =>
              setPassword(''),
            );
          }}
        >
          <div class="flex-1">
            <Field label={u.sign_in.password ? 'Reset password' : 'Set a password'} htmlFor={id + '-pw'}>
              <SecretInput id={id + '-pw'} name="password" value={password} placeholder="At least 8 characters" onInput={setPassword} />
            </Field>
          </div>
          <button type="submit" class={BTN_SECONDARY} disabled={busy || !password}>
            {u.sign_in.password ? 'Reset' : 'Set'}
          </button>
        </form>

        <div class="flex flex-wrap justify-end items-center gap-2">
          {self && <span class="text-xs text-gray-400 mr-auto">You can't disable or delete your own account.</span>}
          <button
            type="button"
            class={BTN_SMALL}
            disabled={busy}
            title={!u.admin_flag && u.admin ? adminSource(u) : undefined}
            onClick={() => void patch({ admin: !u.admin_flag }, u.admin_flag ? 'No longer an admin by their own flag.' : 'Now an admin.')}
          >
            {u.admin_flag ? 'Remove admin' : 'Make admin'}
          </button>
          {!self && (
            <button
              type="button"
              class={BTN_SMALL}
              disabled={busy}
              onClick={() => {
                if (!u.disabled && !confirm(`Disable ${u.username}? They are signed out everywhere and their videos stop.`)) return;
                void patch({ disabled: !u.disabled }, u.disabled ? 'Enabled.' : 'Disabled and signed out everywhere.');
              }}
            >
              {u.disabled ? 'Enable' : 'Disable'}
            </button>
          )}
          {!self && (
            <button
              type="button"
              class={BTN_DANGER}
              disabled={busy}
              onClick={() => {
                if (!confirm(`Delete ${u.username}? Their sign-ins, devices, group memberships, source accounts and watch history go too. This can't be undone.`)) return;
                void act(async () => {
                  await api.delete(`/admin/users/${encodeURIComponent(u.id)}`);
                  onDelete();
                });
              }}
            >
              Delete
            </button>
          )}
        </div>
      </div>
    </details>
  );
}

function AddUser({ onAdded }: { onAdded: (u: AdminUser) => void }) {
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [admin, setAdmin] = useState(false);
  const [err, setErr] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);

  async function submit(e: Event) {
    e.preventDefault();
    const problem = usernameProblem(username.trim()) || passwordProblem(password);
    if (problem) {
      setErr(new Error(problem));
      return;
    }
    setBusy(true);
    setErr(null);
    try {
      onAdded(await api.post<AdminUser>('/admin/users', { username: username.trim(), password, admin }));
      setUsername('');
      setPassword('');
      setAdmin(false);
    } catch (x) {
      setErr(x);
    } finally {
      setBusy(false);
    }
  }

  return (
    <details class={ROW}>
      <summary class={ROW_SUMMARY + ' flex-wrap'}>
        <div>
          <span class="font-medium">Add user</span>
          <div class="text-sm text-gray-400">A local account that signs in with a password</div>
        </div>
        <span class="text-gray-500 text-xs group-open:hidden flex-shrink-0">Expand</span>
      </summary>
      <form onSubmit={submit} class={ROW_BODY + ' space-y-3'}>
        <AdminError err={err} />
        <div class="grid grid-cols-[repeat(auto-fit,minmax(min(100%,10rem),1fr))] gap-3">
          <Field label="Username" htmlFor="new-user-name" required hint="a-z, 0-9, '.', '_', '-'">
            <input
              id="new-user-name"
              value={username}
              required
              maxLength={64}
              autocomplete="off"
              placeholder="ann"
              onInput={(e) => setUsername((e.target as HTMLInputElement).value)}
              class={INPUT}
            />
          </Field>
          <Field label="Password" htmlFor="new-user-pw" required hint="At least 8 characters">
            <SecretInput id="new-user-pw" name="new-password" value={password} required onInput={setPassword} />
          </Field>
        </div>
        <label class="flex items-center gap-2 cursor-pointer">
          <input type="checkbox" class={CHECKBOX} checked={admin} onChange={(e) => setAdmin((e.target as HTMLInputElement).checked)} />
          <span class="text-sm">Admin (sees every enabled source and can change settings)</span>
        </label>
        <div class="flex justify-end">
          <button type="submit" class={BTN_PRIMARY} disabled={busy}>
            Add user
          </button>
        </div>
      </form>
    </details>
  );
}
