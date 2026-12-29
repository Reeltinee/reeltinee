// Approving a TV's pairing code:
// look the code up, show which TV it is, then approve it. With the server's
// profiles capability, the approver also picks the TV's grant: the whole
// household, or only its kids profiles (starting on one of them).

import { pageTitle } from '../brand/theme';
import { useEffect, useState } from 'preact/hooks';
import { api, ApiError } from '../api/client';
import { approvePairing, getProfiles, profileError } from '../api/profiles';
import type { PairDevice, Profile, ProfileGrant, ProfileList } from '../api/types';
import { Avatar } from '../components/Profiles';
import { profilesOn } from '../lib/profiles';
import { useSession } from '../lib/session';
import { BTN_PRIMARY, BTN_SECONDARY, ErrorBox, INPUT, LINK, Notice, PageTitle, PANEL } from '../components/ui';
import { Link } from '../lib/router';

/** What to say when a code isn't accepted. An expired code says exactly that, with the steps to get a new one. */
export function pairError(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.code === 'pairing_expired')
      return 'That code has expired. On the TV, go back and open sign-in again for a new code, then enter the new one here.';
    if (err.code === 'pairing_not_found')
      return 'No TV is waiting with that code. Check the code on the TV and try again; a code works only while the TV shows it.';
    if (err.code === 'rate_limited') return 'Too many tries. Wait a minute and try again.';
    if (err.code === 'invalid_grant') return 'Pick a kids profile for the TV to start on, or let it use the whole household.';
    return profileError(err) ?? err.message;
  }
  return 'The server could not be reached. Try again.';
}

/** Where a household TV opens: the approver's own profile, so its PIN isn't asked for this once. */
function startsOn(profile: Profile): string {
  return `It starts on ${profile.name}${profile.pin_set ? ` without asking for ${profile.name}’s PIN` : ''}.`;
}

export function Pair({ initialCode }: { initialCode: string }) {
  const [code, setCode] = useState(initialCode);
  const [device, setDevice] = useState<PairDevice | null>(null);
  const [approved, setApproved] = useState<PairDevice | null>(null);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const { server, me } = useSession();
  const profiles = profilesOn(server);
  // The household as the server lists it now: this page's own sign-in may not know of a PIN set elsewhere since.
  const [list, setList] = useState<ProfileList | null>(null);
  const kidsProfiles = list?.profiles.filter((p) => p.kind === 'kids') ?? [];
  const active = list?.profiles.find((p) => p.id === list.active_profile_id);
  const [grant, setGrant] = useState<ProfileGrant>('household');
  const [startOn, setStartOn] = useState('');

  useEffect(() => {
    document.title = pageTitle('Pair a TV');
  }, []);
  async function lookup(e: Event) {
    e.preventDefault();
    setBusy(true);
    setError('');
    setApproved(null);
    try {
      if (profiles) {
        const l = await getProfiles();
        // Another tab has moved this browser to another profile: the TV would open on that one, not the one shown here.
        if (me?.profile && l.active_profile_id !== me.profile.id) {
          setError('This browser has switched to another profile. Reload the page, then approve the TV.');
          return;
        }
        setList(l);
        setGrant('household');
        setStartOn(l.profiles.find((p) => p.kind === 'kids')?.id ?? '');
      }
      setDevice(await api.post<PairDevice>('/auth/pair/lookup', { code: code.trim() }));
    } catch (err) {
      setError(pairError(err));
      setDevice(null);
    } finally {
      setBusy(false);
    }
  }

  async function approve() {
    setBusy(true);
    setError('');
    try {
      setApproved(
        profiles
          ? { ...(await approvePairing(code.trim(), grant, grant === 'kids' ? startOn : undefined)) }
          : await api.post<PairDevice>('/auth/pair/approve', { code: code.trim() }),
      );
      setDevice(null);
      setCode('');
    } catch (err) {
      setError(pairError(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div class="max-w-md mx-auto">
      <PageTitle class="mb-5">Pair a TV</PageTitle>
      <div class={PANEL + ' mb-6 p-5 sm:p-6'}>
        <p class="text-sm text-gray-400 mb-4">
          Enter the code your TV shows. {profiles ? 'The TV joins your household once you approve it.' : 'The TV signs in as you once you approve it.'}
        </p>
        <ErrorBox class="mb-4">{error}</ErrorBox>
        <Notice class="mb-4">
          {approved && (
            <>
              Approved <strong>{approved.device_name || 'the TV'}</strong>. It signs in within a few seconds.
            </>
          )}
        </Notice>
        {!device ? (
          <form onSubmit={lookup} class="flex flex-wrap items-end gap-3">
            <div class="max-w-full">
              <label for="pair-code" class="block text-sm font-medium mb-1">
                Code
              </label>
              <input
                id="pair-code"
                name="code"
                value={code}
                onInput={(e) => setCode((e.target as HTMLInputElement).value.toUpperCase())}
                required
                autofocus
                autocomplete="off"
                autocapitalize="characters"
                spellcheck={false}
                maxLength={16}
                class={INPUT + ' !w-48 max-w-full h-11 text-lg tracking-widest font-mono uppercase'}
              />
            </div>
            <button type="submit" disabled={busy || !code.trim()} class={BTN_PRIMARY + ' h-11'}>
              Continue
            </button>
          </form>
        ) : (
          <div>
            <p class="mb-4">
              Sign in <strong>{device.device_name || 'an unnamed TV'}</strong>
              {device.device_kind ? <span class="text-gray-400"> ({device.device_kind})</span> : null}
              {profiles ? '?' : ' as you?'}
            </p>
            {profiles && (
              <fieldset class="mb-5 space-y-2">
                <legend class="text-sm font-medium mb-2">Who can use it</legend>
                <label class="flex items-start gap-2 cursor-pointer">
                  <input type="radio" name="grant" class="mt-1" checked={grant === 'household'} onChange={() => setGrant('household')} />
                  <span class="text-sm">
                    Everyone in the household
                    <span class="block text-xs text-gray-400">
                      Any profile, with its PIN if it has one. {active && startsOn(active)}
                    </span>
                  </span>
                </label>
                <label class={'flex items-start gap-2 ' + (kidsProfiles.length ? 'cursor-pointer' : 'opacity-60')}>
                  <input type="radio" name="grant" class="mt-1" disabled={!kidsProfiles.length} checked={grant === 'kids'} onChange={() => setGrant('kids')} />
                  <span class="text-sm">
                    Kids only
                    <span class="block text-xs text-gray-400">
                      {kidsProfiles.length
                        ? "Only the kids profiles. Nobody can reach a grown-up's profile on the paired device."
                        : 'Add a kids profile in Settings, Profiles first.'}
                    </span>
                  </span>
                </label>
                {grant === 'kids' && kidsProfiles.length > 1 && (
                  <div role="radiogroup" aria-label="Starts on" class="ml-6 flex flex-wrap gap-2 pt-1">
                    {kidsProfiles.map((p) => (
                      <button
                        key={p.id}
                        type="button"
                        role="radio"
                        aria-checked={startOn === p.id}
                        onClick={() => setStartOn(p.id)}
                        class={'flex items-center gap-2 rounded-full pl-1 pr-3 min-h-11 ring-2 ' + (startOn === p.id ? 'ring-cream bg-white/10' : 'ring-transparent hover:bg-white/5')}
                      >
                        <Avatar profile={p} size={32} />
                        <span class="text-sm">{p.name}</span>
                      </button>
                    ))}
                  </div>
                )}
              </fieldset>
            )}
            <div class="flex gap-2">
              <button type="button" disabled={busy} onClick={approve} class={BTN_PRIMARY}>
                Approve
              </button>
              <button type="button" disabled={busy} onClick={() => setDevice(null)} class={BTN_SECONDARY}>
                Cancel
              </button>
            </div>
          </div>
        )}
      </div>
      <Link href="/settings" class={LINK + ' text-sm'}>
        Back to settings
      </Link>
    </div>
  );
}
