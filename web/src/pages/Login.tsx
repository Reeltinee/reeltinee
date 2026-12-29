// Sign-in, from templates/login.html, plus the OIDC button.

import { useEffect, useState } from 'preact/hooks';
import { api, ApiError, url } from '../api/client';
import { Wordmark } from '../components/Shell';
import { pageTitle, TAGLINE } from '../brand/theme';
import { BTN_PRIMARY, BTN_SECONDARY, ErrorBox, INPUT } from '../components/ui';
import { navigate, safeNext } from '../lib/router';
import { oidcName, useSession } from '../lib/session';

const LAST_USER = 'reeltinee:last-user';

function loginError(err: unknown): string {
  if (err instanceof ApiError) {
    switch (err.code) {
      case 'invalid_credentials':
        return 'Invalid username or password';
      case 'rate_limited':
        return 'Too many attempts. Wait a minute and try again.';
      case 'oidc_reauth_required':
        return 'Sign in with your identity provider instead.';
    }
    return err.message;
  }
  return 'The server could not be reached. Try again.';
}

export function Login({ next }: { next: string }) {
  const { server, setMe } = useSession();
  const [lastUser] = useState(() => {
    try {
      return localStorage.getItem(LAST_USER) ?? '';
    } catch {
      return '';
    }
  });
  const [username, setUsername] = useState(lastUser);
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const methods = server?.sign_in ?? ['password'];
  const oidc = methods.includes('oidc');
  const password_ = methods.includes('password') || !server;
  const dest = safeNext(next);

  useEffect(() => {
    document.title = pageTitle('Sign in');
  }, []);

  async function submit(e: Event) {
    e.preventDefault();
    setBusy(true);
    setError('');
    try {
      const me = await api.login(username.trim(), password);
      try {
        localStorage.setItem(LAST_USER, username.trim());
      } catch {
        // Private browsing: nothing to remember.
      }
      setMe(server && !server.capabilities?.includes('profiles') && me ? me : await api.get('/me'));
      navigate(dest, { replace: true });
    } catch (err) {
      setError(loginError(err));
      setBusy(false);
    }
  }

  return (
    <main class="bg-ink h-full flex flex-col p-4 pt-[max(1rem,env(safe-area-inset-top))] pb-[max(1rem,env(safe-area-inset-bottom))] overflow-y-auto">
      <div class="login-card m-auto shrink-0 w-full max-w-sm p-6 sm:p-8 rounded-[24px] bg-surface border border-white/10">
        <h1 class="flex justify-center">
          <Wordmark class="h-14" large />
        </h1>
        <p class="eyebrow text-center text-[13px] mt-3 mb-7">{TAGLINE}</p>
        <ErrorBox class="mb-5 text-center">{error}</ErrorBox>
        {password_ && (
          <form onSubmit={submit} class="space-y-4">
            <div>
              <label for="username" class="block text-sm font-medium mb-1.5">
                Username
              </label>
              <input
                type="text"
                id="username"
                name="username"
                autocomplete="username"
                autocapitalize="none"
                spellcheck={false}
                value={username}
                onInput={(e) => setUsername((e.target as HTMLInputElement).value)}
                required
                autofocus={!lastUser}
                class={INPUT + ' h-11'}
              />
            </div>
            <div>
              <label for="password" class="block text-sm font-medium mb-1.5">
                Password
              </label>
              <input
                type="password"
                id="password"
                name="password"
                autocomplete="current-password"
                value={password}
                onInput={(e) => setPassword((e.target as HTMLInputElement).value)}
                required
                autofocus={!!lastUser}
                class={INPUT + ' h-11'}
              />
            </div>
            <button type="submit" disabled={busy} class={BTN_PRIMARY + ' w-full h-11 text-[15px] !mt-6'}>
              {busy ? 'Signing in…' : 'Sign in'}
            </button>
          </form>
        )}
        {oidc && (
          <>
            {password_ && (
              <div class="flex items-center gap-3 my-5 text-gray-400" aria-hidden="true">
                <div class="flex-1 h-px bg-white/10" />
                <span class="text-sm">or</span>
                <div class="flex-1 h-px bg-white/10" />
              </div>
            )}
            {/* A full-page navigation: the server redirects to the provider and back. */}
            <a
              href={url('/auth/oidc/start', { return_to: dest, device_name: 'Browser (web)' })}
              class={BTN_SECONDARY + ' w-full h-11 text-[15px]'}
            >
              Sign in with {oidcName(server)}
            </a>
          </>
        )}
      </div>
    </main>
  );
}
