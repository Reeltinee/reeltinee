import { useLayoutEffect, useState } from 'preact/hooks';
import { api, type Client, errorMessage } from '../api/client';
import { BTN_PRIMARY, ErrorBox, Field, INPUT, SECTION } from '../components/ui';

export function takeInvitation(): string {
  const token = location.hash.slice(1);
  history.replaceState(null, '', '/join');
  return token;
}

/** Standalone, before session restore. Never sign out or repurpose a login in this browser. */
export function Join({ token, client = api }: { token: string; client?: Client }) {
  const [invite, setInvite] = useState({ token, revision: 0 });
  useLayoutEffect(() => {
    // A second invitation in this tab only changes the fragment.
    function follow() {
      if (location.pathname !== '/join' || !location.hash) return;
      const next = takeInvitation();
      setInvite((prev) => ({ token: next, revision: prev.revision + 1 }));
    }
    window.addEventListener('hashchange', follow);
    return () => window.removeEventListener('hashchange', follow);
  }, []);

  // Remount even for the same link. Late responses belong to the old form.
  return <JoinForm key={invite.revision} token={invite.token} client={client} />;
}

function JoinForm({ token, client }: { token: string; client: Client }) {
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const [done, setDone] = useState(false);
  async function accept(form: HTMLFormElement) {
    if (busy || !token) return;
    const data = new FormData(form);
    setError('');
    setBusy(true);
    try {
      await client.post('/auth/invitations/accept', { token, username: data.get('username'), password: data.get('password') }, { noAuthRetry: true });
      setDone(true);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <main class="max-w-md mx-auto p-5 mt-12">
      <h1 class="font-display text-3xl mb-4">Join a household</h1>
      {done ? (
        <p>Your login is ready. <a class="underline" href="/login">Sign in to Reeltinee</a></p>
      ) : !token ? (
        <p>Open the complete invitation link from your server admin.</p>
      ) : (
        <form class={SECTION + ' space-y-4'} onSubmit={(e) => { e.preventDefault(); void accept(e.currentTarget); }}>
          <p>Create a grown-up login. Everyone in this household shares profiles and recordings. Already have a login? Ask your admin to merge it instead.</p>
          <ErrorBox>{error}</ErrorBox>
          <Field label="New username" htmlFor="username">
            <input class={INPUT} id="username" name="username" required maxLength={40} autoComplete="username" />
          </Field>
          <Field label="New password (at least 8 characters)" htmlFor="password">
            <input class={INPUT} id="password" name="password" required type="password" minLength={8} autoComplete="new-password" />
          </Field>
          <button class={BTN_PRIMARY} disabled={busy}>Create my login</button>
        </form>
      )}
    </main>
  );
}
