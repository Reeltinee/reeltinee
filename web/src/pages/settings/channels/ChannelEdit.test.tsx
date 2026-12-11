import { act, cleanup, fireEvent, screen, waitFor } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { json, routedFetch } from '../../../test/fakes';
import { ChannelEditPage } from './ChannelEdit';
import { adminChannel, renderAsAdmin } from './testing';

afterEach(() => {
  act(() => cleanup());
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const backup = { ref: 'ref-quarry', name: 'Quarry News', source: 'Provider' };

describe('the channel page', () => {
  it('saves its backups with the page, not on their own', async () => {
    const ch = adminChannel({ backups: [backup] });
    const r = routedFetch({
      ['GET /api/v1/admin/channels/' + ch.ref]: () => json(200, ch),
      'GET /api/v1/admin/channel-defaults/s1': () => json(200, {}),
      ['PUT /api/v1/admin/channels/' + ch.ref + '/backups']: () => json(200, { ...ch, backups: [] }),
    });
    vi.stubGlobal('fetch', r.fetch);
    renderAsAdmin(<ChannelEditPage ref_={ch.ref} />);
    await screen.findByText('Quarry News');
    expect(screen.queryByRole('button', { name: 'Save backups' })).toBeNull();
    const save = screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement;
    expect(save.disabled).toBe(true);

    fireEvent.click(screen.getByRole('button', { name: 'Remove Quarry News' }));
    expect(screen.getByText('No backups.')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Discard changes' }));
    expect(screen.getByText('Quarry News')).toBeTruthy();
    expect(save.disabled).toBe(true);

    fireEvent.click(screen.getByRole('button', { name: 'Remove Quarry News' }));
    fireEvent.click(save);
    await waitFor(() => expect(r.calls.some((c) => c.method === 'PUT')).toBe(true));
    const put = r.calls.find((c) => c.method === 'PUT')!;
    expect(put.body).toEqual({ refs: [] });
    expect(r.calls.some((c) => c.method === 'PATCH')).toBe(false);
  });

  it("offers the matched guide channel's logo from the channel itself", async () => {
    const ch = adminChannel({ guide: { method: 'name', guide_id: 'gs1', guide_name: 'Listings', channel_id: 'harbor.us', offset_min: 0, icon: '/api/v1/images/logo' } });
    const r = routedFetch({
      ['GET /api/v1/admin/channels/' + ch.ref]: () => json(200, ch),
      'GET /api/v1/admin/channel-defaults/s1': () => json(200, {}),
    });
    vi.stubGlobal('fetch', r.fetch);
    renderAsAdmin(<ChannelEditPage ref_={ch.ref} />);
    fireEvent.click(await screen.findByRole('button', { name: "Use the guide's" }));
    expect((screen.getByLabelText('Logo URL') as HTMLInputElement).value).toBe('/api/v1/images/logo');
    expect(screen.queryByRole('button', { name: "Use the guide's" })).toBeNull();
    expect(r.calls.some((c) => c.url.includes('guide-candidates'))).toBe(false);
  });
});
