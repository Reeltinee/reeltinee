// What stands in front of every page while a profile switch is settled
// (lib/switching.ts): nothing of the old profile or the new one shows until
// the server has said which one this browser is on.

import { useEffect, useLayoutEffect, useRef, useState } from 'preact/hooks';
import { errorMessage } from '../api/client';
import { profileError, verifyGrownUpPin, verifyMyPin } from '../api/profiles';
import { tooLate } from '../lib/switching';
import type { Who } from '../lib/switching';
import { PinDialog, pinTitle } from './Profiles';
import { BTN_PRIMARY, BTN_SECONDARY, ErrorBox } from './ui';

export type Cover =
  | { kind: 'working'; to: Who }
  /** The server can't be reached, so nobody knows whether the switch happened. */
  | { kind: 'ask'; from: Who; to: Who; answer: (a: 'again' | 'stay') => void }
  /** It happened, but whoever is here now must show a PIN. */
  | { kind: 'gate'; asks: 'profile' | 'grown_up'; to: Who; /** The switch didn't happen. */ stayed: boolean; opened: () => void; back?: { to: Who; go: () => Promise<void> }; signOut: () => Promise<void> };

function titleOf(cover: Cover | null): string {
  switch (cover?.kind) {
    case undefined:
      return 'Switching profile…';
    case 'working':
      return `Switching to ${cover.to.name}…`;
    case 'ask':
      return "Reeltinee's server can't be reached";
    case 'gate':
      return cover.stayed ? `This is still ${cover.to.name}'s profile` : `This is ${cover.to.name}'s profile now`;
  }
}

/** cover null: another tab is the one switching. */
export function SwitchCover({ cover }: { cover: Cover | null }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  // A modal, so that it covers one that was open: the PIN dialog that asked
  // for the switch stays until it hears how that came out.
  const show = () => {
    const el = dialog.current;
    if (!el || el.open) return;
    if (el.showModal) el.showModal();
    else el.setAttribute('open', '');
  };
  useLayoutEffect(() => {
    show();
    return () => dialog.current?.close?.();
  }, []);
  const kind = cover?.kind ?? 'working';
  useEffect(() => heading.current?.focus(), [kind]);
  return (
    <dialog
      data-stop-mini=""
      ref={dialog}
      aria-modal="true"
      aria-labelledby="switch-title"
      // Escape doesn't uncover anything, nor does a browser that closes it all the same.
      onCancel={(e) => e.preventDefault()}
      onClose={show}
      class="fixed inset-0 m-0 h-full w-full max-h-none max-w-none border-0 text-white flex flex-col items-center justify-center gap-4 overflow-y-auto bg-ink px-4 py-8 text-center"
    >
      <h1 id="switch-title" ref={heading} tabIndex={-1} class="font-display text-2xl sm:text-4xl font-bold outline-none">
        {titleOf(cover)}
      </h1>
      {cover?.kind === 'ask' && <Ask {...cover} />}
      {cover?.kind === 'gate' && <Gate {...cover} />}
    </dialog>
  );
}

function Ask({ from, to, answer }: Extract<Cover, { kind: 'ask' }>) {
  return (
    <>
      <p class="text-sm text-gray-400 max-w-md">The switch to {to.name} may not have gone through. Check the connection and try again.</p>
      <div class="flex flex-wrap justify-center gap-3">
        <button type="button" class={BTN_PRIMARY} onClick={() => answer('again')}>
          Try again
        </button>
        <button type="button" class={BTN_SECONDARY} onClick={() => answer('stay')}>
          Stay on {from.name}
        </button>
      </div>
    </>
  );
}

function Gate({ asks, to, stayed, opened, back, signOut }: Extract<Cover, { kind: 'gate' }>) {
  const [asking, setAsking] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  async function run(what: () => Promise<void>) {
    setBusy(true);
    setError('');
    try {
      await what();
    } catch (e) {
      setError(profileError(e) ?? errorMessage(e));
      setBusy(false);
    }
  }
  const title = pinTitle(asks, to);
  return (
    <>
      <p class="text-sm text-gray-400 max-w-md">{stayed ? 'Nothing changed.' : 'The switch finished after a break.'} {title} to go on.</p>
      <ErrorBox class="max-w-md">{error}</ErrorBox>
      <div class="flex flex-wrap justify-center gap-3">
        <button type="button" class={BTN_PRIMARY} disabled={busy} onClick={() => setAsking(true)}>
          {title}
        </button>
        {back && (
          <button type="button" class={BTN_SECONDARY} disabled={busy} onClick={() => void run(back.go)}>
            Go back to {back.to.name}
          </button>
        )}
        <button type="button" class={BTN_SECONDARY} disabled={busy} onClick={() => void run(signOut)}>
          Sign out
        </button>
      </div>
      {asking && (
        <PinDialog
          title={title}
          onCancel={() => setAsking(false)}
          onPin={async (pin) => {
            const began = Date.now();
            await (asks === 'profile' ? verifyMyPin(pin) : verifyGrownUpPin(pin));
            // The device slept meanwhile: whoever is here now may not be who typed it.
            if (tooLate(began)) throw new Error('That took too long. Enter the PIN again.');
            setAsking(false);
            opened();
          }}
        />
      )}
    </>
  );
}
