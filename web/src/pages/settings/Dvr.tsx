// The DVR tab (admins): the settings of GET/PUT /admin/settings/dvr, each
// the deployment's REELTINEE_DVR_* value until changed here (Reset goes back to
// it), and, when only chosen people may record, who they are. Recording
// needs a source with a recorder: an Xtream or M3U source from Dispatcharr
// with its DVR API key (Sources).

import type { ComponentChildren } from 'preact';
import { useEffect, useMemo, useState } from 'preact/hooks';
import { api, type Client } from '../../api/client';
import { listDVRUsers, putDVRSettings, putDVRUser } from '../../api/dvr';
import type { DVRSettings, DVRSettingsPatch, DVRSettingsState, DVRUser } from '../../api/types';
import { Badge, BTN_PRIMARY, INPUT, LINK, Notice, SECTION, SECTION_TITLE, SELECT, SETTING_ROWS, Toggle } from '../../components/ui';
import { bytes } from '../../lib/format';
import { useGet } from '../../lib/hooks';
import { AdminError } from './common';

type Key = keyof DVRSettings;

/** The keys whose draft differs from what is in force, with the drafts; reset keys as null. */
export function dvrPatch(draft: DVRSettings, now: DVRSettings, resets: ReadonlySet<Key>): DVRSettingsPatch {
  const out: Record<string, unknown> = {};
  for (const k of Object.keys(draft) as Key[]) {
    if (resets.has(k)) out[k] = null;
    else if (draft[k] !== now[k]) out[k] = draft[k];
  }
  return out as DVRSettingsPatch;
}

/** A number field's problem, or "". */
export function dvrProblem(d: DVRSettings): string {
  const counts: Key[] = ['retention_days', 'retention_gb', 'padding_before_min', 'padding_after_min', 'max_concurrent', 'quota_recordings', 'quota_gb'];
  for (const k of counts) {
    const v = d[k] as number;
    if (!Number.isInteger(v) || v < 0) return `${k.replace(/_/g, ' ')} must be a whole number, 0 or more.`;
  }
  if (d.padding_before_min > 120 || d.padding_after_min > 120) return 'Padding is at most 120 minutes.';
  return '';
}

export function DvrSection({ client = api }: { client?: Client }) {
  const q = useGet<DVRSettingsState>('/admin/settings/dvr', undefined, client);
  return (
    <div id="dvr">
      <AdminError err={q.failure} />
      {q.loading && !q.data && (
        <p class="text-sm text-gray-400 mb-3" role="status">
          Loading the DVR settings...
        </p>
      )}
      {q.data && <DvrForm initial={q.data} client={client} />}
    </div>
  );
}

const NUMBERS: { key: Key; label: string; hint: string}[] = [
  { key: 'retention_days', label: 'Delete recordings after', hint: 'Days after a recording finishes; 0 keeps them until someone deletes them.' },
  { key: 'retention_gb', label: 'Keep recordings under', hint: 'Gigabytes; past it the oldest are deleted first. 0 for no cap.' },
  { key: 'padding_before_min', label: 'Start early by', hint: 'Minutes recorded before a program starts.' },
  { key: 'padding_after_min', label: 'End late by', hint: 'Minutes recorded after a program ends.' },
  { key: 'max_concurrent', label: 'Recordings at once', hint: "Per source; 0 for its stream limit less one, kept for live TV." },
  { key: 'quota_recordings', label: 'Scheduled recordings per person', hint: '0 for no limit. Admins have none.' },
  { key: 'quota_gb', label: 'Space per person', hint: "Gigabytes of a person's finished recordings; 0 for no limit." },
];

function DvrForm({ initial, client }: { initial: DVRSettingsState; client: Client }) {
  const [state, setState] = useState(initial);
  const [draft, setDraft] = useState<DVRSettings>(initial.settings);
  const [resets, setResets] = useState<ReadonlySet<Key>>(new Set());
  const [failure, setFailure] = useState<unknown>(null);
  const [saved, setSaved] = useState(false);
  const [busy, setBusy] = useState(false);
  const problem = dvrProblem(draft);
  const patch = useMemo(() => dvrPatch(draft, state.settings, resets), [draft, state, resets]);
  const changed = Object.keys(patch).length > 0;

  function edit<K extends Key>(k: K, v: DVRSettings[K]) {
    setDraft((d) => ({ ...d, [k]: v }));
    setResets((r) => new Set([...r].filter((x) => x !== k)));
    setSaved(false);
  }
  function reset(k: Key) {
    setDraft((d) => ({ ...d, [k]: state.defaults[k] }));
    setResets((r) => new Set(r).add(k));
    setSaved(false);
  }
  async function submit(e: Event) {
    e.preventDefault();
    if (problem || !changed) return;
    setBusy(true);
    setFailure(null);
    try {
      const next = await putDVRSettings(patch, client);
      setState(next);
      setDraft(next.settings);
      setResets(new Set());
      setSaved(true);
    } catch (err) {
      setFailure(err);
    } finally {
      setBusy(false);
    }
  }

  const changedHere = (k: Key) => state.overridden.includes(k) && !resets.has(k);
  const row = (k: Key, label: string, hint: string, control: ComponentChildren) => (
    <div key={k} class="flex flex-col sm:flex-row sm:items-start justify-between gap-x-6 gap-y-2.5 py-3.5">
      <div class="min-w-0">
        <label id={'dvr-' + k + '-label'} for={'dvr-' + k} class="block text-[15px] font-medium">
          {label}
          {changedHere(k) && <Badge class="ml-2">changed here</Badge>}
        </label>
        <p class="mt-0.5 text-[13px] leading-snug text-gray-400">{hint}</p>
      </div>
      <div class="flex-shrink-0 w-full sm:w-56">
        {control}
        {changedHere(k) && (
          <p class="mt-1 text-xs text-gray-400">
            <button type="button" class={LINK} aria-label={`Reset ${label} to the deployment default`} onClick={() => reset(k)}>
              Reset
            </button>
          </p>
        )}
      </div>
    </div>
  );
  const select = <K extends Key>(k: K, options: [string, string][]) => (
    <select id={'dvr-' + k} class={SELECT + ' w-full'} value={String(draft[k])} onChange={(e) => edit(k, (e.target as HTMLSelectElement).value as DVRSettings[K])}>
      {options.map(([v, l]) => (
        <option key={v} value={v}>
          {l}
        </option>
      ))}
    </select>
  );
  const toggle = (k: 'enabled' | 'series') => (
    <Toggle labelledBy={'dvr-' + k + '-label'} checked={draft[k]} onChange={(on) => edit(k, on)} />
  );

  return (
    <>
      <form class={SECTION} onSubmit={(e) => void submit(e)} aria-labelledby="dvr-title">
        <h2 id="dvr-title" class={SECTION_TITLE + ' !mb-1'}>
          DVR
        </h2>
        <p class="text-[13px] leading-snug text-gray-400 mb-2">
          {state.recorders.length
            ? `Records through ${state.recorders.map((r) => r.source.name).join(', ')}. ${state.recordings} recording${state.recordings === 1 ? '' : 's'}, ${bytes(state.bytes)}.`
            : "No source can record yet: set REELTINEE_DVR_STORAGE for Reeltinee's own recorder, or give a Dispatcharr source its DVR API key under Sources."}
        </p>
        <AdminError err={failure} />
        {problem && <p class="text-sm text-red-300 mb-2">{problem}</p>}
        <Notice class="mb-3">{saved && 'Saved.'}</Notice>
        <div class={SETTING_ROWS + ' !my-0'}>
          {row('enabled', 'Record', 'Turns the DVR on. Off, nothing records, and recordings are neither synced nor deleted.', toggle('enabled'))}
          {row('record', 'Who records', 'Who may schedule recordings.', select('record', [['everyone', 'Everyone'], ['admins', 'Admins only'], ['per_user', 'People chosen below']]))}
          {row(
            'visibility',
            'Who sees recordings',
            'Shared: everyone who can see the channel. Private: whoever recorded it, and admins.',
            select('visibility', [['shared', 'Shared'], ['private', 'Private'], ['per_recording', 'Chosen per recording']]),
          )}
          {row('series', 'Recurring recordings', 'Record every airing of a program on a channel.', toggle('series'))}
          {row(
            'commercial_skip',
            'Commercials',
            "Ask Dispatcharr's Comskip to find them once a recording finishes (it cuts or marks them as Dispatcharr is set up).",
            select('commercial_skip', [['off', 'Leave them'], ['recorder', "Dispatcharr's Comskip"]]),
          )}
          {NUMBERS.map((n) =>
            row(
              n.key,
              n.label,
              n.hint,
              <input
                id={'dvr-' + n.key}
                type="number"
                inputMode="numeric"
                min={0}
                step={1}
                value={String(draft[n.key])}
                onInput={(e) => {
                  const v = (e.target as HTMLInputElement).value;
                  edit(n.key, (v === '' ? 0 : Number(v)) as never);
                }}
                class={INPUT}
              />,
            ),
          )}
        </div>
        <div class="mt-3">
          <button type="submit" class={BTN_PRIMARY} disabled={busy || !changed || !!problem}>
            {busy ? 'Saving...' : 'Save'}
          </button>
        </div>
      </form>
      {state.settings.record === 'per_user' && <DvrUsers client={client} />}
    </>
  );
}

function DvrUsers({ client }: { client: Client }) {
  const [users, setUsers] = useState<DVRUser[] | null>(null);
  const [failure, setFailure] = useState<unknown>(null);
  useEffect(() => {
    const ac = new AbortController();
    listDVRUsers(client, ac.signal)
      .then((u) => !ac.signal.aborted && setUsers(u))
      .catch((e: unknown) => !ac.signal.aborted && setFailure(e));
    return () => ac.abort();
  }, [client]);
  const set = async (u: DVRUser, on: boolean) => {
    setFailure(null);
    try {
      await putDVRUser(u.id, on, client);
      setUsers((list) => list?.map((x) => (x.id === u.id ? { ...x, may_record: on } : x)) ?? null);
    } catch (e) {
      setFailure(e);
    }
  };
  return (
    <section class={SECTION} aria-labelledby="dvr-users-title">
      <h2 id="dvr-users-title" class={SECTION_TITLE + ' !mb-1'}>
        Who may record
      </h2>
      <p class="text-[13px] leading-snug text-gray-400 mb-2">Admins always may.</p>
      <AdminError err={failure} />
      <div class={SETTING_ROWS + ' !my-0'}>
        {(users ?? []).map((u) => (
          <div key={u.id} class="flex items-center justify-between gap-4 py-2.5">
            <span id={'dvr-user-' + u.id} class="min-w-0 truncate">
              {u.display_name || u.username}
              {u.admin && <Badge class="ml-2">admin</Badge>}
            </span>
            <Toggle labelledBy={'dvr-user-' + u.id} checked={u.admin || u.may_record} onChange={(on) => void set(u, on)} />
          </div>
        ))}
      </div>
    </section>
  );
}
