import { act, cleanup, fireEvent, screen } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { GuideHealth, GuideSource } from '../../../api/lineup';
import { json, routedFetch } from '../../../test/fakes';
import { HealthTab } from './HealthTab';
import { renderAsAdmin } from './testing';

afterEach(() => {
  act(() => cleanup());
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  window.history.replaceState(null, '', '/');
});

const NOW = Date.parse('2026-12-05T12:00:00Z');

const guide: GuideSource = {
  id: 'gs1',
  name: 'Regional listings',
  position: 1,
  url: 'https://guides.example/listings.xml',
  allow_hosts: [],
  refresh_min: 720,
  offset_min: 0,
  enabled: true,
  version: 1,
  state: 'failing',
  last_read: '2026-12-05T11:00:00Z',
  last_error: 'HTTP 503',
  failures: 3,
  took_ms: 2400,
  bytes: 5 * 1024 * 1024,
  programs: 41000,
  channels: 900,
  channels_used: 120,
  reaches: '2026-12-08T12:00:00Z',
};

const health: GuideHealth = {
  counts: { shown: 400, total: 1300, sources: 3, with_guide: 360, placeholder: 20, no_guide: 20, edits: 58, lost: 1, waiting: 7 },
  issues: [
    { kind: 'guide_failing', title: 'Regional listings failed 3 times', detail: 'HTTP 503, three times', guide_id: 'gs1' },
    { kind: 'review', title: '7 new channels are waiting for review', detail: 'Hidden until you choose' },
  ],
  guides: [guide],
};

describe('the Health tab', () => {
  it('shows the counts, what needs a look and each guide', async () => {
    vi.stubGlobal('fetch', routedFetch({ 'GET /api/v1/admin/guide/health': () => json(200, health) }).fetch);
    renderAsAdmin(<HealthTab now={NOW} />);
    expect(await screen.findByText('90%')).toBeTruthy();
    expect(screen.getByText('of 1,300 from 3 sources')).toBeTruthy();
    expect(screen.getByText('1 lost its channel')).toBeTruthy();
    expect(screen.getByText('Regional listings failed 3 times')).toBeTruthy();
    expect(screen.getByText('Failed 3 times')).toBeTruthy();
    expect(screen.getByText('120 of 900')).toBeTruthy();
    expect(screen.getByText('3.0 d')).toBeTruthy();
    expect(screen.getByText('5.0 MB')).toBeTruthy();
  });

  it('renders when a server leaves zero counts out', async () => {
    const sparse = { ...health, issues: [], counts: { shown: 349, total: 349, sources: 1, with_guide: 349, edits: 0 } };
    vi.stubGlobal('fetch', routedFetch({ 'GET /api/v1/admin/guide/health': () => json(200, sparse) }).fetch);
    renderAsAdmin(<HealthTab now={NOW} />);
    expect(await screen.findByText('100%')).toBeTruthy();
    expect(screen.getByText('of 349 from 1 source')).toBeTruthy();
    expect(screen.getByText('every one has its channel')).toBeTruthy();
    expect(screen.getAllByText('0').length).toBeGreaterThanOrEqual(3); // placeholders, no guide, edits
  });

  it('sends Review to the channels waiting for review', async () => {
    vi.stubGlobal('fetch', routedFetch({ 'GET /api/v1/admin/guide/health': () => json(200, health) }).fetch);
    renderAsAdmin(<HealthTab now={NOW} />);
    fireEvent.click(await screen.findByRole('button', { name: 'Review' }));
    expect(window.location.pathname + window.location.search).toBe('/settings/channels?state=review');
    fireEvent.click(screen.getByRole('button', { name: 'Open the guide' }));
    expect(window.location.search).toBe('?tab=guides&guide=gs1');
  });

  it('refreshes a guide now', async () => {
    const r = routedFetch({
      'GET /api/v1/admin/guide/health': () => json(200, health),
      'POST /api/v1/admin/guide-sources/gs1/refresh': () => json(202, {}),
    });
    vi.stubGlobal('fetch', r.fetch);
    renderAsAdmin(<HealthTab now={NOW} />);
    fireEvent.click(await screen.findByRole('button', { name: 'Refresh Regional listings now' }));
    expect(await screen.findByText('Reading Regional listings now.')).toBeTruthy();
    expect(screen.getByText('Loading')).toBeTruthy();
  });

  it('merges duplicates into the one kept', async () => {
    const dups = {
      groups: [
        {
          name: 'Harbor News',
          channels: [
            { ref: 'a1', name: 'Harbor News', source: 'Provider', number: 100, hidden: false, backups: [] },
            { ref: 'b1', name: 'Harbor News', source: 'Antenna tuner', number: 4, hidden: false, backups: [] },
          ],
        },
      ],
    };
    const r = routedFetch({
      'GET /api/v1/admin/guide/health': () => json(200, health),
      'GET /api/v1/admin/channels/duplicates': () => json(200, dups),
      'POST /api/v1/admin/channels/duplicates/merge': () => json(200, { changed: 2 }),
    });
    vi.stubGlobal('fetch', r.fetch);
    renderAsAdmin(<HealthTab now={NOW} />);
    fireEvent.click(await screen.findByRole('button', { name: 'Keep Harbor News from Antenna tuner' }));
    expect(await screen.findByText("Merged Harbor News: the others are hidden and play if it can't.")).toBeTruthy();
    expect(r.calls.find((c) => c.method === 'POST')?.body).toEqual({ keep: 'b1', others: ['a1'] });
  });
});
