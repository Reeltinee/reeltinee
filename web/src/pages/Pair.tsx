// Approving a TV's pairing code:
// look the code up, show which TV it is, then approve it.

import { pageTitle } from '../brand/theme';
import { useEffect, useState } from 'preact/hooks';
import { api, ApiError } from '../api/client';
import type { PairDevice } from '../api/types';
import { BTN_PRIMARY, BTN_SECONDARY, ErrorBox, INPUT, LINK, Notice, PageTitle, PANEL } from '../components/ui';
import { Link } from '../lib/router';

/** What to say when a code isn't accepted. An expired code says exactly that, with the steps to get a new one (owner). */
export function pairError(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.code === 'pairing_expired')
      return 'That code has expired. On the TV, go back and open sign-in again for a new code, then enter the new one here.';
    if (err.code === 'pairing_not_found')
      return 'No TV is waiting with that code. Check the code on the TV and try again; a code works only while the TV shows it.';
    if (err.code === 'rate_limited') return 'Too many tries. Wait a minute and try again.';
    return err.message;
  }
  return 'The server could not be reached. Try again.';
}

export function Pair({ initialCode }: { initialCode: string }) {
  const [code, setCode] = useState(initialCode);
  const [device, setDevice] = useState<PairDevice | null>(null);
  const [approved, setApproved] = useState<PairDevice | null>(null);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    document.title = pageTitle('Pair a TV');
  }, []);

  async function lookup(e: Event) {
    e.preventDefault();
    setBusy(true);
    setError('');
    setApproved(null);
    try {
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
      setApproved(await api.post<PairDevice>('/auth/pair/approve', { code: code.trim() }));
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
          Enter the code your TV shows. The TV signs in as you once you approve it.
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
            <div>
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
                class={INPUT + ' !w-48 h-11 text-lg tracking-widest font-mono uppercase'}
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
              {device.device_kind ? <span class="text-gray-400"> ({device.device_kind})</span> : null} as you?
            </p>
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
