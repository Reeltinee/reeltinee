import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, describe, expect, it } from 'vitest';
import type { DownloadSettings, DownloadSettingsState } from '../../api/downloads';
import { clearCache } from '../../lib/hooks';
import { json, noContent, routedFetch } from '../../test/fakes';
import { downloadsPatch, downloadsProblem, DownloadsSection } from './Downloads';

const defaults: DownloadSettings = { enabled: true, max_height: 1080, keep_days: 7 };
const STATE: DownloadSettingsState = {
  settings: { ...defaults, max_height: 720 },
  defaults,
  overridden: ['max_height'],
  available: true,
  storage: 's3',
  downloads: 2,
  bytes: 3e9,
};

afterEach(() => {
  cleanup();
  clearCache();
});

describe('downloadsPatch', () => {
  it('sends what changed, and resets as null', () => {
    expect(downloadsPatch({ ...defaults, enabled: false }, defaults, new Set())).toEqual({ enabled: false });
    expect(downloadsPatch(defaults, { ...defaults, max_height: 720 }, new Set(['max_height']))).toEqual({ max_height: null });
  });
  it('keeps copies 1 to 30 days', () => {
    expect(downloadsProblem(defaults)).toBe('');
    expect(downloadsProblem({ ...defaults, keep_days: 0 })).not.toBe('');
    expect(downloadsProblem({ ...defaults, keep_days: 31 })).not.toBe('');
  });
});

describe('DownloadsSection', () => {
  it('turns downloads off and a member off', async () => {
    const { client, calls } = routedFetch({
      'GET /api/v1/admin/settings/downloads': () => json(200, STATE),
      'PUT /api/v1/admin/settings/downloads': () => json(200, { ...STATE, settings: { ...STATE.settings, enabled: false } }),
      'GET /api/v1/admin/downloads/users': () =>
        json(200, { users: [{ id: 'u1', username: 'ann', display_name: 'Ann', admin: false, may_download: true, downloads: 2 }] }),
      'PUT /api/v1/admin/downloads/users/u1': () => noContent(),
    });
    const puts = () => calls.filter((c) => c.method === 'PUT').map((c) => ({ url: c.url.replace(/^.*\/api\/v1/, ''), body: c.body }));
    render(<DownloadsSection client={client} />);
    await screen.findByRole('heading', { name: 'Downloads' });
    expect(screen.getByText(/Reeltinee supplies no content/)).toBeTruthy();
    fireEvent.click(screen.getByRole('switch', { name: 'Allow downloads' }));
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(puts()).toEqual([{ url: '/admin/settings/downloads', body: { enabled: false } }]));
    fireEvent.click(await screen.findByRole('switch', { name: /Ann/ }));
    await waitFor(() => expect(puts()[1]).toEqual({ url: '/admin/downloads/users/u1', body: { may_download: false } }));
  });
});
