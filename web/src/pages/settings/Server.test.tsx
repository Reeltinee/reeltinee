import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { AdminServer, AdminSession, PlaybackSettings } from '../../api/types';
import { SessionContext } from '../../lib/session';
import { json, noContent, routedFetch } from '../../test/fakes';
import { ServerSection, WATCHING_EVERY_MS } from './Server';

const defaults: PlaybackSettings = { max_transcodes: 2, max_sessions: 16, max_sessions_per_user: 3, max_height: 0,
  max_height_applies_to: 'conversions',
  subtitle_languages: ['en', 'es'],
  prefer_streamed: true,
};
const SERVER: AdminServer = {
  version: 'v1.2.3',
  started_at: Math.floor(Date.now() / 1000) - 3 * 86_400,
  base_url: 'https://reeltinee.example.com',
  playback: { available: true, hwaccel: 'nvenc', libplacebo: 'interop' },
  sign_in: { oidc: true, oidc_name: 'Pocket ID', oidc_issuer: 'https://id.example.com', oidc_create_users: true, oidc_require_group: true, password_hosts: ['reeltinee.lan'] },
  storage: { data_dir: '/data', transcode_dir: '/data/transcode', image_cache_dir: '/data/cache', image_cache_limit_bytes: 512 * 1024 * 1024 },
  settings: { ...defaults, max_transcodes: 4 },
  defaults,
  overridden: ['max_transcodes'],
};
const SESSION: AdminSession = {
  id: 's1',
  user: { id: 'u2', username: 'maya' },
  item: { ref: 'src:m1', title: 'Dune: Part Two' },
  source: { id: 'src', name: 'Jellyfin', kind: 'jellyfin' },
  method: 'transcode',
  reasons: [],
  started_at: '2026-11-10T19:00:00Z',
  last_active_at: '2026-11-10T19:47:00Z',
  position_ms: 2_832_000,
};

function setup(
  put: (body: unknown) => Response = () => json(200, { settings: defaults, defaults, overridden: [] }),
  server: AdminServer = SERVER,
) {
  let sessions = [SESSION];
  const f = routedFetch({
    'GET /api/v1/admin/server': () => json(200, server),
    'GET /api/v1/admin/sessions': () => json(200, { sessions }),
    'DELETE /api/v1/admin/sessions/*': () => {
      sessions = [];
      return noContent();
    },
    'PUT /api/v1/admin/settings/playback': (c) => put(c.body),
  });
  const me = { id: 'root', username: 'root', display_name: '', email: '', is_admin: true };
  render(
    <SessionContext.Provider value={{ server: null, me, setMe: () => {}, signOut: async () => {} }}>
      <ServerSection client={f.client} />
    </SessionContext.Provider>,
  );
  return f;
}

const puts = (f: ReturnType<typeof routedFetch>) => f.calls.filter((c) => c.method === 'PUT').map((c) => c.body);
const save = () => fireEvent.click(screen.getByRole('button', { name: 'Save limits' }));

afterEach(() => {
  act(() => cleanup());
  vi.restoreAllMocks();
});

describe('Settings, Server', () => {
  it('shows how the server is deployed, read only', async () => {
    setup();
    const title = await screen.findByRole('heading', { name: 'This server' });
    const text = title.closest('section')!.textContent!;
    expect(text).toContain('v1.2.3');
    expect(text).toContain('3 days ago');
    expect(text).toContain('NVIDIA GPU');
    expect(text).toContain('On the GPU');
    expect(text).toContain('Pocket ID at id.example.com; new people get an account automatically; a group is required');
    expect(text).toContain('At reeltinee.lan');
    expect(text).toContain('Up to 512 MB');
    expect(within(title.closest('section')!).queryByRole('textbox')).toBeNull();
  });

  it('says passwords work at every address when no hosts are listed', async () => {
    const hosts = SERVER.sign_in.password_hosts;
    SERVER.sign_in.password_hosts = [];
    try {
      setup();
      const title = await screen.findByRole('heading', { name: 'This server' });
      const text = title.closest('section')!.textContent!;
      expect(text).toContain('Password sign-inAt every address');
      expect(text).not.toContain('Password sign-inOff');
    } finally {
      SERVER.sign_in.password_hosts = hosts;
    }
  });

  it('says when password sign-in is off', async () => {
    SERVER.sign_in.password = false;
    try {
      setup();
      const title = await screen.findByRole('heading', { name: 'This server' });
      expect(title.closest('section')!.textContent!).toContain('Password sign-inOff');
    } finally {
      delete SERVER.sign_in.password;
    }
  });

  it('lists who is watching, and stops a play', async () => {
    const f = setup();
    const list = await screen.findByRole('list', { name: 'Watching now' });
    expect(list.textContent).toContain('Dune: Part Two');
    expect(list.textContent).toContain('maya · Converting · at 47:12 · Jellyfin');
    fireEvent.click(screen.getByRole('button', { name: 'Stop maya watching Dune: Part Two' }));
    await waitFor(() => expect(screen.getByText('Nobody is watching.')).toBeTruthy());
    expect(f.calls.find((c) => c.method === 'DELETE')!.url).toBe('/api/v1/admin/sessions/s1');
  });

  it('asks who is watching again every ten seconds', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    try {
      const f = setup();
      await screen.findByRole('list', { name: 'Watching now' });
      const asked = () => f.calls.filter((c) => c.url === '/api/v1/admin/sessions').length;
      const before = asked();
      // Preact runs the effect after a frame (real timers).
      await new Promise((r) => setTimeout(r, 100));
      act(() => {
        vi.advanceTimersByTime(WATCHING_EVERY_MS);
      });
      await waitFor(() => expect(asked()).toBe(before + 1));
    } finally {
      vi.useRealTimers();
    }
  });

  it('marks a limit changed here, and saves only what changed', async () => {
    const f = setup(() => json(200, { settings: { ...defaults, max_transcodes: 4, max_sessions: 8 }, defaults, overridden: ['max_transcodes', 'max_sessions'] }));
    const conversions = (await screen.findByLabelText(/^Conversions at once/)) as HTMLInputElement;
    expect(conversions.value).toBe('4');
    expect(conversions.closest('div')!.parentElement!.textContent).toContain('changed here');
    expect(conversions.closest('div')!.textContent).toContain('Deployment default: 2');
    // Nothing changed yet: nothing to save.
    expect((screen.getByRole('button', { name: 'Save limits' }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.input(screen.getByLabelText(/^Plays at once/), { target: { value: '8' } });
    save();
    await waitFor(() => expect(screen.getByRole('status', { name: '' }).textContent).toContain('Saved'));
    expect(puts(f)).toEqual([{ max_sessions: 8 }]);
    expect(screen.getByLabelText(/^Plays at once/).closest('div')!.parentElement!.textContent).toContain('changed here');
  });

  it('sends null for a limit put back to the deployment default', async () => {
    const f = setup();
    await screen.findByLabelText(/^Conversions at once/);
    fireEvent.click(screen.getByRole('button', { name: 'Reset max transcodes to the deployment default' }));
    expect((screen.getByLabelText(/^Conversions at once/) as HTMLInputElement).value).toBe('2');
    fireEvent.change(screen.getByLabelText(/^Highest quality converted/), { target: { value: '1080' } });
    fireEvent.input(screen.getByLabelText(/^Subtitle languages/), { target: { value: '' } });
    save();
    await waitFor(() => expect(puts(f)).toHaveLength(1));
    expect(puts(f)[0]).toEqual({ max_transcodes: null, max_height: 1080, subtitle_languages: [] });
  });

  it('sets what the highest quality applies to', async () => {
    const f = setup();
    const select = (await screen.findByLabelText(/^Highest quality applies to/)) as HTMLSelectElement;
    expect(select.value).toBe('conversions');
    expect(select.closest('div')!.textContent).toContain('Deployment default: only videos being converted');
    fireEvent.change(select, { target: { value: 'all' } });
    save();
    await waitFor(() => expect(puts(f)).toHaveLength(1));
    expect(puts(f)[0]).toEqual({ max_height_applies_to: 'all' });
  });

  it('turns the streamed preference off', async () => {
    const f = setup();
    const select = (await screen.findByLabelText(/^Prefer a streamed copy/)) as HTMLSelectElement;
    expect(select.value).toBe('on');
    expect(select.closest('div')!.parentElement!.textContent).toContain('not its upload');
    expect(select.closest('div')!.textContent).toContain('Deployment default: on');
    fireEvent.change(select, { target: { value: 'off' } });
    save();
    await waitFor(() => expect(puts(f)).toHaveLength(1));
    expect(puts(f)[0]).toEqual({ prefer_streamed: false });
  });

  it('shows the streamed preference only once a streamed source exists', async () => {
    const off = { ...defaults, prefer_streamed: false };
    setup(undefined, { ...SERVER, settings: off, defaults: off });
    await screen.findByLabelText(/^Pass channels through/);
    expect(screen.queryByLabelText(/^Prefer a streamed copy/)).toBeNull();
    act(() => cleanup());
    setup(undefined, { ...SERVER, settings: off, defaults: off, playback: { ...SERVER.playback, streamed_sources: true } });
    const select = (await screen.findByLabelText(/^Prefer a streamed copy/)) as HTMLSelectElement;
    expect(select.value).toBe('off');
    expect(select.closest('div')!.textContent).toContain('Deployment default: off');
  });

  it('turns passthrough off', async () => {
    const f = setup();
    const select = (await screen.findByLabelText(/^Pass channels through/)) as HTMLSelectElement;
    expect(select.value).toBe('on');
    expect(select.closest('div')!.textContent).toContain('Deployment default: on');
    fireEvent.change(select, { target: { value: 'off' } });
    save();
    await waitFor(() => expect(puts(f)).toHaveLength(1));
    expect(puts(f)[0]).toEqual({ passthrough: false });
  });

  it('refuses a limit that is not a number from 0 to 64', async () => {
    const f = setup();
    const input = await screen.findByLabelText(/^Plays per person/);
    fireEvent.input(input, { target: { value: '100' } });
    // The browser's own check of the field stops a click on Save; the form checks too.
    fireEvent.submit(input.closest('form')!);
    await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('whole number from 0 to 64'));
    expect(puts(f)).toEqual([]);
  });

  it('shows the server refusing a change', async () => {
    setup(() => json(400, { error: { code: 'bad_request', message: 'max_sessions is too large' } }));
    fireEvent.input(await screen.findByLabelText(/^Plays at once/), { target: { value: '9' } });
    save();
    await waitFor(() => expect(screen.getByRole('alert').textContent).toBe('max_sessions is too large'));
  });
});
