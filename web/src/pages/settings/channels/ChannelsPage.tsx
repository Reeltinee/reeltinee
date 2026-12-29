import { canAdmin } from '../../../lib/profiles';
// Settings › Channels & guide, for admins: the lineup people see, made from
// what the sources send. Four tabs, the open one in ?tab=: Channels (every
// channel, edited one by one or many at once), Groups & rules, Guide
// sources (extra guides and matching channels to them) and Health. A
// channel's own page is /settings/channels/{ref} (ChannelEdit). The page is
// as wide as a desktop allows: the Settings pages' column is too narrow for
// the channel table.

import type { ComponentChildren } from 'preact';
import { useEffect } from 'preact/hooks';
import type { Source, SourceList } from '../../../api/types';
import { pageTitle } from '../../../brand/theme';
import { LINK, PageTitle } from '../../../components/ui';
import { useGet } from '../../../lib/hooks';
import { Link } from '../../../lib/router';
import { useSession } from '../../../lib/session';
import { ChannelsTab } from './ChannelsTab';
import { GuidesTab } from './GuidesTab';
import { HealthTab } from './HealthTab';
import { RulesTab } from './RulesTab';

export type ChannelsTabId = 'channels' | 'rules' | 'guides' | 'health';

export const CHANNEL_TABS: { id: ChannelsTabId; label: string }[] = [
  { id: 'channels', label: 'Channels' },
  { id: 'rules', label: 'Groups & rules' },
  { id: 'guides', label: 'Guide sources' },
  { id: 'health', label: 'Health' },
];

export function tabOf(q: URLSearchParams): ChannelsTabId {
  const t = q.get('tab');
  return CHANNEL_TABS.find((x) => x.id === t)?.id ?? 'channels';
}

/** The page's address with the tab and anything else in its query. */
export function channelsHref(tab: ChannelsTabId, extra: Record<string, string> = {}): string {
  const q = new URLSearchParams(tab === 'channels' ? {} : { tab });
  for (const [k, v] of Object.entries(extra)) if (v) q.set(k, v);
  const s = q.toString();
  return '/settings/channels' + (s ? '?' + s : '');
}

/** The page's frame: Settings ›, the title, and what goes beside it. */
export function ChannelsFrame({ title, crumbs, aside, children }: { title: string; crumbs?: ComponentChildren; aside?: ComponentChildren; children: ComponentChildren }) {
  const { me } = useSession();
  useEffect(() => {
    document.title = pageTitle(title);
  }, [title]);
  if (!canAdmin(me)) {
    return (
      <div class="max-w-3xl mx-auto">
        <PageTitle class="mb-4">{title}</PageTitle>
        <p class="text-gray-300">Only an admin can change channels and guides.</p>
      </div>
    );
  }
  return (
    <div class="max-w-6xl mx-auto">
      <nav aria-label="Breadcrumb" class="text-sm text-gray-400 mb-2">
        <Link href="/settings/sources" class={LINK}>
          Settings
        </Link>
        {' › '}
        {crumbs}
      </nav>
      <div class="flex flex-wrap items-center justify-between gap-3 mb-5">
        <PageTitle>{title}</PageTitle>
        {aside}
      </div>
      {children}
    </div>
  );
}

export function TabBar({ at }: { at: ChannelsTabId }) {
  const tab = (on: boolean) =>
    'flex items-center h-9 px-4 rounded-full text-sm font-semibold whitespace-nowrap transition-colors ' +
    (on ? 'bg-surface-raised text-white' : 'text-gray-300 hover:text-white');
  return (
    <nav aria-label="Channels & guide" class="inline-flex flex-wrap p-[3px] rounded-[var(--button)] bg-white/8">
      {CHANNEL_TABS.map((t) => (
        <Link key={t.id} href={channelsHref(t.id)} aria-current={at === t.id ? 'page' : undefined} class={tab(at === t.id)}>
          {t.label}
        </Link>
      ))}
    </nav>
  );
}

/** The admins' sources, for the source selects. */
export function useSources(): Source[] {
  const q = useGet<SourceList>('/admin/sources');
  return q.data?.sources ?? [];
}

export function ChannelsPage({ query }: { query: URLSearchParams }) {
  const at = tabOf(query);
  const sources = useSources();
  return (
    <ChannelsFrame title="Channels & guide" aside={<TabBar at={at} />}>
      {at === 'channels' && <ChannelsTab query={query} sources={sources} />}
      {at === 'rules' && <RulesTab sources={sources} />}
      {at === 'guides' && <GuidesTab query={query} sources={sources} />}
      {at === 'health' && <HealthTab />}
    </ChannelsFrame>
  );
}
