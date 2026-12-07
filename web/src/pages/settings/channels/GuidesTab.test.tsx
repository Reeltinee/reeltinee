import { act, cleanup, fireEvent, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { json, routedFetch } from '../../../test/fakes';
import { GuidesTab } from './GuidesTab';
import { adminChannel, renderAsAdmin } from './testing';

afterEach(() => {
  act(() => cleanup());
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

function setup(counts: Record<string, number>) {
  const harbor = adminChannel({ name: 'Harbor News', number: 4, guide: { method: 'none', offset_min: 0 } });
  const r = routedFetch({
    'GET /api/v1/admin/channels': () => json(200, { channels: [harbor], counts, total: 1 }),
    'GET /api/v1/admin/channel-groups': () => json(200, { groups: [{ id: 'g1', kind: 'group', name: 'Local news', position: 1, version: 1 }] }),
    'GET /api/v1/admin/channel-groups/source': () => json(200, { groups: [{ ref: 's1:sports', source: 's1', name: 'US| SPORTS', channels: 3, shown: 3 }] }),
    'GET /api/v1/admin/guide-sources': () => json(200, { guides: [] }),
    'GET /api/v1/admin/*': () => json(404, { error: { code: 'not_found', message: 'not here' } }),
  });
  vi.stubGlobal('fetch', r.fetch);
  renderAsAdmin(<GuidesTab query={new URLSearchParams()} sources={[{ id: 's1', name: 'Provider', kind: 'xtream' } as never]} />);
  return r;
}

describe('the Guides tab', () => {
  it('shows 0 for a state count the server left out', async () => {
    setup({ all: 349, lost: 0, shown: 349 });
    const panel = (await screen.findByRole('heading', { name: 'Match channels' })).parentElement!;
    expect(await within(panel).findByRole('button', { name: /^No guide\s*0$/ })).toBeTruthy();
    expect(within(panel).getByRole('button', { name: /^All\s*349$/ })).toBeTruthy();
  });

  it('filters the channels to match by group', async () => {
    const { calls } = setup({ all: 1, shown: 1, hidden: 0, no_guide: 1, placeholder: 0, edited: 0, review: 0, lost: 0 });
    const panel = (await screen.findByRole('heading', { name: 'Match channels' })).parentElement!;
    const sel = within(panel).getByRole('combobox', { name: 'Group' });
    await waitFor(() => expect(within(sel).getByRole('option', { name: 'US| SPORTS' })).toBeTruthy());
    fireEvent.change(sel, { target: { value: 's1:sports' } });
    await waitFor(() => expect(calls.some((c) => c.url.startsWith('/api/v1/admin/channels?') && c.url.includes('group=s1%3Asports'))).toBe(true));
  });
});
