// Admin: sources. Styled after settings.html's Sources section.

import { useEffect, useRef, useState } from 'preact/hooks';
import { api, ApiError } from '../../api/client';
import type { Account, Run, Source, SourceList } from '../../api/types';
import { ChevronIcon } from '../../components/Icons';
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
  SELECT,
} from '../../components/ui';
import { took, when } from '../../lib/format';
import { useGet } from '../../lib/hooks';
import { AdminError, type KnownUser, mergeUsers, resolveUser, UserPicker } from './common';
import {
  buildConfig,
  FormError,
  type FormState,
  initialForm,
  KINDS,
  kindLabel,
  parseHosts,
  secretSet,
  sourceURL,
} from './sourceForm';

export function SourcesSection({ users }: { users: KnownUser[] }) {
  const list = useGet<SourceList>('/admin/sources');
  const kinds = useGet<{ kinds: string[] }>('/admin/source-kinds');
  const [sources, setSources] = useState<Source[]>([]);
  const [err, setErr] = useState<unknown>(null);
  const [fresh, setFresh] = useState<string | null>(null);

  useEffect(() => {
    if (list.data) setSources(list.data.sources);
  }, [list.data]);

  async function move(i: number, by: number) {
    const ids = sources.map((s) => s.id);
    const j = i + by;
    if (j < 0 || j >= ids.length) return;
    [ids[i], ids[j]] = [ids[j]!, ids[i]!];
    setErr(null);
    try {
      const r = await api.put<SourceList>('/admin/sources/order', { ids });
      setSources(r.sources);
    } catch (e) {
      setErr(e);
    }
  }

  function replace(s: Source) {
    setSources((prev) => prev.map((x) => (x.id === s.id ? s : x)));
  }

  return (
    <div id="sources" class={SECTION}>
      <h2 class={SECTION_TITLE}>Sources</h2>
      <p class="text-sm text-gray-400 mb-3">
        Where channels, movies and shows come from. Sources are checked in this order when the same movie is in several.
      </p>
      <AdminError err={list.failure} />
      <AdminError err={err} />
      {list.loading && !list.data && (
        <p class="text-gray-400" role="status">
          Loading sources...
        </p>
      )}
      <ul class="@container space-y-2">
        {sources.map((s, i) => (
          <li key={s.id} class="flex flex-col @min-[14rem]:flex-row gap-2 items-start">
            <SourceRow
              source={s}
              users={users}
              open={fresh === s.id}
              onChange={replace}
              onDelete={() => setSources((prev) => prev.filter((x) => x.id !== s.id))}
            />
            <div class="flex @min-[14rem]:flex-col gap-2 pt-1">
              <button
                type="button"
                class={BTN_SMALL + ' w-9 !px-0'}
                disabled={i === 0}
                onClick={() => void move(i, -1)}
                aria-label={`Move ${s.name} up`}
                title="Move up"
              >
                <ChevronIcon class="w-4 h-4" up />
              </button>
              <button
                type="button"
                class={BTN_SMALL + ' w-9 !px-0'}
                disabled={i === sources.length - 1}
                onClick={() => void move(i, 1)}
                aria-label={`Move ${s.name} down`}
                title="Move down"
              >
                <ChevronIcon class="w-4 h-4" />
              </button>
            </div>
          </li>
        ))}
        <li>
          <AddSource
            kinds={kinds.data?.kinds ?? []}
            onAdded={(s) => {
              setSources((prev) => [...prev, s]);
              setFresh(s.id);
            }}
          />
        </li>
      </ul>
    </div>
  );
}

function StatusBadge({ s, indexing }: { s: Source; indexing: boolean }) {
  let text = 'Disabled';
  let tone: 'gray' | 'red' | 'green' = 'gray';
  if (s.enabled && s.status && !s.status.loaded) {
    text = 'Error';
    tone = 'red';
  } else if (s.enabled && indexing) {
    text = 'Indexing';
  } else if (s.enabled) {
    text = 'Enabled';
    tone = 'green';
  }
  return (
    <Badge tone={tone} class="ml-2">
      {text}
    </Badge>
  );
}

/** Polls a source's runs while one is expected (after an add, edit or refresh). */
function useRuns(id: string) {
  const [runs, setRuns] = useState<Run[] | null>(null);
  const [waitingSince, setWaitingSince] = useState<number | null>(null);
  const [err, setErr] = useState<unknown>(null);
  const load = useRef<() => Promise<Run[] | null>>(async () => null);
  load.current = async () => {
    try {
      const r = await api.get<{ runs: Run[] }>(`/admin/sources/${id}/runs`);
      setRuns(r.runs);
      setErr(null);
      return r.runs;
    } catch (e) {
      setErr(e);
      return null;
    }
  };
  useEffect(() => {
    void load.current();
  }, [id]);
  useEffect(() => {
    if (waitingSince === null) return;
    const t = setInterval(async () => {
      const r = await load.current();
      const newest = r?.[0] ? new Date(r[0].finished).getTime() : 0;
      // Done when a run finished after we asked, or give up after 5 minutes.
      if (newest >= waitingSince - 1000 || Date.now() - waitingSince > 5 * 60_000) setWaitingSince(null);
    }, 2000);
    return () => clearInterval(t);
  }, [waitingSince]);
  return {
    runs,
    err,
    indexing: waitingSince !== null,
    expect: () => setWaitingSince(Date.now()),
  };
}

function SourceRow({
  source: s,
  users,
  open,
  onChange,
  onDelete,
}: {
  source: Source;
  users: KnownUser[];
  open: boolean;
  onChange: (s: Source) => void;
  onDelete: () => void;
}) {
  const runs = useRuns(s.id);
  const [err, setErr] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const expectOnce = useRef(open);

  useEffect(() => {
    // A source just added is being indexed.
    if (expectOnce.current && s.enabled) runs.expect();
    expectOnce.current = false;
  }, []);

  async function act(fn: () => Promise<void>) {
    setBusy(true);
    setErr(null);
    try {
      await fn();
    } catch (e) {
      setErr(e);
    } finally {
      setBusy(false);
    }
  }

  const last = runs.runs?.[0];
  const status = s.enabled && s.status && !s.status.loaded ? s.status.error : '';

  return (
    <details class={ROW + ' w-full min-w-0'} open={open}>
      <summary class={ROW_SUMMARY + ' flex-wrap'}>
        <div class="min-w-0">
          <span class="font-medium">{s.name}</span>
          <Badge class="ml-2">{s.kind}</Badge>
          <StatusBadge s={s} indexing={runs.indexing} />
          <div class="text-sm text-gray-400 truncate max-w-md">{sourceURL(s)}</div>
          {status ? (
            <div class="text-xs text-red-300">{status}</div>
          ) : last ? (
            <div class={'text-xs ' + (last.ok ? 'text-gray-400' : 'text-red-300')}>
              {last.ok ? `${last.items} item${last.items === 1 ? '' : 's'}, indexed ${when(last.finished)}` : `Last index failed ${when(last.finished)}: ${last.error ?? ''}`}
            </div>
          ) : s.enabled ? (
            <div class="text-xs text-gray-400">Not indexed yet</div>
          ) : null}
        </div>
        <span class="text-gray-500 text-xs group-open:hidden flex-shrink-0">Expand</span>
      </summary>
      <div class={ROW_BODY + ' !pt-0 space-y-4'}>
        <AdminError err={err} class="mt-3" />
        <div class="flex flex-wrap gap-2 pt-3">
          <button
            type="button"
            class={BTN_SMALL}
            disabled={busy || !s.enabled || runs.indexing}
            onClick={() =>
              void act(async () => {
                await api.post(`/admin/sources/${s.id}/refresh`);
                runs.expect();
              })
            }
          >
            {runs.indexing && <span class="spinner" aria-hidden="true" />}
            {runs.indexing ? 'Indexing…' : 'Refresh now'}
          </button>
          <button
            type="button"
            class={BTN_SMALL}
            disabled={busy}
            onClick={() =>
              void act(async () => {
                const r = await api.post<Source>(`/admin/sources/${s.id}/${s.enabled ? 'disable' : 'enable'}`);
                onChange(r);
                if (r.enabled) runs.expect();
              })
            }
          >
            {s.enabled ? 'Disable' : 'Enable'}
          </button>
        </div>

        <SourceForm
          kind={s.kind}
          source={s}
          submitLabel="Save"
          onSaved={(r) => {
            onChange(r);
            if (r.enabled) runs.expect();
          }}
        />

        {(s.status?.identity === 'per_user' || ((s.kind === 'jellyfin' || s.kind === 'emby') && !s.status)) && <Accounts source={s} users={users} />}

        <Runs runs={runs.runs} err={runs.err} />

        <div class="flex justify-end">
          <button
            type="button"
            class={BTN_DANGER}
            disabled={busy}
            onClick={() => {
              if (!confirm(`Delete the source ${s.name}? Its channels, movies and shows leave the library. Its scheduled recordings are canceled.`)) return;
              void act(async () => {
                await api.delete(`/admin/sources/${s.id}`);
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

function Runs({ runs, err }: { runs: Run[] | null; err: unknown }) {
  return (
    <div>
      <h3 class="block text-sm font-semibold mb-1.5">Recent index runs</h3>
      <AdminError err={err} />
      {runs === null ? null : runs.length === 0 ? (
        <p class="text-xs text-gray-400">None yet.</p>
      ) : (
        <div class="overflow-x-auto">
          <table class="w-full text-xs text-left">
            <thead class="text-gray-400">
              <tr>
                <th scope="col" class="py-1 pr-3 font-normal">
                  Finished
                </th>
                <th scope="col" class="py-1 pr-3 font-normal">
                  Result
                </th>
                <th scope="col" class="py-1 pr-3 font-normal">
                  Items
                </th>
                <th scope="col" class="py-1 pr-3 font-normal">
                  Changed
                </th>
                <th scope="col" class="py-1 pr-3 font-normal">
                  Took
                </th>
              </tr>
            </thead>
            <tbody>
              {runs.slice(0, 5).map((r, i) => (
                <tr key={i} class="border-t border-white/8">
                  <td class="py-1 pr-3 whitespace-nowrap">{when(r.finished)}</td>
                  <td class={'py-1 pr-3 ' + (r.ok ? 'text-green-300' : 'text-red-300')}>{r.ok ? 'OK' : r.error || 'Failed'}</td>
                  <td class="py-1 pr-3">{r.items}</td>
                  <td class="py-1 pr-3">{r.changed}</td>
                  <td class="py-1 pr-3">{took(r.started, r.finished)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}

function AddSource({ kinds, onAdded }: { kinds: string[]; onAdded: (s: Source) => void }) {
  const [kind, setKind] = useState('');
  const [key, setKey] = useState(0);
  const add = useRef<HTMLDetailsElement>(null);
  useEffect(() => {
    if (location.hash !== '#add-source' || !add.current) return;
    add.current.open = true;
    add.current.querySelector('select')?.focus();
  }, []);
  const k = kind || (kinds.includes('m3u') ? 'm3u' : (kinds[0] ?? ''));
  return (
    <details id="add-source" ref={add} class={ROW}>
      <summary class={ROW_SUMMARY + ' flex-wrap'}>
        <div>
          <span class="font-medium">Add source</span>
        </div>
        <span class="text-gray-500 text-xs group-open:hidden flex-shrink-0">Expand</span>
      </summary>
      <div class={ROW_BODY + ' space-y-3'}>
        <div class="grid grid-cols-[repeat(auto-fit,minmax(min(100%,10rem),1fr))] gap-3">
          <Field label="Type" htmlFor="add-source-kind">
            <select id="add-source-kind" value={k} onChange={(e) => setKind((e.target as HTMLSelectElement).value)} class={SELECT + ' w-full'}>
              {kinds.map((x) => (
                <option key={x} value={x}>
                  {kindLabel(x)}
                </option>
              ))}
            </select>
          </Field>
        </div>
        {k && (
          <SourceForm
            key={k + key}
            kind={k}
            submitLabel="Add source"
            onSaved={(s) => {
              onAdded(s);
              setKey(key + 1);
            }}
          />
        )}
      </div>
    </details>
  );
}

let formSeq = 0;

/** Add (no source) or edit a source's name, settings and allowed hosts. */
function SourceForm({
  kind,
  source,
  submitLabel,
  onSaved,
}: {
  kind: string;
  source?: Source;
  submitLabel: string;
  onSaved: (s: Source) => void;
}) {
  const [form, setForm] = useState<FormState>(() => initialForm(kind, source));
  const [err, setErr] = useState<unknown>(null);
  const [saved, setSaved] = useState(false);
  const [busy, setBusy] = useState(false);
  const [needSecrets, setNeedSecrets] = useState(false);
  const [uid] = useState(() => 'sf' + ++formSeq);
  const def = KINDS[kind];

  function set(key: string, v: string) {
    setForm((f) => ({ ...f, values: { ...f.values, [key]: v } }));
    setSaved(false);
  }

  async function submit(e: Event) {
    e.preventDefault();
    setErr(null);
    setSaved(false);
    let config: Record<string, unknown>;
    try {
      config = buildConfig(kind, form.values, source);
    } catch (x) {
      setErr(x instanceof FormError ? x : new Error(String(x)));
      return;
    }
    const body = {
      name: form.name.trim(),
      config,
      allow_hosts: parseHosts(form.allowHosts),
      ...(source ? {} : { kind, enabled: form.enabled }),
    };
    setBusy(true);
    try {
      const r = source ? await api.patch<Source>(`/admin/sources/${source.id}`, body) : await api.post<Source>('/admin/sources', body);
      setNeedSecrets(false);
      setSaved(!!source);
      if (source) setForm(initialForm(kind, r));
      onSaved(r);
    } catch (x) {
      setNeedSecrets(x instanceof ApiError && x.code === 'secrets_required');
      setErr(x);
    } finally {
      setBusy(false);
    }
  }

  return (
    <form onSubmit={submit} class="space-y-3" aria-label={source ? `Edit ${source.name}` : 'Add a source'}>
      <AdminError err={err} />
      <Field label="Name" htmlFor={uid + '-name'} required>
        <input
          id={uid + '-name'}
          name="name"
          value={form.name}
          required
          maxLength={100}
          placeholder="My IPTV"
          onInput={(e) => {
            setForm({ ...form, name: (e.target as HTMLInputElement).value });
            setSaved(false);
          }}
          class={INPUT}
        />
      </Field>
      {def ? (
        def.fields.map((f) => {
          const id = `${uid}-${f.key}`;
          const stored = secretSet(source, f.key);
          const v = form.values[f.key] ?? '';
          if (f.type === 'secret') {
            return (
              <Field
                key={f.key}
                label={f.label}
                htmlFor={id}
                required={f.required && !stored}
                hint={
                  needSecrets
                    ? 'Enter it again: the URL changed.'
                    : stored
                      ? 'Stored. Leave blank to keep it; type to replace it.'
                      : f.hint
                }
              >
                <SecretInput
                  id={id}
                  name={f.key}
                  value={v}
                  placeholder={stored ? '********' : f.placeholder}
                  required={(f.required && !stored) || needSecrets}
                  onInput={(x) => set(f.key, x)}
                />
              </Field>
            );
          }
          if (f.type === 'select') {
            return (
              <Field key={f.key} label={f.label} htmlFor={id} hint={f.hint}>
                <select id={id} name={f.key} value={v} onChange={(e) => set(f.key, (e.target as HTMLSelectElement).value)} class={SELECT + ' w-full'}>
                  {f.options!.map((o) => (
                    <option key={o.value} value={o.value}>
                      {o.label}
                    </option>
                  ))}
                </select>
              </Field>
            );
          }
          return (
            <Field
              key={f.key}
              label={f.label}
              htmlFor={id}
              required={f.required}
              hint={
                f.type === 'url' && stored
                  ? 'Parts shown as ******** are kept while the URL is unchanged; if you change it, type them in again.'
                  : f.hint
              }
            >
              <input
                id={id}
                name={f.key}
                type="text"
                inputMode={f.type === 'url' ? 'url' : undefined}
                autocomplete="off"
                spellcheck={false}
                value={v}
                required={f.required}
                placeholder={f.placeholder}
                onInput={(e) => set(f.key, (e.target as HTMLInputElement).value)}
                class={INPUT}
              />
            </Field>
          );
        })
      ) : (
        <Field label="Settings (JSON)" htmlFor={uid + '-json'} hint="This kind has no form yet; secrets show as ******** and are kept unless replaced.">
          <textarea
            id={uid + '-json'}
            rows={6}
            value={form.values.__json}
            onInput={(e) => set('__json', (e.target as HTMLTextAreaElement).value)}
            class={INPUT + ' font-mono'}
          />
        </Field>
      )}
      <Field
        label="Allowed local hosts"
        htmlFor={uid + '-hosts'}
        hint="Host names or addresses this source may reach even though they're loopback or link-local (a tuner on 127.0.0.1, say). Comma-separated."
      >
        <input
          id={uid + '-hosts'}
          name="allow_hosts"
          value={form.allowHosts}
          placeholder="127.0.0.1"
          autocomplete="off"
          onInput={(e) => {
            setForm({ ...form, allowHosts: (e.target as HTMLInputElement).value });
            setSaved(false);
          }}
          class={INPUT}
        />
      </Field>
      {!source && (
        <label class="flex items-center gap-2 cursor-pointer">
          <input
            type="checkbox"
            checked={form.enabled}
            onChange={(e) => setForm({ ...form, enabled: (e.target as HTMLInputElement).checked })}
            class={CHECKBOX}
          />
          <span class="text-sm">Enable and index now</span>
        </label>
      )}
      <div class="flex justify-end items-center gap-3">
        {saved && (
          <span class="text-sm text-green-300" role="status">
            Saved
          </span>
        )}
        <button type="submit" class={BTN_PRIMARY} disabled={busy}>
          {busy ? 'Saving…' : submitLabel}
        </button>
      </div>
    </form>
  );
}

/** Per-user source accounts (a Jellyfin user ID per Reeltinee user). */
function Accounts({ source, users }: { source: Source; users: KnownUser[] }) {
  const list = useGet<{ accounts: Account[] }>(`/admin/sources/${source.id}/accounts`);
  const [accounts, setAccounts] = useState<Account[]>([]);
  const [user, setUser] = useState('');
  const [account, setAccount] = useState('');
  const [err, setErr] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (list.data) setAccounts(list.data.accounts);
  }, [list.data]);
  const known = mergeUsers(
    users,
    accounts.map((a) => ({ id: a.user_id, username: a.username })),
  );
  const uid = 'acct-' + source.id;

  async function add(e: Event) {
    e.preventDefault();
    setBusy(true);
    setErr(null);
    try {
      const a = await api.put<Account>(`/admin/sources/${source.id}/accounts/${encodeURIComponent(resolveUser(known, user))}`, {
        account_id: account.trim(),
      });
      setAccounts((prev) => [...prev.filter((x) => x.user_id !== a.user_id), a].sort((x, y) => x.username.localeCompare(y.username)));
      setUser('');
      setAccount('');
    } catch (x) {
      setErr(x instanceof ApiError && x.status === 404 ? new Error('No Reeltinee user with that name or ID.') : x);
    } finally {
      setBusy(false);
    }
  }

  async function remove(a: Account) {
    setErr(null);
    try {
      await api.delete(`/admin/sources/${source.id}/accounts/${encodeURIComponent(a.user_id)}`);
      setAccounts((prev) => prev.filter((x) => x.user_id !== a.user_id));
    } catch (x) {
      setErr(x);
    }
  }

  return (
    <div>
      <h3 class="block text-sm font-semibold mb-1.5">User accounts</h3>
      <p class="text-xs text-gray-400 mb-2">
        Each Reeltinee user sees this source only through their own account on it (their {kindLabel(source.kind)} user ID).
      </p>
      <AdminError err={list.failure} />
      <AdminError err={err} />
      {accounts.length > 0 && (
        <ul class="mb-2 space-y-1">
          {accounts.map((a) => (
            <li key={a.user_id} class="flex items-center justify-between gap-2 text-sm bg-white/5 rounded-lg pl-3 pr-1.5 py-1.5">
              <span class="min-w-0 truncate">
                {a.username} <span class="text-gray-400">→ {a.account_id}</span>
              </span>
              <button type="button" class={BTN_SMALL} onClick={() => void remove(a)} aria-label={`Remove ${a.username}'s account`}>
                Remove
              </button>
            </li>
          ))}
        </ul>
      )}
      <form onSubmit={add} class="grid grid-cols-[1fr_1fr_auto] gap-2 items-end">
        <Field label="User" htmlFor={uid + '-user'}>
          <UserPicker id={uid + '-user'} users={known} value={user} onChange={setUser} />
        </Field>
        <Field label="Account ID" htmlFor={uid + '-id'}>
          <input
            id={uid + '-id'}
            value={account}
            required
            maxLength={200}
            autocomplete="off"
            onInput={(e) => setAccount((e.target as HTMLInputElement).value)}
            class={INPUT}
          />
        </Field>
        <button type="submit" class={BTN_SECONDARY} disabled={busy || !user.trim() || !account.trim()}>
          Link
        </button>
      </form>
    </div>
  );
}
