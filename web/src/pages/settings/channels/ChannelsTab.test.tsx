import { act, cleanup, fireEvent, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { json, routedFetch } from '../../../test/fakes';
import { ChannelsTab } from './ChannelsTab';
import { adminChannel, renderAsAdmin } from './testing';

afterEach(() => {
  act(() => cleanup());
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const counts = { all: 2, shown: 2, hidden: 0, no_guide: 1, placeholder: 0, edited: 1, review: 0, lost: 0 };

function setup() {
  const harbor = adminChannel({ name: 'Harbor News', number: 4, edit: { hidden: false, version: 7, updated_at: '2026-12-01T00:00:00Z' } });
  const quarry = adminChannel({ name: 'Quarry Sports', number: 200, guide: { method: 'none', offset_min: 0 } });
  const r = routedFetch({
    'GET /api/v1/admin/channels': () => json(200, { channels: [harbor, quarry], counts, total: 2 }),
    'GET /api/v1/admin/channel-groups': () => json(200, { groups: [] }),
    'GET /api/v1/admin/channel-groups/source': () => json(200, { groups: [] }),
    'PATCH /api/v1/admin/channels/*': (c) => json(200, { ...harbor, effective: { ...harbor.effective, hidden: (c.body as { hidden: boolean }).hidden } }),
    'POST /api/v1/admin/channels/bulk': () => json(200, { changed: 1 }),
  });
  vi.stubGlobal('fetch', r.fetch);
  renderAsAdmin(<ChannelsTab query={new URLSearchParams()} sources={[{ id: 's1', name: 'Provider', kind: 'xtream' } as never]} />);
  return r;
}

describe('the Channels tab', () => {
  it('lists channels with their source names, guide and state counts', async () => {
    setup();
    expect(await screen.findByText('Harbor News')).toBeTruthy();
    expect(screen.getByText('From source: US| HARBOR NEWS HD')).toBeTruthy();
    expect(screen.getByText('Guide ID')).toBeTruthy();
    expect(screen.getByText('No guide', { selector: '.badge' })).toBeTruthy();
    expect(screen.getByRole('button', { name: /Edited here\s*1/ })).toBeTruthy();
    expect(screen.getByText('Edited')).toBeTruthy();
  });

  it('renders when a server leaves zero counts out', async () => {
    // What 1.8.0 sent for a lineup with every channel shown and none edited.
    const harbor = adminChannel({ name: 'Harbor News', number: 4 });
    vi.stubGlobal(
      'fetch',
      routedFetch({
        'GET /api/v1/admin/channels': () => json(200, { channels: [harbor], counts: { all: 349, lost: 0, shown: 349 }, total: 349 }),
        'GET /api/v1/admin/channel-groups': () => json(200, { groups: [] }),
        'GET /api/v1/admin/channel-groups/source': () => json(200, { groups: [] }),
      }).fetch,
    );
    renderAsAdmin(<ChannelsTab query={new URLSearchParams()} sources={[]} />);
    expect(await screen.findByText('Harbor News')).toBeTruthy();
    expect(screen.getByRole('button', { name: /^All\s*349$/ })).toBeTruthy();
    expect(screen.getByRole('button', { name: /^Hidden\s*0$/ })).toBeTruthy();
    expect(screen.getByRole('button', { name: /^Waiting for review\s*0$/ })).toBeTruthy();
    expect(screen.queryByText(/Loading channels/)).toBeNull();
  });

  it('hides a channel from its switch with a PATCH carrying the edit version', async () => {
    const { calls } = setup();
    const sw = await screen.findByRole('switch', { name: 'Show Harbor News' });
    expect(sw.getAttribute('aria-checked')).toBe('true');
    fireEvent.click(sw);
    await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true));
    const patch = calls.find((c) => c.method === 'PATCH')!;
    expect(patch.url).toBe('/api/v1/admin/channels/ref-harbornews');
    expect(patch.body).toEqual({ hidden: true, version: 7 });
    await waitFor(() => expect(screen.getByRole('switch', { name: 'Show Harbor News' }).getAttribute('aria-checked')).toBe('false'));
  });

  it('hides the selected channels at once', async () => {
    const { calls } = setup();
    fireEvent.click(await screen.findByRole('checkbox', { name: 'Select Quarry Sports' }));
    const bar = screen.getByRole('region', { name: 'Change the selected channels' });
    expect(within(bar).getByText('1 selected')).toBeTruthy();
    fireEvent.click(within(bar).getByRole('button', { name: 'Hide' }));
    await waitFor(() => expect(calls.some((c) => c.method === 'POST')).toBe(true));
    expect(calls.find((c) => c.method === 'POST')!.body).toEqual({ refs: ['ref-quarrysports'], set: { hidden: true } });
    expect(await screen.findByText('Changed 1 channel.')).toBeTruthy();
  });

  it('changes every matching channel by the filter', async () => {
    const { calls } = setup();
    fireEvent.click(await screen.findByRole('checkbox', { name: 'Select Quarry Sports' }));
    fireEvent.click(screen.getByRole('button', { name: 'Select all 2 matching' }));
    fireEvent.click(screen.getByRole('button', { name: 'Show' }));
    await waitFor(() => expect(calls.some((c) => c.method === 'POST')).toBe(true));
    expect(calls.find((c) => c.method === 'POST')!.body).toEqual({ filter: { q: '', source: '', group: '', state: '' }, set: { hidden: false } });
  });
});
