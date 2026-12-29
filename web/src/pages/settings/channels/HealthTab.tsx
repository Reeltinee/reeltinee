// The Health tab: how much of the lineup has a guide, what needs a look
// (a guide that fails to load, channels that lost their guide, edits that
// lost their channel, new channels waiting for review), and each guide's
// last read: how long it took, how big it was, and how far ahead it reaches.

import { useEffect, useState } from 'preact/hooks';
import { duplicates, guideHealth, mergeDuplicates, moveEdit, refreshGuideSource, type DuplicateGroup, type GuideHealth, type GuideSource, type HealthIssue } from '../../../api/lineup';
import { Badge, BTN_SMALL, Notice, SECTION, SECTION_TITLE } from '../../../components/ui';
import { navigate } from '../../../lib/router';
import { AdminError } from '../common';
import { channelsHref } from './ChannelsPage';
import { GuideState } from './GuidesTab';
import { ago, bytes, formatCount, plural } from './shared';

const WEEK_MS = 7 * 24 * 3600 * 1000;

function pct(n: number | undefined, of: number | undefined): string {
  if (!of) return '0%';
  return `${Math.round(((n ?? 0) / of) * 100)}%`;
}

function Tile({ label, value, sub, tone = '', subTone = 'text-gray-400' }: { label: string; value: string; sub?: string; tone?: string; subTone?: string }) {
  return (
    <div class="panel p-4 wrap-anywhere">
      <div class="text-xs font-semibold text-gray-400">{label}</div>
      <div class={'text-3xl font-semibold tabular-nums mt-1 ' + tone}>{value}</div>
      {sub && <div class={'text-xs mt-1 ' + subTone}>{sub}</div>}
    </div>
  );
}

export function HealthTab({ now = Date.now() }: { now?: number }) {
  const [h, setH] = useState<GuideHealth | null>(null);
  const [err, setErr] = useState<unknown>(null);
  const [note, setNote] = useState('');
  const [dups, setDups] = useState<DuplicateGroup[]>([]);
  const load = () => {
    void duplicates().then(setDups, () => setDups([]));
    return guideHealth().then(setH, setErr);
  };

  async function merge(g: DuplicateGroup, keep: string) {
    setErr(null);
    try {
      await mergeDuplicates(keep, g.channels.map((c) => c.ref).filter((r) => r !== keep));
      setNote(`Merged ${g.name}: the others are hidden and play if it can't.`);
      void load();
    } catch (e) {
      setErr(e);
    }
  }
  useEffect(() => {
    void load();
  }, []);

  async function refresh(g: GuideSource) {
    setErr(null);
    try {
      await refreshGuideSource(g.id);
      setNote(`Reading ${g.name} now.`);
      setH((cur) => cur && { ...cur, guides: cur.guides.map((x) => (x.id === g.id ? { ...x, state: 'loading' } : x)) });
    } catch (e) {
      setErr(e);
    }
  }

  async function act(i: HealthIssue) {
    setErr(null);
    switch (i.kind) {
      case 'guide_failing':
        navigate(channelsHref('guides', { guide: i.guide_id ?? '' }));
        break;
      case 'lost_guide':
        navigate(channelsHref('guides', { match: 'no_guide' }) + '#match');
        break;
      case 'lost_edit':
        if (i.ref && i.to) {
          try {
            await moveEdit(i.ref, i.to);
            setNote('Moved the edit.');
            void load();
          } catch (e) {
            setErr(e);
          }
        } else navigate(channelsHref('channels', { state: 'lost' }));
        break;
      case 'review':
        navigate(channelsHref('channels', { state: 'review' }));
        break;
    }
  }

  if (!h) {
    return (
      <div>
        <AdminError err={err} />
        {!err && <p class="text-gray-400">Loading...</p>}
      </div>
    );
  }
  const c = h.counts;
  return (
    <div>
      <AdminError err={err} />
      <Notice class="mb-3">{note}</Notice>
      <div class="grid gap-3 grid-cols-[repeat(auto-fit,minmax(min(100%,10rem),1fr))] mb-6">
        <Tile label="Channels shown" value={formatCount(c.shown)} sub={`of ${formatCount(c.total)} from ${plural(c.sources, 'source')}`} />
        <Tile label="With a guide" value={pct(c.with_guide, c.shown)} sub={`${formatCount(c.with_guide)} of those shown`} tone="text-green-300" />
        <Tile label="Placeholders" value={formatCount(c.placeholder)} sub="the channel's name in blocks" />
        <Tile label="No guide" value={formatCount(c.no_guide)} sub="nothing in the guide" tone={c.no_guide ? 'text-red-300' : ''} />
        <Tile label="Edits kept" value={formatCount(c.edits)} sub={c.lost ? `${c.lost} lost ${c.lost === 1 ? 'its' : 'their'} channel` : 'every one has its channel'} subTone={c.lost ? 'text-yellow-300' : undefined} />
      </div>

      <section class={SECTION}>
        <h2 class={SECTION_TITLE}>Needs a look</h2>
        {h.issues.length === 0 && <p class="text-gray-400">Nothing. Every guide loads and every channel has what it needs.</p>}
        <ul class="divide-y divide-white/8">
          {h.issues.map((i, n) => (
            <li key={n} class="flex flex-wrap items-center gap-3 py-3">
              <span class="w-20 flex justify-center shrink-0">
                <Badge tone={i.kind === 'guide_failing' ? 'red' : i.kind === 'review' ? 'gray' : 'yellow'}>{i.kind === 'guide_failing' ? 'Problem' : i.kind === 'review' ? 'New' : 'Check'}</Badge>
              </span>
              <div class="flex-1 min-w-[min(100%,14rem)]">
                <div class="font-medium">{i.title}</div>
                <div class="text-sm text-gray-400">{i.detail}</div>
              </div>
              <button type="button" class={BTN_SMALL} onClick={() => void act(i)}>
                {i.kind === 'guide_failing' ? 'Open the guide' : i.kind === 'lost_guide' ? 'Match them' : i.kind === 'lost_edit' ? 'Move the edit to it' : 'Review'}
              </button>
            </li>
          ))}
        </ul>
      </section>

      <section class={SECTION}>
        <h2 class={SECTION_TITLE}>Duplicates</h2>
        {dups.length === 0 && <p class="text-gray-400">No two channels have the same name.</p>}
        {dups.length > 0 && <p class="text-sm text-gray-400 mb-2">Keep one of each: the others are hidden and become its backups, played in turn when it can't be.</p>}
        <ul class="divide-y divide-white/8">
          {dups.slice(0, 50).map((g) => (
            <li key={g.name} class="py-3">
              <div class="font-medium mb-1">{g.name}</div>
              <ul class="flex flex-col gap-1">
                {g.channels.map((c) => (
                  <li key={c.ref} class="flex flex-wrap items-center gap-3 text-sm">
                    <span class="tabular-nums w-12 text-gray-300">{c.number || ''}</span>
                    <span class="flex-1 min-w-[min(100%,10rem)]">
                      {c.name} <span class="text-gray-400">· {c.source}</span>
                      {c.hidden && <Badge tone="gray" class="ml-2">Hidden</Badge>}
                      {c.backups.length > 0 && <span class="text-gray-400"> · {plural(c.backups.length, 'backup')}</span>}
                    </span>
                    <button type="button" class={BTN_SMALL} onClick={() => void merge(g, c.ref)} aria-label={`Keep ${c.name} from ${c.source}`}>
                      Keep this one
                    </button>
                  </li>
                ))}
              </ul>
            </li>
          ))}
        </ul>
      </section>

      <section class={SECTION}>
        <h2 class={SECTION_TITLE}>Guides</h2>
        <div class="overflow-x-auto">
          <table class="w-full text-sm">
            <thead>
              <tr class="text-left text-xs text-gray-400 border-b border-white/8">
                <th class="py-2 pr-3">Guide</th>
                <th class="py-2 pr-3">State</th>
                <th class="py-2 pr-3">Last read</th>
                <th class="py-2 pr-3">Took</th>
                <th class="py-2 pr-3">Size</th>
                <th class="py-2 pr-3">Programs</th>
                <th class="py-2 pr-3">Channels used</th>
                <th class="py-2 pr-3">Reaches ahead</th>
                <th class="py-2" />
              </tr>
            </thead>
            <tbody>
              {h.guides.map((g) => {
                const ahead = g.reaches ? Math.max(0, new Date(g.reaches).getTime() - now) : 0;
                const days = ahead / (24 * 3600 * 1000);
                return (
                  <tr key={g.id} class="border-b border-white/5">
                    <td class="py-2 pr-3 font-medium">{g.name}</td>
                    <td class="py-2 pr-3">
                      <GuideState g={g} noTime />
                    </td>
                    <td class="py-2 pr-3 text-gray-300">{ago(g.last_read, now)}</td>
                    <td class="py-2 pr-3 tabular-nums">{g.took_ms ? `${(g.took_ms / 1000).toFixed(1)} s` : '—'}</td>
                    <td class="py-2 pr-3 tabular-nums">{g.bytes ? bytes(g.bytes) : '—'}</td>
                    <td class="py-2 pr-3 tabular-nums">{formatCount(g.programs)}</td>
                    <td class="py-2 pr-3 tabular-nums">
                      {formatCount(g.channels_used)} of {formatCount(g.channels)}
                    </td>
                    <td class="py-2 pr-3">
                      <div class="flex items-center gap-2">
                        <div class="h-1.5 w-24 rounded-full bg-white/10 overflow-hidden" role="meter" aria-valuemin={0} aria-valuemax={7} aria-valuenow={Math.round(days * 10) / 10} aria-label={`${g.name} reaches ahead`}>
                          <div class={'h-full rounded-full ' + (days < 1 ? 'bg-red-400' : days < 3 ? 'bg-yellow-400' : 'bg-green-400')} style={{ width: `${Math.min(100, (ahead / WEEK_MS) * 100)}%` }} />
                        </div>
                        <span class="text-xs text-gray-400 tabular-nums">{g.reaches ? `${days.toFixed(1)} d` : '—'}</span>
                      </div>
                    </td>
                    <td class="py-2 text-right">
                      <button type="button" class={BTN_SMALL} disabled={!g.enabled} title={g.enabled ? undefined : 'Turn this guide on to refresh it'} onClick={() => void refresh(g)} aria-label={`Refresh ${g.name} now`}>
                        Refresh now
                      </button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
        <p class="text-xs text-gray-400 mt-2">Reaches ahead: how far into the future each guide's programs run, of the 7 days kept.</p>
      </section>
    </div>
  );
}
