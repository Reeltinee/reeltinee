// The Channels tab: every channel from every source, as people see it and
// as its source sends it. Filter by words, source, group and state; switch
// a channel on or off in place; select some (or every one the filter
// matches) and change them at once. Edits whose channel left its source
// are listed under "Edit lost its channel", to move to the channel that
// took its place.

import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import {
  bulkChannels,
  listChannels,
  listGroups,
  lostEdits,
  moveEdit,
  patchChannel,
  sourceGroups,
  type AdminChannel,
  type BulkChange,
  type ChannelCounts,
  type ChannelFilter,
  type ChannelPatch,
  type CustomGroup,
  type LostEdit,
  type SourceGroup,
} from '../../../api/lineup';
import type { Source } from '../../../api/types';
import { Badge, BTN_PRIMARY, BTN_SECONDARY, BTN_SMALL, CHECKBOX, INPUT, LINK, Notice, SELECT, Toggle, chip } from '../../../components/ui';
import { SearchIcon } from '../../../components/Icons';
import { Link, navigate } from '../../../lib/router';
import { AdminError } from '../common';
import { channelsHref } from './ChannelsPage';
import { ChannelTile, formatCount, GroupSelect, GuideBadge, num, OFFSETS, offsetText, PLACEHOLDERS, plural, shortDate } from './shared';

const STATES: { id: string; label: string; count: keyof ChannelCounts }[] = [
  { id: '', label: 'All', count: 'all' },
  { id: 'shown', label: 'Shown', count: 'shown' },
  { id: 'hidden', label: 'Hidden', count: 'hidden' },
  { id: 'no_guide', label: 'No guide', count: 'no_guide' },
  { id: 'placeholder', label: 'Placeholder', count: 'placeholder' },
  { id: 'edited', label: 'Edited here', count: 'edited' },
  { id: 'review', label: 'Waiting for review', count: 'review' },
  { id: 'lost', label: 'Edit lost its channel', count: 'lost' },
];

const PAGE = 50;

export function channelHref(ref: string): string {
  return '/settings/channels/' + encodeURIComponent(ref);
}

type Sort = 'number' | 'name' | 'source';

function filtersOf(q: URLSearchParams): ChannelFilter & { sort: Sort } {
  const sort = q.get('sort');
  return {
    q: q.get('q') ?? '',
    source: q.get('source') ?? '',
    group: q.get('group') ?? '',
    state: q.get('state') ?? '',
    sort: sort === 'name' || sort === 'source' ? sort : 'number',
  };
}

export function ChannelsTab({ query, sources }: { query: URLSearchParams; sources: Source[] }) {
  const f = filtersOf(query);
  const key = JSON.stringify(f);
  const [words, setWords] = useState(f.q ?? '');
  const [channels, setChannels] = useState<AdminChannel[]>([]);
  const [counts, setCounts] = useState<ChannelCounts | null>(null);
  const [total, setTotal] = useState(0);
  const [next, setNext] = useState<string | undefined>();
  const [loading, setLoading] = useState(true);
  const [err, setErr] = useState<unknown>(null);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [allMatching, setAllMatching] = useState(false);
  const [note, setNote] = useState('');
  const [tick, setTick] = useState(0);
  const [groups, setGroups] = useState<CustomGroup[]>([]);
  const [srcGroups, setSrcGroups] = useState<SourceGroup[]>([]);

  useEffect(() => {
    listGroups().then(setGroups, () => setGroups([]));
    sourceGroups({}).then(setSrcGroups, () => setSrcGroups([]));
  }, []);

  function setFilter(patch: Partial<ChannelFilter & { sort: Sort }>) {
    const nf = { ...f, ...patch };
    navigate(channelsHref('channels', { q: nf.q ?? '', source: nf.source ?? '', group: nf.group ?? '', state: nf.state ?? '', sort: nf.sort === 'number' ? '' : nf.sort }), { replace: true });
  }

  // The search box asks once typing pauses.
  useEffect(() => {
    if (words === (f.q ?? '')) return;
    const t = setTimeout(() => setFilter({ q: words }), 300);
    return () => clearTimeout(t);
  }, [words]);

  useEffect(() => {
    const ac = new AbortController();
    setLoading(true);
    setErr(null);
    setSelected(new Set());
    setAllMatching(false);
    listChannels({ q: f.q, source: f.source, group: f.group, state: f.state, sort: f.sort, limit: PAGE }, undefined, ac.signal).then(
      (r) => {
        setChannels(r.channels ?? []);
        setCounts(r.counts);
        setTotal(r.total);
        setNext(r.next);
        setLoading(false);
      },
      (e) => {
        if (ac.signal.aborted) return;
        setErr(e);
        setLoading(false);
      },
    );
    return () => ac.abort();
  }, [key, tick]);

  async function more() {
    if (!next) return;
    try {
      const r = await listChannels({ q: f.q, source: f.source, group: f.group, state: f.state, sort: f.sort, limit: PAGE, cursor: next });
      setChannels((prev) => [...prev, ...(r.channels ?? [])]);
      setNext(r.next);
    } catch (e) {
      setErr(e);
    }
  }

  function replace(ch: AdminChannel) {
    setChannels((prev) => prev.map((c) => (c.ref === ch.ref ? ch : c)));
  }

  async function toggleShown(ch: AdminChannel, on: boolean) {
    setErr(null);
    try {
      const patch: ChannelPatch = { hidden: !on };
      if (ch.edit) patch.version = ch.edit.version;
      replace(await patchChannel(ch.ref, patch));
    } catch (e) {
      setErr(e);
    }
  }

  async function bulk(change: BulkChange) {
    setErr(null);
    setNote('');
    try {
      const target = allMatching ? { filter: { q: f.q, source: f.source, group: f.group, state: f.state } } : { refs: [...selected] };
      const r = await bulkChannels(target, change);
      setNote(`Changed ${plural(r.changed, 'channel')}.`);
      setTick((t) => t + 1);
    } catch (e) {
      setErr(e);
    }
  }

  const source = sources.find((s) => s.id === f.source);
  const dispatcharr = source ? (source.kind === 'dispatcharr' ? [source] : []) : sources.filter((s) => s.kind === 'dispatcharr');
  const count = allMatching ? total : selected.size;
  const allOnPage = channels.length > 0 && channels.every((c) => selected.has(c.ref));

  return (
    <div>
      <div class="flex flex-wrap gap-2 mb-3">
        <label class="relative flex-1 min-w-[min(100%,16rem)]">
          <span class="sr-only">Search channels</span>
          <SearchIcon class="w-4 h-4 absolute left-3 top-1/2 -translate-y-1/2 text-gray-400" />
          <input type="search" class={INPUT + ' pl-9'} placeholder="Name, number, guide ID or what's on" value={words} onInput={(e) => setWords((e.target as HTMLInputElement).value)} />
        </label>
        <select class={SELECT + ' w-auto'} aria-label="Source" value={f.source} onChange={(e) => setFilter({ source: (e.target as HTMLSelectElement).value })}>
          <option value="">Every source</option>
          {sources.map((s) => (
            <option key={s.id} value={s.id}>
              {s.name}
            </option>
          ))}
        </select>
        <GroupSelect groups={groups} srcGroups={srcGroups} source={f.source} value={f.group ?? ''} onChange={(group) => setFilter({ group })} />
        <select class={SELECT + ' w-auto'} aria-label="Sort" value={f.sort} onChange={(e) => setFilter({ sort: (e.target as HTMLSelectElement).value as Sort })}>
          <option value="number">Sort: number</option>
          <option value="name">Sort: name</option>
          <option value="source">Sort: source</option>
        </select>
      </div>

      <div class="flex flex-wrap gap-2 mb-4" role="group" aria-label="Show channels">
        {STATES.map((s) => (
          <button key={s.id} type="button" class={chip(f.state === s.id) + ' max-w-full whitespace-normal! h-auto! py-2'} aria-pressed={f.state === s.id} onClick={() => setFilter({ state: s.id })}>
            {s.label}
            {counts && <span class="ml-1.5 font-normal opacity-75">{formatCount(counts[s.count])}</span>}
          </button>
        ))}
      </div>

      {dispatcharr.length > 0 && (
        <div class="panel p-3 mb-4 flex items-start gap-3 text-sm">
          <Badge tone="yellow">Dispatcharr</Badge>
          <p>
            {dispatcharr.every((s) => s.name.trim().toLowerCase() === 'dispatcharr') ? (
              <>Lineups and guide matching from Dispatcharr</>
            ) : (
              <>
                <strong>{dispatcharr.map((s) => s.name).join(', ')}</strong> {dispatcharr.length === 1 ? 'comes' : 'come'} from Dispatcharr. Its lineup and guide matching
              </>
            )}{' '}
            are best changed in Dispatcharr; edits here apply on top, and only in Reeltinee.
          </p>
        </div>
      )}

      <AdminError err={err} />
      <Notice class="mb-3">{note}</Notice>

      {f.state === 'lost' ? (
        <LostEdits onMoved={() => setTick((t) => t + 1)} />
      ) : (
        <>
          {count > 0 && (
            <BulkBar
              count={count}
              total={total}
              allMatching={allMatching}
              review={f.state === 'review'}
              groups={groups.filter((g) => g.kind === 'group')}
              onAll={() => setAllMatching(true)}
              onClear={() => {
                setSelected(new Set());
                setAllMatching(false);
              }}
              onApply={(c) => void bulk(c)}
            />
          )}
          <div class="panel overflow-x-auto">
            <table class="w-full text-sm">
              <thead>
                <tr class="text-left text-xs text-gray-400 border-b border-white/8">
                  <th class="p-3 w-10">
                    <input
                      type="checkbox"
                      class={CHECKBOX}
                      aria-label="Select every channel shown"
                      checked={allOnPage}
                      onChange={(e) => {
                        const on = (e.target as HTMLInputElement).checked;
                        setAllMatching(false);
                        setSelected(on ? new Set(channels.map((c) => c.ref)) : new Set());
                      }}
                    />
                  </th>
                  <th class="p-3">No.</th>
                  <th class="p-3">Channel</th>
                  <th class="p-3">Group</th>
                  <th class="p-3">Source</th>
                  <th class="p-3">Guide</th>
                  <th class="p-3">On now</th>
                  <th class="p-3">Shown</th>
                  <th class="p-3">
                    <span class="sr-only">Edit</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {channels.map((ch) => (
                  <ChannelRow
                    key={ch.ref}
                    ch={ch}
                    selected={allMatching || selected.has(ch.ref)}
                    onSelect={(on) => {
                      setAllMatching(false);
                      setSelected((prev) => {
                        const s = new Set(prev);
                        if (on) s.add(ch.ref);
                        else s.delete(ch.ref);
                        return s;
                      });
                    }}
                    onShown={(on) => void toggleShown(ch, on)}
                  />
                ))}
              </tbody>
            </table>
            {!loading && channels.length === 0 && <p class="p-4 text-gray-400">No channels match.</p>}
            {loading && channels.length === 0 && (
              <p class="p-4 text-gray-400" role="status">
                Loading channels...
              </p>
            )}
            {channels.length > 0 && (
              <div class="flex items-center justify-between gap-3 p-3 border-t border-white/8 text-sm text-gray-400">
                <span>
                  1–{formatCount(channels.length)} of {formatCount(total)}
                </span>
                {next && (
                  <button type="button" class={BTN_SMALL} onClick={() => void more()}>
                    Show more
                  </button>
                )}
              </div>
            )}
          </div>
        </>
      )}
    </div>
  );
}

function ChannelRow({ ch, selected, onSelect, onShown }: { ch: AdminChannel; selected: boolean; onSelect: (on: boolean) => void; onShown: (on: boolean) => void }) {
  const e = ch.effective;
  const s = ch.source_values;
  const renamed = e.name !== s.name;
  const id = 'ch-' + ch.ref.replace(/[^A-Za-z0-9_-]/g, '');
  return (
    <tr class={'border-b border-white/5 align-middle ' + (selected ? 'bg-white/5' : '')}>
      <td class="p-3">
        <input type="checkbox" class={CHECKBOX} aria-label={`Select ${e.name}`} checked={selected} onChange={(ev) => onSelect((ev.target as HTMLInputElement).checked)} />
      </td>
      <td class="p-3 font-semibold tabular-nums">{e.hidden ? '—' : num(e.number)}</td>
      <td class="p-3">
        <div class="flex items-center gap-3 min-w-[14rem]">
          <ChannelTile name={e.name} image={e.image} />
          <div class="min-w-0">
            <div id={id} class="font-semibold">
              {e.name}
              {ch.edit && (
                <Badge tone="yellow" class="ml-2 align-middle">
                  Edited
                </Badge>
              )}
              {ch.review === 'waiting' && (
                <Badge class="ml-2 align-middle" title="New from its source: shown or hidden by the default until you choose">
                  New
                </Badge>
              )}
            </div>
            <div class="text-xs text-gray-400 truncate">{renamed ? 'From source: ' + s.name : ch.source.name}</div>
          </div>
        </div>
      </td>
      <td class="p-3">
        <div>{e.group?.name ?? '—'}</div>
        {s.group && e.group?.ref !== s.group.ref && <div class="text-xs text-gray-400">{s.group.name}</div>}
      </td>
      <td class="p-3 text-gray-300">{ch.source.name}</td>
      <td class="p-3 whitespace-nowrap">
        <GuideBadge ch={ch} />
      </td>
      <td class="p-3 text-gray-300">{ch.now?.title ?? <span class="text-gray-500">Nothing in the guide</span>}</td>
      <td class="p-3">
        <Toggle checked={!e.hidden} onChange={onShown} label={`Show ${e.name}`} />
      </td>
      <td class="p-3 text-right">
        <Link href={channelHref(ch.ref)} class={BTN_SMALL} aria-describedby={id}>
          Edit
        </Link>
      </td>
    </tr>
  );
}

type Pending = 'group' | 'number' | 'offset' | 'placeholder' | null;

function BulkBar({
  count,
  total,
  allMatching,
  review,
  groups,
  onAll,
  onClear,
  onApply,
}: {
  count: number;
  total: number;
  allMatching: boolean;
  review: boolean;
  groups: CustomGroup[];
  onAll: () => void;
  onClear: () => void;
  onApply: (c: BulkChange) => void;
}) {
  const [pending, setPending] = useState<Pending>(null);
  const [value, setValue] = useState('');
  const ask = (p: Pending, v = '') => {
    setPending(p);
    setValue(v);
  };
  function apply() {
    switch (pending) {
      case 'group':
        onApply({ set: { group: value || null } });
        break;
      case 'number': {
        const n = Number(value);
        if (!Number.isFinite(n) || n <= 0) return;
        onApply({ number_from: n });
        break;
      }
      case 'offset':
        onApply({ set: { offset_min: Number(value) || null } });
        break;
      case 'placeholder':
        onApply({ set: { placeholder_min: value === '' ? null : Number(value) } });
        break;
    }
    setPending(null);
  }
  const btn = BTN_SMALL;
  return (
    <div class="sticky top-2 z-20 mb-3 rounded-xl border border-white/10 bg-surface-raised p-3 shadow-lg" role="region" aria-label="Change the selected channels">
      <div class="flex flex-wrap items-center gap-2">
        <strong class="mr-1">{formatCount(count)} selected</strong>
        {!allMatching && total > count && (
          <button type="button" class={LINK + ' text-sm'} onClick={onAll}>
            Select all {formatCount(total)} matching
          </button>
        )}
        <button type="button" class={LINK + ' text-sm'} onClick={onClear}>
          Clear
        </button>
        <span class="flex-1" />
        <button type="button" class={btn} onClick={() => onApply(review ? { review: 'shown' } : { set: { hidden: false } })}>
          Show
        </button>
        <button type="button" class={btn} onClick={() => onApply(review ? { review: 'hidden' } : { set: { hidden: true } })}>
          Hide
        </button>
        <button type="button" class={btn} onClick={() => ask('group', groups[0]?.id ?? '')}>
          Move to group…
        </button>
        <button type="button" class={btn} onClick={() => ask('number', '100')}>
          Number from…
        </button>
        <button type="button" class={btn} onClick={() => ask('offset', '60')}>
          Guide offset…
        </button>
        <button type="button" class={btn} onClick={() => ask('placeholder', '60')}>
          Placeholders…
        </button>
        <button type="button" class="btn btn-sm bg-red-950/70 text-red-100" onClick={() => onApply({ undo: true })}>
          Undo edits
        </button>
      </div>
      {pending && (
        <form
          class="flex flex-wrap items-center gap-2 mt-3 pt-3 border-t border-white/10"
          onSubmit={(e) => {
            e.preventDefault();
            apply();
          }}
        >
          {pending === 'group' && (
            <select class={SELECT + ' w-auto'} aria-label="Group" value={value} onChange={(e) => setValue((e.target as HTMLSelectElement).value)}>
              <option value="">The source's group</option>
              {groups.map((g) => (
                <option key={g.id} value={g.id}>
                  {g.name}
                </option>
              ))}
            </select>
          )}
          {pending === 'number' && (
            <label class="flex items-center gap-2 text-sm">
              Number from
              <input type="number" min="1" step="1" class={INPUT + ' w-28'} value={value} onInput={(e) => setValue((e.target as HTMLInputElement).value)} />
              <span class="text-gray-400">in the list's order</span>
            </label>
          )}
          {pending === 'offset' && (
            <select class={SELECT + ' w-auto'} aria-label="Guide offset" value={value} onChange={(e) => setValue((e.target as HTMLSelectElement).value)}>
              {OFFSETS.map((m) => (
                <option key={m} value={String(m)}>
                  {offsetText(m)}
                </option>
              ))}
            </select>
          )}
          {pending === 'placeholder' && (
            <select class={SELECT + ' w-auto'} aria-label="Placeholders" value={value} onChange={(e) => setValue((e.target as HTMLSelectElement).value)}>
              {PLACEHOLDERS.map((p) => (
                <option key={p.value} value={p.value}>
                  {p.label}
                </option>
              ))}
            </select>
          )}
          <button type="submit" class={BTN_PRIMARY}>
            Apply to {formatCount(count)}
          </button>
          <button type="button" class={BTN_SECONDARY} onClick={() => setPending(null)}>
            Cancel
          </button>
        </form>
      )}
    </div>
  );
}

/** Edits whose channel is gone from its source, each with the channels that may have taken its place. */
export function LostEdits({ onMoved }: { onMoved?: () => void }) {
  const [edits, setEdits] = useState<LostEdit[] | null>(null);
  const [err, setErr] = useState<unknown>(null);
  const mounted = useRef(true);
  useEffect(() => {
    lostEdits().then(
      (e) => mounted.current && setEdits(e),
      (e) => mounted.current && setErr(e),
    );
    return () => {
      mounted.current = false;
    };
  }, []);
  const sorted = useMemo(() => (edits ?? []).slice().sort((a, b) => b.lost_at.localeCompare(a.lost_at)), [edits]);

  async function move(e: LostEdit, to: string) {
    setErr(null);
    try {
      await moveEdit(e.ref, to);
      setEdits((prev) => (prev ?? []).filter((x) => x.ref !== e.ref));
      onMoved?.();
    } catch (x) {
      setErr(x);
    }
  }

  return (
    <div class="panel p-4">
      <h2 class="text-lg font-bold mb-1">Edits that lost their channel</h2>
      <p class="text-sm text-gray-400 mb-3">Each source stopped sending one of these channels. If it came back under another name, move the edit to it; nothing is lost until you do.</p>
      <AdminError err={err} />
      {edits === null && !err && <p class="text-gray-400">Loading...</p>}
      {edits?.length === 0 && <p class="text-gray-400">Every edit has its channel.</p>}
      <ul class="divide-y divide-white/8">
        {sorted.map((e) => (
          <li key={e.ref} class="py-3">
            <div class="font-semibold">{e.seen_name}</div>
            <div class="text-xs text-gray-400 mb-2">
              {e.source.name} · gone since {shortDate(e.lost_at)}
            </div>
            {e.candidates.length === 0 ? (
              <p class="text-sm text-gray-400">No channel like it now.</p>
            ) : (
              <ul class="space-y-1">
                {e.candidates.map((c) => (
                  <li key={c.ref} class="flex items-center gap-3 text-sm">
                    <span class="flex-1">
                      {c.name} <span class="text-gray-400">· {c.source}</span>
                    </span>
                    <button type="button" class={BTN_SMALL} onClick={() => void move(e, c.ref)} aria-label={`Move the edit to ${c.name}`}>
                      Move the edit to it
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </li>
        ))}
      </ul>
    </div>
  );
}
