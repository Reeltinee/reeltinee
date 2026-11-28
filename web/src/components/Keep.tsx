// "Keep in the library" on a streamed film or series' page: the title plays from a stream, and the member can ask for it to
// be kept in the library. The server asks Seerr as the member's own
// account (server/internal/api/keep.go); this shows the button and where
// the request stands: requested, waiting for a release, or in the library.
// Shown only when the title's details say keep, which only a server built
// with the seerr tag does.

import { useEffect, useState } from 'preact/hooks';
import { ApiError, errorMessage } from '../api/client';
import { getKeep, requestKeep } from '../api/playback';
import type { KeepState } from '../api/types';
import { comingLabel } from '../lib/format';
import { CheckIcon, ClockIcon, KeepIcon } from './Icons';
import { NAV } from './ui';

const BUTTON =
  'flex items-center justify-center gap-2 h-11 px-5 rounded-lg bg-white/12 hover:bg-white/20 text-white text-[15px] font-semibold disabled:opacity-60 sm:self-start';
const STATUS = 'flex items-center gap-2 text-[15px] font-semibold';

/** The status line for a state, and whether it can still be asked for. */
function describe(k: KeepState): { icon?: 'check' | 'clock'; title: string; note: string; ask?: string } {
  switch (k.state) {
    case 'none':
      return { title: '', note: 'Plays from a stream. Ask for it to be kept in the library.', ask: 'Keep in the library' };
    case 'partial':
      return { icon: 'check', title: 'Partly in the library', note: 'Some of it is in the library already.', ask: 'Keep the rest' };
    case 'requested':
      return { icon: 'check', title: 'Requested', note: "It'll be in the library once it's ready." };
    case 'waiting': {
      const when = comingLabel({ released: k.release });
      return {
        icon: 'clock',
        title: 'Waiting for a release',
        note: when ? `Requested. A copy is expected ${when}.` : "Requested. It's added once a copy is out.",
      };
    }
    case 'available':
      return { icon: 'check', title: 'In the library', note: '' };
    default:
      return { title: '', note: "This title can't be requested." };
  }
}

export function KeepBlock({ itemRef }: { itemRef: string }) {
  const [keep, setKeep] = useState<KeepState>();
  // noAccount: the server says this member can't ask (no Seerr user).
  const [noAccount, setNoAccount] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    const ac = new AbortController();
    setKeep(undefined);
    setNoAccount('');
    setError('');
    getKeep(itemRef, undefined, ac.signal).then(setKeep, (e: unknown) => {
      if (ac.signal.aborted) return;
      // Unavailable or unknown: the page goes on without it.
      if (e instanceof ApiError && e.code === 'keep_no_account') setNoAccount("Requests aren't set up for your account yet.");
    });
    return () => ac.abort();
  }, [itemRef]);

  const ask = async () => {
    setBusy(true);
    setError('');
    try {
      setKeep(await requestKeep(itemRef));
    } catch (e) {
      if (e instanceof ApiError && e.code === 'keep_quota') setError("You've reached your request limit for now. Try again later.");
      else if (e instanceof ApiError && e.code === 'keep_no_account') setNoAccount("Requests aren't set up for your account yet.");
      else setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  if (noAccount) return <p class="text-xs sm:text-sm text-gray-400">{noAccount}</p>;
  if (!keep) return null;
  const d = describe(keep);
  return (
    <section aria-label="Keep in the library" class="flex flex-col gap-2 sm:max-w-md">
      {d.title && (
        <p class={STATUS + (keep.state === 'waiting' ? ' text-amber-200' : ' text-green-300')} role="status">
          {d.icon === 'clock' ? <ClockIcon class="w-5 h-5" /> : <CheckIcon class="w-5 h-5" />}
          {d.title}
        </p>
      )}
      {d.ask && (
        <button {...NAV} type="button" disabled={busy} onClick={() => void ask()} class={BUTTON}>
          <KeepIcon class="w-5 h-5" />
          {d.ask}
        </button>
      )}
      {d.note && <p class="text-xs sm:text-sm text-gray-400">{d.note}</p>}
      {error && (
        <p role="alert" class="text-sm text-red-300">
          {error}
        </p>
      )}
    </section>
  );
}
