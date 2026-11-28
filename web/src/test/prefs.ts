// Preferences for a test: loaded into the store as a server would give
// them. Call forgetPrefs (and clear localStorage) afterwards.

import type { Preferences } from '../api/types';
import { DEFAULTS, loadPrefs } from '../lib/prefs';
import { json, routedFetch } from './fakes';

export async function givePrefs(over: Partial<Preferences> = {}): Promise<void> {
  const f = routedFetch({ 'GET /api/v1/me/preferences': () => json(200, { ...DEFAULTS, ...over }) });
  await loadPrefs('u1', f.client);
}
