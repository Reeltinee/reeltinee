import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { DVRSettings, DVRSettingsState } from '../../api/types';
import { clearCache } from '../../lib/hooks';
import { json, noContent, routedFetch } from '../../test/fakes';
import { dvrPatch, dvrProblem, DvrSection } from './Dvr';

const defaults: DVRSettings = {
  enabled: true,
  record: 'everyone',
  visibility: 'shared',
  retention_days: 14,
  retention_gb: 0,
  series: true,
  padding_before_min: 0,
  padding_after_min: 0,
  commercial_skip: 'off',
  max_concurrent: 0,
  quota_recordings: 0,
  quota_gb: 0,
};
const STATE: DVRSettingsState = {
  settings: { ...defaults, retention_days: 7 },
  defaults,
  overridden: ['retention_days'],
  active: true,
  recorders: [{ source: { id: 'tv', name: 'Dispatcharr', kind: 'xtream' }, max_concurrent: 1 }],
  recordings: 4,
  bytes: 8e9,
};

afterEach(() => {
  act(() => cleanup());
  vi.restoreAllMocks();
});

describe('dvrPatch', () => {
  it('sends what changed, and null for a reset', () => {
    expect(dvrPatch(defaults, defaults, new Set())).toEqual({});
    expect(dvrPatch({ ...defaults, record: 'admins' }, defaults, new Set(['retention_days']))).toEqual({ record: 'admins', retention_days: null });
    expect(dvrProblem({ ...defaults, retention_days: -1 })).toContain('retention days');
    expect(dvrProblem({ ...defaults, padding_after_min: 500 })).toContain('120');
  });
});

describe('Settings, DVR', () => {
  it('saves a change and a reset, and lists who may record when per_user', async () => {
    const f = routedFetch({
      'GET /api/v1/admin/settings/dvr': () => json(200, STATE),
      'PUT /api/v1/admin/settings/dvr': (c) =>
        json(200, { ...STATE, settings: { ...defaults, ...(c.body as object), retention_days: 14 }, overridden: ['record'] }),
      'GET /api/v1/admin/dvr/users': () => json(200, { users: [{ id: 'u2', username: 'maya', display_name: 'Maya', admin: false, may_record: false }] }),
      'PUT /api/v1/admin/dvr/users/*': () => noContent(),
    });
    clearCache(f.client);
    render(<DvrSection client={f.client} />);
    expect((await screen.findByText(/Records through Dispatcharr/)).textContent).toContain('4 recordings');
    fireEvent.click(screen.getByRole('button', { name: /Reset Delete recordings after/ }));
    fireEvent.change(screen.getByLabelText(/Who records/), { target: { value: 'per_user' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(f.calls.some((c) => c.method === 'PUT')).toBe(true));
    expect(f.calls.find((c) => c.method === 'PUT')!.body).toEqual({ record: 'per_user', retention_days: null });
    const maya = await screen.findByRole('switch', { name: 'Maya' });
    fireEvent.click(maya);
    await waitFor(() => expect(f.calls.some((c) => c.method === 'PUT' && c.url.endsWith('/admin/dvr/users/u2'))).toBe(true));
    expect(f.calls.at(-1)!.body).toEqual({ may_record: true });
  });
});
