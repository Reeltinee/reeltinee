import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'preact/hooks';
import type { Client } from '../api/client';
import {
  blockAt, channelKey, channelLabel, channelOrder, floorHalfHour, halfHourMarks,
  HOUR, isAiring, layoutRow, nowLeft, setLineup, stepChannel, timeOfDay, timeRange, watchLineup,
} from '../lib/guide';
import { useClock } from '../lib/hooks';
import { backKey, selectKey } from '../lib/liveTV';
import { useChannelStars } from '../lib/channelStars';
import { usePrefs } from '../lib/prefs';
import { categoryLabel } from '../pages/Library';
import { useGuideCategories, useGuidePages, useGuideRows } from '../pages/Guide';
import { CardTitle } from './CardTitle';

export const BROWSE_MS = 15_000;
const PAGE = 500;
const initial = { id: 'current', label: 'Current list', category: '' };

export function MiniGuide({ item, direction, client, close, watch }: {
  item: string; direction: -1 | 1; client: Client; close: () => void; watch: (ref: string) => void;
}) {
  const [now] = useClock(BROWSE_MS);
  const from = floorHalfHour(now);
  const to = from + 2.5 * HOUR;
  const scale = 100 / (to - from);
  const [group, setGroup] = useState(initial);
  const [groupFocus, setGroupFocus] = useState<number | null>(null);
  const original = group.id === initial.id;
  const saved = group.id === 'saved';
  const recent = group.id === 'recent';
  const { favorites_first } = usePrefs();
  const { sortedCats, multi } = useGuideCategories(client, groupFocus !== null || !original);
  const groups = [
    initial,
    { id: 'recent', label: 'Recently watched', category: '' },
    { id: 'saved', label: 'Saved', category: '' },
    { id: 'all', label: 'All channels', category: '' },
    ...sortedCats.map(c => ({ id: 'category/' + c.id, label: categoryLabel(c, multi), category: c.id })),
  ];
  const pages = useGuidePages(from, to, group.category, client, PAGE);
  const stars = useChannelStars(client, group.id, !original && !recent && (saved || favorites_first));
  const favorites = saved || favorites_first ? stars.arranged : null;
  const { channels, findingRecent, home } = useGuideRows(pages, client, favorites, saved, recent);
  const guide = useMemo(() => new Map(channels.map(row => [row.channel.ref, row])), [channels]);
  const [, refresh] = useState(0);
  useLayoutEffect(() => watchLineup(() => refresh(n => n + 1)), []);
  const order = channelOrder();
  const refs = original ? (order.includes(item) ? order : [item]) : [...guide.keys()];
  const [cursor, setCursor] = useState<string>();
  const adjacent = (ref: string, by: -1 | 1) => {
    const next = refs[refs.indexOf(ref) + by];
    // Don't cross a boundary between saved and other channels mid-page.
    return original && next ? stepChannel(ref, by, refs) : next;
  };
  const selected = cursor && refs.includes(cursor) ? cursor : original ? adjacent(item, direction) ?? item : refs[0];
  const index = selected ? refs.indexOf(selected) : 0;
  const top = Math.max(0, Math.min(index - 1, refs.length - 3));
  const visible = refs.slice(top, top + 3);
  const missing = original ? visible.some(ref => !guide.has(ref))
    : recent ? findingRecent : index + 4 >= refs.length && (!saved || stars.ready);
  useEffect(() => {
    if (missing && pages.next && !pages.error) pages.loadMore();
  }, [missing, pages.next, pages.error, pages.loadMore]);

  const [at, setAt] = useState(now);
  const rows = visible.map(ref => {
    const row = guide.get(ref);
    const name = row ? [row.channel.number, row.channel.title].filter(Boolean).join(' ') : channelLabel(ref);
    const programmes = row?.programmes ?? [];
    const blocks = layoutRow(programmes, from, to, scale).filter(b => b.stop > now);
    const col = blockAt(blocks, Math.max(at, now));
    const block = blocks[col];
    const title = block ? programmes[block.index]!.title : !row && pages.loading ? 'Loading the guide' : 'No program info';
    return { ref, name, programmes, blocks, col, block, title };
  });
  const current = rows.find(row => row.ref === selected);
  const range = current?.block && timeRange(current.block.start, current.block.stop);
  const empty = pages.error || (saved && stars.loadError) || (recent && home.error) ||
    (pages.loading || (saved && !stars.ready) || (recent && !home.data) ? 'Loading channels' : 'No channels in this group');
  const summary = current ? [current.title, current.name, range].filter(Boolean).join(' · ') : empty;
  const choose = (choice: typeof initial) => {
    setGroup(choice);
    setCursor(undefined);
    setAt(now);
  };
  // Moving between groups never changes the order used by the player until Select.
  const tune = (ref: string) => {
    if (!original && ref !== item) {
      setLineup(channels.map(row => row.channel), pages.next && !recent ? {
        kind: 'guide', cursor: pages.next, category: group.category, from, to,
        limit: PAGE, savedOnly: saved, favorites,
      } : false);
    }
    watch(ref);
  };
  const nowX = nowLeft(now, from, to, scale);
  const summaryButton = useRef<HTMLButtonElement>(null);
  const strip = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const button = groupFocus === null ? summaryButton.current : strip.current?.querySelectorAll('button')[groupFocus];
    button?.focus({ preventScroll: true });
    if (groupFocus !== null) button?.scrollIntoView?.({ inline: 'nearest', block: 'nearest' });
  }, [groupFocus]);
  // A clock tick or a page arriving must never extend the timeout.
  const timeout = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useLayoutEffect(() => {
    timeout.current = setTimeout(close, BROWSE_MS);
    return () => clearTimeout(timeout.current);
  }, [close]);
  useLayoutEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.ctrlKey || e.altKey || e.metaKey) return;
      clearTimeout(timeout.current);
      timeout.current = setTimeout(close, BROWSE_MS);
      if (channelKey(e)) {
        close();
        return; // The player handles the channel key itself.
      }
      if (backKey(e) || e.key === 'Tab') close();
      else if (selectKey(e)) {
        if (!e.repeat) {
          if (groupFocus !== null) choose(groups[groupFocus] ?? initial);
          else if (selected) tune(selected);
        }
      } else if (groupFocus !== null) {
        if (e.key === 'ArrowDown' && selected) setGroupFocus(null);
        else if (e.key === 'ArrowLeft') setGroupFocus(Math.max(0, groupFocus - 1));
        else if (e.key === 'ArrowRight') setGroupFocus(Math.min(groups.length - 1, groupFocus + 1));
        else if (!e.key.startsWith('Arrow')) return;
      } else if (e.key === 'ArrowUp' && !index) {
        setGroupFocus(Math.max(0, groups.findIndex(g => g.id === group.id)));
      } else if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
        const next = selected && adjacent(selected, e.key === 'ArrowUp' ? -1 : 1);
        if (next) setCursor(next);
      } else if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
        const next = current?.blocks[current.col + (e.key === 'ArrowLeft' ? -1 : 1)];
        if (next) setAt(Math.max(next.start, now));
      } else return;
      e.preventDefault();
      e.stopPropagation();
    };
    window.addEventListener('keydown', key, true);
    return () => window.removeEventListener('keydown', key, true);
  });

  return <section role="dialog" aria-label="Mini guide" class="mini-guide">
    {groupFocus !== null
      ? <div class="mini-groups" role="group" aria-label="Filter channels" ref={strip}>
        {groups.map((g, i) => <button key={g.id} type="button" class="card" aria-pressed={g.id === group.id}
          tabIndex={i === groupFocus ? 0 : -1} onClick={() => { setGroupFocus(i); choose(g); }}>
          <CardTitle>{g.label}</CardTitle>
        </button>)}
      </div>
      : <button type="button" ref={summaryButton} class="card mini-summary" aria-live="polite"
        aria-label={selected ? 'Watch ' + summary : summary} onClick={() => selected && tune(selected)}>
        <CardTitle>{summary}</CardTitle>
      </button>}
    {!current && groupFocus !== null && <p role="status">{empty}</p>}
    <div class="mini-marks" aria-hidden="true">
      {halfHourMarks(from, to, scale).map(m => <span key={m.t} style={{ left: m.left + '%' }}>{timeOfDay(m.t)}</span>)}
    </div>
    {rows.map(row => <button type="button" key={row.ref} class="mini-row" tabIndex={-1}
      aria-current={row.ref === selected ? 'true' : undefined}
      aria-label={['Watch', row.name, row.title].filter(Boolean).join(' ')} onClick={() => tune(row.ref)}>
      <span class={'mini-station ' + (row.ref === item ? 'bg-cell-now' : 'bg-card')}>
        <CardTitle>{row.name || 'Channel'}</CardTitle>
      </span>
      <span class="mini-times">
        {!row.blocks.length && <span class="mini-cell bg-cell"><CardTitle>{row.title}</CardTitle></span>}
        {row.blocks.map((b, i) => <span key={b.index}
          class={'mini-cell ' + (isAiring(b, now) ? 'bg-cell-now' : 'bg-cell')}
          data-selected={row.ref === selected && row.col === i ? '' : undefined}
          style={{ left: b.left + '%', width: b.width + '%' }}>
          <CardTitle>{row.programmes[b.index]!.title}</CardTitle>
          <CardTitle class="mini-time">{timeRange(b.start, b.stop)}</CardTitle>
        </span>)}
        {nowX !== null && <span class="mini-now bg-accent" aria-hidden="true" style={{ left: nowX + '%' }} />}
      </span>
    </button>)}
  </section>;
}
