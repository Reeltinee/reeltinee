// Admin: groups, their members and access policy, and the default policy.
// No Python equivalent; styled after settings.html.

import { useEffect, useState } from 'preact/hooks';
import { api, ApiError } from '../../api/client';
import type { Category, Group, Policy, Source } from '../../api/types';
import { CloseIcon } from '../../components/Icons';
import { Badge, BTN_DANGER, BTN_PRIMARY, BTN_SECONDARY, CHECKBOX, Field, INPUT, ROW, ROW_BODY, ROW_SUMMARY, SECTION, SECTION_TITLE, SELECT } from '../../components/ui';
import { profilesOn } from '../../lib/profiles';
import { useSession } from '../../lib/session';
import { AdminError, type KnownUser, resolveUser, UserPicker } from './common';
import { describePolicy, formToPolicy, type PolicyForm, policyToForm, RATING_CHOICES } from './policy';

export function GroupsSection({
  groups,
  setGroups,
  sources,
  kinds,
  users,
  error,
}: {
  groups: Group[];
  setGroups: (f: (g: Group[]) => Group[]) => void;
  sources: Source[];
  kinds: string[];
  users: KnownUser[];
  error: unknown;
}) {
  const profiles = profilesOn(useSession().server);
  const name = (id: string) => sources.find((s) => s.id === id)?.name ?? id;
  return (
    <>
      <div id="groups" class={SECTION}>
        <h2 class={SECTION_TITLE}>Groups</h2>
        <p class="text-sm text-gray-400 mb-3">
          {profiles
            ? 'Source and Kids limits here apply when a new login is created. Existing households and profiles keep their own limits. Group admin rights still apply.'
            : "A group's policy says which sources its members see and whether they are admins. A user sees what all their groups allow."}
        </p>
        <AdminError err={error} />
        <ul class="space-y-2">
          {groups.map((g) => (
            <li key={g.id}>
              <GroupRow
                group={g}
                summary={describePolicy(g.policy, name)}
                sources={sources}
                kinds={kinds}
                users={users}
                onChange={(n) => setGroups((gs) => gs.map((x) => (x.id === n.id ? n : x)))}
                onDelete={() => setGroups((gs) => gs.filter((x) => x.id !== g.id))}
              />
            </li>
          ))}
          <li>
            <AddGroup sources={sources} kinds={kinds} onAdded={(g) => setGroups((gs) => [...gs, g].sort((a, b) => a.name.localeCompare(b.name)))} />
          </li>
        </ul>
      </div>
      <DefaultPolicy sources={sources} kinds={kinds} />
    </>
  );
}

function PolicyEditor({
  id,
  value,
  onChange,
  sources,
  kinds,
  allowAdmin = true,
  allowUnset = true,
}: {
  id: string;
  value: PolicyForm;
  onChange: (f: PolicyForm) => void;
  sources: Source[];
  kinds: string[];
  allowAdmin?: boolean;
  allowUnset?: boolean;
}) {
  const modes: { v: PolicyForm['mode']; label: string }[] = [
    ...(allowUnset ? [{ v: 'unset' as const, label: "Not set (this group neither grants nor restricts sources)" }] : []),
    { v: 'all', label: 'Every enabled source' },
    { v: 'some', label: 'Only these sources:' },
  ];
  return (
    <div class="space-y-3">
      {allowAdmin && (
        <label class="flex items-center gap-2 cursor-pointer">
          <input type="checkbox" class={CHECKBOX} checked={value.admin} onChange={(e) => onChange({ ...value, admin: (e.target as HTMLInputElement).checked })} />
          <span class="text-sm">Members are admins (admins see every enabled source)</span>
        </label>
      )}
      <fieldset>
        <legend class="block text-sm font-medium mb-1">Sources</legend>
        <div class="space-y-1">
          {modes.map((m) => (
            <label key={m.v} class="flex items-center gap-2 cursor-pointer">
              <input
                type="radio"
                name={id + '-mode'}
                class={CHECKBOX}
                checked={value.mode === m.v}
                onChange={() => onChange({ ...value, mode: m.v })}
              />
              <span class="text-sm">{m.label}</span>
            </label>
          ))}
        </div>
        {value.mode === 'some' && (
          <div class="mt-2 ml-6 flex flex-wrap gap-x-4 gap-y-1">
            {sources.length === 0 && <span class="text-xs text-gray-400">No sources yet.</span>}
            {sources.map((s) => (
              <label key={s.id} class="flex items-center gap-2 cursor-pointer">
                <input
                  type="checkbox"
                  class={CHECKBOX}
                  checked={value.ids.includes(s.id)}
                  onChange={(e) => {
                    const on = (e.target as HTMLInputElement).checked;
                    onChange({ ...value, ids: on ? [...value.ids, s.id] : value.ids.filter((x) => x !== s.id) });
                  }}
                />
                <span class="text-sm">{s.name}</span>
              </label>
            ))}
          </div>
        )}
      </fieldset>
      <Field label="Preferred source kinds" htmlFor={id + '-prefer'} hint={`Best first, comma-separated: which copy of a movie in several sources is listed. Kinds: ${kinds.join(', ')}.`}>
        <input
          id={id + '-prefer'}
          value={value.prefer}
          placeholder={kinds.slice(0, 2).join(', ')}
          autocomplete="off"
          onInput={(e) => onChange({ ...value, prefer: (e.target as HTMLInputElement).value })}
          class={INPUT}
        />
      </Field>
      <KidsControls id={id} value={value} onChange={onChange} />
    </div>
  );
}

function KidsControls({ id, value, onChange }: { id: string; value: PolicyForm; onChange: (f: PolicyForm) => void }) {
  const [names, setNames] = useState<string[]>([]);
  useEffect(() => {
    if (!value.kids) return;
    api
      .get<{ categories: Category[] }>('/categories?kind=channel')
      .then((r) => setNames([...new Set(r.categories.map((c) => c.name))].sort((a, b) => a.localeCompare(b))))
      .catch(() => setNames([]));
  }, [value.kids]);
  // A saved name no longer in the lineup stays listed so it can be unchecked.
  const all = [...new Set([...names, ...value.liveCategories])];
  return (
    <fieldset class="space-y-3">
      <legend class="block text-sm font-medium mb-1">Kids profile</legend>
      <label class="flex items-center gap-2 cursor-pointer">
        <input type="checkbox" role="switch" class={CHECKBOX} checked={value.kids} onChange={(e) => onChange({ ...value, kids: (e.target as HTMLInputElement).checked })} />
        <span class="text-sm">Kids profile (blocks titles above the highest allowed rating everywhere)</span>
      </label>
      {value.kids && (
        <div class="ml-6 space-y-3">
          <Field label="Highest allowed rating" htmlFor={id + '-max-age'}>
            <select id={id + '-max-age'} class={SELECT} value={String(value.maxAge)} onChange={(e) => onChange({ ...value, maxAge: Number((e.target as HTMLSelectElement).value) })}>
              {RATING_CHOICES.map((r) => (
                <option key={r.age} value={String(r.age)}>
                  {r.label}
                </option>
              ))}
            </select>
          </Field>
          <label class="flex items-center gap-2 cursor-pointer">
            <input type="checkbox" role="switch" class={CHECKBOX} checked={value.allowUnrated} onChange={(e) => onChange({ ...value, allowUnrated: (e.target as HTMLInputElement).checked })} />
            <span class="text-sm">Allow titles without a rating</span>
          </label>
          <fieldset>
            <legend class="block text-sm font-medium mb-1">Live TV categories</legend>
            <p class="text-xs text-gray-400 mb-1">Only these categories show. None checked means no live TV.</p>
            <div class="flex flex-wrap gap-x-4 gap-y-1">
              {all.length === 0 && <span class="text-xs text-gray-400">No categories yet.</span>}
              {all.map((n) => (
                <label key={n} class="flex items-center gap-2 cursor-pointer">
                  <input
                    type="checkbox"
                    class={CHECKBOX}
                    checked={value.liveCategories.includes(n)}
                    onChange={(e) => {
                      const on = (e.target as HTMLInputElement).checked;
                      onChange({ ...value, liveCategories: on ? [...value.liveCategories, n] : value.liveCategories.filter((x) => x !== n) });
                    }}
                  />
                  <span class="text-sm">{n}</span>
                </label>
              ))}
            </div>
          </fieldset>
        </div>
      )}
    </fieldset>
  );
}

function GroupRow({
  group: g,
  summary,
  sources,
  kinds,
  users,
  onChange,
  onDelete,
}: {
  group: Group;
  summary: string;
  sources: Source[];
  kinds: string[];
  users: KnownUser[];
  onChange: (g: Group) => void;
  onDelete: () => void;
}) {
  const [name, setName] = useState(g.name);
  const [oidc, setOidc] = useState(g.oidc_group ?? '');
  const [policy, setPolicy] = useState(() => policyToForm(g.policy));
  const [member, setMember] = useState('');
  const [err, setErr] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const [saved, setSaved] = useState(false);
  const id = 'g-' + g.id;

  async function act(fn: () => Promise<void>) {
    setBusy(true);
    setErr(null);
    setSaved(false);
    try {
      await fn();
    } catch (e) {
      setErr(e);
    } finally {
      setBusy(false);
    }
  }

  return (
    <details class={ROW}>
      <summary class={ROW_SUMMARY + ' flex-wrap'}>
        <div class="min-w-0">
          <span class="font-medium">{g.name}</span>
          {g.policy.admin && <Badge class="ml-2 !bg-white/85 !text-ink">admin</Badge>}
          {g.oidc_group && <Badge class="ml-2">OIDC: {g.oidc_group}</Badge>}
          <div class="text-sm text-gray-400 truncate">
            {g.members.length} member{g.members.length === 1 ? '' : 's'} · {summary}
          </div>
        </div>
        <span class="text-gray-500 text-xs group-open:hidden flex-shrink-0">Expand</span>
      </summary>
      <div class={ROW_BODY + ' space-y-4'}>
        <AdminError err={err} />
        <form
          class="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            void act(async () => {
              const r = await api.patch<Group>(`/admin/groups/${g.id}`, { name: name.trim(), oidc_group: oidc.trim(), policy: formToPolicy(policy) });
              onChange(r);
              setSaved(true);
            });
          }}
        >
          <div class="grid grid-cols-[repeat(auto-fit,minmax(min(100%,10rem),1fr))] gap-3">
            <Field label="Name" htmlFor={id + '-name'} required>
              <input id={id + '-name'} value={name} required maxLength={100} onInput={(e) => setName((e.target as HTMLInputElement).value)} class={INPUT} />
            </Field>
            <Field label="OIDC group" htmlFor={id + '-oidc'}>
              <input
                id={id + '-oidc'}
                value={oidc}
                maxLength={200}
                placeholder="reeltinee-users"
                onInput={(e) => setOidc((e.target as HTMLInputElement).value)}
                class={INPUT}
              />
            </Field>
          </div>
          {g.oidc_group && (
            <p class="text-xs text-gray-400">Members follow the provider's group at each sign-in, so changes made here last only until then.</p>
          )}
          <PolicyEditor id={id} value={policy} onChange={setPolicy} sources={sources} kinds={kinds} />
          <div class="flex justify-end items-center gap-3">
            {saved && (
              <span class="text-sm text-green-300" role="status">
                Saved
              </span>
            )}
            <button type="submit" class={BTN_PRIMARY} disabled={busy}>
              Save
            </button>
          </div>
        </form>

        <div>
          <h3 class="block text-sm font-semibold mb-1.5">Members</h3>
          {g.members.length === 0 ? (
            <p class="text-xs text-gray-400 mb-2">No members.</p>
          ) : (
            <ul class="mb-2 flex flex-wrap gap-2">
              {g.members.map((m) => (
                <li key={m.user_id} class="flex items-center text-sm bg-white/10 rounded-full pl-3">
                  {m.username}
                  <button
                    type="button"
                    class="chip relative flex items-center justify-center w-8 h-8 text-gray-400 hover:text-white rounded-full"
                    aria-label={`Remove ${m.username} from ${g.name}`}
                    title="Remove"
                    onClick={() =>
                      void act(async () => {
                        await api.delete(`/admin/groups/${g.id}/members/${encodeURIComponent(m.user_id)}`);
                        onChange({ ...g, members: g.members.filter((x) => x.user_id !== m.user_id) });
                      })
                    }
                  >
                    <CloseIcon class="w-3.5 h-3.5" />
                  </button>
                </li>
              ))}
            </ul>
          )}
          <form
            class="flex gap-2 items-end"
            onSubmit={(e) => {
              e.preventDefault();
              void act(async () => {
                try {
                  const r = await api.put<Group>(`/admin/groups/${g.id}/members/${encodeURIComponent(resolveUser(users, member))}`);
                  onChange(r);
                  setMember('');
                } catch (x) {
                  throw x instanceof ApiError && x.status === 404 ? new Error('No Reeltinee user with that name or ID.') : x;
                }
              });
            }}
          >
            <div class="flex-1">
              <label class="sr-only" for={id + '-member'}>
                Add a member
              </label>
              <UserPicker id={id + '-member'} users={users} value={member} onChange={setMember} exclude={g.members.map((m) => m.user_id)} />
            </div>
            <button type="submit" class={BTN_SECONDARY} disabled={busy || !member.trim()}>
              Add member
            </button>
          </form>
        </div>

        <div class="flex justify-end">
          <button
            type="button"
            class={BTN_DANGER}
            disabled={busy}
            onClick={() => {
              if (!confirm(`Delete the group ${g.name}?`)) return;
              void act(async () => {
                await api.delete(`/admin/groups/${g.id}`);
                onDelete();
              });
            }}
          >
            Delete
          </button>
        </div>
      </div>
    </details>
  );
}

function AddGroup({ sources, kinds, onAdded }: { sources: Source[]; kinds: string[]; onAdded: (g: Group) => void }) {
  const [name, setName] = useState('');
  const [oidc, setOidc] = useState('');
  const [policy, setPolicy] = useState(() => policyToForm({}));
  const [err, setErr] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);

  async function submit(e: Event) {
    e.preventDefault();
    setBusy(true);
    setErr(null);
    try {
      const body: Record<string, unknown> = { name: name.trim(), policy: formToPolicy(policy) };
      if (oidc.trim()) body.oidc_group = oidc.trim();
      onAdded(await api.post<Group>('/admin/groups', body));
      setName('');
      setOidc('');
      setPolicy(policyToForm({}));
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
          <span class="font-medium">Add group</span>
        </div>
        <span class="text-gray-500 text-xs group-open:hidden flex-shrink-0">Expand</span>
      </summary>
      <form onSubmit={submit} class={ROW_BODY + ' space-y-3'}>
        <AdminError err={err} />
        <div class="grid grid-cols-[repeat(auto-fit,minmax(min(100%,10rem),1fr))] gap-3">
          <Field label="Name" htmlFor="new-group-name" required>
            <input id="new-group-name" value={name} required maxLength={100} placeholder="family" onInput={(e) => setName((e.target as HTMLInputElement).value)} class={INPUT} />
          </Field>
          <Field label="OIDC group" htmlFor="new-group-oidc">
            <input id="new-group-oidc" value={oidc} maxLength={200} placeholder="reeltinee-users" onInput={(e) => setOidc((e.target as HTMLInputElement).value)} class={INPUT} />
          </Field>
        </div>
        <PolicyEditor id="new-group" value={policy} onChange={setPolicy} sources={sources} kinds={kinds} />
        <div class="flex justify-end">
          <button type="submit" class={BTN_PRIMARY} disabled={busy}>
            Add group
          </button>
        </div>
      </form>
    </details>
  );
}

function DefaultPolicy({ sources, kinds }: { sources: Source[]; kinds: string[] }) {
  const [form, setForm] = useState<PolicyForm | null>(null);
  const [err, setErr] = useState<unknown>(null);
  const [saved, setSaved] = useState(false);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    api
      .get<{ policy: Policy }>('/admin/settings/default-policy')
      .then((r) => setForm(policyToForm(r.policy)))
      .catch(setErr);
  }, []);

  async function submit(e: Event) {
    e.preventDefault();
    if (!form) return;
    setBusy(true);
    setErr(null);
    setSaved(false);
    try {
      const r = await api.put<{ policy: Policy }>('/admin/settings/default-policy', { policy: formToPolicy({ ...form, admin: false }) });
      setForm(policyToForm(r.policy));
      setSaved(true);
    } catch (x) {
      setErr(x);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div id="default-access" class={SECTION}>
      <h2 class={SECTION_TITLE}>Default access</h2>
      <p class="text-sm text-gray-400 mb-3">For users in no group that sets sources.</p>
      <AdminError err={err} />
      {form && (
        <form onSubmit={submit} class="space-y-3">
          <PolicyEditor id="default-policy" value={form} onChange={(f) => { setForm(f); setSaved(false); }} sources={sources} kinds={kinds} allowAdmin={false} allowUnset={false} />
          <div class="flex justify-end items-center gap-3">
            {saved && (
              <span class="text-sm text-green-300" role="status">
                Saved
              </span>
            )}
            <button type="submit" class={BTN_PRIMARY} disabled={busy}>
              Save
            </button>
          </div>
        </form>
      )}
    </div>
  );
}
