// Test fixtures for the Channels & guide pages: a channel as the admin API
// returns it, and a render wrapped in an admin's session.

import { render } from '@testing-library/preact';
import type { ComponentChildren } from 'preact';
import type { AdminChannel } from '../../../api/lineup';
import { SessionContext } from '../../../lib/session';

export function adminChannel(over: Partial<AdminChannel> & { name?: string; number?: number } = {}): AdminChannel {
  const { name = 'Harbor News', number = 4, ...rest } = over;
  return {
    ref: 'ref-' + name.replace(/\W/g, '').toLowerCase(),
    source: { id: 's1', name: 'Provider', kind: 'xtream' },
    source_values: { name: 'US| ' + name.toUpperCase() + ' HD', number, group: { ref: 'g-news', name: 'US| NEWS' }, hidden: false },
    effective: { name, number, group: { ref: 'g-news', name: 'US| NEWS' }, hidden: false },
    set_by: { name: 'strip', number: 'source', group: 'source', image: 'source', hidden: 'default', guide: 'guide', offset: 'source', placeholder: 'source' },
    guide: { method: 'guide_id', guide_id: 'gs1', guide_name: 'Listings', channel_id: 'harbor.us', offset_min: 0 },
    placeholder_min: 0,
    review: 'reviewed',
    lost: false,
    ...rest,
  };
}

export function renderAsAdmin(ui: ComponentChildren) {
  const me = { id: 'root', username: 'root', display_name: '', email: '', is_admin: true };
  return render(<SessionContext.Provider value={{ server: null, me, setMe: () => {}, signOut: async () => {} }}>{ui}</SessionContext.Provider>);
}
