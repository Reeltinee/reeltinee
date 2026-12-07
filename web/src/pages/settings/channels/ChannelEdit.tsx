// One channel's page, /settings/channels/{ref}: its name, number, group,
// logo and guide as people see them, each beside what its source sends and
// "Use the source's" to go back to it. Save sends only what changed, with
// the edit's version, so two admins don't overwrite each other unseen.
// Backups are the channels played instead when this one fails.

import { Fragment } from 'preact';
import { useEffect, useState } from 'preact/hooks';
import { ApiError } from '../../../api/client';
import {
  getChannel,
  getDefaults,
  guideCandidates,
  listChannels,
  listGroups,
  listRules,
  patchChannel,
  putBackups,
  undoChannel,
  type AdminChannel,
  type ChannelBrief,
  type ChannelPatch,
  type ChannelRule,
  type CustomGroup,
  type GuideCandidate,
  type GuideMode,
} from '../../../api/lineup';
import { Badge, BTN_DANGER, BTN_PRIMARY, BTN_SECONDARY, BTN_SMALL, ErrorBox, INPUT, LINK, Notice, SELECT, Toggle } from '../../../components/ui';
import { Link, navigate } from '../../../lib/router';
import { AdminError } from '../common';
import { ChannelsFrame, channelsHref } from './ChannelsPage';
import { Card, ChannelTile, clock, GuideBadge, MoveButtons, num, OFFSETS, offsetText, PLACEHOLDERS, setByText, swapped, SearchField } from './shared';

type Draft = {
  name?: string | null;
  number?: number | null;
  group?: string | null;
  image?: string | null;
  hidden?: boolean | null;
  offset_min?: number | null;
  placeholder_min?: number | null;
  guide?: { mode: GuideMode | null; guide_id?: string; guide_channel?: string; label: string };
};

export function ChannelEditPage({ ref_ }: { ref_: string }) {
  const [ch, setCh] = useState<AdminChannel | null>(null);
  const [err, setErr] = useState<unknown>(null);
  const [tick, setTick] = useState(0);
  const [rules, setRules] = useState<ChannelRule[]>([]);
  const [groups, setGroups] = useState<CustomGroup[]>([]);
  const [seriesVia, setSeriesVia] = useState('');

  useEffect(() => {
    let live = true;
    setErr(null);
    getChannel(ref_).then(
      (c) => {
        if (!live) return;
        setCh(c);
        getDefaults(c.source.id).then(
          (d) => live && setSeriesVia(d.records_series_via ?? ''),
          () => {},
        );
      },
      (e) => live && setErr(e),
    );
    return () => {
      live = false;
    };
  }, [ref_, tick]);

  useEffect(() => {
    listRules().then(setRules, () => {});
    listGroups().then((g) => setGroups(g.filter((x) => x.kind === 'group')), () => {});
  }, []);

  const crumbs = (
    <>
      <Link href={channelsHref('channels')} class={LINK}>
        Channels & guide
      </Link>
      {' › '}
    </>
  );
  if (!ch) {
    return (
      <ChannelsFrame title="Channel" crumbs={crumbs}>
        <AdminError err={err} />
        {!err && <p class="text-gray-400">Loading the channel...</p>}
      </ChannelsFrame>
    );
  }
  return (
    <ChannelsFrame title={ch.effective.name} crumbs={crumbs} aside={<span class="text-sm text-gray-400">{ch.source.name}</span>}>
      <ChannelForm key={(ch.edit?.version ?? 0) + ':' + tick} ch={ch} rules={rules} groups={groups} seriesVia={seriesVia} onSaved={setCh} onReload={() => setTick((t) => t + 1)} />
    </ChannelsFrame>
  );
}

function ChannelForm({
  ch,
  rules,
  groups,
  seriesVia,
  onSaved,
  onReload,
}: {
  ch: AdminChannel;
  rules: ChannelRule[];
  groups: CustomGroup[];
  seriesVia: string;
  onSaved: (c: AdminChannel) => void;
  onReload: () => void;
}) {
  const [draft, setDraft] = useState<Draft>({});
  const [backups, setBackups] = useState<ChannelBrief[]>(ch.backups ?? []);
  const backupsChanged = JSON.stringify(backups.map((b) => b.ref)) !== JSON.stringify((ch.backups ?? []).map((b) => b.ref));
  const [err, setErr] = useState<unknown>(null);
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const [picking, setPicking] = useState(false);
  const [guideIcon, setGuideIcon] = useState<string | undefined>();
  const e = ch.effective;
  const s = ch.source_values;

  // The logo of the guide channel it's matched to, for "Use the guide's".
  useEffect(() => {
    if (!ch.guide.channel_id) return;
    guideCandidates(ch.ref, ch.guide.channel_id).then(
      (cs) => setGuideIcon(cs.find((c) => c.channel_id === ch.guide.channel_id && (c.guide_id ?? '') === (ch.guide.guide_id ?? ''))?.icon),
      () => {},
    );
  }, [ch.ref, ch.guide.channel_id]);

  const set = (patch: Draft) => setDraft((d) => ({ ...d, ...patch }));
  const val = <K extends keyof Draft>(k: K, cur: Draft[K], src: Draft[K]): Draft[K] => (k in draft ? (draft[k] === null ? src : draft[k]) : cur);

  const name = val('name', e.name, s.name) as string;
  const number = val('number', e.number, s.number) as number;
  const groupCur = e.group?.custom ? e.group.ref : '';
  const group = 'group' in draft ? (draft.group ?? '') : groupCur;
  const image = (val('image', e.image ?? '', s.image ?? '') as string) ?? '';
  const hidden = val('hidden', e.hidden, s.hidden) as boolean;
  const offset = 'offset_min' in draft ? (draft.offset_min ?? 0) : (ch.edit?.offset_min ?? 0);
  const placeholder = 'placeholder_min' in draft ? draft.placeholder_min : ch.edit?.placeholder_min;
  const changed = Object.keys(draft).length > 0 || backupsChanged;

  function patchOf(): ChannelPatch {
    const p: ChannelPatch = {};
    if ('name' in draft) p.name = draft.name === null || draft.name === s.name ? null : draft.name;
    if ('number' in draft) p.number = draft.number;
    if ('group' in draft) p.group = draft.group || null;
    if ('image' in draft) p.image = draft.image || null;
    if ('hidden' in draft) p.hidden = draft.hidden;
    if ('offset_min' in draft) p.offset_min = draft.offset_min || null;
    if ('placeholder_min' in draft) p.placeholder_min = draft.placeholder_min ?? null;
    if (draft.guide) {
      p.guide_mode = draft.guide.mode;
      p.guide_id = draft.guide.mode === 'manual' ? (draft.guide.guide_id ?? null) : null;
      p.guide_channel = draft.guide.mode === 'manual' ? (draft.guide.guide_channel ?? null) : null;
    }
    if (ch.edit) p.version = ch.edit.version;
    return p;
  }

  async function save() {
    setBusy(true);
    setErr(null);
    setNote('');
    try {
      // Backups first: they carry no version, so if the PATCH then fails,
      // saving again repeats them harmlessly instead of a stale PATCH.
      let c = ch;
      if (backupsChanged) c = await putBackups(ch.ref, backups.map((b) => b.ref));
      if (Object.keys(draft).length > 0) c = await patchChannel(ch.ref, patchOf());
      onSaved(c);
    } catch (x) {
      setErr(x);
    } finally {
      setBusy(false);
    }
  }

  async function undoAll() {
    setBusy(true);
    setErr(null);
    try {
      await undoChannel(ch.ref, ch.edit?.version);
      onReload();
    } catch (x) {
      setErr(x);
      setBusy(false);
    }
  }

  const conflict = err instanceof ApiError && (err.status === 409 || err.code === 'conflict');
  const fromSource = (shown: string, differs: boolean, onUse: () => void) => (
    <div class="flex flex-wrap items-center gap-x-3 text-xs text-gray-400 mt-1">
      <span>From source: {shown || '—'}</span>
      {differs && (
        <button type="button" class={LINK + ' text-xs'} onClick={onUse}>
          Use the source's
        </button>
      )}
    </div>
  );

  const shownGuide = draft.guide ? draft.guide.label : null;

  return (
    <div class="grid gap-5 lg:grid-cols-[minmax(0,1fr)_20rem]">
      <div class="space-y-5">
        {seriesVia === 'dispatcharr' && (
          <div role="note" class="p-3 rounded-lg border border-yellow-500/40 bg-yellow-500/10 text-sm text-yellow-100">
            Series recordings on {ch.source.name} are made by Dispatcharr, by its own names and guide. A new name or guide here doesn't change which programs it records.
          </div>
        )}
        {conflict ? (
          <ErrorBox retry={onReload}>Someone changed this channel since you loaded it; reload to see their change.</ErrorBox>
        ) : (
          <AdminError err={err} />
        )}
        <Notice>{note}</Notice>

        <section class="panel p-4 sm:p-5 space-y-4">
          <div class="grid gap-4 sm:grid-cols-[minmax(0,1fr)_8rem]">
            <div>
              <label class="block text-sm font-medium mb-1" for="ch-name">
                Name
              </label>
              <input id="ch-name" class={INPUT} value={name} onInput={(ev) => set({ name: (ev.target as HTMLInputElement).value })} />
              {fromSource(s.name, name !== s.name, () => set({ name: null }))}
            </div>
            <div>
              <label class="block text-sm font-medium mb-1" for="ch-number">
                Number
              </label>
              <input
                id="ch-number"
                type="number"
                min="0"
                step="0.1"
                class={INPUT}
                value={number || ''}
                onInput={(ev) => {
                  const v = (ev.target as HTMLInputElement).value;
                  set({ number: v === '' ? null : Number(v) });
                }}
              />
              {fromSource(num(s.number), number !== s.number, () => set({ number: null }))}
            </div>
          </div>
          <div class="grid gap-4 sm:grid-cols-2">
            <div>
              <label class="block text-sm font-medium mb-1" for="ch-group">
                Group
              </label>
              <select id="ch-group" class={SELECT} value={group} onChange={(ev) => set({ group: (ev.target as HTMLSelectElement).value || null })}>
                <option value="">{s.group ? `The source's: ${s.group.name}` : 'No group'}</option>
                {groups.map((g) => (
                  <option key={g.id} value={g.id}>
                    {g.name}
                  </option>
                ))}
              </select>
              <div class="text-xs text-gray-400 mt-1">
                From source: {s.group?.name ?? '—'}
                {ch.set_by.group.startsWith('rule:') && !('group' in draft) && <> · from {setByText(ch.set_by.group, rules).toLowerCase()}</>}
              </div>
            </div>
            <div>
              <label class="block text-sm font-medium mb-1" for="ch-image">
                Logo URL
              </label>
              <div class="flex gap-2 items-center">
                <ChannelTile name={name} image={image || undefined} size="w-12 h-10" />
                <input id="ch-image" type="url" class={INPUT} value={image} onInput={(ev) => set({ image: (ev.target as HTMLInputElement).value })} />
              </div>
              <div class="flex flex-wrap items-center gap-x-3 text-xs text-gray-400 mt-1">
                <span class="truncate max-w-[14rem]">From source: {s.image ? 'a logo' : 'none'}</span>
                {image !== (s.image ?? '') && (
                  <button type="button" class={LINK + ' text-xs'} onClick={() => set({ image: null })}>
                    Use the source's
                  </button>
                )}
                {guideIcon && guideIcon !== image && (
                  <button type="button" class={LINK + ' text-xs'} onClick={() => set({ image: guideIcon })}>
                    Use the guide's
                  </button>
                )}
              </div>
            </div>
          </div>
          <div class="flex items-center justify-between gap-3">
            <div>
              <div id="ch-shown" class="text-sm font-medium">
                Shown
              </div>
              <div class="text-xs text-gray-400">
                {hidden ? 'Hidden from everyone.' : 'In the guide and the channel list.'}
                {('hidden' in draft ? draft.hidden !== null && draft.hidden !== s.hidden : ch.edit?.hidden !== undefined) && (
                  <>
                    {' '}
                    <button type="button" class={LINK + ' text-xs'} onClick={() => set({ hidden: null })}>
                      Use the source's
                    </button>
                  </>
                )}
              </div>
            </div>
            <Toggle checked={!hidden} onChange={(on) => set({ hidden: !on })} labelledBy="ch-shown" />
          </div>
        </section>

        <section class="panel p-4 sm:p-5">
          <div class="flex items-center justify-between gap-3 mb-3">
            <h2 class="text-lg font-bold">Guide</h2>
            <button type="button" class={BTN_SMALL} onClick={() => setPicking(!picking)} aria-expanded={picking}>
              Change…
            </button>
          </div>
          <div class="flex flex-wrap items-center gap-2 text-sm">
            {shownGuide ? (
              <span>
                {shownGuide} <span class="text-gray-400">(when you save)</span>
              </span>
            ) : (
              <>
                <GuideBadge ch={ch} />
                <span>
                  {ch.guide.method === 'none'
                    ? 'Not matched to a guide.'
                    : ch.guide.method === 'own'
                      ? "The source's own guide"
                      : `${ch.guide.guide_name ?? 'A guide'}${ch.guide.channel_id ? ': ' + ch.guide.channel_id : ''}`}
                </span>
              </>
            )}
          </div>
          {picking && (
            <GuidePicker
              ch={ch}
              onPick={(g) => {
                set({ guide: g });
                setPicking(false);
              }}
            />
          )}
          <div class="grid gap-4 sm:grid-cols-2 mt-4">
            <div>
              <label class="block text-sm font-medium mb-1" for="ch-offset">
                Time offset
              </label>
              <select id="ch-offset" class={SELECT} value={String(offset)} onChange={(ev) => set({ offset_min: Number((ev.target as HTMLSelectElement).value) })}>
                {OFFSETS.map((m) => (
                  <option key={m} value={String(m)}>
                    {offsetText(m)}
                  </option>
                ))}
              </select>
              <div class="text-xs text-gray-400 mt-1">For a guide whose times are off by a time zone.</div>
            </div>
            <div>
              <label class="block text-sm font-medium mb-1" for="ch-placeholder">
                When the guide has nothing
              </label>
              <select
                id="ch-placeholder"
                class={SELECT}
                value={placeholder === undefined || placeholder === null ? '' : String(placeholder)}
                onChange={(ev) => {
                  const v = (ev.target as HTMLSelectElement).value;
                  set({ placeholder_min: v === '' ? null : Number(v) });
                }}
              >
                {PLACEHOLDERS.map((p) => (
                  <option key={p.value} value={p.value}>
                    {p.label}
                  </option>
                ))}
              </select>
              <div class="text-xs text-gray-400 mt-1">Placeholders show the channel's name in blocks.</div>
            </div>
          </div>
        </section>

        <Backups ch={ch} list={backups} setList={setBackups} />

        <div class="flex flex-wrap items-center gap-2">
          <button type="button" class={BTN_PRIMARY} disabled={!changed || busy} onClick={() => void save()}>
            Save
          </button>
          <button type="button" class={BTN_SECONDARY} disabled={!changed || busy} onClick={() => {
              setDraft({});
              setBackups(ch.backups ?? []);
            }}>
            Discard changes
          </button>
          <span class="flex-1" />
          {ch.edit && (
            <button type="button" class={BTN_DANGER} disabled={busy} onClick={() => void undoAll()}>
              Undo every edit
            </button>
          )}
          <button type="button" class={BTN_SECONDARY} onClick={() => navigate(channelsHref('channels'))}>
            Back to channels
          </button>
        </div>
      </div>

      <aside class="space-y-5">
        <Card title="As people see it">
          <div class="flex items-center gap-3 mb-2">
            <ChannelTile name={e.name} image={e.image} size="w-14 h-10" />
            <div>
              <div class="font-semibold">
                {e.hidden ? 'Hidden' : num(e.number)} · {e.name}
              </div>
              <div class="text-xs text-gray-400">{e.group?.name ?? 'No group'}</div>
            </div>
          </div>
          <ul class="space-y-1.5">
            {ch.now ? (
              <li class="rounded-lg border-l-4 border-action bg-white/10 px-3 py-2 text-sm">
                <div class="text-xs font-semibold uppercase tracking-wide text-gray-300">
                  On now · {clock(ch.now.start)}–{clock(ch.now.stop)}
                </div>
                <div class="font-medium">{ch.now.title}</div>
              </li>
            ) : (
              <li class="text-sm text-gray-400">Nothing in the guide now.</li>
            )}
            {(ch.next ?? []).slice(0, 3).map((n) => (
              <li key={n.start} class="rounded-lg bg-white/5 px-3 py-2 text-sm">
                <div class="text-xs text-gray-400 tabular-nums">{clock(n.start)}</div>
                <div>{n.title}</div>
              </li>
            ))}
          </ul>
        </Card>
        <Card title="What set each field">
          <dl class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1.5 text-sm">
            {(
              [
                ['Name', ch.set_by.name],
                ['Number', ch.set_by.number],
                ['Group', ch.set_by.group],
                ['Logo', ch.set_by.image],
                ['Shown', ch.set_by.hidden],
                ['Guide', ch.set_by.guide],
                ['Offset', ch.set_by.offset],
                ['Placeholders', ch.set_by.placeholder],
              ] as const
            ).map(([k, v]) => (
              <Fragment key={k}>
                <dt class="text-gray-400">{k}</dt>
                <dd>{withDate(setByText(v || 'source', rules, ch))}</dd>
              </Fragment>
            ))}
          </dl>
        </Card>
      </aside>
    </div>
  );
}

const WHY: Record<string, string> = { same_id: 'Same ID', same_name: 'Same name', same_number: 'Same number', search: 'Search match' };

/** Keeps the date at the end of "Edited here by …, Dec 2, 2026" on one line. */
function withDate(text: string) {
  const i = text.indexOf(', ');
  if (i < 0) return text;
  return (
    <>
      {text.slice(0, i + 1)} <span class="whitespace-nowrap">{text.slice(i + 2)}</span>
    </>
  );
}

export function whyBadges(c: Pick<GuideCandidate, 'why' | 'score'>) {
  return c.why.map((w) => (
    <Badge key={w} tone={w === 'similar_name' || w === 'search' ? 'yellow' : 'green'}>
      {w === 'similar_name' ? `Similar name ${c.score}%` : (WHY[w] ?? w)}
    </Badge>
  ));
}

function GuidePicker({ ch, onPick }: { ch: AdminChannel; onPick: (g: NonNullable<Draft['guide']>) => void }) {
  const [q, setQ] = useState('');
  const [list, setList] = useState<GuideCandidate[] | null>(null);
  const [err, setErr] = useState<unknown>(null);
  useEffect(() => {
    const ac = new AbortController();
    const t = setTimeout(() => {
      guideCandidates(ch.ref, q, undefined, ac.signal).then(setList, (e) => !ac.signal.aborted && setErr(e));
    }, 250);
    return () => {
      clearTimeout(t);
      ac.abort();
    };
  }, [q]);
  return (
    <div class="mt-3 p-3 rounded-lg bg-white/5">
      <SearchField class="mb-2" placeholder="Search the guides" label="Search the guides" value={q} onInput={setQ} />
      <AdminError err={err} />
      {list === null && !err && <p class="text-sm text-gray-400">Looking...</p>}
      {list?.length === 0 && <p class="text-sm text-gray-400">No guide channel like it.</p>}
      <ul class="divide-y divide-white/8 max-h-80 overflow-y-auto">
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
              aria-label={`Use ${c.names[0] ?? c.channel_id} from ${c.guide_name}`}
              onClick={() => onPick({ mode: 'manual', guide_id: c.guide_id, guide_channel: c.channel_id, label: `${c.guide_name}: ${c.channel_id}` })}
            >
              Use
            </button>
          </li>
        ))}
      </ul>
      <div class="flex flex-wrap gap-2 mt-3">
        <button type="button" class={BTN_SMALL} onClick={() => onPick({ mode: 'own', label: "The source's own guide" })}>
          Use the source's own guide
        </button>
        <button type="button" class={BTN_SMALL} onClick={() => onPick({ mode: null, label: 'Matched automatically' })}>
          Match automatically
        </button>
        <button type="button" class={BTN_SMALL} onClick={() => onPick({ mode: 'none', label: 'No guide' })}>
          No guide
        </button>
      </div>
    </div>
  );
}

/** The channels played, in order, when this one fails to start. */
/** The channel's backups, in order; saved with the rest of the page. */
function Backups({ ch, list, setList }: { ch: AdminChannel; list: ChannelBrief[]; setList: (f: (l: ChannelBrief[]) => ChannelBrief[]) => void }) {
  const [q, setQ] = useState('');
  const [found, setFound] = useState<ChannelBrief[]>([]);

  useEffect(() => {
    if (q.trim() === '') {
      setFound([]);
      return;
    }
    const ac = new AbortController();
    const t = setTimeout(() => {
      listChannels({ q, limit: 8 }, undefined, ac.signal).then(
        (r) => setFound((r.channels ?? []).filter((c) => c.ref !== ch.ref).map((c) => ({ ref: c.ref, name: c.effective.name, source: c.source.name }))),
        () => {},
      );
    }, 250);
    return () => {
      clearTimeout(t);
      ac.abort();
    };
  }, [q]);

  return (
    <section class="panel p-4 sm:p-5">
      <h2 class="text-lg font-bold mb-1">Backups</h2>
      <p class="text-sm text-gray-400 mb-3">When this channel won't start, these play instead, in this order. Saved with the rest of the page.</p>
      {list.length === 0 && <p class="text-sm text-gray-400 mb-2">No backups.</p>}
      <ol class="space-y-1 mb-3">
        {list.map((b, i) => (
          <li key={b.ref} class="flex items-center gap-2 text-sm">
            <span class="w-5 text-gray-400 tabular-nums">{i + 1}.</span>
            <span class="flex-1">
              {b.name} <span class="text-gray-400">· {b.source}</span>
            </span>
            <MoveButtons name={b.name} first={i === 0} last={i === list.length - 1} onMove={(by) => setList((l) => swapped(l, i, by) ?? l)} />
            <button type="button" class={BTN_SMALL} onClick={() => setList((l) => l.filter((x) => x.ref !== b.ref))} aria-label={`Remove ${b.name}`}>
              Remove
            </button>
          </li>
        ))}
      </ol>
      <SearchField placeholder="Add a backup: search channels" label="Add a backup" value={q} onInput={setQ} />
      {found.length > 0 && (
        <ul class="mt-1 rounded-lg bg-white/5 divide-y divide-white/8">
          {found
            .filter((f) => !list.some((b) => b.ref === f.ref))
            .map((f) => (
              <li key={f.ref}>
                <button
                  type="button"
                  class="w-full text-left px-3 py-2 text-sm hover:bg-white/10"
                  onClick={() => {
                    setList((l) => [...l, f]);
                    setQ('');
                  }}
                >
                  {f.name} <span class="text-gray-400">· {f.source}</span>
                </button>
              </li>
            ))}
        </ul>
      )}
    </section>
  );
}
