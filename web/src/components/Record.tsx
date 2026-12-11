// The record buttons of a guide program, shared by the guide's details
// panel and the player's now/next: Record, Record series, and Cancel or
// Stop series once it will record. They show only when the DVR is on, the
// caller may record and the channel can be recorded (the server's
// recordable). What the server says (a conflict, a quota) shows beside them.

import { useState } from 'preact/hooks';
import { api, type Client, errorMessage } from '../api/client';
import { deleteRecording, deleteSeries, scheduleRecording, stopRecording } from '../api/dvr';
import type { DVRInfo, Programme, ProgrammeRecording, Recording, RecordingSeries } from '../api/types';
import { type MarkChange, recordableAt, scheduledBy, sharedDVRConfirmation, stateLabel, upcoming } from '../lib/dvr';
import { forgetGets, useGet } from '../lib/hooks';
import { ChoiceDialog } from './ChoiceDialog';
import { Badge, BTN_SMALL } from './ui';

/** GET /dvr, remembered across pages; undefined until it answers or while the DVR can't be asked. */
export function useDVR(client: Client = api, enabled = true): DVRInfo | undefined {
  return useGet<DVRInfo>(enabled ? '/dvr' : null, undefined, client).data;
}

/** The red dot of a program that will record, or is recording. */
export function RecordDot({ mark }: { mark: ProgrammeRecording | undefined }) {
  if (!upcoming(mark)) return null;
  const now = mark!.state === 'recording';
  return (
    <span
      data-testid="record-dot"
      class={'inline-block w-2 h-2 rounded-full bg-red-500 mr-1.5 align-middle' + (now ? ' animate-pulse' : '')}
      title={now ? 'Recording' : mark!.series ? 'Series recording' : 'Will record'}
      aria-hidden="true"
    />
  );
}

/** The DVR lists as RecordControls asks them: fresh, but one answer serves the hero's next programmes for 30 s. */
const DVR_LISTS = { fresh: true, reuseMs: 30_000 };

/** Drops the remembered DVR lists after a schedule or cancel, here or on the Recordings page. */
export function forgetDVRLists(client: Client = api): void {
  forgetGets(client, '/recordings');
  forgetGets(client, '/recording-series');
}

export function RecordControls({
  info,
  channel,
  recordable,
  programme,
  mark,
  now,
  onChange,
  class: cls = '',
  buttonClass = BTN_SMALL,
  client = api,
}: {
  info: DVRInfo | undefined;
  channel: string;
  recordable: boolean | undefined;
  programme: Programme;
  mark: ProgrammeRecording | undefined;
  now: number;
  onChange: (c: MarkChange) => void;
  class?: string;
  /** The buttons' look: small ones in a panel, the hero's larger ones in the guide. */
  buttonClass?: string;
  client?: Client;
}) {
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState<{ text: string; bad: boolean } | null>(null);
  const [shared, setShared] = useState(true);
  const [confirm, setConfirm] = useState<{ title: string; action: string; run: () => void }>();
  // A guide mark names the recording or rule. The DVR lists carry ownership and permissions:
  // asked afresh, but shared for a while by the next programmes the hero shows (forgotten at a change, below).
  const recs = useGet<{ recordings: Recording[] }>(mark?.id ? '/recordings' : null, undefined, client, DVR_LISTS);
  const rules = useGet<{ series: RecordingSeries[] }>(mark?.series ? '/recording-series' : null, undefined, client, DVR_LISTS);
  const recording = recs.data?.recordings?.find((r) => r.id === mark?.id);
  const rule = rules.data?.series?.find((s) => s.id === mark?.series);
  const target = mark?.series ? rule : recording;
  const attribution = [...new Set([scheduledBy(recording), scheduledBy(rule)].filter(Boolean))];
  const canSchedule = !!info?.enabled && info.can_record && recordable;
  if (!mark && !canSchedule) return null;

  const run = async (f: () => Promise<string>) => {
    setBusy(true);
    setNote(null);
    try {
      setNote({ text: await f(), bad: false });
    } catch (e) {
      setNote({ text: errorMessage(e), bad: true });
    } finally {
      forgetDVRLists(client);
      setBusy(false);
    }
  };
  const schedule = (series?: 'all') =>
    run(async () => {
      const r = await scheduleRecording(
        { channel, start: programme.start, series, shared: info?.choose_visibility ? shared : undefined },
        client,
      );
      if (r.series) onChange({ kind: 'series', channel, title: programme.title, id: r.series.id });
      if (r.recording) {
        onChange({ kind: 'airing', channel, start: programme.start, mark: { id: r.recording.id, state: r.recording.state } });
      }
      const warn = (r.warnings ?? []).map((w) => w.message).join(' ');
      return warn || (series ? 'Recording every airing.' : r.recording?.state === 'recording' ? 'Recording now.' : 'Will record.');
    });
  const cancel = (id: string) =>
    run(async () => {
      if (mark?.state === 'recording' && info?.stop) {
        // The server stops it and keeps what was recorded.
        const got = await stopRecording(id, client);
        onChange({ kind: 'airing', channel, start: programme.start, mark: { id: got.id, state: got.state } });
        return got.state === 'recording' ? 'Stopping; what was recorded is kept.' : 'Stopped; what was recorded is kept.';
      }
      await deleteRecording(id, client);
      onChange({ kind: 'airing', channel, start: programme.start, mark: null });
      return mark?.state === 'recording' ? 'Stopped and deleted.' : 'Canceled.';
    });
  const stopSeries = (id: string) =>
    run(async () => {
      await deleteSeries(id, client);
      onChange({ kind: 'series', channel, title: programme.title, id: null });
      return 'Series stopped; recorded episodes stay.';
    });

  const askCancel = (id: string, series: boolean) => {
    const action = series ? 'Stop series' : mark?.state === 'recording' ? 'Stop recording' : 'Cancel recording';
    const perform = () => void (series ? stopSeries(id) : cancel(id));
    const title = target ? sharedDVRConfirmation(target, 'Cancel') : '';
    if (title) setConfirm({ title, action, run: perform });
    else perform();
  };

  // Until the lists answer, offer it as before: the server refuses what the member may not delete.
  const canDelete = target?.can_delete ?? true;
  const open = recordableAt(programme, now);
  const buttons = [];
  if (mark?.series && canDelete) {
    buttons.push(
      <button key="stop" type="button" class={buttonClass} disabled={busy} onClick={() => askCancel(mark.series!, true)}>
        Stop series
      </button>,
    );
  } else if (!mark?.series && mark?.id && canDelete && upcoming(mark)) {
    buttons.push(
      <button key="cancel" type="button" class={buttonClass} disabled={busy} onClick={() => askCancel(mark.id!, false)}>
        {mark.state === 'recording' ? 'Stop recording' : 'Cancel recording'}
      </button>,
    );
  } else if (!mark && canSchedule && open) {
    buttons.push(
      <button key="rec" type="button" class={buttonClass} data-record="" disabled={busy} onClick={() => void schedule()}>
        <span class="inline-block w-2 h-2 rounded-full bg-red-500 mr-1.5" aria-hidden="true" />
        Record
      </button>,
    );
    if (info?.series) {
      buttons.push(
        <button key="series" type="button" class={buttonClass} disabled={busy} onClick={() => void schedule('all')}>
          Record series
        </button>,
      );
    }
  }
  if (!buttons.length && !mark && !note) return null;

  return (
    <div class={'flex flex-wrap items-center gap-2 ' + cls} data-testid="record-controls">
      {mark && (
        <Badge tone={upcoming(mark) ? 'red' : 'gray'} class="text-[11px]">
          {stateLabel(mark.state)}
        </Badge>
      )}
      {attribution.map((by) => <span key={by} class="text-xs text-gray-300">{by}</span>)}
      {buttons}
      {confirm && (
        <ChoiceDialog
          title={confirm.title}
          primary="Cancel"
          secondary={confirm.action}
          onPrimary={() => setConfirm(undefined)}
          onSecondary={() => {
            setConfirm(undefined);
            confirm.run();
          }}
        />
      )}
      {!mark && open && info?.choose_visibility && (
        <label class="text-xs text-gray-300 flex items-center gap-1">
          <input type="checkbox" checked={shared} onChange={(e) => setShared((e.target as HTMLInputElement).checked)} />
          Shared
        </label>
      )}
      {note && (
        <span role="status" class={'text-xs ' + (note.bad ? 'text-red-300' : 'text-gray-300')}>
          {note.text}
        </span>
      )}
    </div>
  );
}
