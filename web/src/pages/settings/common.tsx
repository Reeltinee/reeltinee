import type { ComponentChildren } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import { ApiError, url } from '../../api/client';
import { BTN_PRIMARY, ErrorBox, INPUT } from '../../components/ui';
import { usePrefsStatus } from '../../lib/prefs';
import { useSession } from '../../lib/session';

/**
 * An admin request's error. "reauth_required" (admin changes need a sign-in
 * within the last hour) offers a fresh sign-in; "secrets_required" (a
 * source's URL changed, so its secrets must be entered again) and every
 * other error show the server's message.
 */
export function AdminError({ err, class: cls = 'mb-3' }: { err: unknown; class?: string }) {
  const { me, signOut } = useSession();
  if (!err) return null;
  if (err instanceof ApiError && err.code === 'reauth_required') {
    const here = window.location.pathname + window.location.search;
    const oidc = me?.session?.method === 'oidc';
    return (
      <ErrorBox class={cls}>
        <p class="mb-2">Admin changes need a recent sign-in. Sign in again to continue.</p>
        {oidc ? (
          <a href={url('/auth/oidc/start', { reauth: 1, return_to: here })} class={BTN_PRIMARY}>
            Sign in again
          </a>
        ) : (
          <button type="button" class={BTN_PRIMARY} onClick={() => void signOut(here)}>
            Sign in again
          </button>
        )}
      </ErrorBox>
    );
  }
  const msg = err instanceof Error ? err.message : String(err);
  return <ErrorBox class={cls}>{msg}</ErrorBox>;
}

export interface KnownUser {
  id: string;
  username: string;
}

/**
 * The users the admin pages can name: everyone in /admin/users, with the
 * signed-in admin, group members and source-account holders added in case
 * that list hasn't loaded (or failed).
 */
export function mergeUsers(...lists: KnownUser[][]): KnownUser[] {
  const m = new Map<string, KnownUser>();
  for (const l of lists) for (const u of l) if (u.id) m.set(u.id, u);
  return [...m.values()].sort((a, b) => a.username.localeCompare(b.username));
}

/** Picks a known user, or takes a user ID typed in. */
export function UserPicker({
  id,
  users,
  value,
  onChange,
  exclude = [],
}: {
  id: string;
  users: KnownUser[];
  value: string;
  onChange: (v: string) => void;
  exclude?: string[];
}) {
  const options = users.filter((u) => !exclude.includes(u.id));
  return (
    <>
      <input
        id={id}
        list={id + '-list'}
        value={value}
        onInput={(e) => onChange((e.target as HTMLInputElement).value)}
        placeholder="Username or user ID"
        autocomplete="off"
        class={INPUT}
      />
      <datalist id={id + '-list'}>
        {options.map((u) => (
          <option key={u.id} value={u.username} />
        ))}
      </datalist>
    </>
  );
}

/** The user ID for what a UserPicker holds: a known username, else the text as an ID. */
export function resolveUser(users: KnownUser[], text: string): string {
  const t = text.trim();
  return users.find((u) => u.username === t.toLowerCase())?.id ?? t;
}

/**
 * How a preference change went, quietly, beside a page's heading:
 * "Saved" for a moment after each one kept, or why one wasn't.
 */
export function SavedNote() {
  const st = usePrefsStatus();
  const [fresh, setFresh] = useState(false);
  const seen = useRef(st.saved);
  useEffect(() => {
    if (st.saved === seen.current) return;
    seen.current = st.saved;
    setFresh(true);
    const t = setTimeout(() => setFresh(false), 2500);
    return () => clearTimeout(t);
  }, [st.saved]);
  if (st.error) {
    return (
      <p role="alert" class="text-[13px] text-red-300">
        {st.error}
      </p>
    );
  }
  return (
    <p role="status" class="text-[13px] text-gray-400 min-h-5">
      {st.saving > 0 ? 'Saving…' : fresh ? 'Saved' : ''}
    </p>
  );
}

/** A tab of a person's own preferences: what it is for, and how the last change went. */
export function PrefsIntro({ children }: { children: ComponentChildren }) {
  return (
    <div class="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1 mb-4">
      <p class="text-sm text-gray-400">{children}</p>
      <SavedNote />
    </div>
  );
}
