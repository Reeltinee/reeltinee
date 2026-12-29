// A person's account: who they are signed in as, their password (when
// they have one here) and the devices they are signed in on, each of
// which can be signed out; pairing a TV starts here too.

import { useEffect, useState } from 'preact/hooks';
import { changePassword, getDevices, removeDevice, setPin } from '../../api/account';
import { api, ApiError, type Client, errorMessage } from '../../api/client';
import type { Device, Me } from '../../api/types';
import { Badge, BTN_PRIMARY, BTN_SECONDARY, BTN_SMALL, ErrorBox, Field, INPUT, Notice, SECTION, SECTION_TITLE } from '../../components/ui';
import { when } from '../../lib/format';
import { usePrefs } from '../../lib/prefs';
import { Link } from '../../lib/router';
import { oidcName, useSession } from '../../lib/session';
import { onKidsProfile, profilesOn } from '../../lib/profiles';
import { PinDialog, pinTitle } from '../../components/Profiles';

/** How a sign-in method reads; provider is what the OIDC provider is called. */
function methodName(method: string, provider: string): string {
  return method === 'oidc' ? provider : method === 'pairing' ? 'paired with a code' : method;
}

export function AccountSection({ client = api }: { client?: Client }) {
  const { me, setMe, signOut, server } = useSession();
  // Times follow the clock preference.
  usePrefs();
  // Whether there is a password to change comes only with GET /me, not with signing in.
  const known = me?.has_password !== undefined;
  useEffect(() => {
    if (!me || known) return;
    let gone = false;
    client
      .get<Me>('/me')
      .then((m) => !gone && setMe(m))
      // An older server doesn't say: no password form.
      .catch(() => {});
    return () => {
      gone = true;
    };
  }, [known]);
  const [devicesAt, setDevicesAt] = useState(0);
  const [askPin, setAskPin] = useState(false);
  if (!me) return null;
  const profiles = profilesOn(server) && !!me.profile;
  // Leaving a kids profile, signing out too, needs a grown-up's PIN (server/docs/profiles.md).
  const kids = profiles && onKidsProfile(me);
  return (
    <>
      <div id="account" class={SECTION}>
        <h2 class={SECTION_TITLE}>Account</h2>
        <dl class="grid grid-cols-[auto_1fr] gap-x-6 gap-y-1.5 text-sm mb-5">
          {profiles && me.profile && (
            <>
              <dt class="text-gray-400">Profile</dt>
              <dd>
                {me.profile.name}
                {me.household ? <span class="text-gray-400"> ({me.household.name})</span> : null}
              </dd>
            </>
          )}
          <dt class="text-gray-400">Username</dt>
          <dd>{me.username}</dd>
          {me.display_name && (
            <>
              <dt class="text-gray-400">Name</dt>
              <dd>{me.display_name}</dd>
            </>
          )}
          {me.groups && me.groups.length > 0 && (
            <>
              <dt class="text-gray-400">Groups</dt>
              <dd>{me.groups.join(', ')}</dd>
            </>
          )}
          <dt class="text-gray-400">Role</dt>
          <dd>{me.is_admin ? 'Admin' : 'User'}</dd>
          {me.session && (
            <>
              <dt class="text-gray-400">Signed in</dt>
              <dd>
                {when(me.session.signed_in_at)} ({methodName(me.session.method, oidcName(server))})
              </dd>
            </>
          )}
        </dl>
        <button type="button" class={BTN_SECONDARY} onClick={() => (kids && !me.kids_pin_exempt ? setAskPin(true) : void signOut())}>
          Sign out
        </button>
        {askPin && (
          <PinDialog
            title={pinTitle('grown_up')}
            hint="Signing out of a kids profile needs a grown-up."
            onCancel={() => setAskPin(false)}
            onPin={(pin) => signOut(undefined, pin)}
          />
        )}
      </div>
      {me.has_password && <PasswordForm client={client} onChanged={() => setDevicesAt((n) => n + 1)} />}
      {me.pin_set !== undefined && !me.kids && (
        <PinForm
          client={client}
          pinSet={me.pin_set}
          profiles={profiles}
          onChanged={(pinSet) => setMe({ ...me, pin_set: pinSet, ...(me.profile ? { profile: { ...me.profile, pin_set: pinSet } } : {}) })}
        />
      )}
      <Devices key={devicesAt} client={client} />
    </>
  );
}

/** What to tell a person when their password change is refused. */
export function passwordError(err: unknown): string {
  if (err instanceof ApiError) {
    switch (err.code) {
      case 'invalid_credentials':
        return "That isn't your current password. Check it and try again.";
      case 'no_password':
        return "This account has no password here; it signs in another way.";
      case 'password_login_disabled':
        return "Signing in with a password is turned off, so it can't be changed here.";
      case 'bad_request':
        return 'The new password must be at least 8 characters, and different from the current one.';
      case 'conflict':
        return 'Your password was just changed somewhere else. Try again.';
      case 'rate_limited':
        return 'Too many tries. Wait a minute and try again.';
      case 'busy':
        return 'The server is busy. Try again in a moment.';
    }
    return err.message;
  }
  return 'The server could not be reached. Try again.';
}

/** Why a new password can't be sent, or "" if it can. */
export function newPasswordProblem(current: string, next: string, again: string): string {
  if (next.length < 8) return 'The new password must be at least 8 characters.';
  if (next.length > 1024) return 'The new password is too long.';
  if (next === current) return 'The new password must be different from the current one.';
  if (next !== again) return "The two new passwords don't match.";
  return '';
}

function PasswordForm({ client, onChanged }: { client: Client; onChanged: () => void }) {
  const [current, setCurrent] = useState('');
  const [next, setNext] = useState('');
  const [again, setAgain] = useState('');
  const [error, setError] = useState('');
  const [done, setDone] = useState(false);
  const [busy, setBusy] = useState(false);

  async function submit(e: Event) {
    e.preventDefault();
    setDone(false);
    const problem = newPasswordProblem(current, next, again);
    setError(problem);
    if (problem) return;
    setBusy(true);
    try {
      await changePassword(current, next, client);
      setCurrent('');
      setNext('');
      setAgain('');
      setDone(true);
      onChanged();
    } catch (err) {
      setError(passwordError(err));
    } finally {
      setBusy(false);
    }
  }

  const input = (id: string, v: string, set: (v: string) => void, autocomplete: 'current-password' | 'new-password') => (
    <input
      id={id}
      name={id}
      type="password"
      autocomplete={autocomplete}
      value={v}
      required
      onInput={(e) => set((e.target as HTMLInputElement).value)}
      class={INPUT}
    />
  );

  return (
    <form class={SECTION} onSubmit={(e) => void submit(e)} aria-labelledby="password-title">
      <h2 id="password-title" class={SECTION_TITLE}>
        Change password
      </h2>
      <ErrorBox class="mb-3">{error}</ErrorBox>
      <Notice class="mb-3">{done && 'Password changed. Your other devices were signed out.'}</Notice>
      <div class="space-y-3 sm:max-w-sm">
        <Field label="Current password" htmlFor="current-password">
          {input('current-password', current, setCurrent, 'current-password')}
        </Field>
        <Field label="New password" htmlFor="new-password" hint="At least 8 characters.">
          {input('new-password', next, setNext, 'new-password')}
        </Field>
        <Field label="New password again" htmlFor="confirm-password">
          {input('confirm-password', again, setAgain, 'new-password')}
        </Field>
      </div>
      <button type="submit" class={BTN_PRIMARY + ' mt-4'} disabled={busy}>
        {busy ? 'Changing…' : 'Change password'}
      </button>
    </form>
  );
}

/** What to tell a person when setting their TV PIN is refused. */
export function pinError(err: unknown): string {
  if (err instanceof ApiError) {
    switch (err.code) {
      case 'bad_request':
        return 'A PIN is 4 digits.';
      case 'kids_no_pin':
        return "A kids profile doesn't have a PIN.";
      case 'last_grown_up_pin':
        return "This is the household's last grown-up PIN, and leaving a kids profile needs one. Set another grown-up's PIN first, in Profiles.";
      case 'rate_limited':
        return 'Too many tries. Wait a few minutes and try again.';
      case 'busy':
        return 'The server is busy. Try again in a moment.';
    }
    return err.message;
  }
  return 'The server could not be reached. Try again.';
}

/**
 * The PIN a shared TV asks for before it switches to this person ("Who's
 * watching?"). The same PIN works on every TV. Signed in here, it changes or
 * turns off without the current one, so a forgotten PIN is reset here.
 */
function PinForm({ client, pinSet, profiles = false, onChanged }: { client: Client; pinSet: boolean; profiles?: boolean; onChanged: (pinSet: boolean) => void }) {
  const [pin, setPinValue] = useState('');
  const [error, setError] = useState('');
  const [done, setDone] = useState('');
  const [busy, setBusy] = useState(false);

  async function save(next: string | null) {
    setDone('');
    if (next !== null && !/^[0-9]{4}$/.test(next)) {
      setError('A PIN is 4 digits.');
      return;
    }
    setError('');
    setBusy(true);
    try {
      await setPin(next, client);
      setPinValue('');
      setDone(next === null ? 'PIN turned off.' : profiles ? 'PIN saved. Picking your profile asks for it.' : 'PIN saved. TVs ask for it before switching to you.');
      onChanged(next !== null);
    } catch (err) {
      setError(pinError(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form
      class={SECTION}
      aria-labelledby="pin-title"
      onSubmit={(e) => {
        e.preventDefault();
        void save(pin);
      }}
    >
      <h2 id="pin-title" class={SECTION_TITLE}>
        {profiles ? 'Profile PIN' : 'TV profile PIN'}
      </h2>
      <p class="text-sm text-gray-400 mb-3 sm:max-w-prose">
        {profiles
          ? "Picking your profile asks for this PIN, here and on every TV. It's also the grown-up's PIN that lets someone leave a kids profile."
          : 'On a TV that several people use, Reeltinee asks for this PIN before switching to you. It works on every TV.'}
        {pinSet ? ' Forgot it? Set a new one here.' : ''}
      </p>
      <ErrorBox class="mb-3">{error}</ErrorBox>
      <Notice class="mb-3">{done}</Notice>
      <div class="sm:max-w-[12rem]">
        <Field label={pinSet ? 'New PIN' : 'PIN'} htmlFor="tv-pin" hint="4 digits.">
          <input
            id="tv-pin"
            name="tv-pin"
            type="password"
            inputMode="numeric"
            autocomplete="off"
            maxLength={4}
            value={pin}
            onInput={(e) => setPinValue((e.target as HTMLInputElement).value.replace(/[^0-9]/g, ''))}
            class={INPUT}
          />
        </Field>
      </div>
      <div class="flex gap-3 mt-4">
        <button type="submit" class={BTN_PRIMARY} disabled={busy}>
          {pinSet ? 'Change PIN' : 'Set PIN'}
        </button>
        {pinSet && (
          <button type="button" class={BTN_SECONDARY} disabled={busy} onClick={() => void save(null)}>
            Turn off PIN
          </button>
        )}
      </div>
    </form>
  );
}

/** What kind of device a session is on. */
function kindName(kind: string): string {
  return kind === 'web' ? 'Browser' : kind === 'tv' ? 'TV' : kind === 'mobile' ? 'Phone' : kind;
}

function Devices({ client }: { client: Client }) {
  const { signOut, server } = useSession();
  const [devices, setDevices] = useState<Device[] | null>(null);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState('');

  useEffect(() => {
    const ac = new AbortController();
    getDevices(client, ac.signal)
      .then((d) => setDevices(d))
      .catch((e: unknown) => {
        if (!ac.signal.aborted) setError(errorMessage(e));
      });
    return () => ac.abort();
  }, [client]);

  async function remove(d: Device) {
    if (d.current) {
      await signOut();
      return;
    }
    setBusy(d.id);
    setError('');
    try {
      await removeDevice(d.id, client);
      setDevices((list) => (list ?? []).filter((x) => x.id !== d.id));
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy('');
    }
  }

  return (
    <section class={SECTION} aria-labelledby="devices-title">
      <h2 id="devices-title" class={SECTION_TITLE + ' !mb-1'}>
        Your devices
      </h2>
      <p class="text-[13px] leading-snug text-gray-400 mb-3">
        Where you are signed in. Sign out a device you no longer use; it will need to sign in again.
      </p>
      <ErrorBox class="mb-3">{error}</ErrorBox>
      {!devices && !error && (
        <p class="text-sm text-gray-400 mb-3" role="status">
          Loading devices...
        </p>
      )}
      {devices && (
        <ul class="divide-y divide-white/8 mb-4" aria-label="Your devices">
          {devices.map((d) => (
            <li key={d.id} class="flex items-center justify-between gap-3 py-2.5">
              <div class="min-w-0">
                <div class="flex items-center gap-2 min-w-0">
                  <span class="text-[15px] font-medium truncate">{d.name || kindName(d.kind)}</span>
                  {d.current && (
                    <Badge tone="green" class="flex-shrink-0">
                      this device
                    </Badge>
                  )}
                </div>
                <div class="text-[13px] text-gray-400">
                  {[kindName(d.kind), methodName(d.method, oidcName(server)), d.current ? 'in use now' : 'last used ' + when(d.last_seen_at)]
                    .filter(Boolean)
                    .join(' · ')}
                </div>
              </div>
              <button
                type="button"
                class={BTN_SMALL + ' flex-shrink-0'}
                disabled={busy === d.id}
                aria-label={`Sign out ${d.name || kindName(d.kind)}${d.current ? ' (this device)' : ''}`}
                onClick={() => void remove(d)}
              >
                Sign out
              </button>
            </li>
          ))}
        </ul>
      )}
      <Link href="/pair" class={BTN_PRIMARY}>
        Pair a TV
      </Link>
    </section>
  );
}
