// The record buttons of a guide programme, shared by the guide's details
// panel and the player's now/next: Record, Record series, and Cancel or
// Stop series once it will record. They show only when the DVR is on, the
// caller may record and the channel can be recorded (the server's
// recordable). What the server says (a conflict, a quota) shows beside them.

import { useState } from 'preact/hooks';
import { api, type Client, errorMessage } from '../api/client';
import { deleteRecording, deleteSeries, scheduleRecording } from '../api/dvr';
import type { DVRInfo, Programme, ProgrammeRecording } from '../api/types';
import { type MarkChange, recordableAt, stateLabel, upcoming } from '../lib/dvr';
import { useGet } from '../lib/hooks';
import { Badge, BTN_SMALL } from './ui';

/** GET /dvr, remembered across pages; undefined until it answers or while the DVR can't be asked. */
export function useDVR(client: Client = api, enabled = true): DVRInfo | undefined {
  return useGet<DVRInfo>(enabled ? '/dvr' : null, undefined, client).data;
}

/** The red dot of a programme that will record, or is recording. */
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
  if (!info?.enabled || !info.can_record || !recordable) return null;

  const run = async (f: () => Promise<string>) => {
    setBusy(true);
    setNote(null);
    try {
      setNote({ text: await f(), bad: false });
    } catch (e) {
      setNote({ text: errorMessage(e), bad: true });
    } finally {
      setBusy(false);
    }
  };
  const schedule = (series?: 'all') =>
    run(async () => {
      const r = await scheduleRecording(
        { channel, start: programme.start, series, shared: info.choose_visibility ? shared : undefined },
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
      await deleteRecording(id, client);
      onChange({ kind: 'airing', channel, start: programme.start, mark: null });
      return mark?.state === 'recording' ? 'Stopped; what was recorded is kept.' : 'Cancelled.';
    });
  const stopSeries = (id: string) =>
    run(async () => {
      await deleteSeries(id, client);
      onChange({ kind: 'series', channel, title: programme.title, id: null });
      return 'Series stopped; recorded episodes stay.';
    });

  const open = recordableAt(programme, now);
  const buttons = [];
  if (mark?.series) {
    buttons.push(
      <button key="stop" type="button" class={buttonClass} disabled={busy} onClick={() => void stopSeries(mark.series!)}>
        Stop series
      </button>,
    );
  } else if (mark?.id && upcoming(mark)) {
    buttons.push(
      <button key="cancel" type="button" class={buttonClass} disabled={busy} onClick={() => void cancel(mark.id!)}>
        {mark.state === 'recording' ? 'Stop recording' : 'Cancel recording'}
      </button>,
    );
  } else if (!mark && open) {
    buttons.push(
      <button key="rec" type="button" class={buttonClass} data-record="" disabled={busy} onClick={() => void schedule()}>
        <span class="inline-block w-2 h-2 rounded-full bg-red-500 mr-1.5" aria-hidden="true" />
        Record
      </button>,
    );
    if (info.series) {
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
      {buttons}
      {!mark && open && info.choose_visibility && (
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
