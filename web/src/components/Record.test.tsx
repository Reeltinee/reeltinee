import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { DVRInfo, Programme, ProgrammeRecording } from '../api/types';
import type { MarkChange } from '../lib/dvr';
import { json, noContent, routedFetch } from '../test/fakes';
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
    'POST /api/v1/recordings': opts.post ?? (() => json(201, { recording: { id: 'r1', state: 'scheduled' }, warnings: [] })),
    'DELETE /api/v1/recordings/*': () => noContent(),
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

  it('records a program and reports the new mark', async () => {
    const { f, changes } = setup();
    fireEvent.click(screen.getByRole('button', { name: 'Record' }));
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Will record.'));
    expect(f.calls[0]!.body).toEqual({ channel: 'ch1', start: PROG.start });
    expect(changes).toEqual([{ kind: 'airing', channel: 'ch1', start: PROG.start, mark: { id: 'r1', state: 'scheduled' } }]);
  });

  it("records a series, and shows the server's warnings", async () => {
    const { f, changes } = setup({
      post: () => json(201, { series: { id: 's1' }, warnings: [{ code: 'conflict', message: 'Two other recordings overlap.' }] }),
    });
    fireEvent.click(screen.getByRole('button', { name: 'Record series' }));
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

  it('cancels a scheduled recording', async () => {
    const { f, changes } = setup({ mark: { id: 'r9', state: 'scheduled' } });
    expect(screen.queryByRole('button', { name: 'Record' })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Cancel recording' }));
    await waitFor(() => expect(changes).toHaveLength(1));
    const del = f.calls.find((c) => c.method === 'DELETE');
    expect(del?.url).toContain('/recordings/r9');
    expect(changes[0]).toEqual({ kind: 'airing', channel: 'ch1', start: PROG.start, mark: null });
  });

  it('stops a series rule', async () => {
    const { f, changes } = setup({ mark: { state: 'series', series: 's1' } });
    fireEvent.click(screen.getByRole('button', { name: 'Stop series' }));
    await waitFor(() => expect(changes).toHaveLength(1));
    expect(f.calls.find((c) => c.method === 'DELETE')?.url).toContain('/recording-series/s1');
    expect(changes[0]).toEqual({ kind: 'series', channel: 'ch1', title: 'Evening News', id: null });
  });
});
