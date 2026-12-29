import { cleanup, fireEvent, render, screen } from '@testing-library/preact';
import { afterEach, expect, it, vi } from 'vitest';
import { App } from './App';
import { api } from './api/client';
import { canAdmin, notePicked } from './lib/profiles';
import { fixtures, SAM } from './test/profiles';
import { json, routedFetch } from './test/fakes';

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  sessionStorage.clear();
  window.history.replaceState(null, '', '/');
});

it.each(['/', '/play/example'])('keeps %s unmounted while profiles fail or await a choice', async (path) => {
  window.history.replaceState(null, '', path);
  notePicked(SAM, 'a-previous-session');
  let available = false;
  const f = routedFetch({
    'GET /api/v1/server': () => json(200, fixtures.server()),
    'POST /api/v1/auth/refresh': () => json(200, { expires_in: 0 }),
    'GET /api/v1/me': () => json(200, fixtures.meGrownUp()),
    'GET /api/v1/profiles': () => available ? json(200, fixtures.profiles()) : json(503, { error: { code: 'busy', message: 'busy' } }),
  });
  vi.stubGlobal('fetch', f.fetch);
  render(<App />);
  const retry = await screen.findByRole('button', { name: 'Try again' });
  available = true;
  fireEvent.click(retry);
  await screen.findByRole('button', { name: 'Sam, PIN' });
  expect(f.calls.map((c) => c.url)).toEqual(['/api/v1/server', '/api/v1/me', '/api/v1/auth/refresh', '/api/v1/profiles', '/api/v1/profiles']);
  api.onUnauthorized();
  expect(sessionStorage.getItem('reeltinee.profilePicked')).toBeNull();
});

it('uses active permissions for an admin login', () => {
  expect(canAdmin({ ...fixtures.meKids(), is_admin: true })).toBe(false);
  expect(canAdmin({ is_admin: true })).toBe(true);
});

it('does not offer password sign-in until server capabilities are known', async () => {
  window.history.replaceState(null, '', '/login');
  let available = false;
  const f = routedFetch({
    'GET /api/v1/server': () => available ? json(200, fixtures.server()) : json(503, {}),
    'POST /api/v1/auth/refresh': () => json(401, {}),
    'GET /api/v1/me': () => json(401, {}),
  });
  vi.stubGlobal('fetch', f.fetch);
  const later = globalThis.setTimeout;
  let retry: (() => void) | undefined;
  vi.stubGlobal('setTimeout', (fn: () => void, ms: number) => {
    if (ms !== 15_000) return later(fn, ms);
    retry = fn;
    return 0;
  });
  render(<App />);
  await screen.findByText(/Trying again/);
  expect(screen.queryByLabelText('Password')).toBeNull();
  available = true;
  retry!();
  expect(await screen.findByLabelText('Password')).toBeTruthy();
});
