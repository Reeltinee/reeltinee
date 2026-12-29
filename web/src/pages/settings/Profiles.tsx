// Settings, Profiles (server/docs/profiles.md): the household's profiles,
// for any grown-up (all grown-ups are equal). Add one, rename it, pick its
// avatar and color, set a kids profile's limits, set or clear another
// grown-up's PIN, and remove one. A kids profile sees none of it. Shown only
// with the server's profiles capability.

import { useEffect, useState } from 'preact/hooks';
import { api, type Client, errorMessage } from '../../api/client';
import { createProfile, deleteProfile, getProfiles, profileError, setProfilePin, updateProfile } from '../../api/profiles';
import type { Category, KidsLimits, Profile, ProfileKind, ProfileList } from '../../api/types';
import { ChoiceDialog } from '../../components/ChoiceDialog';
import { PencilIcon, PlusIcon } from '../../components/Icons';
import { Avatar } from '../../components/Profiles';
import { BTN_PRIMARY, BTN_SECONDARY, BTN_SMALL, CHECKBOX, Choice, ErrorBox, Field, INPUT, Loading, Notice, SECTION, SECTION_TITLE, SELECT, Toggle } from '../../components/ui';
import { askAfterIdle, AVATARS, canManageProfiles, COLOR_IDS, colorValue, setAskAfterIdle } from '../../lib/profiles';
import { Link } from '../../lib/router';
import { useSession } from '../../lib/session';
import { RATING_CHOICES } from './policy';

/** A household has at most this many profiles. */
export const PROFILE_LIMIT = 12;

/** What a profile's row says under its name. */
export function profileSummary(p: Profile): string {
  if (p.kind === 'kids') {
    const l = p.kids_limits;
    const age = l && l.max_age > 0 ? `up to ${l.max_age}+` : 'all ages';
    const live = !l || l.live_categories.length === 0 ? 'no live TV' : `live TV: ${l.live_categories.join(', ')}`;
    return `Kids, ${age}, ${live}`;
  }
  return p.pin_set ? 'Grown-up, PIN on' : 'Grown-up, no PIN';
}

/** The color a new profile starts with, picked from its name, as the server does when none is sent. */
export function colorFor(name: string): string {
  let h = 0;
  for (const c of name) h = (h * 31 + c.codePointAt(0)!) >>> 0;
  return COLOR_IDS[h % COLOR_IDS.length]!;
}

interface Draft {
  name: string;
  kind: ProfileKind;
  avatar: string | null;
  color: string;
  limits: KidsLimits;
}

const NEW_LIMITS: KidsLimits = { max_age: 7, allow_unrated: false, live_categories: [] };

function draftOf(p: Profile | null): Draft {
  return p
    ? { name: p.name, kind: p.kind, avatar: p.avatar, color: p.color, limits: p.kids_limits ?? NEW_LIMITS }
    : { name: '', kind: 'grown_up', avatar: null, color: '', limits: NEW_LIMITS };
}

/** Why a draft can't be saved, or "". */
export function draftProblem(d: Pick<Draft, 'name'>): string {
  const n = d.name.trim();
  if (!n) return 'Give the profile a name.';
  if ([...n].length > 40) return 'A name is 40 characters at most.';
  return '';
}

export function ProfilesSection({ client = api }: { client?: Client }) {
  const { me, setMe } = useSession();
  const [list, setList] = useState<ProfileList | null>(null);
  const [error, setError] = useState('');
  const [editing, setEditing] = useState<string | null>(null);
  const [removing, setRemoving] = useState<Profile | null>(null);
  const [note, setNote] = useState('');

  const load = () => {
    getProfiles(client)
      .then(setList)
      .catch((e: unknown) => setError(errorMessage(e)));
  };
  useEffect(load, []);

  if (!canManageProfiles(me)) {
    return (
      <div class={SECTION}>
        <h2 class={SECTION_TITLE}>Profiles</h2>
        <p class="text-sm text-gray-400">A grown-up manages the household's profiles.</p>
      </div>
    );
  }
  if (!list) return error ? <ErrorBox retry={load}>{error}</ErrorBox> : <Loading what="profiles" />;

  const grownUpPin = list.profiles.some((p) => p.kind === 'grown_up' && p.pin_set);
  const full = list.profiles.length >= PROFILE_LIMIT;

  function saved(p: Profile) {
    setList((l) => (l ? { ...l, profiles: l.profiles.some((x) => x.id === p.id) ? l.profiles.map((x) => (x.id === p.id ? p : x)) : [...l.profiles, p] } : l));
    // The active profile's own changes show in the header at once.
    if (me?.profile?.id === p.id) setMe({ ...me, profile: p });
    setEditing(null);
  }

  async function remove(p: Profile) {
    setRemoving(null);
    setError('');
    try {
      await deleteProfile(p.id, client);
      setList((l) => (l ? { ...l, profiles: l.profiles.filter((x) => x.id !== p.id) } : l));
      setNote(`Removed ${p.name}.`);
    } catch (e) {
      setError(profileError(e) ?? errorMessage(e));
    }
  }

  return (
    <>
      <div class={SECTION}>
        <h2 class={SECTION_TITLE}>Profiles</h2>
        <p class="text-sm text-gray-400 mb-4 sm:max-w-prose">
          Each profile in {list.household.name} has its own Continue watching, Saved and settings. Any grown-up can change these.
        </p>
        <ErrorBox class="mb-3">{error}</ErrorBox>
        <Notice class="mb-3">{note}</Notice>
        <ul class="space-y-2" aria-label="Profiles">
          {list.profiles.map((p) => (
            <li key={p.id} class="rounded-lg bg-white/5">
              <div class="flex items-center gap-3 px-3 py-2 min-h-14">
                <Avatar profile={p} size={44} />
                <div class="min-w-0 flex-1">
                  <div class="font-semibold truncate">
                    {p.name}
                    {p.id === list.active_profile_id && <span class="text-gray-400 font-normal"> (you)</span>}
                  </div>
                  <div class="text-xs text-gray-400 truncate">{profileSummary(p)}</div>
                </div>
                <button
                  type="button"
                  class={BTN_SMALL + ' inline-flex items-center gap-1.5'}
                  aria-expanded={editing === p.id}
                  aria-label={`Edit ${p.name}`}
                  onClick={() => setEditing(editing === p.id ? null : p.id)}
                >
                  <PencilIcon class="w-4 h-4" />
                  Edit
                </button>
              </div>
              {editing === p.id && (
                <div class="p-3 border-t border-white/8 space-y-5">
                  <ProfileForm client={client} profile={p} grownUpPin={grownUpPin} onSaved={saved} onCancel={() => setEditing(null)} />
                  {p.kind === 'grown_up' && p.id !== list.active_profile_id && (
                    <OtherPin
                      client={client}
                      profile={p}
                      onChanged={(pinSet) => setList((l) => (l ? { ...l, profiles: l.profiles.map((x) => (x.id === p.id ? { ...x, pin_set: pinSet } : x)) } : l))}
                    />
                  )}
                  {p.id === list.active_profile_id ? (
                    <p class="text-xs text-gray-400">
                      Your own PIN is in{' '}
                      <Link href="/settings/account" class="underline">
                        Account
                      </Link>
                      . To remove this profile, switch to another one first.
                    </p>
                  ) : (
                    <button type="button" class="btn btn-danger" onClick={() => setRemoving(p)}>
                      Remove {p.name}
                    </button>
                  )}
                </div>
              )}
            </li>
          ))}
        </ul>
        <div class="mt-4">
          {editing === 'new' ? (
            <div class="rounded-lg bg-white/5 p-3">
              <h3 class="font-semibold mb-3">Add a profile</h3>
              <ProfileForm client={client} profile={null} grownUpPin={grownUpPin} onSaved={saved} onCancel={() => setEditing(null)} />
            </div>
          ) : (
            <button type="button" class={BTN_PRIMARY + ' inline-flex items-center gap-1.5'} disabled={full} onClick={() => setEditing('new')}>
              <PlusIcon class="w-4 h-4" />
              Add profile
            </button>
          )}
          {full && <p class="text-xs text-gray-400 mt-2">A household can have up to {PROFILE_LIMIT} profiles.</p>}
        </div>
      </div>
      <AskAgain />
      {removing && (
        <ChoiceDialog
          title={`Remove ${removing.name}?`}
          primary="Keep"
          secondary="Remove"
          onPrimary={() => setRemoving(null)}
          onSecondary={() => void remove(removing)}
        >
          <p class="text-sm text-gray-300 mt-2">Their watch history, saved items, settings and downloads go with them. The household's recordings stay.</p>
        </ChoiceDialog>
      )}
    </>
  );
}

/** This device's choice to ask "Who's watching?" again after about 4 hours away. */
function AskAgain() {
  const [on, setOn] = useState(askAfterIdle);
  return (
    <div class={SECTION}>
      <div class="flex items-center justify-between gap-4">
        <div>
          <div id="ask-again" class="font-medium">
            Ask who's watching after 4 hours away
          </div>
          <div id="ask-again-hint" class="text-xs text-gray-400">
            This browser only. It always asks when it opens.
          </div>
        </div>
        <Toggle
          checked={on}
          labelledBy="ask-again"
          describedBy="ask-again-hint"
          onChange={(v) => {
            setAskAfterIdle(v);
            setOn(v);
          }}
        />
      </div>
    </div>
  );
}

/** Add (profile null) or change a profile. */
export function ProfileForm({
  client,
  profile,
  grownUpPin,
  onSaved,
  onCancel,
}: {
  client: Client;
  profile: Profile | null;
  grownUpPin: boolean;
  onSaved: (p: Profile) => void;
  onCancel: () => void;
}) {
  const [d, setD] = useState(() => draftOf(profile));
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const id = 'pf-' + (profile?.id ?? 'new');
  const color = d.color || colorFor(d.name);
  const needsPin = !profile && d.kind === 'kids' && !grownUpPin;

  async function submit(e: Event) {
    e.preventDefault();
    const problem = draftProblem(d);
    setError(problem);
    if (problem) return;
    setBusy(true);
    try {
      const name = d.name.trim();
      const p = profile
        ? await updateProfile(
            profile.id,
            {
              ...(name !== profile.name ? { name } : {}),
              ...(d.avatar !== profile.avatar ? { avatar: d.avatar ?? '' } : {}),
              ...(color !== profile.color ? { color } : {}),
              ...(profile.kind === 'kids' ? { kids_limits: d.limits } : {}),
            },
            client,
          )
        : await createProfile({ name, kind: d.kind, avatar: d.avatar, color, ...(d.kind === 'kids' ? { kids_limits: d.limits } : {}) }, client);
      onSaved(p);
    } catch (err) {
      setError(profileError(err) ?? errorMessage(err));
      setBusy(false);
    }
  }

  return (
    <form onSubmit={submit} class="space-y-4" aria-label={profile ? `Edit ${profile.name}` : 'Add a profile'}>
      <ErrorBox>{error}</ErrorBox>
      <div class="flex items-end gap-4">
        <Avatar profile={{ name: d.name || '?', avatar: d.avatar, color }} size={64} />
        <div class="flex-1 sm:max-w-xs">
          <Field label="Name" htmlFor={id + '-name'}>
            <input
              id={id + '-name'}
              value={d.name}
              maxLength={40}
              autocomplete="off"
              required
              onInput={(e) => setD({ ...d, name: (e.target as HTMLInputElement).value })}
              class={INPUT}
            />
          </Field>
        </div>
      </div>
      {!profile && (
        <div>
          <div id={id + '-kind'} class="block text-sm font-medium mb-1">
            Kind
          </div>
          <Choice
            labelledBy={id + '-kind'}
            value={d.kind}
            options={[
              { value: 'grown_up', label: 'Grown-up' },
              { value: 'kids', label: 'Kids' },
            ]}
            onChange={(kind) => setD({ ...d, kind })}
          />
          <p class="text-xs text-gray-400 mt-1">
            {d.kind === 'kids'
              ? "A kids profile sees only what its limits allow, and leaving it needs a grown-up's PIN."
              : "Every grown-up can manage profiles. This can't change later."}
          </p>
        </div>
      )}
      <fieldset>
        <legend class="block text-sm font-medium mb-1">Avatar</legend>
        <div role="radiogroup" aria-label="Avatar" class="flex flex-wrap gap-2">
          {[null, ...AVATARS].map((a) => {
            const on = d.avatar === a;
            return (
              <button
                key={a ?? 'initials'}
                type="button"
                role="radio"
                aria-checked={on}
                aria-label={a ?? 'Initials'}
                onClick={() => setD({ ...d, avatar: a })}
                class={'rounded-full p-0.5 ring-2 ' + (on ? 'ring-cream' : 'ring-transparent hover:ring-white/40')}
              >
                <Avatar profile={{ name: d.name || '?', avatar: a, color }} size={44} />
              </button>
            );
          })}
        </div>
      </fieldset>
      <fieldset>
        <legend class="block text-sm font-medium mb-1">Color</legend>
        <div role="radiogroup" aria-label="Color" class="flex flex-wrap gap-2">
          {COLOR_IDS.map((c) => {
            const on = color === c;
            return (
              <button
                key={c}
                type="button"
                role="radio"
                aria-checked={on}
                aria-label={c}
                onClick={() => setD({ ...d, color: c })}
                class={'w-11 h-11 rounded-full flex items-center justify-center ring-2 ' + (on ? 'ring-cream' : 'ring-transparent hover:ring-white/40')}
              >
                <span class="block w-8 h-8 rounded-full" style={{ background: colorValue(c) }} />
              </button>
            );
          })}
        </div>
      </fieldset>
      {(profile ? profile.kind : d.kind) === 'kids' && <KidsLimitsForm id={id} value={d.limits} client={client} onChange={(limits) => setD({ ...d, limits })} />}
      {needsPin && (
        <Notice>
          Leaving a kids profile needs a grown-up's PIN, and no grown-up has one yet. Set yours in{' '}
          <Link href="/settings/account" class="underline">
            Account
          </Link>{' '}
          first.
        </Notice>
      )}
      <div class="flex flex-wrap gap-2">
        <button type="submit" class={BTN_PRIMARY} disabled={busy || needsPin}>
          {profile ? 'Save' : 'Add profile'}
        </button>
        <button type="button" class={BTN_SECONDARY} onClick={onCancel}>
          Cancel
        </button>
      </div>
    </form>
  );
}

/** A kids profile's limits. No category checked means no live TV. */
function KidsLimitsForm({ id, value, client, onChange }: { id: string; value: KidsLimits; client: Client; onChange: (l: KidsLimits) => void }) {
  const [names, setNames] = useState<string[]>([]);
  useEffect(() => {
    client
      .get<{ categories: Category[] }>('/categories?kind=channel')
      .then((r) => setNames([...new Set(r.categories.map((c) => c.name))].sort((a, b) => a.localeCompare(b))))
      .catch(() => setNames([]));
  }, []);
  // A saved name no longer in the lineup stays listed so it can be unchecked.
  const all = [...new Set([...names, ...value.live_categories])];
  return (
    <fieldset class="space-y-3">
      <legend class="block text-sm font-medium mb-1">Kids limits</legend>
      <Field label="Highest allowed rating" htmlFor={id + '-max-age'}>
        <select
          id={id + '-max-age'}
          class={SELECT + ' sm:max-w-xs'}
          value={String(value.max_age)}
          onChange={(e) => onChange({ ...value, max_age: Number((e.target as HTMLSelectElement).value) })}
        >
          {RATING_CHOICES.map((r) => (
            <option key={r.age} value={String(r.age)}>
              {r.label}
            </option>
          ))}
        </select>
      </Field>
      <label class="flex items-center gap-2 cursor-pointer">
        <input
          type="checkbox"
          role="switch"
          class={CHECKBOX}
          checked={value.allow_unrated}
          onChange={(e) => onChange({ ...value, allow_unrated: (e.target as HTMLInputElement).checked })}
        />
        <span class="text-sm">Allow titles without a rating</span>
      </label>
      <fieldset>
        <legend class="block text-sm font-medium mb-1">Live TV categories</legend>
        <p class="text-xs text-gray-400 mb-1">Only these categories show. None checked means no live TV.</p>
        <div class="flex flex-wrap gap-x-4 gap-y-1">
          {all.length === 0 && <span class="text-xs text-gray-400">No categories yet.</span>}
          {all.map((n) => (
            <label key={n} class="flex items-center gap-2 cursor-pointer min-h-8">
              <input
                type="checkbox"
                class={CHECKBOX}
                checked={value.live_categories.includes(n)}
                onChange={(e) => {
                  const on = (e.target as HTMLInputElement).checked;
                  onChange({ ...value, live_categories: on ? [...value.live_categories, n] : value.live_categories.filter((x) => x !== n) });
                }}
              />
              <span class="text-sm">{n}</span>
            </label>
          ))}
        </div>
      </fieldset>
    </fieldset>
  );
}

/** Another grown-up's PIN, for a forgotten one: any grown-up sets or clears it. */
function OtherPin({ client, profile, onChanged }: { client: Client; profile: Profile; onChanged: (pinSet: boolean) => void }) {
  const [pin, setPin] = useState('');
  const [error, setError] = useState('');
  const [done, setDone] = useState('');
  const [busy, setBusy] = useState(false);
  const id = 'op-' + profile.id;
  const { me } = useSession();
  const pairedPin = (me?.session?.method === 'pairing' || !!me?.grant) && me?.profile?.pin_set;
  const [current, setCurrent] = useState('');

  async function save(next: string | null) {
    setDone('');
    if (pairedPin && current.length !== 4) {
      setError('Enter your own four-digit PIN.');
      return;
    }
    if (next !== null && !/^[0-9]{4}$/.test(next)) {
      setError('A PIN is 4 digits.');
      return;
    }
    setError('');
    setBusy(true);
    try {
      await setProfilePin(profile.id, next, client, pairedPin ? current : undefined);
      setCurrent('');
      setPin('');
      setDone(next === null ? `${profile.name}'s PIN is off.` : `${profile.name}'s PIN is set.`);
      onChanged(next !== null);
    } catch (e) {
      setError(profileError(e) ?? errorMessage(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form
      aria-label={`${profile.name}'s PIN`}
      onSubmit={(e) => {
        e.preventDefault();
        void save(pin);
      }}
    >
      <ErrorBox class="mb-2">{error}</ErrorBox>
      <Notice class="mb-2">{done}</Notice>
      <div class="flex flex-wrap items-end gap-2">
        {pairedPin && (
          <Field label="Your current PIN" htmlFor={id + '-current'}>
            <input id={id + '-current'} type="password" inputMode="numeric" autocomplete="off" maxLength={4}
              value={current} onInput={(e) => setCurrent(e.currentTarget.value.replace(/[^0-9]/g, ''))} class={INPUT} />
          </Field>
        )}
        <div class="w-40">
          <Field label={profile.pin_set ? `New PIN for ${profile.name}` : `PIN for ${profile.name}`} htmlFor={id}>
            <input
              id={id}
              type="password"
              inputMode="numeric"
              autocomplete="off"
              maxLength={4}
              value={pin}
              onInput={(e) => setPin((e.target as HTMLInputElement).value.replace(/[^0-9]/g, ''))}
              class={INPUT}
            />
          </Field>
        </div>
        <button type="submit" class={BTN_SECONDARY} disabled={busy}>
          {profile.pin_set ? 'Change PIN' : 'Set PIN'}
        </button>
        {profile.pin_set && (
          <button type="button" class={BTN_SECONDARY} disabled={busy} onClick={() => void save(null)}>
            Turn off PIN
          </button>
        )}
      </div>
    </form>
  );
}
