import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { SessionContext } from '../lib/session';
import { fixtures } from '../test/profiles';
import { FavoritesPage } from './Favorites';
import type { DVRInfo, Me, Recording, RecordingSeries } from '../api/types';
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
function setup(recs: Recording[], rules: RecordingSeries[] = [SERIES], info: DVRInfo = INFO, elsewhere = false, viewer?: { me: Me; saved: boolean }) {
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
      list = list.filter((r) => !c.url.split('?')[0]!.endsWith('/' + r.id));
      return noContent();
    },
    'DELETE /api/v1/recording-series/*': () => {
      series = [];
      return noContent();
    },
  });
  clearCache(f.client);
  const page = viewer?.saved
    ? <FavoritesPage query={new URLSearchParams('tab=recordings')} client={f.client} />
    : <Recordings client={f.client} />;
  render(viewer ? <SessionContext.Provider value={{ me: viewer.me, server: null, setMe: () => {}, signOut: async () => {} }}>
    {page}
  </SessionContext.Provider> : page);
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
      ['Channels', '/live', null],
      ['Guide', '/channels', null],
      ['Sports', '/sports', null],
      ['Recordings', '/recordings', 'page'],
    ]);
    expect(segment.parentElement!.contains(screen.getByRole('heading', { level: 1 }))).toBe(true);
  });
});

describe('Recordings', () => {
  it('keeps existing recordings playable by address when the DVR is off', async () => {
    setup([rec({ item: 'tv:finished' })], [], { ...INFO, enabled: false, can_record: false });
    await screen.findByText(/The DVR is off/);
    expect((await screen.findByRole('link', { name: 'Play' })).getAttribute('href')).toBe('/play/tv%3Afinished?start=0');
    expect(screen.queryByText(/Record from the/)).toBeNull();
  });

  describe.each([
    ['a kids profile', fixtures.meKids()],
    ['a member without record permission', fixtures.meWithoutRecord()],
  ] as const)('%s', (_, me) => {
    it.each([false, true])('can play but cannot change a shared DVR (Saved %s)', async (saved) => {
      // Household ownership can give the entries can_delete even on a kids profile.
      const f = setup([
        rec({ id: 'finished', item: 'tv:finished', position_ms: 42000 }),
        rec({ id: 'live', state: 'recording' }),
        rec({ id: 'later', state: 'scheduled' }),
      ], [SERIES], { ...INFO, stop: true, can_record: !!me.kids }, false, { me, saved });
      const play = await screen.findByRole('link', { name: 'Play' });
      expect(screen.getByRole('link', { name: 'Recordings' }).getAttribute('aria-current')).toBe('page');
      expect(screen.getAllByTestId('recording-row')).toHaveLength(3);
      expect(screen.queryByRole('button')).toBeNull();
      expect(screen.queryByText(/Record from the/)).toBeNull();
      expect(screen.queryByText('Recording rules')).toBeNull();
      expect(f.calls.every((c) => c.method === 'GET')).toBe(true);
      fireEvent.click(play);
      expect(location.pathname + location.search).toBe('/play/tv%3Afinished?start=42000');
    });
  });

  it('honors the current DVR denial without profiles even on owned recordings', async () => {
    const f = setup([rec({ item: 'tv:finished' }), rec({ id: 'r2', state: 'recording' })], [SERIES], { ...INFO, can_record: false, stop: true });
    await screen.findByRole('link', { name: 'Play' });
    expect(screen.queryByRole('button')).toBeNull();
    expect(f.calls.some((c) => c.url.includes('recording-series'))).toBe(false);
  });

  it('requires ownership for each recording and series action even for a recorder', async () => {
    setup([
      rec({ item: 'tv:finished', can_delete: false }),
      rec({ id: 'live', state: 'recording', can_delete: false }),
      rec({ id: 'later', state: 'scheduled', can_delete: false }),
    ], [{ ...SERIES, can_delete: false }], { ...INFO, stop: true });
    await screen.findByRole('link', { name: 'Play' });
    expect(screen.queryByRole('button')).toBeNull();
  });

  it.each([false, true])('keeps recordings playable when rules are unavailable (series %s)', async series => {
    const f = routedFetch({
      'GET /api/v1/dvr': () => json(200, { ...INFO, series }),
      'GET /api/v1/recordings': () => json(200, { recordings: [rec({ item: 'done' })] }),
      'GET /api/v1/recording-series': () => json(404, {}),
    });
    render(<Recordings client={f.client} />);
    await screen.findByRole('link', { name: 'Play' });
    expect(f.calls.some(c => c.url.endsWith('/recording-series'))).toBe(series);
    if (series) expect(await screen.findByText(/Couldn’t load recording rules/)).toBeTruthy();
  });

  it('lists scheduled, then recorded, then series rules', async () => {
    setup([
      rec({ id: 'done', item: 'cmVj', position_ms: 600_000, duration_ms: 3_600_000 }),
      rec({ id: 'next', state: 'scheduled', title: 'Late Show', finished_at: null, expires_at: null, mine: false, can_delete: false, owner: { id: 'u2', username: 'maya' } }),
    ]);
    const rows = await screen.findAllByTestId('recording-row');
    expect(rows.map((r) => r.getAttribute('data-state'))).toEqual(['scheduled', 'completed']);
    expect(rows[0]!.textContent).toContain('Scheduled by maya');
    expect(rows[0]!.querySelector('.card-title')?.textContent).toBe('Late Show');
    expect(rows[0]!.tabIndex).toBe(0); // No action to focus in this row.
    expect(within(rows[0]!).queryByRole('button')).toBeNull();
    expect(within(rows[1]!).getByRole('link', { name: 'Play' }).getAttribute('href')).toBe('/play/cmVj?start=600000');
    expect(rows[1]!.textContent).toContain('Deletes in 14 days');
    expect(screen.getByTestId('series-row').textContent).toContain('3 recorded');
  });

  it('deletes a finished recording after asking', async () => {
    const f = setup([rec({ id: 'done', item: 'cmVj' })]);
    fireEvent.click(await screen.findByRole('button', { name: 'Delete recording' }));
    const d = screen.getByRole('dialog', { name: 'Delete this recording?' });
    fireEvent.click(within(d).getByRole('button', { name: 'Delete recording' }));
    await waitFor(() => expect(screen.queryAllByTestId('recording-row')).toHaveLength(0));
    expect(f.calls.some((c) => c.method === 'DELETE' && c.url.endsWith('/recordings/done'))).toBe(true);
  });

  it('asks before deleting another member’s recording or stopping their series', async () => {
    const owner = { id: 'u2', username: 'maya' };
    const f = setup([rec({ id: 'done', mine: false, owner })], [{ ...SERIES, mine: false, owner }]);
    fireEvent.click(await screen.findByRole('button', { name: 'Delete recording' }));
    const deletion = screen.getByRole('dialog', { name: 'Delete this recording?' });
    expect(deletion.textContent).toContain('maya scheduled this. This change affects everyone.');
    const cancel = within(deletion).getByRole('button', { name: 'Keep' });
    expect(document.activeElement).toBe(cancel);
    fireEvent.click(cancel);
    expect(f.calls.some((c) => c.method === 'DELETE')).toBe(false);

    fireEvent.click(screen.getByRole('button', { name: 'Cancel rule' }));
    const stopping = screen.getByRole('dialog', { name: 'Cancel recording rule?' });
    expect(stopping.textContent).toContain('maya scheduled this. This change affects everyone.');
    fireEvent.click(within(stopping).getByRole('button', { name: 'Cancel rule' }));
    await waitFor(() => expect(screen.queryByTestId('series-row')).toBeNull());
    expect(f.calls.some((c) => c.method === 'DELETE' && c.url.endsWith('/recording-series/s1'))).toBe(true);
  });

  it('stops a recording under way and keeps it, on a server that can', async () => {
    const f = setup([rec({ id: 'live', state: 'recording', finished_at: null, expires_at: null })], [], { ...INFO, stop: true });
    const row = (await screen.findAllByTestId('recording-row'))[0]!;
    expect(within(row).getAllByRole('button').map((b) => b.textContent)).toEqual(['Stop recording', 'Stop and delete']);
    fireEvent.click(within(row).getByRole('button', { name: 'Stop recording' }));
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Stop recording' }));
    await waitFor(() => expect(screen.getAllByTestId('recording-row')[0]!.getAttribute('data-state')).toBe('stopped'));
    expect(f.calls.some((c) => c.method === 'POST' && c.url.endsWith('/recordings/live/stop'))).toBe(true);
    expect(f.calls.some((c) => c.method === 'DELETE')).toBe(false);
  });

  it('shows Stopping… until another server has stopped it', async () => {
    setup([rec({ id: 'live', state: 'recording', finished_at: null, expires_at: null })], [], { ...INFO, stop: true }, true);
    const row = (await screen.findAllByTestId('recording-row'))[0]!;
    fireEvent.click(within(row).getByRole('button', { name: 'Stop recording' }));
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Stop recording' }));
    const busy = await screen.findByRole('button', { name: 'Stopping…' });
    expect((busy as HTMLButtonElement).disabled).toBe(true);
    await waitFor(() => expect(screen.getAllByTestId('recording-row')[0]!.getAttribute('data-state')).toBe('stopped'), {
      timeout: 6000,
    });
  });

  it('asks before deleting a recording under way when Stop keeps it', async () => {
    const f = setup([rec({ id: 'live', state: 'recording', finished_at: null, expires_at: null })], [], { ...INFO, stop: true });
    fireEvent.click(await screen.findByRole('button', { name: 'Stop and delete' }));
    const d = screen.getByRole('dialog', { name: 'Stop and delete this recording?' });
    expect(d.textContent).toContain("What's recorded so far of Evening News is deleted.");
    fireEvent.click(within(d).getByRole('button', { name: 'Keep recording' }));
    expect(f.calls.some((c) => c.method === 'DELETE')).toBe(false);
  });

  it('asks before stopping another member’s recording', async () => {
    const owner = { id: 'u2', username: 'maya' };
    const f = setup([rec({ id: 'live', state: 'recording', mine: false, owner, finished_at: null, expires_at: null })], [], { ...INFO, stop: true });
    fireEvent.click(await screen.findByRole('button', { name: 'Stop recording' }));
    const d = screen.getByRole('dialog', { name: 'Stop this recording?' });
    expect(d.textContent).toContain('maya scheduled this. This change affects everyone.');
    fireEvent.click(within(d).getByRole('button', { name: 'Stop recording' }));
    await waitFor(() => expect(f.calls.some((c) => c.method === 'POST' && c.url.endsWith('/recordings/live/stop'))).toBe(true));
  });

  it('keeps a single Stop, which deletes, on an older server', async () => {
    setup([rec({ id: 'live', state: 'recording', finished_at: null, expires_at: null })], []);
    const row = (await screen.findAllByTestId('recording-row'))[0]!;
    expect(within(row).getAllByRole('button').map((b) => b.textContent)).toEqual(['Stop and delete']);
  });

  it('says why a series rule records nothing new', async () => {
    setup([], [SERIES, { ...SERIES, id: 's2', title: 'Late Show', problem: 'channel_gone' }]);
    const rows = await screen.findAllByTestId('series-row');
    expect(within(rows[0]!).queryByTestId('series-problem')).toBeNull();
    expect(within(rows[1]!).getByTestId('series-problem').textContent).toContain('Channel gone');
  });

  it('keeps a scheduled recording on Escape and cancels only on confirmation', async () => {
    const f = setup([rec({ state: 'scheduled' })]);
    const button = await screen.findByRole('button', { name: 'Cancel recording' });
    button.focus();
    fireEvent.click(button);
    const d = screen.getByRole('dialog', { name: 'Cancel this recording?' });
    expect(d.textContent).toContain("Evening News won't be recorded.");
    expect(document.activeElement).toBe(within(d).getByRole('button', { name: 'Keep' }));
    fireEvent.keyDown(d, { key: 'Escape' });
    expect(document.activeElement).toBe(button);
    expect(f.calls.some((c) => c.method === 'DELETE')).toBe(false);
    fireEvent.click(button);
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel recording' }));
    await waitFor(() => expect(screen.queryByTestId('recording-row')).toBeNull());
    expect(f.calls.filter((c) => c.method === 'DELETE').map((c) => c.url)).toEqual(['/api/v1/recordings/r?only=scheduled']);
  });

  it('asks before canceling a series rule', async () => {
    const f = setup([]);
    fireEvent.click(await screen.findByRole('button', { name: 'Cancel rule' }));
    const dialog = screen.getByRole('dialog', { name: 'Cancel recording rule?' });
    expect(dialog.textContent).toContain('Upcoming recordings of Evening News will be canceled. Episodes already recorded stay.');
    expect(document.activeElement).toBe(within(dialog).getByRole('button', { name: 'Keep rule' }));
    expect(f.calls.some((c) => c.method === 'DELETE')).toBe(false);
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel rule' }));
    await waitFor(() => expect(screen.queryByTestId('series-row')).toBeNull());
  });
});
