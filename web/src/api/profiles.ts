// A household's profiles under /api/v1/profiles (server/docs/profiles.md).
// Every call here is made only when the server's `capabilities` has
// "profiles" (lib/profiles.ts profilesOn); without it the server answers
// 404 profiles_off and the app keeps one person per sign-in.

import { api, ApiError, type Client } from './client';
import type { Profile, ProfileCreate, ProfileGrant, ProfileList, ProfilePatch, SwitchFate, SwitchPrepared, TokenResponse } from './types';

/** GET /profiles: the household's profiles this device may switch to, oldest first. */
export function getProfiles(c: Client = api, signal?: AbortSignal): Promise<ProfileList> {
  return c.get<ProfileList>('/profiles', { signal });
}

/**
 * POST /profiles/switch with prepare: checks that this session may switch,
 * and changes nothing. `pin` is the one PIN the switch needs, if any: the
 * target grown-up's, or a grown-up's to leave a kids profile.
 */
export function prepareSwitch(profileId: string, pin?: string, c: Client = api): Promise<SwitchPrepared> {
  return c.post<SwitchPrepared>('/profiles/switch', { profile_id: profileId, ...(pin ? { pin } : {}), prepare: true });
}

/** POST /profiles/switch/confirm: makes a prepared switch (new cookies), or gives its answer again. */
export async function confirmSwitch(token: string, c: Client = api, signal?: AbortSignal): Promise<TokenResponse> {
  const t = await c.post<TokenResponse>('/profiles/switch/confirm', { switch_token: token }, { noAuthRetry: true, signal });
  c.scheduleRefresh(t.expires_in);
  return t;
}

/** POST /profiles/switch/cancel: makes sure a prepared switch can't happen, or says that it has. */
export async function cancelSwitch(token: string, c: Client = api, signal?: AbortSignal): Promise<SwitchFate> {
  return (await c.post<{ status: SwitchFate }>('/profiles/switch/cancel', { switch_token: token }, { noAuthRetry: true, signal })).status;
}

export function createProfile(p: ProfileCreate, c: Client = api): Promise<Profile> {
  return c.post<Profile>('/profiles', p);
}

export function updateProfile(id: string, patch: ProfilePatch, c: Client = api): Promise<Profile> {
  return c.patch<Profile>('/profiles/' + encodeURIComponent(id), patch);
}

export function deleteProfile(id: string, c: Client = api): Promise<void> {
  return c.delete<void>('/profiles/' + encodeURIComponent(id));
}

/** PUT /profiles/{id}/pin: a grown-up sets (or clears, null) another grown-up's PIN. */
export function setProfilePin(id: string, pin: string | null, c: Client = api, current?: string): Promise<void> {
  return c.put<void>('/profiles/' + encodeURIComponent(id) + '/pin', { pin, current_pin: current });
}

/** POST /profiles/grown-up-pin/verify: whether a PIN is any grown-up's in the household. Grants nothing. */
export function verifyGrownUpPin(pin: string, c: Client = api): Promise<void> {
  return c.post<void>('/profiles/grown-up-pin/verify', { pin });
}

/** POST /me/pin/verify: whether a PIN is the active profile's (picking it again needs no switch). */
export function verifyMyPin(pin: string, c: Client = api): Promise<void> {
  return c.post<void>('/me/pin/verify', { pin });
}

/** POST /auth/pair/approve with a grant: the whole household, or its kids profiles only (starting on profileId). */
export function approvePairing(code: string, grant: ProfileGrant, profileId?: string, c: Client = api) {
  return c.post<{ device_name: string; device_kind: string; expires_in: number }>(
    '/auth/pair/approve',
    grant === 'kids' && profileId ? { code, grant, profile_id: profileId } : { code, grant },
  );
}

/** Which PIN a refused switch, sign-out or gate asks for, or null when the refusal isn't about a PIN. */
export type PinAsk = 'profile' | 'grown_up';

export function pinAsked(e: unknown): PinAsk | null {
  if (!(e instanceof ApiError) || e.status !== 403) return null;
  if (e.code === 'pin_required') return 'profile';
  if (e.code === 'grown_up_pin_required') return 'grown_up';
  return null;
}

/** The words for a refusal of anything on this page, in the app's voice; other errors keep the server's. */
export function profileError(e: unknown): string | null {
  if (!(e instanceof ApiError)) return null;
  switch (e.code) {
    case 'wrong_pin':
      return "That PIN isn't right. Try again.";
    case 'rate_limited':
      return 'Too many wrong PINs. Wait a few minutes and try again.';
    case 'grown_up_pin_needed':
      return "Set a PIN for your own profile first, so a kids profile can only be left with a grown-up's PIN.";
    case 'last_grown_up_pin':
      return "This is the last grown-up PIN, and leaving a kids profile needs one. Set another grown-up's PIN first.";
    case 'last_grown_up':
      return 'A household needs at least one grown-up profile.';
    case 'kids_login_default':
      return "A login starts on this kids profile. An admin must remove the child's login before you can remove this profile.";
    case 'profile_active':
      return "That's the profile you're using. Switch to another profile first.";
    case 'profile_limit':
      return 'A household can have up to 12 profiles.';
    case 'no_kids_profile':
      return 'There are no kids profiles yet. Add one in Settings, Profiles first.';
    case 'kids_profile':
      return "A kids profile can't do that. Ask a grown-up.";
    case 'switch_changed':
      return "The household's profiles have changed. Choose again.";
    case 'switch_expired':
    case 'switch_not_found':
    case 'switch_not_yours':
      return "The switch didn't happen. Choose the profile again.";
    case 'profile_not_found':
      return "That profile isn't here any more.";
    case 'profile_not_allowed':
      return "This device can't switch to that profile.";
    default:
      return null;
  }
}
