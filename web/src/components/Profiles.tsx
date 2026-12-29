// Profiles in the app's frame (server/docs/profiles.md): a profile's
// avatar, the PIN dialog, "Who's watching?" and the header's profile menu.
// All of it shows only when the server has the profiles capability.

import type { ComponentChildren } from 'preact';
import { useEffect, useId, useLayoutEffect, useRef, useState } from 'preact/hooks';
import { api, type Client, errorMessage } from '../api/client';
import { getProfiles, pinAsked, type PinAsk, profileError, verifyGrownUpPin, verifyMyPin } from '../api/profiles';
import type { Profile, ProfileList } from '../api/types';
import { allowed, avatarSrc, canManageProfiles, colorValue, firstName, initial, INITIALS_TEXT, notePicked, onKidsProfile, pinFor, profilesOn, wantsPicker } from '../lib/profiles';
import { Link, navigate } from '../lib/router';
import { useSession } from '../lib/session';
import { LockIcon } from './Icons';
import { BTN_PRIMARY, BTN_SECONDARY, ErrorBox, INPUT, Loading } from './ui';

/** A profile's picture: its preset on its color, or its first letter on it. Decorative: its name is always beside it. */
export function Avatar({ profile, size = 40, class: cls = '' }: { profile: Pick<Profile, 'name' | 'avatar' | 'color'>; size?: number; class?: string }) {
  const src = avatarSrc(profile.avatar);
  return (
    <span
      aria-hidden="true"
      class={'relative inline-flex flex-shrink-0 items-center justify-center rounded-full overflow-hidden select-none ' + cls}
      style={{ width: size + 'px', height: size + 'px', background: colorValue(profile.color), color: INITIALS_TEXT }}
    >
      {src ? (
        <img src={src} alt="" width={size} height={size} class="block w-full h-full" draggable={false} />
      ) : (
        // Drawn by CSS, not as text: the letter is a picture of the name beside it, not more words.
        <span data-initial={initial(profile.name)} class="font-bold leading-none before:content-[attr(data-initial)]" style={{ fontSize: Math.round(size * 0.45) + 'px' }} />
      )}
    </span>
  );
}

/** What the PIN dialog asks for. */
export function pinTitle(ask: PinAsk, who?: Pick<Profile, 'name'>): string {
  return ask === 'profile' && who ? `Enter ${who.name}'s PIN` : "Enter a grown-up's PIN";
}

/**
 * Asks for a 4-digit PIN and hands it to onPin, which throws when it isn't
 * taken: the dialog stays open with the reason and an empty field.
 */
export function PinDialog({ title, hint, onPin, onCancel }: { title: string; hint?: string; onPin: (pin: string) => Promise<void>; onCancel: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const input = useRef<HTMLInputElement>(null);
  // Its own ids: one can be open over another (SwitchCover's over the picker's).
  const id = useId();
  const [pin, setPin] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  useLayoutEffect(() => {
    const el = dialog.current;
    const previous = document.activeElement as HTMLElement | null;
    if (el?.showModal) el.showModal();
    else el?.setAttribute('open', '');
    input.current?.focus();
    return () => {
      el?.close?.();
      previous?.focus({ preventScroll: true });
    };
  }, []);

  async function submit(e: Event) {
    e.preventDefault();
    if (pin.length !== 4 || busy) return;
    setBusy(true);
    setError('');
    try {
      await onPin(pin);
    } catch (err) {
      setError(profileError(err) ?? errorMessage(err));
      setPin('');
      setBusy(false);
      input.current?.focus();
    }
  }

  return (
    <dialog
      ref={dialog}
      aria-labelledby={id + '-title'}
      aria-modal="true"
      class="popover m-auto w-[min(90vw,22rem)] p-5 text-white backdrop:bg-black/70"
      onCancel={(e) => {
        e.preventDefault();
        onCancel();
      }}
    >
      <form onSubmit={submit}>
        <h2 id={id + '-title'} class="text-lg font-semibold mb-1">
          {title}
        </h2>
        {hint && <p class="text-sm text-gray-400 mb-3">{hint}</p>}
        <ErrorBox class="mb-3">{error}</ErrorBox>
        <label for={id + '-input'} class="sr-only">
          PIN
        </label>
        <input
          ref={input}
          id={id + '-input'}
          type="password"
          inputMode="numeric"
          autocomplete="off"
          pattern="[0-9]{4}"
          maxLength={4}
          value={pin}
          onInput={(e) => setPin((e.target as HTMLInputElement).value.replace(/\D/g, '').slice(0, 4))}
          class={INPUT + ' !w-40 h-12 text-center text-2xl tracking-[0.5em] font-mono'}
        />
        <div class="flex flex-wrap gap-2 mt-4">
          <button type="submit" class={BTN_PRIMARY} disabled={busy || pin.length !== 4}>
            Continue
          </button>
          <button type="button" class={BTN_SECONDARY} onClick={onCancel}>
            Cancel
          </button>
        </div>
      </form>
    </dialog>
  );
}

interface Asking {
  ask: PinAsk;
  manage?: boolean;
  profile: Profile;
}

/**
 * "Who's watching?": the household's profiles, full screen. Choosing the
 * active one needs no switch (its PIN, if it has one, is checked with
 * /me/pin/verify); choosing another switches, with at most one PIN.
 * `onClose` makes it dismissable (opened from the menu); at launch a choice is needed.
 */
export function ProfilePicker({ onDone, onClose, launch = false, client = api }: { launch?: boolean; onDone: () => void; onClose?: () => void; client?: Client }) {
  const { me, switchProfile } = useSession();
  const [list, setList] = useState<ProfileList | null>(null);
  const [error, setError] = useState('');
  const [asking, setAsking] = useState<Asking | null>(null);
  const [busy, setBusy] = useState('');
  const [retry, setRetry] = useState(0);
  const heading = useRef<HTMLHeadingElement>(null);

  useEffect(() => {
    const ac = new AbortController();
    getProfiles(client, ac.signal)
      .then((l) => {
        if (ac.signal.aborted) return;
        if (!l.profiles.some((p) => p.id === l.active_profile_id) || l.active_profile_id !== me?.profile?.id) {
          setError('This session changed. Reload the page to continue.');
          return;
        }
        if (launch && !wantsPicker(l.profiles, Date.now(), l.active_profile_id, me?.session?.id)) {
          onDone();
          return;
        }
        setList(l);
      })
      .catch((e: unknown) => {
        if (!ac.signal.aborted) setError(errorMessage(e));
      });
    return () => ac.abort();
  }, [retry]);
  useEffect(() => {
    if (list) heading.current?.focus();
  }, [!!list]);

  const active = list?.profiles.find((p) => p.id === list.active_profile_id);

  function done(p: Profile) {
    if (p.id === active?.id) notePicked(p.id, me?.session?.id);
    onDone();
  }

  async function go(p: Profile, pin?: string, manage = false) {
    if (p.id === active?.id) {
      if (pin) await verifyMyPin(pin, client);
      if (manage) navigate('/settings/profiles');
      done(p);
      return;
    }
    if (!switchProfile) throw new Error("Switching isn't available here.");
    await switchProfile(p.id, pin);
    done(p);
  }

  async function choose(p: Profile, manage = false) {
    if (busy) return;
    setError('');
    const ask = p.id === active?.id ? (p.pin_set ? 'profile' : null) : pinFor(active, p, list?.grant === 'kids');
    if (ask) {
      setAsking({ ask, profile: p, manage });
      return;
    }
    setBusy(p.id);
    try {
      await go(p, undefined, manage);
    } catch (e) {
      const again = pinAsked(e);
      if (again) setAsking({ ask: again, profile: p });
      else setError(profileError(e) ?? errorMessage(e));
    } finally {
      setBusy('');
    }
  }

  return (
    <div
      data-stop-mini=""
      role="dialog"
      aria-modal="true"
      aria-labelledby="who-title"
      class="fixed inset-0 z-50 flex flex-col items-center justify-center overflow-y-auto bg-ink px-4 py-[max(2rem,env(safe-area-inset-top))]"
      onKeyDown={(e) => {
        if (e.key === 'Escape' && onClose && !asking) onClose();
      }}
    >
      <h1 id="who-title" ref={heading} tabIndex={-1} class="font-display text-3xl sm:text-5xl font-bold mb-8 sm:mb-12 outline-none">
        Who's watching?
      </h1>
      <ErrorBox class="mb-6 max-w-md">{error}</ErrorBox>
      {!list && !error && <Loading what="profiles" />}
      {list && (
        <ul class="flex flex-wrap justify-center gap-5 sm:gap-8 max-w-4xl" aria-label={list.household.name}>
          {list.profiles.map((p) => (
            <li key={p.id}>
              <button
                type="button"
                data-profile={p.id}
                disabled={!!busy}
                aria-current={p.id === list.active_profile_id ? 'true' : undefined}
                // Its visible words first (name, Kids), then whether it asks for a PIN.
                aria-label={p.name + (p.kind === 'kids' ? ' Kids' : '') + (p.pin_set ? ', PIN' : '')}
                onClick={() => void choose(p)}
                class="group flex flex-col items-center gap-2 w-28 sm:w-36 rounded-xl p-2"
              >
                <span class="relative flex rounded-full ring-0 group-hover:ring-4 group-focus-visible:ring-4 ring-cream transition-shadow">
                  <Avatar profile={p} size={112} class="!w-24 !h-24 sm:!w-28 sm:!h-28" />
                  {p.pin_set && (
                    <span class="absolute -bottom-1 -right-1 flex items-center justify-center w-8 h-8 rounded-full bg-ink border border-white/20">
                      <LockIcon class="w-4 h-4" />
                    </span>
                  )}
                </span>
                <span class="text-base sm:text-lg font-semibold text-gray-200 group-hover:text-white max-w-full truncate">{p.name}</span>{' '}
                {p.kind === 'kids' && <span class="badge bg-white/10 text-gray-200">Kids</span>}
              </button>
            </li>
          ))}
        </ul>
      )}
      <div class="flex flex-wrap justify-center gap-3 mt-10">
        {!list && error && (
          <button type="button" class={BTN_SECONDARY} onClick={() => { setError(''); setRetry(retry + 1); }}>Try again</button>
        )}
        {active && canManageProfiles(me) && (
          <button type="button" class={BTN_SECONDARY} disabled={!!busy} onClick={() => void choose(active, true)}>
            Manage profiles
          </button>
        )}
        {onClose && (
          <button type="button" class={BTN_SECONDARY} onClick={onClose}>
            Cancel
          </button>
        )}
      </div>
      {asking && (
        <PinDialog
          title={pinTitle(asking.ask, asking.profile)}
          hint={asking.ask === 'grown_up' ? 'Leaving a kids profile needs a grown-up.' : undefined}
          onCancel={() => setAsking(null)}
          onPin={async (pin) => {
            try {
              await go(asking.profile, pin, asking.manage);
            } catch (e) {
              const again = pinAsked(e);
              // The server asked for the other PIN: ask for that one instead.
              if (again && again !== asking.ask) {
                setAsking({ ask: again, profile: asking.profile });
                return;
              }
              throw e;
            }
            setAsking(null);
          }}
        />
      )}
    </div>
  );
}

/** One row of the profile menu. */
function MenuItem({ children, onSelect, href }: { children: ComponentChildren; onSelect: () => void; href?: string }) {
  const cls = 'flex w-full items-center gap-3 min-h-11 px-3 rounded-lg text-left text-sm text-gray-200 hover:bg-white/10 hover:text-white focus-visible:bg-white/10';
  return href ? (
    <Link role="menuitem" href={href} class={cls} onClick={onSelect}>
      {children}
    </Link>
  ) : (
    <button role="menuitem" type="button" class={cls} onClick={onSelect}>
      {children}
    </button>
  );
}

/**
 * The header's person: the active profile's avatar and first name (just
 * the avatar on a phone), opening Switch profile, Manage profiles (grown-ups)
 * and Account. Not drawn without the profiles capability.
 */
export function ProfileMenu({ small = false }: { small?: boolean }) {
  const { me, pickProfile } = useSession();
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (!open) return;
    box.current?.querySelector<HTMLElement>('[role="menuitem"]')?.focus();
    const away = (e: Event) => {
      if (!box.current?.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener('pointerdown', away);
    return () => document.removeEventListener('pointerdown', away);
  }, [open]);

  const profile = me?.profile;
  if (!profile) return null;
  const close = () => {
    setOpen(false);
    button.current?.focus();
  };

  return (
    <div
      ref={box}
      class="relative"
      onKeyDown={(e) => {
        if (!open) return;
        if (e.key === 'Escape') {
          e.preventDefault();
          close();
        } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
          e.preventDefault();
          const items = [...(box.current?.querySelectorAll<HTMLElement>('[role="menuitem"]') ?? [])];
          const at = items.indexOf(document.activeElement as HTMLElement);
          items[(at + (e.key === 'ArrowDown' ? 1 : items.length - 1)) % items.length]?.focus();
        }
      }}
    >
      <button
        ref={button}
        type="button"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={`${profile.name}, profile menu`}
        onClick={() => setOpen((o) => !o)}
        class={
          'flex items-center gap-2 rounded-full min-h-10 ' +
          (small ? '' : 'pr-3 pl-1 hover:bg-white/10 ' + (open ? 'bg-white/10 ' : ''))
        }
      >
        <Avatar profile={profile} size={small ? 40 : 34} />
        {!small && <span class="text-[15px] font-semibold text-gray-200 max-w-32 truncate">{firstName(profile.name)}</span>}
      </button>
      {open && (
        <div role="menu" aria-label="Profile" class="popover absolute right-0 top-full mt-2 z-40 w-60 p-1.5">
          <div class="flex items-center gap-3 px-3 py-2 mb-1 border-b border-white/8">
            <Avatar profile={profile} size={36} />
            <div class="min-w-0">
              <div class="font-semibold truncate">{profile.name}</div>
              {me.household && <div class="text-xs text-gray-400 truncate">{me.household.name}</div>}
            </div>
          </div>
          <MenuItem
            onSelect={() => {
              setOpen(false);
              pickProfile?.();
            }}
          >
            Switch profile
          </MenuItem>
          {canManageProfiles(me) && (
            <MenuItem href="/settings/profiles" onSelect={() => setOpen(false)}>
              Manage profiles
            </MenuItem>
          )}
          <MenuItem href="/settings/account" onSelect={() => setOpen(false)}>
            Account
          </MenuItem>
        </div>
      )}
    </div>
  );
}

/** Goes Home first when a page plays something: switching ends the old session's playback. */
export function leavePlayback(): void {
  if (window.location.pathname.startsWith('/play/')) navigate('/', { replace: true });
}

/**
 * The kids lock (server/docs/profiles.md): on a kids profile, Settings and
 * pairing a TV wait for a grown-up's PIN, checked with
 * /profiles/grown-up-pin/verify. Anything else passes straight through.
 */
export function KidsGate({ children, client = api, destination = 'continue' }: { children: ComponentChildren; client?: Client; destination?: string }) {
  const { me, server } = useSession();
  const [asking, setAsking] = useState(false);
  const [open, setOpen] = useState(false);
  if (!profilesOn(server) || !onKidsProfile(me) || me?.kids_pin_exempt || open) return <>{children}</>;
  return (
    <div class="max-w-md mx-auto text-center pt-10">
      <h1 class="text-xl font-bold mb-2">Ask a grown-up</h1>
      <p class="text-sm text-gray-400 mb-5">To {destination}, enter a grown-up's PIN.</p>
      <button type="button" class={BTN_PRIMARY + ' max-w-full whitespace-normal! h-auto! py-2'} onClick={() => setAsking(true)}>
        Enter a grown-up's PIN
      </button>
      {asking && (
        <PinDialog
          title={pinTitle('grown_up')}
          onCancel={() => setAsking(false)}
          onPin={async (pin) => {
            await verifyGrownUpPin(pin, client);
            setAsking(false);
            setOpen(true);
          }}
        />
      )}
    </div>
  );
}

/**
 * Draws its children only when this session may do `what` (/me's
 * permissions, with profiles on): a kids profile sees no Record, Keep or
 * problem report; its screens are otherwise the same. Without profiles the
 * server's own answers decide, as before.
 */
export function Allowed({ what, children }: { what: 'record' | 'keep' | 'report_problems'; children: ComponentChildren }) {
  const { me } = useSession();
  return allowed(me, what) ? <>{children}</> : null;
}
