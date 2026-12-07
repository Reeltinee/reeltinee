// Pieces the Channels & guide tabs share: a channel's tile and guide badge,
// up/down buttons, the offset and placeholder choices, and a few words.

import type { ComponentChildren } from 'preact';
import type { AdminChannel, ChannelRule, CustomGroup, GuideMethod, SourceGroup } from '../../../api/lineup';
import { ChevronIcon, SearchIcon } from '../../../components/Icons';
import { Badge, BTN_SMALL, INPUT, SELECT, tint } from '../../../components/ui';

/** A source's channel number, or a dash for none. */
export function num(n: number | undefined | null): string {
  if (!n) return '—';
  return Number.isInteger(n) ? String(n) : n.toFixed(1);
}

/** "+1 h", "−30 min": a time offset in minutes. */
export function offsetText(min: number): string {
  if (!min) return 'None';
  const sign = min > 0 ? '+' : '−';
  const a = Math.abs(min);
  if (a % 60 === 0) return `${sign}${a / 60} h`;
  if (a > 60) return `${sign}${Math.floor(a / 60)} h ${a % 60} min`;
  return `${sign}${a} min`;
}

/** None, ±30 min, ±1 h … ±12 h. */
export const OFFSETS: number[] = (() => {
  const steps = [30, 60, 90, 120, 180, 240, 300, 360, 420, 480, 540, 600, 660, 720];
  return [...steps.map((m) => -m).reverse(), 0, ...steps];
})();

/** A channel's placeholder blocks: the server's default (null), none, or minutes. */
export const PLACEHOLDERS: { value: string; label: string }[] = [
  { value: '', label: "The server's default" },
  { value: '0', label: 'No placeholders' },
  { value: '30', label: '30-minute blocks' },
  { value: '60', label: '1-hour blocks' },
  { value: '120', label: '2-hour blocks' },
  { value: '180', label: '3-hour blocks' },
];

const METHOD: Record<GuideMethod, { label: string; tone: 'green' | 'gray' | 'yellow' | 'red' }> = {
  own: { label: 'Own guide', tone: 'green' },
  guide_id: { label: 'Guide ID', tone: 'green' },
  name: { label: 'Exact name', tone: 'green' },
  number: { label: 'Number', tone: 'green' },
  fuzzy: { label: 'Similar name', tone: 'yellow' },
  manual: { label: 'Chosen by hand', tone: 'gray' },
  none: { label: 'No guide', tone: 'red' },
};

/** How a channel got its guide, as a badge: "Guide ID · +1 h", "Placeholder", "No guide". */
export function GuideBadge({ ch }: { ch: AdminChannel }) {
  const m = ch.guide.method;
  if (m === 'none' && ch.placeholder_min > 0) return <Badge tone="yellow">Placeholder</Badge>;
  const { label, tone } = METHOD[m] ?? METHOD.none;
  const off = ch.guide.offset_min ? ' · ' + offsetText(ch.guide.offset_min) : '';
  return (
    <Badge tone={tone} title={ch.guide.guide_name ? `${ch.guide.guide_name}${ch.guide.channel_id ? ': ' + ch.guide.channel_id : ''}` : undefined}>
      {label + off}
    </Badge>
  );
}

/** Up to three letters of a name, for a channel without a logo. */
export function initials(name: string): string {
  const words = name
    .replace(/[^\p{L}\p{N} ]/gu, ' ')
    .split(/\s+/)
    .filter(Boolean);
  if (words.length === 0) return '?';
  if (words.length === 1) return words[0]!.slice(0, 3).toUpperCase();
  return words
    .slice(0, 3)
    .map((w) => w[0])
    .join('')
    .toUpperCase();
}

/** A channel's logo, or its initials on a tile tinted by its name. */
export function ChannelTile({ name, image, size = 'w-12 h-8' }: { name: string; image?: string; size?: string }) {
  if (image) {
    return (
      <span class={size + ' flex-shrink-0 rounded-md bg-white/8 flex items-center justify-center overflow-hidden'}>
        <img src={image} alt="" class="max-w-full max-h-full object-contain" loading="lazy" />
      </span>
    );
  }
  return (
    <span
      aria-hidden="true"
      class={size + ' flex-shrink-0 rounded-md flex items-center justify-center text-[11px] font-bold text-gray-100'}
      style={{ background: tint(name, 30) }}
    >
      {initials(name)}
    </span>
  );
}

/** Move up / Move down, as Sources has them. */
export function MoveButtons({ name, first, last, onMove }: { name: string; first: boolean; last: boolean; onMove: (by: number) => void }) {
  return (
    <span class="inline-flex gap-1">
      <button type="button" class={BTN_SMALL + ' w-9 !px-0'} disabled={first} onClick={() => onMove(-1)} aria-label={`Move ${name} up`} title="Move up">
        <ChevronIcon class="w-4 h-4" up />
      </button>
      <button type="button" class={BTN_SMALL + ' w-9 !px-0'} disabled={last} onClick={() => onMove(1)} aria-label={`Move ${name} down`} title="Move down">
        <ChevronIcon class="w-4 h-4" />
      </button>
    </span>
  );
}

/** ids with the one at i swapped with its neighbor by; null if that runs off an end. */
export function swapped<T>(list: T[], i: number, by: number): T[] | null {
  const j = i + by;
  if (j < 0 || j >= list.length) return null;
  const out = list.slice();
  [out[i], out[j]] = [out[j]!, out[i]!];
  return out;
}

/** "Rule 3" for "rule:<id>", by the rule's place in the list. */
export function setByText(v: string, rules: ChannelRule[], ch?: AdminChannel): string {
  if (v.startsWith('rule:')) {
    const i = rules.findIndex((r) => r.id === v.slice(5));
    return i >= 0 ? `Rule ${i + 1}` : 'A rule';
  }
  if (v.startsWith('group:')) return "The group's numbering";
  switch (v) {
    case 'source':
      return 'The source';
    case 'default':
      return "The source's default";
    case 'review':
      return 'Your review';
    case 'strip':
      return 'Channel names';
    case 'guide':
      return 'The guide';
    case 'edit': {
      const e = ch?.edit;
      if (!e) return 'Edited here';
      return `Edited here${e.updated_by ? ' by ' + e.updated_by : ''}, ${shortDate(e.updated_at)}`;
    }
    default:
      return v;
  }
}

export function shortDate(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' });
}

/** "6 min ago", "3 h ago", "2 days ago". */
export function ago(iso: string | undefined, now = Date.now()): string {
  if (!iso) return 'never';
  const s = Math.max(0, (now - new Date(iso).getTime()) / 1000);
  if (s < 60) return 'just now';
  if (s < 3600) return `${Math.round(s / 60)} min ago`;
  if (s < 86400) return `${Math.round(s / 3600)} h ago`;
  const d = Math.round(s / 86400);
  return `${d} day${d === 1 ? '' : 's'} ago`;
}

export function clock(iso: string): string {
  const d = new Date(iso);
  return d.toLocaleTimeString('en-US', { hour: 'numeric', minute: '2-digit' });
}

export function bytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(0)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

/**
 * A count for display, "1,234". A missing count is 0: an older server leaves
 * a zero count out, and undefined must not break the page.
 */
export function formatCount(n: number | undefined | null): string {
  return (n ?? 0).toLocaleString('en-US');
}

export function plural(n: number | undefined | null, one: string, many = one + 's'): string {
  return `${formatCount(n)} ${n === 1 ? one : many}`;
}

/** A side panel's card. */
export function Card({ title, children, class: cls = '' }: { title?: ComponentChildren; children: ComponentChildren; class?: string }) {
  return (
    <section class={'panel p-4 ' + cls}>
      {title && <h3 class="text-sm font-semibold uppercase tracking-wide text-gray-400 mb-3">{title}</h3>}
      {children}
    </section>
  );
}

/** A rule as a sentence: "Channels whose group is Sports: move to Sports". */
export function ruleSentence(r: Pick<ChannelRule, 'match' | 'action'>, names: { sources: Map<string, string>; groups: Map<string, string> }): string {
  const field = { source: 'source', group: 'group', name: 'name' } as const;
  const op = { is: 'is', is_not: 'is not', matches: 'matches', not_matches: "doesn't match" } as const;
  const conds = r.match.all.map((c) => {
    const vals = c.values.map((v) => (c.field === 'source' ? (names.sources.get(v) ?? v) : v));
    const shown = c.op === 'matches' || c.op === 'not_matches' ? vals.map((v) => `/${v}/`) : vals.map((v) => `“${v}”`);
    return `${field[c.field]} ${op[c.op]} ${shown.join(' or ')}`;
  });
  const when = conds.length ? 'Channels whose ' + conds.join(' and ') : 'Every channel';
  const a = r.action;
  let then = '';
  switch (a.do) {
    case 'show':
      then = 'show them';
      break;
    case 'hide':
      then = 'hide them';
      break;
    case 'group':
      then = `move them to ${names.groups.get(a.group ?? '') ?? 'a group'}`;
      break;
    case 'rename':
      then = `rename “${a.find ?? ''}” to “${a.replace ?? ''}”`;
      break;
    case 'offset':
      then = `shift their guide ${offsetText(a.minutes ?? 0)}`;
      break;
    case 'placeholder':
      then = a.minutes ? `fill gaps with ${a.minutes}-minute placeholders` : 'use no placeholders';
      break;
  }
  return `${when}: ${then}.`;
}

const PILL = 'font-mono text-[12px] rounded bg-white/10 px-1.5 py-0.5';

/** ruleSentence as the rules list shows it: patterns and replacements in code pills, the action in bold. */
export function RuleSentence({ rule: r, names }: { rule: Pick<ChannelRule, 'match' | 'action'>; names: { sources: Map<string, string>; groups: Map<string, string> } }) {
  const field = { source: 'source', group: 'group', name: 'name' } as const;
  const op = { is: 'is', is_not: 'is not', matches: 'matches', not_matches: "doesn't match" } as const;
  const conds = r.match.all.map((c, i) => {
    const vals = c.values.map((v) => (c.field === 'source' ? (names.sources.get(v) ?? v) : v));
    const pattern = c.op === 'matches' || c.op === 'not_matches';
    return (
      <span key={i}>
        {i > 0 && ' and '}
        {field[c.field]} {op[c.op]}{' '}
        {vals.map((v, j) => (
          <span key={j}>
            {j > 0 && ' or '}
            {pattern ? <code class={PILL}>{v}</code> : `“${v}”`}
          </span>
        ))}
      </span>
    );
  });
  const a = r.action;
  let then: ComponentChildren = null;
  switch (a.do) {
    case 'show':
      then = 'show them';
      break;
    case 'hide':
      then = 'hide them';
      break;
    case 'group':
      then = `move them to ${names.groups.get(a.group ?? '') ?? 'a group'}`;
      break;
    case 'rename':
      then = (
        <>
          rename <code class={PILL}>{a.find ?? ''}</code> to <code class={PILL}>{a.replace || '(nothing)'}</code>
        </>
      );
      break;
    case 'offset':
      then = `shift their guide ${offsetText(a.minutes ?? 0)}`;
      break;
    case 'placeholder':
      then = a.minutes ? `fill gaps with ${a.minutes}-minute placeholders` : 'use no placeholders';
      break;
  }
  return (
    <>
      {conds.length ? <>Channels whose {conds}</> : 'Every channel'} → <strong class="font-semibold">{then}</strong>
    </>
  );
}

/** A search input with the magnifying glass every search field here shows. */
export function SearchField({ value, onInput, placeholder, label, class: cls = '' }: { value: string; onInput: (v: string) => void; placeholder: string; label: string; class?: string }) {
  return (
    <label class={'relative block ' + cls}>
      <SearchIcon class="w-4 h-4 absolute left-3 top-1/2 -translate-y-1/2 text-gray-400 pointer-events-none" />
      <input type="search" class={INPUT + ' pl-9'} placeholder={placeholder} aria-label={label} value={value} onInput={(e) => onInput((e.target as HTMLInputElement).value)} />
    </label>
  );
}

/** The group filter: your groups, then the source groups of the chosen source (or every source). */
export function GroupSelect({
  groups,
  srcGroups,
  source,
  value,
  onChange,
}: {
  groups: CustomGroup[];
  srcGroups: SourceGroup[];
  source?: string;
  value: string;
  onChange: (group: string) => void;
}) {
  const own = groups.filter((g) => g.kind === 'group');
  return (
    <select class={SELECT + ' w-auto'} aria-label="Group" value={value} onChange={(e) => onChange((e.target as HTMLSelectElement).value)}>
      <option value="">Every group</option>
      {own.length > 0 && (
        <optgroup label="Your groups">
          {own.map((g) => (
            <option key={g.id} value={g.id}>
              {g.name}
            </option>
          ))}
        </optgroup>
      )}
      {srcGroups.length > 0 && (
        <optgroup label="Source groups">
          {srcGroups
            .filter((g) => !source || g.source === source)
            .map((g) => (
              <option key={g.ref} value={g.ref}>
                {g.name}
              </option>
            ))}
        </optgroup>
      )}
    </select>
  );
}
