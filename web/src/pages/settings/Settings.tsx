// Settings, after templates/settings.html. Everyone has their own
// preferences (Playback, Live TV and Home rows), this device's Appearance and
// their account, and About (Send Log); admins also the server, sources, groups and users. Each is its own page, linked by a
// row of tabs (pills, which scroll sideways on a phone rather than clip).

import { Fragment } from 'preact';
import { pageTitle } from '../../brand/theme';
import { useEffect, useRef, useState } from 'preact/hooks';
import type { AdminUser, Group, Source, SourceList, UserList } from '../../api/types';
import { chip, PageTitle } from '../../components/ui';
import { useGet } from '../../lib/hooks';
import { Link } from '../../lib/router';
import { useSession } from '../../lib/session';
import { AboutSection } from './About';
import { AccountSection } from './Account';
import { AgentsSection } from './Agents';
import { AppearanceSection } from './Appearance';
import { mergeUsers } from './common';
import { DownloadsSection } from './Downloads';
import { DvrSection } from './Dvr';
import { Households } from './Households';
import { GroupsSection } from './Groups';
import { HomeRowsPanel, LiveSection } from './Live';
import { PlaybackSection } from './Playback';
import { ProfilesSection } from './Profiles';
import { canAdmin, canManageProfiles, profilesOn } from '../../lib/profiles';
import { ServerSection } from './Server';
import { SourcesSection } from './Sources';
import { UsersSection } from './Users';

export type Tab = 'households' | 'profiles' | 'playback' | 'live' | 'home' | 'appearance' | 'account' | 'server' | 'dvr' | 'downloads' | 'sources' | 'groups' | 'users' | 'agents' | 'about';
type AdminTab = 'sources' | 'groups' | 'users';

export const TABS: { tab: Tab; href: string; label: string; admin: boolean; profiles?: boolean }[] = [
  { tab: 'appearance', href: '/settings/appearance', label: 'Appearance', admin: false },
  { tab: 'playback', href: '/settings', label: 'Playback', admin: false },
  { tab: 'live', href: '/settings/live', label: 'Live TV', admin: false },
  { tab: 'home', href: '/settings/home', label: 'Home rows', admin: false },
  { tab: 'account', href: '/settings/account', label: 'Account', admin: false },
  // Only with the server's profiles capability, for a grown-up.
  { tab: 'profiles', href: '/settings/profiles', label: 'Profiles', admin: false, profiles: true },
  { tab: 'about', href: '/settings/about', label: 'About', admin: false },
  { tab: 'server', href: '/settings/server', label: 'Server', admin: true },
  { tab: 'dvr', href: '/settings/dvr', label: 'DVR', admin: true },
  { tab: 'downloads', href: '/settings/downloads', label: 'Downloads', admin: true },
  { tab: 'sources', href: '/settings/sources', label: 'Sources', admin: true },
  { tab: 'groups', href: '/settings/groups', label: 'Groups', admin: true },
  { tab: 'users', href: '/settings/users', label: 'Users', admin: true },
  { tab: 'households', href: '/settings/households', label: 'Households', admin: true },
  { tab: 'agents', href: '/settings/agents', label: 'Agents', admin: true },
];

/** The tab a /settings path shows, or null for none; /settings itself keeps opening Playback. */
export function settingsTab(path: string): Tab | null {
  if (path === '/settings' || path === '/settings/playback') return 'playback';
  return TABS.find((t) => t.href === path)?.tab ?? null;
}

export function Settings({ tab }: { tab: Tab }) {
  const { me, server } = useSession();
  const admin = canAdmin(me);
  const profiles = profilesOn(server) && canManageProfiles(me);
  const has = (t: (typeof TABS)[number]) => (admin || !t.admin) && (profiles || !t.profiles);
  // An admin's page asked for by someone who isn't one, or Profiles without them: their own playback preferences.
  const asked = TABS.find((t) => t.tab === tab);
  const shown = !asked || has(asked) ? tab : 'playback';

  useEffect(() => {
    document.title = pageTitle('Settings');
  }, []);

  // On a phone the row scrolls: keep the open tab in sight.
  const nav = useRef<HTMLElement>(null);
  useEffect(() => {
    const row = nav.current;
    const at = row?.querySelector<HTMLElement>('[aria-current="page"]');
    if (!row || !at) return;
    const over = at.offsetLeft + at.offsetWidth - row.clientWidth;
    if (over > 0 || at.offsetLeft < row.scrollLeft) row.scrollLeft = Math.max(0, over + 16);
  }, [shown]);

  return (
    <div class="max-w-3xl mx-auto">
      <PageTitle class="mb-4">Settings</PageTitle>
      {/* A phone scrolls the row; a wider screen wraps it, so every tab shows. */}
      <nav ref={nav} class="shelf flex gap-2 overflow-x-auto py-1 mb-5 -mx-4 px-4 sm:mx-0 sm:px-0.5 sm:flex-wrap sm:overflow-visible" aria-label="Settings">
        {TABS.filter(has).map((t) => (
          <Fragment key={t.tab}>
            <Link href={t.href} aria-current={shown === t.tab ? 'page' : undefined} class={chip(shown === t.tab)}>
              {t.label}
            </Link>
            {/* Channels & guide is its own, wider page, beside Sources. */}
            {t.tab === 'sources' && (
              <Link href="/settings/channels" class={chip(false)}>
                Channels & guide
              </Link>
            )}
          </Fragment>
        ))}
      </nav>
      {shown === 'playback' && <PlaybackSection />}
      {shown === 'live' && <LiveSection />}
      {shown === 'home' && <HomeRowsPanel />}
      {shown === 'appearance' && <AppearanceSection />}
      {shown === 'account' && <AccountSection />}
      {shown === 'profiles' && <ProfilesSection />}
      {shown === 'server' && <ServerSection />}
      {shown === 'dvr' && <DvrSection />}
      {shown === 'downloads' && <DownloadsSection />}
      {shown === 'households' && <Households />}
      {shown === 'agents' && <AgentsSection />}
      {shown === 'about' && <AboutSection />}
      {(shown === 'sources' || shown === 'groups' || shown === 'users') && <AdminPages tab={shown} />}
    </div>
  );
}

function AdminPages({ tab }: { tab: AdminTab }) {
  const { me } = useSession();
  const groupsQ = useGet<{ groups: Group[] }>(tab === 'users' ? null : '/admin/groups');
  const usersQ = useGet<UserList>('/admin/users');
  const sourcesQ = useGet<SourceList>(tab === 'groups' ? '/admin/sources' : null);
  const kindsQ = useGet<{ kinds: string[] }>(tab === 'groups' ? '/admin/source-kinds' : null);
  const [groups, setGroups] = useState<Group[]>([]);
  const [userList, setUserList] = useState<AdminUser[]>([]);
  useEffect(() => {
    if (groupsQ.data) setGroups(groupsQ.data.groups);
  }, [groupsQ.data]);
  useEffect(() => {
    if (usersQ.data) setUserList(usersQ.data.users);
  }, [usersQ.data]);
  if (tab === 'users') {
    return <UsersSection users={userList} setUsers={(f) => setUserList(f)} meId={me?.id ?? ''} loading={usersQ.loading} error={usersQ.failure} />;
  }
  const users = mergeUsers(
    me ? [{ id: me.id, username: me.username }] : [],
    userList.map((u) => ({ id: u.id, username: u.username })),
    ...groups.map((g) => g.members.map((m) => ({ id: m.user_id, username: m.username }))),
  );
  if (tab === 'sources') return <SourcesSection users={users} />;
  const sources: Source[] = sourcesQ.data?.sources ?? [];
  return (
    <GroupsSection
      groups={groups}
      setGroups={(f) => setGroups(f)}
      sources={sources}
      kinds={kindsQ.data?.kinds ?? []}
      users={users}
      error={groupsQ.failure || sourcesQ.failure}
    />
  );
}
