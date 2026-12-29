// The profiles contract's fixtures (server/docs/profiles-fixtures, copied
// into profiles-fixtures/ beside this file; lib/profiles.test.ts checks the
// copy against the server's when both are checked out): one household, Sam
// (a grown-up with a PIN), Alex (a grown-up without one) and Mia (kids).

import type { Me, Profile, ProfileList, ServerInfo, TokenResponse } from '../api/types';
import meGrownUp from './profiles-fixtures/me-grown-up.json';
import meKids from './profiles-fixtures/me-kids.json';
import profiles from './profiles-fixtures/profiles.json';
import profilesKidsGrant from './profiles-fixtures/profiles-kids-grant.json';
import server from './profiles-fixtures/server.json';
import switchResponse from './profiles-fixtures/switch-response.json';
import createResponse from './profiles-fixtures/create-response.json';

const copy = <T,>(v: unknown): T => structuredClone(v) as T;

export const fixtures = {
  server: () => copy<ServerInfo>(server),
  /** The same server before the capability is switched on. */
  serverOff: (): ServerInfo => ({ ...copy<ServerInfo>(server), capabilities: [] }),
  meGrownUp: () => copy<Me>(meGrownUp),
  meKids: () => copy<Me>(meKids),
  meWithoutRecord: () => {
    const me = copy<Me>(meGrownUp);
    me.permissions!.record = false;
    return me;
  },
  profiles: () => copy<ProfileList>(profiles),
  profilesKidsGrant: () => copy<ProfileList>(profilesKidsGrant),
  switchResponse: () => copy<TokenResponse>(switchResponse),
  createResponse: () => copy<Profile>(createResponse),
};

/** profiles.json with another profile active (Sam's is). */
export function profilesActive(id: string): ProfileList {
  return { ...fixtures.profiles(), active_profile_id: id };
}

export const SAM = 'pr_01JF3QA';
export const ALEX = 'pr_01JF3QB';
export const MIA = 'pr_01JF3QC';
