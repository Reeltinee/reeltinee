import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { DVRInfo, Recording, RecordingSeries } from '../api/types';
import { clearCache } from '../lib/hooks';
import { json, noContent, routedFetch } from '../test/fakes';
import { Recordings } from './Recordings';

const INFO: DVRInfo = {
  enabled: true,
  can_record: true,
  series: true,
  visibility: 'shared',
  choose_visibility: false,
  padding_before_min: 2,
  padding_after_min: 5,
  retention_days: 14,
  quota_recordings: 0,
  scheduled: 1,
};
const SRC = { id: 'tv', name: 'Dispatcharr', kind: 'xtream' };
const rec = (over: Partial<Recording>): Recording => ({
  id: 'r',
  channel: 'ch1',
  channel_name: 'News 1',
  source: SRC,
  title: 'Evening News',
  programme_start: '2026-11-16T20:00:00Z',
  programme_stop: '2026-11-16T21:00:00Z',
  start: '2026-11-16T19:58:00Z',
  stop: '2026-11-16T21:05:00Z',
  state: 'completed',
  shared: true,
  owner: { id: 'u1', username: 'ana' },
  mine: true,
  can_delete: true,
  bytes: 2_000_000_000,
  finished_at: '2026-11-16T21:05:00Z',
  expires_at: new Date(Date.now() + 13.5 * 86_400_000).toISOString(),
  overlaps: 0,
  conflict: false,
  ...over,
});
const SERIES: RecordingSeries = {
  id: 's1',
  channel: 'ch1',
  channel_name: 'News 1',
  source: SRC,
  title: 'Evening News',
  new_only: false,
  shared: true,
  owner: { id: 'u1', username: 'ana' },
  mine: true,
  can_delete: true,
  keep_last: 0,
  recordings: 3,
  created_at: '2026-11-10T00:00:00Z',
};

// elsewhere: a stop answers "recording" (another server runs it), and the
// recording shows stopped from the second list after it.
function setup(recs: Recording[], rules: RecordingSeries[] = [SERIES], info: DVRInfo = INFO, elsewhere = false) {
  let list = recs;
  let series = rules;
  let pending = '';
  let lists = 0;
  const f = routedFetch({
    'GET /api/v1/dvr': () => json(200, info),
    'POST /api/v1/recordings/*': (c) => {
      const id = c.url.split('/recordings/')[1]!.split('/')[0]!;
      if (elsewhere) {
        pending = id;
        lists = 0;
        return json(200, list.find((r) => r.id === id));
      }
      list = list.map((r) => (r.id === id ? { ...r, state: 'stopped', item: 'cmVj' } : r));
      return json(200, list.find((r) => r.id === id));
    },
    'GET /api/v1/recordings': () => {
      if (pending && ++lists >= 2) {
        list = list.map((r) => (r.id === pending ? { ...r, state: 'stopped', item: 'cmVj' } : r));
        pending = '';
      }
      return json(200, { recordings: list });
    },
    'GET /api/v1/recording-series': () => json(200, { series }),
    'DELETE /api/v1/recordings/*': (c) => {
      list = list.filter((r) => !c.url.endsWith('/' + r.id));
      return noContent();
    },
    'DELETE /api/v1/recording-series/*': () => {
      series = [];
      return noContent();
    },
  });
  clearCache(f.client);
  render(<Recordings client={f.client} />);
  return f;
}

afterEach(() => {
  act(() => cleanup());
  vi.restoreAllMocks();
});

describe('Recordings, in the Guide | Recordings segment', () => {
  it('is Live TV with Recordings selected in its Guide | Recordings segment', async () => {
    setup([rec({ id: 'done' })]);
    await screen.findAllByTestId('recording-row');
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('Live TV');
    const segment = screen.getByRole('navigation', { name: 'Live TV' });
    const parts = within(segment).getAllByRole('link');
    expect(parts.map((a) => [a.textContent, a.getAttribute('href'), a.getAttribute('aria-current')])).toEqual([
      ['Guide', '/channels', null],
      ['Recordings', '/recordings', 'page'],
      ['Sports', '/sports', null],
    ]);
    expect(segment.parentElement!.contains(screen.getByRole('heading', { level: 1 }))).toBe(true);
  });
});

describe('Recordings', () => {
  it('lists scheduled, then recorded, then series rules', async () => {
    setup([
      rec({ id: 'done', item: 'cmVj', position_ms: 600_000, duration_ms: 3_600_000 }),
      rec({ id: 'next', state: 'scheduled', title: 'Late Show', finished_at: null, expires_at: null, mine: false, can_delete: false, owner: { id: 'u2', username: 'maya' } }),
    ]);
    const rows = await screen.findAllByTestId('recording-row');
    expect(rows.map((r) => r.getAttribute('data-state'))).toEqual(['scheduled', 'completed']);
    expect(rows[0]!.textContent).toContain('Scheduled by maya');
    expect(within(rows[0]!).queryByRole('button')).toBeNull();
    expect(within(rows[1]!).getByRole('link', { name: 'Play' }).getAttribute('href')).toBe('/play/cmVj?start=600000');
    expect(rows[1]!.textContent).toContain('Deletes in 14 days');
    expect(screen.getByTestId('series-row').textContent).toContain('3 recorded');
  });

  it('deletes a finished recording after asking', async () => {
    const f = setup([rec({ id: 'done', item: 'cmVj' })]);
    const ask = vi.spyOn(window, 'confirm').mockReturnValue(true);
    fireEvent.click(await screen.findByRole('button', { name: 'Delete' }));
    expect(ask).toHaveBeenCalled();
    await waitFor(() => expect(screen.queryAllByTestId('recording-row')).toHaveLength(0));
    expect(f.calls.some((c) => c.method === 'DELETE' && c.url.endsWith('/recordings/done'))).toBe(true);
  });

  it('asks before deleting another member’s recording or stopping their series', async () => {
    const owner = { id: 'u2', username: 'maya' };
    const f = setup([rec({ id: 'done', mine: false, owner })], [{ ...SERIES, mine: false, owner }]);
    fireEvent.click(await screen.findByRole('button', { name: 'Delete' }));
    const deletion = screen.getByRole('dialog', { name: 'maya scheduled this. Delete it for everyone?' });
    const cancel = within(deletion).getByRole('button', { name: 'Cancel' });
    expect(document.activeElement).toBe(cancel);
    fireEvent.click(cancel);
    expect(f.calls.some((c) => c.method === 'DELETE')).toBe(false);

    fireEvent.click(screen.getByRole('button', { name: 'Stop series' }));
    const stopping = screen.getByRole('dialog', { name: 'maya scheduled this. Cancel it for everyone?' });
    fireEvent.click(within(stopping).getByRole('button', { name: 'Stop series' }));
    await waitFor(() => expect(screen.queryByTestId('series-row')).toBeNull());
    expect(f.calls.some((c) => c.method === 'DELETE' && c.url.endsWith('/recording-series/s1'))).toBe(true);
  });

  it('stops a recording under way and keeps it, on a server that can', async () => {
    const f = setup([rec({ id: 'live', state: 'recording', finished_at: null, expires_at: null })], [], { ...INFO, stop: true });
    const row = (await screen.findAllByTestId('recording-row'))[0]!;
    expect(within(row).getAllByRole('button').map((b) => b.textContent)).toEqual(['Stop', 'Delete']);
    fireEvent.click(within(row).getByRole('button', { name: 'Stop' }));
    await waitFor(() => expect(screen.getAllByTestId('recording-row')[0]!.getAttribute('data-state')).toBe('stopped'));
    expect(f.calls.some((c) => c.method === 'POST' && c.url.endsWith('/recordings/live/stop'))).toBe(true);
    expect(f.calls.some((c) => c.method === 'DELETE')).toBe(false);
  });

  it('shows Stopping… until another server has stopped it', async () => {
    setup([rec({ id: 'live', state: 'recording', finished_at: null, expires_at: null })], [], { ...INFO, stop: true }, true);
    const row = (await screen.findAllByTestId('recording-row'))[0]!;
    fireEvent.click(within(row).getByRole('button', { name: 'Stop' }));
    const busy = await screen.findByRole('button', { name: 'Stopping…' });
    expect((busy as HTMLButtonElement).disabled).toBe(true);
    await waitFor(() => expect(screen.getAllByTestId('recording-row')[0]!.getAttribute('data-state')).toBe('stopped'), {
      timeout: 6000,
    });
  });

  it('asks before deleting a recording under way when Stop keeps it', async () => {
    const f = setup([rec({ id: 'live', state: 'recording', finished_at: null, expires_at: null })], [], { ...INFO, stop: true });
    const ask = vi.spyOn(window, 'confirm').mockReturnValue(false);
    fireEvent.click(await screen.findByRole('button', { name: 'Delete' }));
    expect(ask).toHaveBeenCalled();
    expect(f.calls.some((c) => c.method === 'DELETE')).toBe(false);
  });

  it('asks before stopping another member’s recording', async () => {
    const owner = { id: 'u2', username: 'maya' };
    const f = setup([rec({ id: 'live', state: 'recording', mine: false, owner, finished_at: null, expires_at: null })], [], { ...INFO, stop: true });
    fireEvent.click(await screen.findByRole('button', { name: 'Stop' }));
    const d = screen.getByRole('dialog', { name: 'maya scheduled this. Stop recording it now? What was recorded is kept.' });
    fireEvent.click(within(d).getByRole('button', { name: 'Stop recording' }));
    await waitFor(() => expect(f.calls.some((c) => c.method === 'POST' && c.url.endsWith('/recordings/live/stop'))).toBe(true));
  });

  it('keeps a single Stop, which deletes, on an older server', async () => {
    setup([rec({ id: 'live', state: 'recording', finished_at: null, expires_at: null })], []);
    const row = (await screen.findAllByTestId('recording-row'))[0]!;
    expect(within(row).getAllByRole('button').map((b) => b.textContent)).toEqual(['Stop']);
  });

  it('says why a series rule records nothing new', async () => {
    setup([], [SERIES, { ...SERIES, id: 's2', title: 'Late Show', problem: 'channel_gone' }]);
    const rows = await screen.findAllByTestId('series-row');
    expect(within(rows[0]!).queryByTestId('series-problem')).toBeNull();
    expect(within(rows[1]!).getByTestId('series-problem').textContent).toContain('Channel gone');
  });

  it('stops a series rule', async () => {
    setup([]);
    fireEvent.click(await screen.findByRole('button', { name: 'Stop series' }));
    await waitFor(() => expect(screen.queryByTestId('series-row')).toBeNull());
  });
});
