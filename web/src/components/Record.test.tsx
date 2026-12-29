import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { DVRInfo, Programme, ProgrammeRecording } from '../api/types';
import type { MarkChange } from '../lib/dvr';
import { json, noContent, routedFetch } from '../test/fakes';
import { SessionContext } from '../lib/session';
import { fixtures } from '../test/profiles';
import { RecordControls } from './Record';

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
  scheduled: 0,
};
const NOW = Date.parse('2026-11-17T19:00:00Z');
const PROG: Programme = { start: '2026-11-17T20:00:00Z', stop: '2026-11-17T21:00:00Z', title: 'Evening News' };

function setup(opts: { info?: DVRInfo; mark?: ProgrammeRecording; recordable?: boolean; post?: () => Response } = {}) {
  const changes: MarkChange[] = [];
  const f = routedFetch({
    'GET /api/v1/recordings': () => json(200, { recordings: [{ id: opts.mark?.id, mine: true, can_delete: true }] }),
    'GET /api/v1/recording-series': () => json(200, { series: [{ id: opts.mark?.series, mine: true, can_delete: true }] }),
    'POST /api/v1/recordings': opts.post ?? (() => json(201, { recording: { id: 'r1', state: 'scheduled' }, warnings: [] })),
    'DELETE /api/v1/recordings/*': () => noContent(),
    'POST /api/v1/recordings/*': () => json(200, { id: 'r1', state: 'stopped' }),
    'DELETE /api/v1/recording-series/*': () => noContent(),
  });
  render(
    <RecordControls
      info={opts.info ?? INFO}
      channel="ch1"
      recordable={opts.recordable ?? true}
      programme={PROG}
      mark={opts.mark}
      now={NOW}
      onChange={(c) => changes.push(c)}
      client={f.client}
    />,
  );
  return { f, changes };
}

afterEach(() => {
  act(() => cleanup());
  vi.restoreAllMocks();
});

describe('RecordControls', () => {
  it('shows nothing when the DVR is off, the caller may not record or the channel cannot', () => {
    setup({ info: { ...INFO, enabled: false } });
    expect(screen.queryByRole('button')).toBeNull();
    cleanup();
    setup({ info: { ...INFO, can_record: false } });
    expect(screen.queryByRole('button')).toBeNull();
    cleanup();
    setup({ recordable: false });
    expect(screen.queryByRole('button')).toBeNull();
  });

  it.each([fixtures.meKids(), fixtures.meWithoutRecord(), null])('keeps Play and hides all changes for $profile.name without record permission', async (me) => {
    const f = routedFetch({
      'GET /api/v1/recordings': () => json(200, { recordings: [{ id: 'r', state: 'completed', item: 'tv:done', can_delete: true }] }),
      'GET /api/v1/recording-series': () => json(200, { series: [{ id: 's', can_delete: true }] }),
    });
    const props = { sheet: true, info: { ...INFO, can_record: !!me, choose_visibility: true, stop: true }, channel: 'ch1',
      recordable: true, programme: PROG, now: NOW, client: f.client, onChange: vi.fn() };
    render(<SessionContext.Provider value={{ me, server: null, setMe: () => {}, signOut: async () => {} }}>
      <RecordControls {...props} mark={undefined} />
      <RecordControls {...props} mark={{ id: 'r', state: 'completed', series: 's' }} />
    </SessionContext.Provider>);
    expect((await screen.findByRole('link', { name: 'Play' })).getAttribute('href')).toBe('/play/tv%3Adone?start=0');
    expect(screen.queryByRole('button')).toBeNull();
    expect(screen.queryByRole('checkbox')).toBeNull();
  });

  it('records a program and reports the new mark', async () => {
    const { f, changes } = setup();
    fireEvent.click(screen.getByRole('button', { name: 'Record' }));
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Recording scheduled'));
    expect(f.calls[0]!.body).toEqual({ channel: 'ch1', start: PROG.start });
    expect(changes).toEqual([{ kind: 'airing', channel: 'ch1', start: PROG.start, mark: { id: 'r1', state: 'scheduled' } }]);
  });

  it("records a series, and shows the server's warnings", async () => {
    const { f, changes } = setup({
      post: () => json(201, { series: { id: 's1' }, warnings: [{ code: 'conflict', message: 'Two other recordings overlap.' }] }),
    });
    fireEvent.click(screen.getByRole('button', { name: 'Record all episodes' }));
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Two other recordings overlap.'));
    expect(f.calls[0]!.body).toEqual({ channel: 'ch1', start: PROG.start, series: 'all' });
    expect(changes).toEqual([{ kind: 'series', channel: 'ch1', title: 'Evening News', id: 's1' }]);
  });

  it('shows a refusal', async () => {
    setup({ post: () => json(409, { error: { code: 'quota', message: 'You have 10 recordings scheduled, your limit.' } }) });
    fireEvent.click(screen.getByRole('button', { name: 'Record' }));
    await waitFor(() => expect(screen.getByRole('status').textContent).toContain('limit'));
  });

  it('asks who sees it when the server lets each recording choose', async () => {
    const { f } = setup({ info: { ...INFO, choose_visibility: true } });
    fireEvent.click(screen.getByRole('checkbox', { name: 'Shared' }));
    fireEvent.click(screen.getByRole('button', { name: 'Record' }));
    await waitFor(() => expect(f.calls).toHaveLength(1));
    expect(f.calls[0]!.body).toEqual({ channel: 'ch1', start: PROG.start, shared: false });
  });

  it('requires explicit delete permission for both an airing and its rule', async () => {
    const f = routedFetch({
      'GET /api/v1/recordings': () => json(200, { recordings: [{ id: 'r', item: 'tv:done', state: 'recording', mine: true }] }),
      'GET /api/v1/recording-series': () => json(200, { series: [{ id: 's', mine: true }] }),
    });
    render(<RecordControls sheet info={{ ...INFO, stop: true }} channel="ch1" recordable programme={PROG}
      mark={{ id: 'r', series: 's', state: 'recording' }} now={NOW} client={f.client} onChange={vi.fn()} />);
    await screen.findByRole('link', { name: 'Play' });
    expect(screen.queryByRole('button')).toBeNull();
  });

  it('cancels a scheduled recording', async () => {
    const { f, changes } = setup({ mark: { id: 'r9', state: 'scheduled' } });
    expect(screen.queryByRole('button', { name: 'Record' })).toBeNull();
    await act(async () => {});
    fireEvent.click(await screen.findByRole('button', { name: 'Cancel recording' }));
    expect(f.calls.some((c) => c.method === 'DELETE' || c.method === 'POST')).toBe(false);
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel recording' }));
    await waitFor(() => expect(changes).toHaveLength(1));
    const del = f.calls.find((c) => c.method === 'DELETE');
    expect(del?.url).toBe('/api/v1/recordings/r9?only=scheduled');
    expect(changes[0]).toEqual({ kind: 'airing', channel: 'ch1', start: PROG.start, mark: null });
  });

  it('stops a recording under way and keeps it, on a server that can', async () => {
    const { f, changes } = setup({ info: { ...INFO, stop: true }, mark: { id: 'r1', state: 'recording' } });
    await act(async () => {});
    fireEvent.click(await screen.findByRole('button', { name: 'Stop recording' }));
    expect(f.calls.some((c) => c.method === 'DELETE' || c.method === 'POST')).toBe(false);
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Stop recording' }));
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Stopped; what was recorded is kept.'));
    expect(f.calls.some((c) => c.method === 'POST' && c.url.endsWith('/recordings/r1/stop'))).toBe(true);
    expect(f.calls.some((c) => c.method === 'DELETE')).toBe(false);
    expect(changes).toEqual([{ kind: 'airing', channel: 'ch1', start: PROG.start, mark: { id: 'r1', state: 'stopped' } }]);
  });

  it('says a recording under way was deleted, on a server that can only delete', async () => {
    const { f } = setup({ mark: { id: 'r1', state: 'recording' } });
    await act(async () => {});
    fireEvent.click(await screen.findByRole('button', { name: 'Stop and delete' }));
    expect(f.calls.some((c) => c.method === 'DELETE' || c.method === 'POST')).toBe(false);
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Stop and delete' }));
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Stopped and deleted.'));
    expect(f.calls.some((c) => c.method === 'DELETE')).toBe(true);
  });

  it("asks for the DVR lists once for the hero's next programmes, and again after a change", async () => {
    const f = routedFetch({
      'GET /api/v1/recordings': () => json(200, { recordings: [{ id: 'r9', state: 'scheduled', can_delete: true }] }),
      'DELETE /api/v1/recordings/*': () => noContent(),
    });
    const hero = (start: string) => (
      <RecordControls
        key={start}
        info={INFO}
        channel="ch1"
        recordable
        programme={{ ...PROG, start }}
        mark={{ id: 'r9', state: 'scheduled' }}
        now={NOW}
        onChange={() => {}}
        client={f.client}
      />
    );
    const gets = () => f.calls.filter((c) => c.method === 'GET' && c.url.includes('/recordings')).length;
    const { rerender } = render(hero('2026-11-17T20:00:00Z'));
    await waitFor(() => expect(gets()).toBe(1));
    rerender(hero('2026-11-17T21:00:00Z'));
    rerender(hero('2026-11-17T22:00:00Z'));
    await act(async () => {});
    expect(gets()).toBe(1);
    fireEvent.click(await screen.findByRole('button', { name: 'Cancel recording' }));
    expect(f.calls.some((c) => c.method === 'DELETE' || c.method === 'POST')).toBe(false);
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel recording' }));
    await waitFor(() => expect(f.calls.some((c) => c.method === 'DELETE')).toBe(true));
    await act(async () => {});
    rerender(hero('2026-11-17T23:00:00Z'));
    await waitFor(() => expect(gets()).toBe(2));
  });

  it('refreshes an outdated guide mark when the airing starts during confirmation', async () => {
    let started = false;
    const f = routedFetch({
      'GET /api/v1/recordings': () => json(200, { recordings: [
        { id: 'r1', state: started ? 'recording' : 'scheduled', mine: true, can_delete: true },
      ] }),
      'DELETE /api/v1/recordings/*': () => {
        started = true;
        return json(409, { error: { code: 'recording_started', message: 'Already started' } });
      },
    });
    render(
      <RecordControls sheet info={{ ...INFO, stop: true }} channel="ch1" recordable programme={PROG}
        mark={{ id: 'r1', state: 'scheduled' }} now={NOW} onChange={() => {}} client={f.client} />,
    );
    await act(async () => {});
    fireEvent.click(await screen.findByRole('button', { name: 'Cancel recording' }));
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel recording' }));
    await screen.findByRole('button', { name: 'Stop recording' });
    expect(screen.getByRole('button', { name: 'Stop and delete' })).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Cancel recording' })).toBeNull();
    expect(f.calls.filter((c) => c.method === 'DELETE').map((c) => c.url)).toEqual(['/api/v1/recordings/r1?only=scheduled']);
  });

  it.each(['recording', 'series'])('waits for %s ownership and retries before asking', async (kind) => {
    const series = kind === 'series';
    const mark: ProgrammeRecording = series ? { series: 's1', state: 'series' } : { id: 'r1', state: 'scheduled' };
    const entry = { id: series ? 's1' : 'r1', can_delete: true, mine: false, owner: { username: 'maya' } };
    let attempts = 0;
    const f = routedFetch({
      'GET /api/v1/*': () => ++attempts === 1 ? json(503, {}) : json(200, series ? { series: [entry] } : { recordings: [entry] }),
    });
    render(
      <RecordControls info={INFO} channel="ch1" recordable programme={PROG} mark={mark}
        now={NOW} onChange={() => {}} client={f.client} />,
    );
    const retry = await screen.findByRole('button', { name: 'Try again' });
    const name = series ? 'Cancel rule' : 'Cancel recording';
    expect(screen.queryByRole('button', { name })).toBeNull();
    fireEvent.click(retry);
    const action = await screen.findByRole('button', { name });
    fireEvent.click(action);
    expect(screen.getByRole('dialog').textContent).toContain('maya scheduled this. This change affects everyone.');
    expect(f.calls.every((c) => c.method === 'GET')).toBe(true);
  });

  it('stops a series rule', async () => {
    const { f, changes } = setup({ mark: { state: 'series', series: 's1' } });
    await act(async () => {});
    fireEvent.click(await screen.findByRole('button', { name: 'Cancel rule' }));
    expect(f.calls.some((c) => c.method === 'DELETE' || c.method === 'POST')).toBe(false);
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel rule' }));
    await waitFor(() => expect(changes).toHaveLength(1));
    expect(f.calls.find((c) => c.method === 'DELETE')?.url).toContain('/recording-series/s1');
    expect(changes[0]).toEqual({ kind: 'series', channel: 'ch1', title: 'Evening News', id: null });
  });
});
