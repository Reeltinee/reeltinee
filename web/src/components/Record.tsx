// The record buttons of a guide program, shared by the guide's details
// panel and the player's now/next: Record, Record all episodes, and Cancel or
// Cancel rule once it will record. They show only when the DVR is on, the
// caller may record and the channel can be recorded (the server's
// recordable). What the server says (a conflict, a quota) shows beside them.

import { useState } from 'preact/hooks';
import { api, ApiError, type Client, errorMessage } from '../api/client';
import { deleteRecording, deleteSeries, scheduleRecording, stopRecording } from '../api/dvr';
import type { DVRInfo, Programme, ProgrammeRecording, Recording, RecordingSeries } from '../api/types';
import { type MarkChange, recordableAt, scheduledBy, stateLabel, upcoming } from '../lib/dvr';
import { forgetGets, useGet } from '../lib/hooks';
import { allowed, onKidsProfile } from '../lib/profiles';
import { useSession } from '../lib/session';
import { Link } from '../lib/router';
import { removalAction, useDVRConfirmation } from './DVRConfirmation';
import { Badge, BTN_SMALL, playHref } from './ui';

/** GET /dvr, refreshed on entry; undefined until it answers or while the DVR can't be asked. */
export function useDVR(client: Client = api, enabled = true): DVRInfo | undefined {
  return useGet<DVRInfo>(enabled ? '/dvr' : null, undefined, client, { fresh: true }).data;
}

/** Kids can play recordings, but cannot change the DVR even on a shared account. */
export function useMayRecord(info: DVRInfo | undefined) {
  const { me } = useSession();
  return !!info?.enabled && info.can_record && !me?.kids && !onKidsProfile(me) && allowed(me, 'record');
}

/** The red dot of a program that will record, or is recording. */
export function RecordDot({ mark }: { mark: ProgrammeRecording | undefined }) {
  if (!upcoming(mark)) return null;
  const now = mark!.state === 'recording';
  return (
    <span
      data-testid="record-dot"
      class={'inline-block w-2 h-2 rounded-full bg-red-500 mr-1.5 align-middle' + (now ? ' animate-pulse' : '')}
      title={now ? 'Recording' : mark!.series ? 'Recurring recording' : 'Will record'}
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
  sheet = false,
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
  /** The phone sheet also offers playback and the full set of DVR choices. */
  sheet?: boolean;
  client?: Client;
}) {
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState<{ text: string; bad: boolean } | null>(null);
  const [shared, setShared] = useState(true);
  const { ask, dialog } = useDVRConfirmation();
  // A guide mark names the recording or rule. The DVR lists carry ownership and permissions:
  // asked afresh, but shared for a while by the next programmes the hero shows (forgotten at a change, below).
  const recs = useGet<{ recordings: Recording[] }>(mark?.id ? '/recordings' : null, undefined, client, DVR_LISTS);
  const rules = useGet<{ series: RecordingSeries[] }>(mark?.series ? '/recording-series' : null, undefined, client, DVR_LISTS);
  const recording = recs.data?.recordings?.find((r) => r.id === mark?.id);
  const rule = rules.data?.series?.find((s) => s.id === mark?.series);
  // The guide can stay open across an airing boundary. Use the more recent
  // DVR answer for both the question and the request it authorizes.
  const state = recording?.state ?? mark?.state;
  const retryRecording = mark?.id && !recs.loading && (recs.error || !recording);
  const retryRule = mark?.series && !rules.loading && (rules.error || !rule);
  const attribution = [...new Set([scheduledBy(recording), scheduledBy(rule)].filter(Boolean))];
  const mayRecord = useMayRecord(info);
  const canSchedule = mayRecord && recordable;
  if (!mark && !canSchedule) return null;

  const run = async (f: () => Promise<string>) => {
    setBusy(true);
    setNote(null);
    try {
      setNote({ text: await f(), bad: false });
    } catch (e) {
      if (e instanceof ApiError && e.code === 'recording_started') recs.reload();
      setNote({ text: errorMessage(e), bad: true });
    } finally {
      forgetDVRLists(client);
      setBusy(false);
    }
  };
  const schedule = (series?: 'all' | 'new') =>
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
      return warn || (r.recording?.state === 'recording' ? 'Recording now' : 'Recording scheduled');
    });
  const cancel = (id: string, state: Recording['state'], keep: boolean) =>
    run(async () => {
      if (keep) {
        // The server stops it and keeps what was recorded.
        const got = await stopRecording(id, client);
        recs.reload();
        onChange({ kind: 'airing', channel, start: programme.start, mark: { id: got.id, state: got.state } });
        return got.state === 'recording' ? 'Stopping; what was recorded is kept.' : 'Stopped; what was recorded is kept.';
      }
      await deleteRecording(id, state, client);
      onChange({ kind: 'airing', channel, start: programme.start, mark: null });
      return state === 'recording' ? 'Stopped and deleted.' : state === 'scheduled' ? 'Canceled.' : 'Deleted.';
    });
  const stopSeries = (id: string) =>
    run(async () => {
      await deleteSeries(id, client);
      onChange({ kind: 'series', channel, title: programme.title, id: null });
      return 'Rule canceled. Recorded episodes stay.';
    });

  const open = recordableAt(programme, now);
  const buttons = [];
  const removeClass = sheet ? 'btn btn-danger h-11' : buttonClass;
  if (sheet && recording?.item) {
    buttons.push(
      <Link key="play" href={playHref(recording.item, recording.played ? 0 : (recording.position_ms ?? 0))} class={buttonClass}>
        Play
      </Link>,
    );
  }
  if (mayRecord && mark?.series && rule?.can_delete === true) {
    const id = mark.series;
    buttons.push(
      <button key="seriesCancel" type="button" class={removeClass} disabled={busy || rules.loading || !rule || !!rules.error}
        onClick={() => ask({ action: 'Cancel rule', name: programme.title, entry: rule, run: () => void stopSeries(id) })}>
        Cancel rule
      </button>,
    );
  }
  if (mayRecord && mark?.id && state && state !== 'series' && recording?.can_delete === true && (sheet || (!mark.series && upcoming(mark)))) {
    const id = mark.id;
    const canKeep = state === 'recording' && info?.stop;
    const action = removalAction(state);
    if (canKeep) {
      buttons.push(
        <button key="keep" type="button" class={buttonClass} disabled={busy || recs.loading || !recording || !!recs.error}
          onClick={() => ask({ action: 'Stop recording', name: programme.title, entry: recording, run: () => void cancel(id, state, true) })}>
          Stop recording
        </button>,
      );
    }
    if (!canKeep || sheet) {
      buttons.push(
        <button key="remove" type="button" class={removeClass} disabled={busy || recs.loading || !recording || !!recs.error}
          onClick={() => ask({ action, name: programme.title, entry: recording, run: () => void cancel(id, state, false) })}>
          {action}
        </button>,
      );
    }
  }
  if (!mark && canSchedule && open) {
    buttons.push(
      <button key="rec" type="button" class={buttonClass} data-record="" disabled={busy} onClick={() => void schedule()}>
        <span class="inline-block w-2 h-2 rounded-full bg-red-500 mr-1.5" aria-hidden="true" />
        Record
      </button>,
    );
    if (info?.series) {
      buttons.push(
        <button key="series" type="button" class={buttonClass} disabled={busy} onClick={() => void schedule('all')}>
          Record all episodes
        </button>,
      );
      if (sheet) {
        buttons.push(
          <button key="new" type="button" class={buttonClass} disabled={busy} onClick={() => void schedule('new')}>
            Record new episodes
          </button>,
        );
      }
    }
  }
  if (!buttons.length && !mark && !note) return null;

  return (
    <div class={'flex flex-wrap items-center gap-2 ' + cls} data-testid="record-controls">
      {state && (
        <Badge tone={upcoming({ state }) ? 'red' : 'gray'} class="text-[11px]">
          {stateLabel(state)}
        </Badge>
      )}
      {attribution.map((by) => <span key={by} class="text-xs text-gray-300">{by}</span>)}
      {buttons}
      {(retryRecording || retryRule) && (
        <span class="text-sm text-gray-300" role="alert">
          Couldn't check the recording details.{' '}
          <button type="button" class="underline min-h-11" onClick={() => {
            if (retryRecording) recs.reload();
            if (retryRule) rules.reload();
          }}>Try again</button>
        </span>
      )}
      {dialog}
      {!mark && open && info?.choose_visibility && (
        <label class={sheet ? 'min-h-11 flex items-center gap-2 text-sm' : 'text-xs text-gray-300 flex items-center gap-1'}>
          <input type="checkbox" checked={shared} onChange={(e) => setShared((e.target as HTMLInputElement).checked)} />
          Shared
        </label>
      )}
      <span role="status" class={note ? 'text-sm ' + (note.bad ? 'text-red-300' : 'text-gray-300') : 'sr-only'}>
        {note?.text}
      </span>
    </div>
  );
}
