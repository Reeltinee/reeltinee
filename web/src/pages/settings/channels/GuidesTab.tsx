// The Guide sources tab: each source's own guide and the extra XMLTV
// guides added here, in order (where two guides have a channel, the higher
// one wins); how channels are matched to them; matching the channels left
// without a guide by hand; the matcher's suggestions; and fixes to program
// titles and descriptions.

import { useEffect, useRef, useState } from 'preact/hooks';
import {
  acceptSuggestions,
  dismissSuggestions,
  createGuideSource,
  deleteGuideSource,
  getGuideSettings,
  getProgramFixes,
  guideCandidates,
  guideSuggestions,
  listChannels,
  listGroups,
  listGuideSources,
  orderGuideSources,
  patchChannel,
  patchGuideSource,
  putGuideSettings,
  putProgramFixes,
  refreshGuideSource,
  sourceGroups,
  type AdminChannel,
  type ChannelCounts,
  type ChannelPatch,
  type CustomGroup,
  type GuideCandidate,
  type GuideSettings,
  type GuideSource,
  type GuideSourceInput,
  type GuideSuggestion,
  type ProgramFix,
  type ProgramFixes,
  type SourceGroup,
} from '../../../api/lineup';
import type { Source } from '../../../api/types';
import { CloseIcon } from '../../../components/Icons';
import { Badge, BTN_PRIMARY, BTN_SECONDARY, BTN_SMALL, CHECKBOX, chip, INPUT, LINK, Notice, SECTION, SECTION_TITLE, SELECT, Toggle } from '../../../components/ui';
import { AdminError } from '../common';
import { whyBadges } from './ChannelEdit';
import { ago, ChannelTile, formatCount, GroupSelect, GuideBadge, MoveButtons, num, OFFSETS, offsetText, plural, SearchField, shortDate, swapped } from './shared';

export const REFRESHES: { value: number; label: string }[] = [
  { value: 15, label: 'Every 15 minutes' },
  { value: 60, label: 'Every hour' },
  { value: 180, label: 'Every 3 hours' },
  { value: 360, label: 'Every 6 hours' },
  { value: 720, label: 'Every 12 hours' },
  { value: 1440, label: 'Every day' },
  { value: 4320, label: 'Every 3 days' },
  { value: 10080, label: 'Every 7 days' },
];

function every(min: number): string {
  if (min % 1440 === 0) return min === 1440 ? 'every day' : `every ${min / 1440} days`;
  if (min % 60 === 0) return min === 60 ? 'every hour' : `every ${min / 60} hours`;
  return `every ${min} min`;
}

/** A guide's state as a pill: "OK · 6 min ago", "Failed 3 times", "Loading", "Off". */
export function GuideState({ g, noTime = false }: { g: GuideSource; noTime?: boolean }) {
  if (!g.enabled || g.state === 'off') return <Badge>Off</Badge>;
  if (g.state === 'loading') return <Badge tone="yellow">Loading</Badge>;
  if (g.state === 'never') return <Badge>Not read yet</Badge>;
  if (g.state === 'failing')
    return (
      <Badge tone="red" title={g.last_error}>
        Failed {g.failures === 1 ? 'once' : `${g.failures} times`}
      </Badge>
    );
  return <Badge tone="green">{noTime ? 'OK' : `OK · ${ago(g.last_read)}`}</Badge>;
}

export function guideKind(g: GuideSource): string {
  if (g.source_id) return `${g.source_name ?? 'The source'}'s own guide`;
  let host = g.url ?? '';
  try {
    host = new URL(g.url ?? '').host;
  } catch {
    // Not a URL: shown as it is.
  }
  return [host, every(g.refresh_min), g.offset_min ? 'offset ' + offsetText(g.offset_min) : ''].filter(Boolean).join(' · ');
}

export function GuidesTab({ query, sources }: { query: URLSearchParams; sources: Source[] }) {
  const matchRef = useRef<HTMLElement>(null);
  const want = query.get('match');
  useEffect(() => {
    if (want) matchRef.current?.scrollIntoView?.({ block: 'start' });
  }, [want]);
  return (
    <div>
      <GuideList open={query.get('guide')} />
      <MatchSettings />
      <section ref={matchRef} id="match">
        <MatchChannels sources={sources} initial={want === 'placeholder' || want === 'all' ? want : 'no_guide'} />
      </section>
      <Suggestions />
      <ProgramFixesEditor />
    </div>
  );
}

function GuideList({ open }: { open: string | null }) {
  const [guides, setGuides] = useState<GuideSource[] | null>(null);
  const [err, setErr] = useState<unknown>(null);
  const [editing, setEditing] = useState<string | null>(open);
  const [adding, setAdding] = useState(false);
  const [note, setNote] = useState('');
  const load = () => listGuideSources().then(setGuides, setErr);
  useEffect(() => {
    void load();
  }, []);
  const list = guides ?? [];
  const replace = (g: GuideSource) => setGuides((prev) => (prev ?? []).map((x) => (x.id === g.id ? g : x)));

  async function move(i: number, by: number) {
    const ids = swapped(
      list.map((g) => g.id),
      i,
      by,
    );
    if (!ids) return;
    try {
      setGuides(await orderGuideSources(ids));
    } catch (e) {
      setErr(e);
    }
  }
  async function enable(g: GuideSource, on: boolean) {
    try {
      replace(await patchGuideSource(g.id, { enabled: on, version: g.version }));
    } catch (e) {
      setErr(e);
    }
  }
  async function refresh(g: GuideSource) {
    setErr(null);
    try {
      await refreshGuideSource(g.id);
      replace({ ...g, state: 'loading' });
      setNote(`Reading ${g.name} now.`);
    } catch (e) {
      setErr(e);
    }
  }

  return (
    <section class={SECTION}>
      <div class="flex items-center justify-between gap-3 mb-1">
        <h2 class={SECTION_TITLE + ' !mb-0'}>Guides</h2>
        {!adding && (
          <button type="button" class={BTN_PRIMARY + ' btn-sm'} onClick={() => setAdding(true)}>
            Add a guide
          </button>
        )}
      </div>
      <p class="text-sm text-gray-400 mb-3">Where a channel's programs come from. When two guides have the same channel, the one higher in the list wins.</p>
      <AdminError err={err} />
      <Notice class="mb-3">{note}</Notice>
      {adding && (
        <GuideForm
          onCancel={() => setAdding(false)}
          onSave={async (input) => {
            const g = await createGuideSource(input);
            setGuides((prev) => [...(prev ?? []), g]);
            setAdding(false);
          }}
        />
      )}
      {guides === null && !err && <p class="text-gray-400">Loading guides...</p>}
      <ol class="space-y-2">
        {list.map((g, i) => (
          <li key={g.id} class={'rounded-lg bg-white/5 p-3 ' + (g.enabled ? '' : 'opacity-70')}>
            <div class="flex flex-wrap items-center gap-3">
              <span class="w-6 text-center font-bold tabular-nums text-gray-300">{i + 1}</span>
              <Toggle checked={g.enabled} onChange={(on) => void enable(g, on)} label={`Use ${g.name}`} />
              <div class="flex-1 min-w-[12rem]">
                <div class="font-semibold">{g.name}</div>
                <div class="text-xs text-gray-400 truncate">{guideKind(g)}</div>
              </div>
              <div class="text-sm text-gray-300 w-44">
                {plural(g.channels, 'channel')}
                {g.reaches && <div class="text-xs text-gray-400">until {shortDate(g.reaches)}</div>}
              </div>
              <GuideState g={g} />
              <button
                type="button"
                class={BTN_SMALL}
                disabled={!g.enabled}
                title={g.enabled ? undefined : 'Turn this guide on to refresh it'}
                onClick={() => void refresh(g)}
                aria-label={`Refresh ${g.name} now`}
              >
                Refresh now
              </button>
              <button type="button" class={BTN_SMALL} onClick={() => setEditing(editing === g.id ? null : g.id)} aria-label={`Edit ${g.name}`} aria-expanded={editing === g.id}>
                Edit
              </button>
              <MoveButtons name={g.name} first={i === 0} last={i === list.length - 1} onMove={(by) => void move(i, by)} />
            </div>
            {g.state === 'failing' && g.last_error && <p class="mt-2 ml-9 text-xs text-red-300">{g.last_error}</p>}
            {editing === g.id && (
              <div class="mt-3">
                <GuideForm
                  guide={g}
                  onCancel={() => setEditing(null)}
                  onSave={async (input) => {
                    replace(await patchGuideSource(g.id, { ...input, version: g.version }));
                    setEditing(null);
                  }}
                  onDelete={
                    g.source_id
                      ? undefined
                      : async () => {
                          await deleteGuideSource(g.id, g.version);
                          setGuides((prev) => (prev ?? []).filter((x) => x.id !== g.id));
                        }
                  }
                />
              </div>
            )}
          </li>
        ))}
      </ol>
    </section>
  );
}

function GuideForm({
  guide,
  onSave,
  onCancel,
  onDelete,
}: {
  guide?: GuideSource;
  onSave: (g: GuideSourceInput) => Promise<void>;
  onCancel: () => void;
  onDelete?: () => Promise<void>;
}) {
  const own = !!guide?.source_id;
  const [name, setName] = useState(guide?.name ?? '');
  const [url, setUrl] = useState(guide?.url ?? '');
  const [refresh, setRefresh] = useState(guide?.refresh_min ?? 720);
  const [offset, setOffset] = useState(guide?.offset_min ?? 0);
  const [hosts, setHosts] = useState((guide?.allow_hosts ?? []).join(', '));
  const [err, setErr] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const id = guide?.id ?? 'new';

  async function submit(e: Event) {
    e.preventDefault();
    setBusy(true);
    setErr(null);
    try {
      const input: GuideSourceInput = { name, offset_min: offset };
      if (!own) {
        input.url = url;
        input.refresh_min = refresh;
        input.allow_hosts = hosts
          .split(/[\s,]+/)
          .map((h) => h.trim())
          .filter(Boolean);
      }
      await onSave(input);
    } catch (x) {
      setErr(x);
      setBusy(false);
    }
  }
  async function remove() {
    if (!onDelete) return;
    setBusy(true);
    try {
      await onDelete();
    } catch (x) {
      setErr(x);
      setBusy(false);
    }
  }

  return (
    <form class="rounded-lg bg-white/5 p-3 mb-3 grid gap-3 sm:grid-cols-2" onSubmit={(e) => void submit(e)} aria-label={guide ? `Edit ${guide.name}` : 'Add a guide'}>
      <div class="sm:col-span-2">
        <AdminError err={err} class="" />
      </div>
      <label class="block text-sm">
        <span class="block font-medium mb-1">Name</span>
        <input id={`g-name-${id}`} class={INPUT} required value={name} onInput={(e) => setName((e.target as HTMLInputElement).value)} placeholder="Regional listings" />
      </label>
      {!own && (
        <label class="block text-sm">
          <span class="block font-medium mb-1">XMLTV URL</span>
          <input class={INPUT} type="url" required value={url} onInput={(e) => setUrl((e.target as HTMLInputElement).value)} placeholder="https://guides.example/listings.xml.gz" />
        </label>
      )}
      {!own && (
        <label class="block text-sm">
          <span class="block font-medium mb-1">Read it</span>
          <select class={SELECT} value={String(refresh)} onChange={(e) => setRefresh(Number((e.target as HTMLSelectElement).value))}>
            {REFRESHES.map((r) => (
              <option key={r.value} value={String(r.value)}>
                {r.label}
              </option>
            ))}
          </select>
        </label>
      )}
      <label class="block text-sm">
        <span class="block font-medium mb-1">Time offset</span>
        <select class={SELECT} value={String(offset)} onChange={(e) => setOffset(Number((e.target as HTMLSelectElement).value))}>
          {OFFSETS.map((m) => (
            <option key={m} value={String(m)}>
              {offsetText(m)}
            </option>
          ))}
        </select>
      </label>
      {!own && (
        <label class="block text-sm sm:col-span-2">
          <span class="block font-medium mb-1">Private addresses it may reach (optional)</span>
          <input class={INPUT} value={hosts} onInput={(e) => setHosts((e.target as HTMLInputElement).value)} placeholder="guide.lan, 10.0.0.5" />
          <span class="text-xs text-gray-400">Only for a guide on your own network; public addresses need nothing here.</span>
        </label>
      )}
      <div class="sm:col-span-2 flex flex-wrap gap-2">
        <button type="submit" class={BTN_PRIMARY} disabled={busy}>
          {guide ? 'Save' : 'Add the guide'}
        </button>
        <button type="button" class={BTN_SECONDARY} onClick={onCancel}>
          Cancel
        </button>
        {onDelete && (
          <button type="button" class={BTN_SMALL + ' ml-auto text-red-300'} disabled={busy} onClick={() => void remove()}>
            Delete the guide
          </button>
        )}
      </div>
    </form>
  );
}

const METHODS: { id: string; label: string }[] = [
  { id: 'guide_id', label: 'Guide ID' },
  { id: 'name', label: 'Exact name' },
  { id: 'number', label: 'Number' },
  { id: 'fuzzy', label: 'Similar name' },
];

function MatchSettings() {
  const [s, setS] = useState<GuideSettings | null>(null);
  const [draft, setDraft] = useState<GuideSettings | null>(null);
  const [err, setErr] = useState<unknown>(null);
  useEffect(() => {
    getGuideSettings().then(setS, setErr);
  }, []);
  if (!s) return <AdminError err={err} />;
  const words = METHODS.filter((m) => s.methods.includes(m.id)).map((m) => (m.id === 'fuzzy' && s.fuzzy_accept ? `similar name (${s.fuzzy_accept}% or more)` : m.id === 'guide_id' ? 'guide ID' : m.label.toLowerCase()));
  async function save() {
    if (!draft) return;
    setErr(null);
    try {
      setS(await putGuideSettings(draft));
      setDraft(null);
    } catch (e) {
      setErr(e);
    }
  }
  return (
    <section class={SECTION}>
      <p class="text-sm">
        <span class="text-gray-400">Matched automatically by </span>
        {words.length ? words.join(', ') : 'nothing: every channel is matched by hand'}
        <span class="text-gray-400">; when a guide has nothing, {s.placeholder_min ? `${s.placeholder_min}-minute placeholders` : 'no placeholders'}. </span>
        {!draft && (
          <button type="button" class={LINK} onClick={() => setDraft({ ...s, methods: [...s.methods] })}>
            Change
          </button>
        )}
      </p>
      <AdminError err={err} class="mt-3" />
      {draft && (
        <div class="mt-3 grid gap-3 sm:grid-cols-3">
          <fieldset>
            <legend class="text-sm font-medium mb-1">Match by</legend>
            {METHODS.map((m) => (
              <label key={m.id} class="flex items-center gap-2 text-sm py-0.5">
                <input
                  type="checkbox"
                  class={CHECKBOX}
                  checked={draft.methods.includes(m.id)}
                  onChange={(e) => {
                    const on = (e.target as HTMLInputElement).checked;
                    setDraft({ ...draft, methods: on ? [...draft.methods, m.id] : draft.methods.filter((x) => x !== m.id) });
                  }}
                />
                {m.label}
              </label>
            ))}
          </fieldset>
          <label class="block text-sm">
            <span class="block font-medium mb-1">Accept a similar name by itself</span>
            <select class={SELECT} value={String(draft.fuzzy_accept)} onChange={(e) => setDraft({ ...draft, fuzzy_accept: Number((e.target as HTMLSelectElement).value) })}>
              <option value="0">Never: suggest it instead</option>
              <option value="90">At 90% or more</option>
              <option value="95">At 95% or more</option>
            </select>
          </label>
          <label class="block text-sm">
            <span class="block font-medium mb-1">When a guide has nothing</span>
            <select class={SELECT} value={String(draft.placeholder_min)} onChange={(e) => setDraft({ ...draft, placeholder_min: Number((e.target as HTMLSelectElement).value) })}>
              <option value="0">No placeholders</option>
              <option value="30">30-minute blocks</option>
              <option value="60">1-hour blocks</option>
              <option value="120">2-hour blocks</option>
              <option value="180">3-hour blocks</option>
            </select>
          </label>
          <div class="sm:col-span-3 flex gap-2">
            <button type="button" class={BTN_PRIMARY} onClick={() => void save()}>
              Save
            </button>
            <button type="button" class={BTN_SECONDARY} onClick={() => setDraft(null)}>
              Cancel
            </button>
          </div>
        </div>
      )}
    </section>
  );
}

type MatchState = 'no_guide' | 'placeholder' | 'all';

function MatchChannels({ sources, initial }: { sources: Source[]; initial: MatchState }) {
  const [state, setState] = useState<MatchState>(initial);
  const [q, setQ] = useState('');
  const [src, setSrc] = useState('');
  const [group, setGroup] = useState('');
  const [groups, setGroups] = useState<CustomGroup[]>([]);
  const [srcGroups, setSrcGroups] = useState<SourceGroup[]>([]);
  const [channels, setChannels] = useState<AdminChannel[]>([]);
  const [counts, setCounts] = useState<ChannelCounts | null>(null);
  const [sel, setSel] = useState<AdminChannel | null>(null);
  const [err, setErr] = useState<unknown>(null);
  const [tick, setTick] = useState(0);

  useEffect(() => {
    listGroups().then(setGroups, () => setGroups([]));
    sourceGroups({}).then(setSrcGroups, () => setSrcGroups([]));
  }, []);

  useEffect(() => {
    const ac = new AbortController();
    const t = setTimeout(() => {
      listChannels({ q, source: src, group, state: state === 'all' ? '' : state, limit: 40 }, undefined, ac.signal).then(
        (r) => {
          setChannels(r.channels ?? []);
          setCounts(r.counts);
          setSel((cur) => (cur && r.channels?.some((c) => c.ref === cur.ref) ? cur : (r.channels?.[0] ?? null)));
        },
        (e) => !ac.signal.aborted && setErr(e),
      );
    }, 250);
    return () => {
      clearTimeout(t);
      ac.abort();
    };
  }, [state, q, src, group, tick]);

  async function apply(ch: AdminChannel, patch: ChannelPatch) {
    setErr(null);
    try {
      if (ch.edit) patch.version = ch.edit.version;
      await patchChannel(ch.ref, patch);
      const i = channels.findIndex((c) => c.ref === ch.ref);
      setSel(channels[i + 1] ?? channels[i - 1] ?? null);
      setTick((t) => t + 1);
    } catch (e) {
      setErr(e);
    }
  }

  const chips: { id: MatchState; label: string; n?: number }[] = [
    { id: 'no_guide', label: 'No guide', n: counts?.no_guide },
    { id: 'placeholder', label: 'Placeholder', n: counts?.placeholder },
    { id: 'all', label: 'All', n: counts?.all },
  ];

  return (
    <div class={SECTION}>
      <h2 class={SECTION_TITLE}>Match channels</h2>
      <AdminError err={err} />
      <div class="grid gap-4 lg:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]">
        <div>
          <div class="flex flex-wrap gap-2 mb-2">
            {chips.map((c) => (
              <button key={c.id} type="button" class={chip(state === c.id)} aria-pressed={state === c.id} onClick={() => setState(c.id)}>
                {c.label}
                {counts && <span class="ml-1.5 font-normal opacity-75">{formatCount(c.n)}</span>}
              </button>
            ))}
          </div>
          <div class="flex gap-2 mb-2">
            <SearchField class="flex-1" placeholder="Search channels" label="Search channels to match" value={q} onInput={setQ} />
            <select class={SELECT + ' w-auto'} aria-label="Source" value={src} onChange={(e) => setSrc((e.target as HTMLSelectElement).value)}>
              <option value="">Every source</option>
              {sources.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </select>
            <GroupSelect groups={groups} srcGroups={srcGroups} source={src} value={group} onChange={setGroup} />
          </div>
          <ul class="rounded-lg bg-white/5 divide-y divide-white/8 max-h-[28rem] overflow-y-auto" aria-label="Channels to match">
            {channels.map((c) => (
              <li key={c.ref}>
                <button
                  type="button"
                  aria-current={sel?.ref === c.ref ? 'true' : undefined}
                  class={'w-full flex items-center gap-3 px-3 py-2 text-left text-sm hover:bg-white/10 border-l-4 ' + (sel?.ref === c.ref ? 'bg-white/15 border-action' : 'border-transparent')}
                  onClick={() => setSel(c)}
                >
                  <ChannelTile name={c.effective.name} image={c.effective.image} size="w-10 h-7" />
                  <span class="flex-1 min-w-0">
                    <span class="block truncate font-medium">{c.effective.name}</span>
                    <span class="block truncate text-xs text-gray-400">
                      {num(c.effective.number)} · {c.source.name}
                    </span>
                  </span>
                  <GuideBadge ch={c} />
                </button>
              </li>
            ))}
            {channels.length === 0 && <li class="px-3 py-4 text-sm text-gray-400">Nothing to match here.</li>}
          </ul>
        </div>
        <div>{sel ? <Candidates key={sel.ref} ch={sel} onUse={(p) => void apply(sel, p)} /> : <p class="text-gray-400 text-sm">Pick a channel on the left.</p>}</div>
      </div>
    </div>
  );
}

function Candidates({ ch, onUse }: { ch: AdminChannel; onUse: (p: ChannelPatch) => void }) {
  const [q, setQ] = useState('');
  const [list, setList] = useState<GuideCandidate[] | null>(null);
  const [err, setErr] = useState<unknown>(null);
  useEffect(() => {
    const ac = new AbortController();
    const t = setTimeout(() => {
      guideCandidates(ch.ref, q, undefined, ac.signal).then(setList, (e) => !ac.signal.aborted && setErr(e));
    }, 200);
    return () => {
      clearTimeout(t);
      ac.abort();
    };
  }, [ch.ref, q]);
  return (
    <div class="rounded-lg bg-white/5 p-3">
      <div class="flex items-center gap-3 mb-3">
        <ChannelTile name={ch.effective.name} image={ch.effective.image} size="w-14 h-10" />
        <div>
          <div class="font-semibold">{ch.effective.name}</div>
          <div class="text-xs text-gray-400">
            {ch.source.name}
            {ch.source_values.epg_id && <> · guide ID {ch.source_values.epg_id}</>}
          </div>
        </div>
      </div>
      <SearchField class="mb-2" placeholder="Search every guide" label="Search every guide" value={q} onInput={setQ} />
      <AdminError err={err} />
      {list === null && !err && <p class="text-sm text-gray-400">Looking...</p>}
      <ul class="divide-y divide-white/8">
        {(list ?? []).map((c) => (
          <li key={c.guide_id + '/' + c.channel_id} class="flex items-center gap-3 py-2">
            <ChannelTile name={c.names[0] ?? c.channel_id} image={c.icon} size="w-10 h-8" />
            <div class="flex-1 min-w-0">
              <div class="font-medium truncate">{c.names[0] ?? c.channel_id}</div>
              <div class="text-xs text-gray-400 truncate">
                {c.guide_name} · {c.channel_id}
                {c.now && <> · now: {c.now.title}</>}
              </div>
              <div class="flex flex-wrap gap-1 mt-1">{whyBadges(c)}</div>
            </div>
            <button
              type="button"
              class={BTN_SMALL}
              aria-label={`Use ${c.names[0] ?? c.channel_id} for ${ch.effective.name}`}
              onClick={() => onUse({ guide_mode: 'manual', guide_id: c.guide_id, guide_channel: c.channel_id })}
            >
              Use
            </button>
          </li>
        ))}
      </ul>
      {list?.length === 0 && <p class="text-sm text-gray-400 py-2">No guide has a channel like it.</p>}
      <p class="text-sm text-gray-400 mt-3">
        No match?{' '}
        <button type="button" class={LINK} onClick={() => onUse({ guide_mode: 'none', placeholder_min: 60 })}>
          Use placeholders
        </button>{' '}
        or{' '}
        <button type="button" class={LINK} onClick={() => onUse({ hidden: true })}>
          Hide the channel
        </button>
        .
      </p>
    </div>
  );
}

function Suggestions() {
  const [list, setList] = useState<GuideSuggestion[] | null>(null);
  const [err, setErr] = useState<unknown>(null);
  const [note, setNote] = useState('');
  const load = () => guideSuggestions().then(setList, setErr);
  useEffect(() => {
    void load();
  }, []);
  async function accept(by: { refs: string[] } | { min_score: number }) {
    setErr(null);
    try {
      const r = await acceptSuggestions(by);
      setNote(`Matched ${plural(r.changed, 'channel')}.`);
      void load();
    } catch (e) {
      setErr(e);
    }
  }
  async function dismiss(s: GuideSuggestion) {
    setErr(null);
    try {
      await dismissSuggestions([s.ref]);
      setNote(`Dismissed ${s.channel_name} for ${s.name}.`);
      void load();
    } catch (e) {
      setErr(e);
    }
  }
  const high = (list ?? []).filter((s) => s.score >= 90).length;
  return (
    <section class={SECTION}>
      <div class="flex flex-wrap items-center justify-between gap-3 mb-1">
        <h2 class={SECTION_TITLE + ' !mb-0'}>Suggestions</h2>
        {high > 0 && (
          <button type="button" class={BTN_SMALL} onClick={() => void accept({ min_score: 90 })}>
            Accept every suggestion of 90% or more ({high})
          </button>
        )}
      </div>
      <p class="text-sm text-gray-400 mb-3">Close name matches, not close enough to use without you. A dismissed one stays dismissed.</p>
      <AdminError err={err} />
      <Notice class="mb-3">{note}</Notice>
      {list?.length === 0 && <p class="text-gray-400">No suggestions.</p>}
      <ul class="divide-y divide-white/8">
        {(list ?? []).map((s) => (
          <li key={s.ref} class="grid grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)_auto_auto_auto] items-center gap-3 py-2 text-sm">
            <span class="min-w-0 truncate text-right">
              <span class="font-medium">{s.name}</span> <span class="text-gray-400">· {s.source}</span>
            </span>
            <span class="text-gray-400">→</span>
            <span class="min-w-0 truncate">
              {s.channel_name} <span class="text-gray-400">· {s.guide_name}</span>
            </span>
            <Badge tone={s.score >= 90 ? 'green' : 'yellow'}>{s.score}%</Badge>
            <button type="button" class={BTN_SMALL} onClick={() => void accept({ refs: [s.ref] })} aria-label={`Accept ${s.channel_name} for ${s.name}`}>
              Accept
            </button>
            <button type="button" class={BTN_SMALL} onClick={() => void dismiss(s)} aria-label={`Dismiss ${s.channel_name} for ${s.name}`}>
              Dismiss
            </button>
          </li>
        ))}
      </ul>
    </section>
  );
}

function ProgramFixesEditor() {
  const [data, setData] = useState<ProgramFixes | null>(null);
  const [fixes, setFixes] = useState<ProgramFix[]>([]);
  const [guides, setGuides] = useState<GuideSource[]>([]);
  const [err, setErr] = useState<unknown>(null);
  const [saved, setSaved] = useState(false);
  useEffect(() => {
    getProgramFixes().then((d) => {
      setData(d);
      setFixes(d.fixes ?? []);
    }, setErr);
    listGuideSources().then(setGuides, () => {});
  }, []);
  const dirty = data !== null && JSON.stringify(fixes) !== JSON.stringify(data.fixes ?? []);
  const change = (i: number, patch: Partial<ProgramFix>) => {
    setFixes((f) => f.map((x, j) => (j === i ? { ...x, ...patch } : x)));
    setSaved(false);
  };
  async function save() {
    setErr(null);
    try {
      const d = await putProgramFixes(fixes.filter((f) => f.find.trim() !== ''));
      setData(d);
      setFixes(d.fixes ?? []);
      setSaved(true);
    } catch (e) {
      setErr(e);
    }
  }
  return (
    <section class={SECTION}>
      <h2 class={SECTION_TITLE + ' !mb-1'}>Program fixes</h2>
      <p class="text-sm text-gray-400 mb-3">Find and replace in program titles and descriptions, such as a tag a guide puts on every title.</p>
      <AdminError err={err} />
      {fixes.length === 0 && data && <p class="text-gray-400 mb-2">Programs are shown as each guide sends them.</p>}
      <ul class="space-y-2 mb-3">
        {fixes.map((f, i) => (
          <li key={i} class="flex flex-wrap items-center gap-2">
            <input class={INPUT + ' flex-1 min-w-[8rem]'} aria-label={`Find ${i + 1}`} placeholder="Find" value={f.find} onInput={(e) => change(i, { find: (e.target as HTMLInputElement).value })} />
            <input class={INPUT + ' flex-1 min-w-[8rem]'} aria-label={`Replace ${i + 1}`} placeholder="Replace with (blank removes)" value={f.replace} onInput={(e) => change(i, { replace: (e.target as HTMLInputElement).value })} />
            <select class={SELECT + ' w-auto'} aria-label={`In ${i + 1}`} value={f.field} onChange={(e) => change(i, { field: (e.target as HTMLSelectElement).value as ProgramFix['field'] })}>
              <option value="title">Title</option>
              <option value="description">Description</option>
              <option value="both">Title & description</option>
            </select>
            <label class="flex items-center gap-1.5 text-sm">
              <input type="checkbox" class={CHECKBOX} checked={f.regex} onChange={(e) => change(i, { regex: (e.target as HTMLInputElement).checked })} />
              Pattern
            </label>
            <select class={SELECT + ' w-auto'} aria-label={`Guide ${i + 1}`} value={f.guide_id ?? ''} onChange={(e) => change(i, { guide_id: (e.target as HTMLSelectElement).value || undefined })}>
              <option value="">Every guide</option>
              {guides.map((g) => (
                <option key={g.id} value={g.id}>
                  {g.name}
                </option>
              ))}
            </select>
            <Toggle checked={f.enabled} onChange={(on) => change(i, { enabled: on })} label={`Use fix ${i + 1}`} />
            <button
              type="button"
              class="icon-btn"
              aria-label={`Remove fix ${i + 1}`}
              onClick={() => {
                setFixes((x) => x.filter((_, j) => j !== i));
                setSaved(false);
              }}
            >
              <CloseIcon class="w-4 h-4" />
            </button>
          </li>
        ))}
      </ul>
      <div class="flex items-center gap-3 mb-3">
        <button
          type="button"
          class={BTN_SMALL}
          onClick={() => {
            setFixes((f) => [...f, { enabled: true, field: 'title', find: '', replace: '', regex: false }]);
            setSaved(false);
          }}
        >
          Add a fix
        </button>
        <button type="button" class={BTN_PRIMARY} disabled={!dirty} onClick={() => void save()}>
          Save fixes
        </button>
        {saved && !dirty && <span class="text-sm text-green-300">Saved.</span>}
      </div>
      {(data?.sample ?? []).length > 0 && (
        <div class="rounded-lg bg-white/5 p-3">
          <h3 class="text-xs font-semibold uppercase tracking-wide text-gray-400 mb-2">For example</h3>
          <ul class="text-sm space-y-0.5">
            {data!.sample.slice(0, 6).map((x, i) => (
              <li key={i}>
                <span class="text-gray-400">{x.before}</span> → {x.after} <span class="text-xs text-gray-500">· {x.guide}</span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </section>
  );
}
