import type { JSX } from 'preact';
import { match } from '../../lib/router';
import { ChannelEditPage } from './channels/ChannelEdit';
import { ChannelsPage } from './channels/ChannelsPage';
import { Settings, settingsTab } from './Settings';

/**
 * Every /settings page, in their own chunk (App loads it on first use):
 * most of it is admin pages, which members never open.
 */
export function SettingsRoutes({ path, query, notFound }: { path: string; query: URLSearchParams; notFound: JSX.Element }) {
  let m: Record<string, string> | null;
  if (path === '/settings/channels') return <ChannelsPage query={query} />;
  if ((m = match('/settings/channels/:ref', path))) return <ChannelEditPage key={m.ref} ref_={m.ref!} />;
  const tab = settingsTab(path);
  if (tab) return <Settings tab={tab} />;
  return notFound;
}
