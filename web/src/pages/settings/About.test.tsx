import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, describe, expect, it } from 'vitest';
import type { Me } from '../../api/types';
import { SessionContext } from '../../lib/session';
import { clearLines, recordLine } from '../../lib/sendLog';
import { expectAccessible, AXE_TIMEOUT } from '../../test/axe';
import { json, noContent, routedFetch } from '../../test/fakes';
import { AboutSection, type SentLog } from './About';

const LOG: SentLog = {
  id: 'l1',
  code: 'K7QM-4ZTX',
  user_id: 'u2',
  username: 'ana',
  platform: 'tvos',
  device: 'Apple TV 4K',
  app_version: '1.4 (120)',
  note: 'stutters on channel 5',
  bytes: 2048,
  created_at: '2026-12-10T12:00:00Z',
  expires_at: '2026-12-24T12:00:00Z',
};

function setup(admin: boolean, send: () => Response = () => json(201, { id: 'l9', code: 'ABCD-2345', created_at: '2026-12-10T12:00:00Z', expires_at: '2026-12-24T12:00:00Z' })) {
  let logs = [LOG];
  const f = routedFetch({
    'GET /api/v1/server': () => json(200, { name: 'Family TV', version: '1.18.0', api_version: '1', sign_in: ['password'] }),
    'POST /api/v1/diagnostics/logs': send,
    'GET /api/v1/admin/diagnostics/logs': () => json(200, { logs }),
    'DELETE /api/v1/admin/diagnostics/logs/*': () => {
      logs = [];
      return noContent();
    },
  });
  const me: Me = { id: admin ? 'root' : 'u2', username: admin ? 'root' : 'ana', display_name: '', email: '', is_admin: admin };
  render(
    <SessionContext.Provider value={{ server: null, me, setMe: () => {}, signOut: async () => {} }}>
      <AboutSection client={f.client} />
    </SessionContext.Provider>,
  );
  return f;
}

afterEach(() => {
  act(() => cleanup());
  clearLines();
});

describe('Settings, About', () => {
  it('links to the help pages on the website', async () => {
    setup(false);
    const link = await screen.findByRole('link', { name: 'Open Reeltinee help' });
    expect(link.getAttribute('href')).toBe('https://reeltinee.app/help/');
    expect(link.getAttribute('rel')).toContain('noopener');
  });

  it('sends the log with the server version and shows the code', async () => {
    recordLine('error', ['Authorization: Bearer ' + 'abcdefgh' + '12345678']);
    const f = setup(false);
    await screen.findByText('1.18.0');
    fireEvent.input(screen.getByLabelText('What happened? (optional)'), { target: { value: 'no sound' } });
    fireEvent.click(screen.getByRole('button', { name: 'Send Log' }));
    expect((await screen.findByTestId('log-code')).textContent).toBe('ABCD-2345');
    const post = f.calls.find((c) => c.method === 'POST')!;
    const body = post.body as Record<string, string>;
    expect(body.platform).toBe('web');
    expect(body.app_version).toBe('1.18.0');
    expect(body.note).toBe('no sound');
    expect(body.log).toContain('Authorization: [redacted]');
    // A member sees no one's logs.
    expect(screen.queryByRole('heading', { name: 'Sent logs' })).toBeNull();
    expect(f.calls.some((c) => c.url.includes('/admin/'))).toBe(false);
  });

  it('says when too many were sent', async () => {
    setup(false, () => json(429, { error: { code: 'rate_limited', message: 'too many requests; try again shortly' } }));
    fireEvent.click(await screen.findByRole('button', { name: 'Send Log' }));
    expect(await screen.findByText(/sent a few logs just now/)).toBeTruthy();
  });

  it('lists sent logs for an admin, to download or delete', async () => {
    const f = setup(true);
    expect(await screen.findByText('K7QM-4ZTX')).toBeTruthy();
    expect(screen.getByText(/Apple TV · 1.4 \(120\) · Apple TV 4K/)).toBeTruthy();
    expect(screen.getByText('“stutters on channel 5”')).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Download' }).getAttribute('href')).toBe('/api/v1/admin/diagnostics/logs/l1/download');
    fireEvent.input(screen.getByLabelText('Find a code'), { target: { value: 'zzzz' } });
    expect(screen.getByText('No log has that code.')).toBeTruthy();
    fireEvent.input(screen.getByLabelText('Find a code'), { target: { value: 'k7qm-4' } });
    expect(screen.getByText('K7QM-4ZTX')).toBeTruthy();
    fireEvent.input(screen.getByLabelText('Find a code'), { target: { value: '' } });
    fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
    await waitFor(() => expect(screen.getByText('No logs yet.')).toBeTruthy());
    expect(f.calls.some((c) => c.method === 'DELETE' && c.url.endsWith('/admin/diagnostics/logs/l1'))).toBe(true);
  });

  it('is accessible', async () => {
    setup(true);
    await screen.findByText('K7QM-4ZTX');
    await expectAccessible();
  }, AXE_TIMEOUT);
});
