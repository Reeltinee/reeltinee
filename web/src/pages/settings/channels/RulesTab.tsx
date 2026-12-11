// The Groups & rules tab: what each source does with channels no rule
// mentions, the rules (in order: a later rule wins), your own groups and
// favorites lists, the words taken off channel names, and the groups each
// source sends, hidden or shown with a rule in one click.

import { useEffect, useMemo, useState } from 'preact/hooks';
import {
  createGroup,
  createRule,
  deleteGroup,
  deleteRule,
  getDefaults,
  getNames,
  listChannels,
  listChannelsOf,
  listGroups,
  listRules,
  orderGroups,
  orderRules,
  patchGroup,
  patchRule,
  previewRule,
  putDefaults,
  putListChannels,
  putNames,
  sourceGroups,
  type ChannelDefaults,
  type ChannelNames,
  type ChannelRule,
  type CustomGroup,
  type ListChannel,
  type NameStrip,
  type RuleAction,
  type RuleCond,
  type RulePreview,
  type SourceGroup,
} from '../../../api/lineup';
import type { Source } from '../../../api/types';
import { CloseIcon } from '../../../components/Icons';
import { BTN_PRIMARY, BTN_SECONDARY, BTN_SMALL, INPUT, SECTION, SECTION_TITLE, SELECT, SETTING_ROWS, SettingRow, Toggle } from '../../../components/ui';
import { AdminError } from '../common';
import { formatCount, MoveButtons, num, OFFSETS, offsetText, plural, RuleSentence, SearchField, swapped } from './shared';

export function RulesTab({ sources }: { sources: Source[] }) {
  const [rules, setRules] = useState<ChannelRule[]>([]);
  const [groups, setGroups] = useState<CustomGroup[]>([]);
  const [err, setErr] = useState<unknown>(null);
  const [editing, setEditing] = useState<ChannelRule | 'new' | null>(null);
  const [seed, setSeed] = useState<Partial<ChannelRule> | null>(null);

  const reloadRules = () => listRules().then(setRules, setErr);
  const reloadGroups = () => listGroups().then(setGroups, setErr);
  useEffect(() => {
    void reloadRules();
    void reloadGroups();
  }, []);

  const names = useMemo(
    () => ({ sources: new Map(sources.map((s) => [s.id, s.name])), groups: new Map(groups.map((g) => [g.id, g.name])) }),
    [sources, groups],
  );

  return (
    <div>
      <AdminError err={err} />
      <Defaults sources={sources} />
      <div class={editing ? 'grid gap-5 lg:grid-cols-[minmax(0,1fr)_26rem] items-start' : ''}>
        <Rules
          rules={rules}
          names={names}
          open={editing && editing !== 'new' ? editing.id : null}
          onRules={setRules}
          onEdit={(r) => {
            setSeed(null);
            setEditing(r);
          }}
          onErr={setErr}
        />
        {editing && (
          <RuleEditor
            key={editing === 'new' ? 'new' : editing.id + ':' + editing.version}
            rule={editing === 'new' ? null : editing}
            number={editing === 'new' ? 0 : rules.findIndex((r) => r.id === editing.id) + 1}
            seed={seed}
            sources={sources}
            groups={groups.filter((g) => g.kind === 'group')}
            position={rules.length}
            onClose={() => setEditing(null)}
            onSaved={() => {
              setEditing(null);
              void reloadRules();
            }}
          />
        )}
      </div>
      <Groups kind="group" groups={groups.filter((g) => g.kind === 'group')} onGroups={setGroups} all={groups} />
      <Groups kind="list" groups={groups.filter((g) => g.kind === 'list')} onGroups={setGroups} all={groups} />
      <NamesEditor sources={sources} />
      <SourceGroups
        sources={sources}
        rules={rules}
        onRule={() => void reloadRules()}
        onErr={setErr}
      />
    </div>
  );
}

// Per-source defaults

function Defaults({ sources }: { sources: Source[] }) {
  const [src, setSrc] = useState('');
  const [d, setD] = useState<ChannelDefaults | null>(null);
  const [err, setErr] = useState<unknown>(null);
  const id = src || sources[0]?.id || '';
  useEffect(() => {
    if (!id) return;
    setD(null);
    getDefaults(id).then(setD, setErr);
  }, [id]);

  async function save(patch: Partial<ChannelDefaults>) {
    if (!d) return;
    const next = { ...d, ...patch };
    setD(next);
    setErr(null);
    try {
      setD(await putDefaults(id, next));
    } catch (e) {
      setErr(e);
      setD(d);
    }
  }

  return (
    <section class={SECTION}>
      <div class="flex flex-wrap items-center justify-between gap-3 mb-1">
        <h2 class={SECTION_TITLE + ' !mb-0'}>Each source's defaults</h2>
        <select class={SELECT + ' w-auto'} aria-label="Source" value={id} onChange={(e) => setSrc((e.target as HTMLSelectElement).value)}>
          {sources.map((s) => (
            <option key={s.id} value={s.id}>
              {s.name}
            </option>
          ))}
        </select>
      </div>
      <AdminError err={err} />
      {d && (
        <div class={SETTING_ROWS}>
          <SettingRow id="def-unmatched" htmlFor="def-unmatched-c" label="Channels no rule mentions" hint="A big provider's thousands of channels are easier hidden until a rule shows the ones you want.">
            <select id="def-unmatched-c" class={SELECT + ' w-full sm:w-80'} value={d.unmatched} onChange={(e) => void save({ unmatched: (e.target as HTMLSelectElement).value as ChannelDefaults['unmatched'] })}>
              <option value="hidden">Hidden unless a rule shows them</option>
              <option value="shown">Shown unless a rule hides them</option>
            </select>
          </SettingRow>
          <SettingRow id="def-hold" label="Hold new channels for review" hint="A channel the source adds later waits under Waiting for review, hidden, until you choose." inline>
            <Toggle checked={d.hold_new} onChange={(on) => void save({ hold_new: on })} labelledBy="def-hold" describedBy="def-hold-hint" />
          </SettingRow>
          <SettingRow id="def-logos" htmlFor="def-logos-c" label="Logos">
            <select id="def-logos-c" class={SELECT + ' w-full sm:w-80'} value={d.logos} onChange={(e) => void save({ logos: (e.target as HTMLSelectElement).value as ChannelDefaults['logos'] })}>
              <option value="source">Source's logos</option>
              <option value="guide">Guide's logos first</option>
              <option value="guide_if_missing">Guide's logos where the source has none</option>
            </select>
          </SettingRow>
        </div>
      )}
    </section>
  );
}

// Rules

type Names = { sources: Map<string, string>; groups: Map<string, string> };

function Rules({
  rules,
  names,
  open,
  onRules,
  onEdit,
  onErr,
}: {
  rules: ChannelRule[];
  names: Names;
  open: string | null;
  onRules: (r: ChannelRule[]) => void;
  onEdit: (r: ChannelRule | 'new') => void;
  onErr: (e: unknown) => void;
}) {
  async function move(i: number, by: number) {
    const ids = swapped(
      rules.map((r) => r.id),
      i,
      by,
    );
    if (!ids) return;
    try {
      onRules(await orderRules(ids));
    } catch (e) {
      onErr(e);
    }
  }
  async function enable(r: ChannelRule, on: boolean) {
    try {
      const n = await patchRule(r.id, { enabled: on, version: r.version });
      onRules(rules.map((x) => (x.id === r.id ? n : x)));
    } catch (e) {
      onErr(e);
    }
  }
  return (
    <section class={SECTION}>
      <div class="flex items-center justify-between gap-3 mb-1">
        <h2 class={SECTION_TITLE + ' !mb-0'}>Rules</h2>
        <button type="button" class={BTN_PRIMARY + ' btn-sm'} onClick={() => onEdit('new')}>
          Add a rule
        </button>
      </div>
      <p class="text-sm text-gray-400 mb-3">Applied in this order to every channel; where two rules disagree, the later one wins. An edit to one channel wins over every rule.</p>
      {rules.length === 0 && <p class="text-gray-400">No rules yet.</p>}
      <ol class="space-y-2">
        {rules.map((r, i) => (
          <li
            key={r.id}
            aria-current={open === r.id ? 'true' : undefined}
            class={'flex items-center gap-3 rounded-lg p-3 ' + (open === r.id ? 'bg-white/12 ring-2 ring-action' : 'bg-white/5') + (r.enabled ? '' : ' opacity-60')}
          >
            <span class="w-6 text-center font-bold tabular-nums text-gray-300">{i + 1}</span>
            <Toggle checked={r.enabled} onChange={(on) => void enable(r, on)} label={`Rule ${i + 1} on`} />
            <div class="flex-1 min-w-0">
              <div class="text-sm">
                <RuleSentence rule={r} names={names} />
              </div>
              <div class="text-xs text-gray-400">{r.enabled ? `${plural(r.matched, 'channel')}.` : `Off · would affect ${plural(r.matched, 'channel')}.`}</div>
            </div>
            <button type="button" class={BTN_SMALL} onClick={() => onEdit(r)} aria-label={`Edit rule ${i + 1}`}>
              Edit
            </button>
            <MoveButtons name={`rule ${i + 1}`} first={i === 0} last={i === rules.length - 1} onMove={(by) => void move(i, by)} />
          </li>
        ))}
      </ol>
    </section>
  );
}

const FIELDS: { value: RuleCond['field']; label: string }[] = [
  { value: 'source', label: 'Source' },
  { value: 'group', label: "Source's group" },
  { value: 'name', label: 'Name' },
];
const OPS: { value: RuleCond['op']; label: string }[] = [
  { value: 'is', label: 'is' },
  { value: 'is_not', label: 'is not' },
  { value: 'matches', label: 'matches' },
  { value: 'not_matches', label: "doesn't match" },
];
const DOS: { value: RuleAction['do']; label: string }[] = [
  { value: 'show', label: 'Show' },
  { value: 'hide', label: 'Hide' },
  { value: 'group', label: 'Move to a group' },
  { value: 'rename', label: 'Rename' },
  { value: 'offset', label: 'Time offset' },
  { value: 'placeholder', label: 'Placeholders' },
];

/** A rule's conditions and action, with a live count of the channels it matches. */
export function RuleEditor({
  rule,
  number = 0,
  seed,
  sources,
  groups,
  position,
  onClose,
  onSaved,
}: {
  rule: ChannelRule | null;
  /** The rule's place in the list, from 1; 0 for a new rule. */
  number?: number;
  seed?: Partial<ChannelRule> | null;
  sources: Source[];
  groups: CustomGroup[];
  position: number;
  onClose: () => void;
  onSaved: () => void;
}) {
  const start = rule ?? seed;
  const [conds, setConds] = useState<RuleCond[]>(start?.match?.all?.length ? start.match.all.map((c) => ({ ...c, values: [...c.values] })) : [{ field: 'group', op: 'is', values: [] }]);
  const [action, setAction] = useState<RuleAction>(start?.action ?? { do: 'show' });
  const [typing, setTyping] = useState<string[]>(['', '', '']);
  const [preview, setPreview] = useState<RulePreview | null>(null);
  const [previewErr, setPreviewErr] = useState<unknown>(null);
  const [err, setErr] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);

  const title = number > 0 ? `Edit rule ${number}` : 'Edit the rule';
  const match = { all: conds.filter((c) => c.values.length > 0) };
  const ready = match.all.length > 0 && (action.do !== 'group' || !!action.group) && (action.do !== 'rename' || !!action.find);
  const key = JSON.stringify([match, action]);

  useEffect(() => {
    if (!ready) {
      setPreview(null);
      return;
    }
    const ac = new AbortController();
    const t = setTimeout(() => {
      previewRule({ id: rule?.id, position: rule ? undefined : position, match, action }, undefined, ac.signal).then(
        (p) => {
          setPreview(p);
          setPreviewErr(null);
        },
        (e) => !ac.signal.aborted && setPreviewErr(e),
      );
    }, 400);
    return () => {
      clearTimeout(t);
      ac.abort();
    };
  }, [key]);

  const setCond = (i: number, patch: Partial<RuleCond>) => setConds((cs) => cs.map((c, j) => (j === i ? { ...c, ...patch } : c)));
  function addValue(i: number, v: string) {
    const t = v.trim();
    if (!t) return;
    setCond(i, { values: [...(conds[i]?.values ?? []).filter((x) => x !== t), t] });
    setTyping((ts) => ts.map((x, j) => (j === i ? '' : x)));
  }

  async function save() {
    setBusy(true);
    setErr(null);
    try {
      if (rule) await patchRule(rule.id, { match, action, version: rule.version });
      else await createRule({ enabled: true, match, action });
      onSaved();
    } catch (e) {
      setErr(e);
      setBusy(false);
    }
  }
  async function remove() {
    if (!rule) return;
    setBusy(true);
    try {
      await deleteRule(rule.id, rule.version);
      onSaved();
    } catch (e) {
      setErr(e);
      setBusy(false);
    }
  }

  return (
    <section class={SECTION + ' lg:sticky lg:top-4'} aria-label={rule ? title : 'New rule'}>
      <div class="flex items-center justify-between mb-3">
        <h2 class={SECTION_TITLE + ' !mb-0'}>{rule ? title : 'New rule'}</h2>
        <button type="button" class="icon-btn" aria-label="Close" onClick={onClose}>
          <CloseIcon class="w-5 h-5" />
        </button>
      </div>
      <AdminError err={err} />
      <h3 class="text-sm font-semibold text-gray-300 mb-2">When a channel's…</h3>
      <div class="space-y-3 mb-4">
        {conds.map((c, i) => (
          <div key={i} class="rounded-lg bg-white/5 p-3">
            {i > 0 && <div class="text-xs font-semibold uppercase text-gray-400 mb-2">and</div>}
            <div class="flex gap-2 mb-2">
              <select class={SELECT + ' flex-1 min-w-0'} aria-label={`Condition ${i + 1} field`} value={c.field} onChange={(e) => setCond(i, { field: (e.target as HTMLSelectElement).value as RuleCond['field'], values: [] })}>
                {FIELDS.map((f) => (
                  <option key={f.value} value={f.value}>
                    {f.label}
                  </option>
                ))}
              </select>
              <select class={SELECT + ' flex-1 min-w-0'} aria-label={`Condition ${i + 1} test`} value={c.op} onChange={(e) => setCond(i, { op: (e.target as HTMLSelectElement).value as RuleCond['op'] })}>
                {OPS.map((o) => (
                  <option key={o.value} value={o.value}>
                    {o.label}
                  </option>
                ))}
              </select>
              {conds.length > 1 && (
                <button type="button" class="icon-btn flex-shrink-0" aria-label={`Remove condition ${i + 1}`} onClick={() => setConds((cs) => cs.filter((_, j) => j !== i))}>
                  <CloseIcon class="w-4 h-4" />
                </button>
              )}
            </div>
            <div class="flex flex-wrap gap-1.5 mb-2">
              {c.values.map((v) => (
                <span key={v} class="inline-flex items-center gap-1 rounded-full bg-white/12 pl-3 pr-1 py-0.5 text-sm">
                  {c.field === 'source' ? (sources.find((s) => s.id === v)?.name ?? v) : v}
                  <button type="button" class="rounded-full px-1.5 hover:bg-white/20" aria-label={`Remove ${v}`} onClick={() => setCond(i, { values: c.values.filter((x) => x !== v) })}>
                    ×
                  </button>
                </span>
              ))}
            </div>
            {c.field === 'source' && (c.op === 'is' || c.op === 'is_not') ? (
              <select class={SELECT} aria-label={`Condition ${i + 1} value`} value="" onChange={(e) => addValue(i, (e.target as HTMLSelectElement).value)}>
                <option value="">Add a source…</option>
                {sources.map((s) => (
                  <option key={s.id} value={s.id}>
                    {s.name}
                  </option>
                ))}
              </select>
            ) : (
              <input
                class={INPUT}
                aria-label={`Condition ${i + 1} value`}
                placeholder={c.op === 'matches' || c.op === 'not_matches' ? 'A pattern, then Enter' : 'A value, then Enter'}
                value={typing[i] ?? ''}
                onInput={(e) => {
                  const v = (e.target as HTMLInputElement).value;
                  setTyping((ts) => ts.map((x, j) => (j === i ? v : x)));
                }}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault();
                    addValue(i, (e.target as HTMLInputElement).value);
                  }
                }}
                onBlur={(e) => addValue(i, (e.target as HTMLInputElement).value)}
              />
            )}
          </div>
        ))}
        {conds.length < 3 && (
          <button type="button" class={BTN_SMALL} onClick={() => setConds((cs) => [...cs, { field: 'name', op: 'matches', values: [] }])}>
            Add a condition
          </button>
        )}
      </div>

      <h3 class="text-sm font-semibold text-gray-300 mb-2">Then</h3>
      <div class="space-y-2 mb-4">
        <select class={SELECT} aria-label="Then" value={action.do} onChange={(e) => setAction({ do: (e.target as HTMLSelectElement).value as RuleAction['do'] })}>
          {DOS.map((d) => (
            <option key={d.value} value={d.value}>
              {d.label}
            </option>
          ))}
        </select>
        {action.do === 'group' && (
          <select class={SELECT} aria-label="Group" value={action.group ?? ''} onChange={(e) => setAction({ ...action, group: (e.target as HTMLSelectElement).value })}>
            <option value="">Choose a group…</option>
            {groups.map((g) => (
              <option key={g.id} value={g.id}>
                {g.name}
              </option>
            ))}
          </select>
        )}
        {action.do === 'rename' && (
          <div class="grid grid-cols-2 gap-2">
            <input class={INPUT} aria-label="Find" placeholder="Find (a pattern)" value={action.find ?? ''} onInput={(e) => setAction({ ...action, find: (e.target as HTMLInputElement).value })} />
            <input class={INPUT} aria-label="Replace with" placeholder="Replace with" value={action.replace ?? ''} onInput={(e) => setAction({ ...action, replace: (e.target as HTMLInputElement).value })} />
          </div>
        )}
        {action.do === 'offset' && (
          <select class={SELECT} aria-label="Offset" value={String(action.minutes ?? 0)} onChange={(e) => setAction({ ...action, minutes: Number((e.target as HTMLSelectElement).value) })}>
            {OFFSETS.map((m) => (
              <option key={m} value={String(m)}>
                {offsetText(m)}
              </option>
            ))}
          </select>
        )}
        {action.do === 'placeholder' && (
          <select class={SELECT} aria-label="Placeholders" value={String(action.minutes ?? 60)} onChange={(e) => setAction({ ...action, minutes: Number((e.target as HTMLSelectElement).value) })}>
            <option value="0">No placeholders</option>
            <option value="30">30-minute blocks</option>
            <option value="60">1-hour blocks</option>
            <option value="120">2-hour blocks</option>
            <option value="180">3-hour blocks</option>
          </select>
        )}
      </div>

      <div class="rounded-lg bg-white/5 p-3 mb-4" aria-live="polite">
        <AdminError err={previewErr} />
        {!ready && <p class="text-sm text-gray-400">Add a value to see which channels it matches.</p>}
        {ready && !preview && !previewErr && <p class="text-sm text-gray-400">Counting...</p>}
        {ready && preview && (
          <>
            <p class="font-semibold">
              Matches {plural(preview.channels, 'channel')} in {plural(preview.groups, 'group')}
            </p>
            <p class="text-xs text-gray-400 mb-2">
              Shown: {formatCount(preview.before)} now, {formatCount(preview.shown)} with this rule
            </p>
            <ul class="text-sm space-y-0.5">
              {preview.sample.slice(0, 8).map((c) => (
                <li key={c.ref} class={c.effective.hidden ? 'text-gray-500' : ''}>
                  <span class="tabular-nums text-gray-400 inline-block w-10">{c.effective.hidden ? '—' : num(c.effective.number)}</span>
                  {c.effective.name}
                </li>
              ))}
            </ul>
            {preview.channels > Math.min(preview.sample.length, 8) && <p class="text-xs text-gray-400 mt-1">and {(preview.channels - Math.min(preview.sample.length, 8)).toLocaleString('en-US')} more</p>}
          </>
        )}
      </div>

      <div class="flex flex-wrap gap-2">
        <button type="button" class={BTN_PRIMARY} disabled={!ready || busy} onClick={() => void save()}>
          {rule ? 'Save the rule' : 'Add the rule'}
        </button>
        <button type="button" class={BTN_SECONDARY} onClick={onClose}>
          Cancel
        </button>
        {rule && (
          <button type="button" class={BTN_SMALL + ' ml-auto text-red-300'} disabled={busy} onClick={() => void remove()}>
            Delete the rule
          </button>
        )}
      </div>
    </section>
  );
}

// Your groups and favorites lists

function Groups({ kind, groups, all, onGroups }: { kind: 'group' | 'list'; groups: CustomGroup[]; all: CustomGroup[]; onGroups: (g: CustomGroup[]) => void }) {
  const [err, setErr] = useState<unknown>(null);
  const [edit, setEdit] = useState<string | null>(null);
  const [name, setName] = useState('');
  const [from, setFrom] = useState('');
  const [adding, setAdding] = useState(false);
  const [doomed, setDoomed] = useState<string | null>(null);
  const [open, setOpen] = useState<string | null>(null);
  const others = all.filter((g) => g.kind !== kind);
  const isList = kind === 'list';

  const startEdit = (g: CustomGroup | null) => {
    setEdit(g?.id ?? null);
    setAdding(!g);
    setName(g?.name ?? '');
    setFrom(g?.number_from != null ? String(g.number_from) : '');
  };
  const fromValue = () => (from.trim() === '' ? null : Number(from));

  async function save(g: CustomGroup | null) {
    setErr(null);
    try {
      if (g) {
        const n = await patchGroup(g.id, isList ? { name, version: g.version } : { name, number_from: fromValue(), version: g.version });
        onGroups([...others, ...groups.map((x) => (x.id === g.id ? n : x))]);
      } else {
        const n = await createGroup(isList ? { kind, name } : { kind, name, number_from: fromValue() });
        onGroups([...others, ...groups, n]);
      }
      setEdit(null);
      setAdding(false);
    } catch (e) {
      setErr(e);
    }
  }
  async function move(i: number, by: number) {
    const ids = swapped(
      groups.map((g) => g.id),
      i,
      by,
    );
    if (!ids) return;
    try {
      onGroups([...others, ...(await orderGroups(kind, ids))]);
    } catch (e) {
      setErr(e);
    }
  }
  async function remove(g: CustomGroup) {
    try {
      await deleteGroup(g.id, g.version);
      onGroups(all.filter((x) => x.id !== g.id));
      setDoomed(null);
    } catch (e) {
      setErr(e);
    }
  }

  const form = (g: CustomGroup | null) => (
    <form
      class="flex flex-wrap items-center gap-2 w-full"
      onSubmit={(e) => {
        e.preventDefault();
        void save(g);
      }}
    >
      <input class={INPUT + ' flex-1 min-w-[10rem]'} aria-label={isList ? 'List name' : 'Group name'} placeholder={isList ? 'Family favorites' : 'Sports'} value={name} onInput={(e) => setName((e.target as HTMLInputElement).value)} required />
      {!isList && (
        <input class={INPUT + ' w-36'} type="number" min="1" aria-label="Numbered from" placeholder="Numbered from" value={from} onInput={(e) => setFrom((e.target as HTMLInputElement).value)} />
      )}
      <button type="submit" class={BTN_PRIMARY}>
        {g ? 'Save' : isList ? 'Add the list' : 'Add the group'}
      </button>
      <button
        type="button"
        class={BTN_SECONDARY}
        onClick={() => {
          setEdit(null);
          setAdding(false);
        }}
      >
        Cancel
      </button>
    </form>
  );

  return (
    <section class={SECTION}>
      <div class="flex items-center justify-between gap-3 mb-1">
        <h2 class={SECTION_TITLE + ' !mb-0'}>{isList ? 'Favorites lists' : 'Your groups'}</h2>
        {!adding && (
          <button type="button" class={BTN_SMALL} onClick={() => startEdit(null)}>
            {isList ? 'Add a list' : 'Add a group'}
          </button>
        )}
      </div>
      <p class="text-sm text-gray-400 mb-3">
        {isList
          ? 'Lists people can pick in the guide, each in its own order and with its own names. A channel can be in several.'
          : 'Groups the guide shows instead of the sources’ own. A rule or an edit moves channels into one; a group with a starting number numbers its channels in order.'}
      </p>
      <AdminError err={err} />
      {adding && <div class="mb-3">{form(null)}</div>}
      {groups.length === 0 && !adding && <p class="text-gray-400">{isList ? 'No lists yet.' : 'No groups yet.'}</p>}
      <ul class="space-y-2">
        {groups.map((g, i) => (
          <li key={g.id} class="rounded-lg bg-white/5 p-3">
            {edit === g.id ? (
              form(g)
            ) : (
              <div class="flex flex-wrap items-center gap-3">
                <div class="flex-1 min-w-0">
                  <div class="font-semibold">{g.name}</div>
                  <div class="text-xs text-gray-400">
                    {plural(g.channels, 'channel')}
                    {!isList && g.number_from != null && <> · numbered from {num(g.number_from)}</>}
                  </div>
                </div>
                {isList && (
                  <button type="button" class={BTN_SMALL} aria-expanded={open === g.id} onClick={() => setOpen(open === g.id ? null : g.id)}>
                    Channels
                  </button>
                )}
                <button type="button" class={BTN_SMALL} onClick={() => startEdit(g)} aria-label={`Edit ${g.name}`}>
                  {isList ? 'Rename' : 'Edit'}
                </button>
                {doomed === g.id ? (
                  <button type="button" class={BTN_SMALL + ' text-red-300'} onClick={() => void remove(g)}>
                    Delete {g.name}?
                  </button>
                ) : (
                  <button type="button" class={BTN_SMALL + ' text-red-300'} onClick={() => setDoomed(g.id)} aria-label={`Delete ${g.name}`}>
                    Delete
                  </button>
                )}
                <MoveButtons name={g.name} first={i === 0} last={i === groups.length - 1} onMove={(by) => void move(i, by)} />
              </div>
            )}
            {open === g.id && <ListChannels list={g} onSaved={(n) => onGroups(all.map((x) => (x.id === g.id ? { ...x, channels: n } : x)))} />}
          </li>
        ))}
      </ul>
    </section>
  );
}

function ListChannels({ list, onSaved }: { list: CustomGroup; onSaved: (n: number) => void }) {
  const [rows, setRows] = useState<ListChannel[] | null>(null);
  const [q, setQ] = useState('');
  const [found, setFound] = useState<ListChannel[]>([]);
  const [err, setErr] = useState<unknown>(null);
  const [saved, setSaved] = useState(false);
  useEffect(() => {
    listChannelsOf(list.id).then(setRows, setErr);
  }, [list.id]);
  useEffect(() => {
    if (!q.trim()) {
      setFound([]);
      return;
    }
    const ac = new AbortController();
    const t = setTimeout(() => {
      listChannels({ q, limit: 8 }, undefined, ac.signal).then(
        (r) => setFound((r.channels ?? []).map((c) => ({ ref: c.ref, channel: c.effective.name, source: c.source.name, image: c.effective.image, hidden: c.effective.hidden }))),
        () => {},
      );
    }, 250);
    return () => {
      clearTimeout(t);
      ac.abort();
    };
  }, [q]);
  async function save() {
    if (!rows) return;
    setErr(null);
    try {
      const r = await putListChannels(
        list.id,
        rows.map((x) => ({ ref: x.ref, name: x.name?.trim() ? x.name.trim() : null })),
      );
      setRows(r);
      setSaved(true);
      onSaved(r.length);
    } catch (e) {
      setErr(e);
    }
  }
  const change = (next: ListChannel[]) => {
    setRows(next);
    setSaved(false);
  };
  return (
    <div class="mt-3 pt-3 border-t border-white/8">
      <AdminError err={err} />
      {rows === null && !err && <p class="text-sm text-gray-400">Loading...</p>}
      {rows?.length === 0 && <p class="text-sm text-gray-400 mb-2">No channels in this list yet.</p>}
      <ol class="space-y-1 mb-2">
        {(rows ?? []).map((r, i) => (
          <li key={r.ref} class="flex flex-wrap items-center gap-2 text-sm">
            <span class="w-6 text-gray-400 tabular-nums">{i + 1}.</span>
            <span class="w-48 truncate">
              {r.channel} <span class="text-gray-400">· {r.source}</span>
            </span>
            <input
              class={INPUT + ' flex-1 min-w-[8rem] !py-1'}
              aria-label={`Name in this list for ${r.channel}`}
              placeholder="Its own name here (optional)"
              value={r.name ?? ''}
              onInput={(e) => change(rows!.map((x) => (x.ref === r.ref ? { ...x, name: (e.target as HTMLInputElement).value } : x)))}
            />
            <MoveButtons name={r.channel} first={i === 0} last={i === rows!.length - 1} onMove={(by) => change(swapped(rows!, i, by) ?? rows!)} />
            <button type="button" class={BTN_SMALL} aria-label={`Remove ${r.channel}`} onClick={() => change(rows!.filter((x) => x.ref !== r.ref))}>
              Remove
            </button>
          </li>
        ))}
      </ol>
      <SearchField placeholder="Add a channel: search" label={`Add a channel to ${list.name}`} value={q} onInput={setQ} />
      {found.length > 0 && (
        <ul class="mt-1 rounded-lg bg-white/5 divide-y divide-white/8">
          {found
            .filter((f) => !(rows ?? []).some((r) => r.ref === f.ref))
            .map((f) => (
              <li key={f.ref}>
                <button
                  type="button"
                  class="w-full text-left px-3 py-2 text-sm hover:bg-white/10"
                  onClick={() => {
                    change([...(rows ?? []), f]);
                    setQ('');
                  }}
                >
                  {f.channel} <span class="text-gray-400">· {f.source}</span>
                </button>
              </li>
            ))}
        </ul>
      )}
      <div class="flex items-center gap-3 mt-2">
        <button type="button" class={BTN_SECONDARY} onClick={() => void save()}>
          Save the list
        </button>
        {saved && <span class="text-sm text-green-300">Saved.</span>}
      </div>
    </div>
  );
}

// Channel names

/** Words taken off the start, end or anywhere in channel names ("US|", "HD"), with a before→after sample. */
export function NamesEditor({ sources }: { sources: Source[] }) {
  const [names, setNames] = useState<ChannelNames | null>(null);
  const [strips, setStrips] = useState<NameStrip[]>([]);
  const [err, setErr] = useState<unknown>(null);
  const [saved, setSaved] = useState(false);
  useEffect(() => {
    getNames().then((n) => {
      setNames(n);
      setStrips(n.strips ?? []);
    }, setErr);
  }, []);
  const dirty = names !== null && JSON.stringify(strips) !== JSON.stringify(names.strips ?? []);
  const change = (i: number, patch: Partial<NameStrip>) => {
    setStrips((s) => s.map((x, j) => (j === i ? { ...x, ...patch } : x)));
    setSaved(false);
  };
  const missing = (names?.suggested ?? []).filter((s) => !strips.some((x) => x.text.toLowerCase() === s.text.toLowerCase() && x.place === s.place && (x.source ?? '') === (s.source ?? '')));

  async function save() {
    setErr(null);
    try {
      const n = await putNames(strips.filter((s) => s.text.trim() !== ''));
      setNames(n);
      setStrips(n.strips ?? []);
      setSaved(true);
    } catch (e) {
      setErr(e);
    }
  }

  return (
    <section class={SECTION}>
      <div class="flex items-center justify-between gap-3 mb-1">
        <h2 class={SECTION_TITLE + ' !mb-0'}>Channel names</h2>
        {missing.length > 0 && (
          <button
            type="button"
            class={BTN_SMALL}
            onClick={() => {
              setStrips((s) => [...s, ...missing.map((m) => ({ ...m, id: undefined, enabled: true }))]);
              setSaved(false);
            }}
          >
            Add the common ones
          </button>
        )}
      </div>
      <p class="text-sm text-gray-400 mb-3">Words taken off every channel's name before rules see it, such as a country code in front or a quality at the end.</p>
      <AdminError err={err} />
      {strips.length === 0 && names && <p class="text-gray-400 mb-2">Names are used as each source sends them.</p>}
      <ul class="space-y-2 mb-3">
        {strips.map((s, i) => (
          <li key={i} class="flex flex-wrap items-center gap-2">
            <input class={INPUT + ' flex-1 min-w-[8rem]'} aria-label={`Text ${i + 1}`} value={s.text} onInput={(e) => change(i, { text: (e.target as HTMLInputElement).value })} />
            <select class={SELECT + ' w-auto'} aria-label={`Where ${i + 1}`} value={s.place} onChange={(e) => change(i, { place: (e.target as HTMLSelectElement).value as NameStrip['place'] })}>
              <option value="prefix">Prefix</option>
              <option value="suffix">Suffix</option>
              <option value="anywhere">Anywhere</option>
            </select>
            <select class={SELECT + ' w-auto'} aria-label={`Source ${i + 1}`} value={s.source ?? ''} onChange={(e) => change(i, { source: (e.target as HTMLSelectElement).value || undefined })}>
              <option value="">Every source</option>
              {sources.map((x) => (
                <option key={x.id} value={x.id}>
                  {x.name}
                </option>
              ))}
            </select>
            <Toggle checked={s.enabled} onChange={(on) => change(i, { enabled: on })} label={`Use ${s.text || 'this'}`} />
            <button
              type="button"
              class="icon-btn"
              aria-label={`Remove ${s.text || 'this'}`}
              onClick={() => {
                setStrips((x) => x.filter((_, j) => j !== i));
                setSaved(false);
              }}
            >
              <CloseIcon class="w-4 h-4" />
            </button>
          </li>
        ))}
      </ul>
      <div class="flex items-center gap-3 mb-4">
        <button
          type="button"
          class={BTN_SMALL}
          onClick={() => {
            setStrips((s) => [...s, { enabled: true, text: '', place: 'prefix' }]);
            setSaved(false);
          }}
        >
          Add a word
        </button>
        <button type="button" class={BTN_PRIMARY} disabled={!dirty} onClick={() => void save()}>
          Save names
        </button>
        {saved && !dirty && <span class="text-sm text-green-300">Saved.</span>}
      </div>
      {(names?.sample ?? []).length > 0 && (
        <div class="rounded-lg bg-white/5 p-3">
          <h3 class="text-xs font-semibold uppercase tracking-wide text-gray-400 mb-2">{dirty ? 'As saved' : 'For example'}</h3>
          <ul class="text-sm space-y-0.5">
            {names!.sample.slice(0, 6).map((x, i) => (
              <li key={i}>
                <span class="text-gray-400">{x.before}</span> → {x.after}
              </li>
            ))}
          </ul>
        </div>
      )}
    </section>
  );
}

// The groups each source sends

// decidedBy names what decides a source group's shown count: the rule
// (by its place in the list), the source's default, review, channel edits,
// or several of these.
export function decidedBy(by: string, rules: ChannelRule[]): string {
  if (by.startsWith('rule:')) {
    const i = rules.findIndex((r) => r.id === by.slice(5));
    return i < 0 ? 'A deleted rule' : `Rule ${i + 1}`;
  }
  switch (by) {
    case 'source':
    case 'default':
      return 'Source default';
    case 'review':
      return 'Held for review';
    case 'edit':
      return 'Channel edits';
    case 'mixed':
      return 'Several';
    default:
      return by;
  }
}

export function SourceGroups({
  sources,
  rules,
  onRule,
  onErr,
}: {
  sources: Source[];
  rules: ChannelRule[];
  onRule: () => void;
  onErr: (e: unknown) => void;
}) {
  const [src, setSrc] = useState('');
  const [q, setQ] = useState('');
  const [shown, setShown] = useState('');
  const [list, setList] = useState<SourceGroup[] | null>(null);
  const [tick, setTick] = useState(0);
  useEffect(() => {
    const t = setTimeout(() => {
      sourceGroups({ source: src, q }).then(setList, onErr);
    }, 250);
    return () => clearTimeout(t);
  }, [src, q, tick]);
  const name = (id: string) => sources.find((s) => s.id === id)?.name ?? id;
  const rows = (list ?? []).filter((g) => (shown === 'shown' ? g.shown > 0 : shown === 'hidden' ? g.shown === 0 : true));

  async function rule(g: SourceGroup, show: boolean) {
    try {
      await createRule({
        enabled: true,
        match: {
          all: [
            { field: 'source', op: 'is', values: [g.source] },
            { field: 'group', op: 'is', values: [g.name] },
          ],
        },
        action: { do: show ? 'show' : 'hide' },
      });
      onRule();
      setTick((t) => t + 1);
    } catch (e) {
      onErr(e);
    }
  }

  return (
    <section class={SECTION}>
      <h2 class={SECTION_TITLE}>Source groups</h2>
      <div class="flex flex-wrap gap-2 mb-3">
        <SearchField class="flex-1 min-w-[12rem]" placeholder="Filter groups" label="Filter groups" value={q} onInput={setQ} />
        <select class={SELECT + ' w-auto'} aria-label="Source" value={src} onChange={(e) => setSrc((e.target as HTMLSelectElement).value)}>
          <option value="">Every source</option>
          {sources.map((s) => (
            <option key={s.id} value={s.id}>
              {s.name}
            </option>
          ))}
        </select>
        <select class={SELECT + ' w-auto'} aria-label="Shown or hidden" value={shown} onChange={(e) => setShown((e.target as HTMLSelectElement).value)}>
          <option value="">Shown and hidden</option>
          <option value="shown">Shown</option>
          <option value="hidden">Hidden</option>
        </select>
      </div>
      <div class="overflow-x-auto">
        <table class="w-full text-sm">
          <thead>
            <tr class="text-left text-xs uppercase tracking-wide text-gray-400 border-b border-white/8">
              <th class="py-2 pr-3">Group</th>
              <th class="py-2 pr-3">Source</th>
              <th class="py-2 pr-3">Channels</th>
              <th class="py-2 pr-3">Shown</th>
              <th class="py-2 pr-3">Decided by</th>
              <th class="py-2" />
            </tr>
          </thead>
          <tbody>
            {rows.map((g) => (
              <tr key={g.ref} class="border-b border-white/5">
                <td class="py-2 pr-3 font-medium">{g.name}</td>
                <td class="py-2 pr-3 text-gray-300">{name(g.source)}</td>
                <td class="py-2 pr-3 tabular-nums">{formatCount(g.channels)}</td>
                <td class="py-2 pr-3 tabular-nums">{g.shown === 0 ? 'None' : g.shown === g.channels ? 'All' : formatCount(g.shown)}</td>
                <td class="py-2 pr-3 text-gray-300">{decidedBy(g.decided_by, rules)}</td>
                <td class="py-2 text-right">
                  <button type="button" class={BTN_SMALL} onClick={() => void rule(g, g.shown === 0)}>
                    {g.shown === 0 ? 'Show with a rule' : 'Hide with a rule'}
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        {list !== null && rows.length === 0 && <p class="py-3 text-gray-400">No groups match.</p>}
      </div>
    </section>
  );
}
