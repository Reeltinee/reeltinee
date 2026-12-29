// Recordings (/recordings): the DVR's recordings the caller sees. Under
// way and scheduled first (soonest first), then the finished ones, newest
// first, each with Play (when there is something to play), Delete when the
// caller may (theirs, or any for an admin), Stop for one under way (it keeps
// what was recorded, on servers that can) and how long until the server's
// retention deletes it; then the series rules, with Cancel rule. Recording is done
// from the guide (and the player's now/next).

import { CardTitle } from '../components/CardTitle';
import { RecordingNotices } from '../components/Ready';
import { pageTitle } from '../brand/theme';
import { useEffect, useState } from 'preact/hooks';
import { api, type Client, errorMessage } from '../api/client';
import { deleteRecording, deleteSeries, listRecordings, listSeries, stopRecording } from '../api/dvr';
import type { DVRInfo, Recording, RecordingSeries } from '../api/types';
import { removalAction, useDVRConfirmation } from '../components/DVRConfirmation';
import { forgetDVRLists, useMayRecord } from '../components/Record';
import { Artwork, Badge, BTN_SMALL, ErrorBox, LINK, LiveTVTabs, NAV, PageTitle, PANEL, playHref } from '../components/ui';
import { expiresLabel, scheduledBy, stateLabel } from '../lib/dvr';
import { bytes, day } from '../lib/format';
import { timeRange } from '../lib/guide';
import { useClock, useGet } from '../lib/hooks';
import { Link } from '../lib/router';

/** How often the lists are asked for again while the page is open (a recording's state moves on its own). */
const REFRESH_MS = 60_000;

// How soon a recording asked to stop is looked at again while it still
// answers "recording".
const STOP_RECHECK_MS = 3000;

// Why a series rule records nothing new now (RecordingSeries.problem).
const SERIES_PROBLEMS: Record<NonNullable<RecordingSeries['problem']>, string> = {
  channel_gone: 'Channel gone: nothing new is recorded until it is back',
  no_guide: 'No guide for this channel: nothing new is recorded until it has one',
};

export function Recordings({ client = api, saved }: { client?: Client; saved?: DVRInfo }) {
  const access = useGet<DVRInfo>(saved ? null : '/dvr', undefined, client, { fresh: true });
  const dvr = saved ?? access.data;
  const mayRecord = useMayRecord(dvr);
  const [recs, setRecs] = useState<Recording[] | null>(null);
  const [rulesError, setRulesError] = useState('');
  const [series, setSeries] = useState<RecordingSeries[]>([]);
  const { ask, dialog } = useDVRConfirmation();
  const [error, setError] = useState('');
  const [tick, setTick] = useState(0);
  // Recordings asked to stop that still answer "recording": another server
  // stops them within moments.
  const [stopping, setStopping] = useState<ReadonlySet<string>>(new Set());
  const [now] = useClock(REFRESH_MS);

  useEffect(() => {
    document.title = pageTitle(saved ? 'Saved' : 'Recordings');
  }, []);

  useEffect(() => {
    if (access.loading) return;
    const ac = new AbortController();
    if (mayRecord && dvr?.series) {
      listSeries(client, ac.signal).then(rules => {
        if (ac.signal.aborted) return;
        setSeries(rules);
        setRulesError('');
      }).catch(() => {
        if (!ac.signal.aborted) setRulesError('Couldn’t load recording rules.');
      });
    }
    listRecordings(undefined, client, ac.signal)
      .then((r) => {
        if (ac.signal.aborted) return;
        setRecs(r);
        setError('');
      })
      .catch((e: unknown) => {
        if (ac.signal.aborted) return;
        setError(errorMessage(e));
        // A stop waiting on the list looks again.
        setRecs((list) => (list ? [...list] : list));
      });
    return () => ac.abort();
  }, [client, tick, now, mayRecord, dvr?.series, access.loading]);

  const remove = async (r: Recording) => {
    try {
      await deleteRecording(r.id, r.state, client);
      forgetDVRLists(client);
      setRecs((list) => list?.filter((x) => x.id !== r.id) ?? null);
      setTick((t) => t + 1);
    } catch (e) {
      setError(errorMessage(e));
    }
  };
  useEffect(() => {
    if (!recs || stopping.size === 0) return;
    const left = new Set([...stopping].filter((id) => recs.some((x) => x.id === id && x.state === 'recording')));
    if (left.size !== stopping.size) setStopping(left);
    if (left.size === 0) return;
    const t = setTimeout(() => setTick((n) => n + 1), STOP_RECHECK_MS);
    return () => clearTimeout(t);
  }, [recs, stopping]);
  const stopKeep = async (r: Recording) => {
    setStopping((s) => new Set(s).add(r.id));
    try {
      const got = await stopRecording(r.id, client);
      setRecs((list) => list?.map((x) => (x.id === r.id ? got : x)) ?? null);
      setTick((t) => t + 1);
    } catch (e) {
      setStopping((s) => new Set([...s].filter((id) => id !== r.id)));
      setError(errorMessage(e));
    }
  };
  const stop = async (s: RecordingSeries) => {
    try {
      await deleteSeries(s.id, client);
      forgetDVRLists(client);
      setSeries((list) => list.filter((x) => x.id !== s.id));
      setTick((t) => t + 1);
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  const askStopKeep = (r: Recording) =>
    ask({ action: 'Stop recording', name: r.title, entry: r, run: () => void stopKeep(r) });
  const askRemove = (r: Recording) =>
    ask({ action: removalAction(r.state), name: r.title, entry: r, run: () => void remove(r) });
  const askStop = (s: RecordingSeries) =>
    ask({ action: 'Cancel rule', name: s.title, entry: s, run: () => void stop(s) });

  const ahead = (recs ?? []).filter((r) => r.state === 'scheduled' || r.state === 'recording');
  ahead.sort((a, b) => Date.parse(a.start) - Date.parse(b.start));
  const done = (recs ?? []).filter((r) => r.state !== 'scheduled' && r.state !== 'recording');
  done.sort((a, b) => Date.parse(b.programme_start) - Date.parse(a.programme_start));

  return (
    <div class={saved ? "pb-8" : "live-page pb-8"}>
      {dialog}
      {!saved && <div class="live-head">
        <PageTitle class="mr-auto">Live TV</PageTitle>
        <LiveTVTabs at="recordings" recordings />
      </div>}
      <div>
      <h2 class="sr-only">Recordings</h2>
      {!saved && dvr?.enabled && <RecordingNotices client={client} />}
      <ErrorBox class="mb-3" retry={access.reload}>{access.error}</ErrorBox>
      {dvr && !dvr.enabled && <p class="text-gray-400 mb-4">The DVR is off. An admin can turn it on in Settings, under DVR.</p>}
      {mayRecord && dvr && <p class="text-sm text-gray-400 mb-4">
        Record from the{' '}
        <Link href="/channels" class={LINK}>
          guide
        </Link>
        .{dvr.retention_days > 0 && ` Recordings are deleted ${dvr.retention_days} day${dvr.retention_days === 1 ? '' : 's'} after they finish.`}
        {dvr.quota_recordings > 0 && ` You have ${dvr.scheduled} of ${dvr.quota_recordings} recording${dvr.quota_recordings === 1 ? '' : 's'} scheduled.`}
      </p>}
      <ErrorBox class="mb-3" retry={() => setTick((t) => t + 1)}>{error}</ErrorBox>
      {recs === null && !error && (
        <p class="text-gray-400" role="status">
          Loading…
        </p>
      )}

      {ahead.length > 0 && (
        <section class="mb-6" aria-labelledby="rec-ahead">
          <h2 id="rec-ahead" class="text-lg font-semibold mb-2">
            Scheduled
          </h2>
          <ul class="space-y-2">
            {ahead.map((r) => (
              <RecordingRow key={r.id} r={r} now={now} mayRecord={mayRecord} canStop={!!dvr?.stop} stopping={stopping.has(r.id)} onStop={askStopKeep} onDelete={askRemove} />
            ))}
          </ul>
        </section>
      )}

      {recs !== null && (
        <section class="mb-6" aria-labelledby="rec-done">
          <h2 id="rec-done" class="text-lg font-semibold mb-2">
            Recorded
          </h2>
          {done.length ? (
            <ul class="space-y-2">
              {done.map((r) => (
                <RecordingRow key={r.id} r={r} now={now} mayRecord={mayRecord} canStop={!!dvr?.stop} stopping={stopping.has(r.id)} onStop={askStopKeep} onDelete={askRemove} />
              ))}
            </ul>
          ) : (
            <p class="text-gray-400">Nothing recorded yet.</p>
          )}
        </section>
      )}

      {mayRecord && dvr?.series && <ErrorBox class="mb-3" retry={() => setTick(t => t + 1)}>{rulesError}</ErrorBox>}
      {mayRecord && dvr?.series && series.length > 0 && (
        <section aria-labelledby="rec-series">
          <h2 id="rec-series" class="text-lg font-semibold mb-2">
            Recording rules
          </h2>
          <ul class="space-y-2">
            {series.map((s) => (
              <li key={s.id} class={PANEL + ' card recording-card px-4 py-3 flex flex-wrap items-center gap-3'} tabIndex={s.can_delete === true ? undefined : 0} data-testid="series-row">
                <div class="min-w-0 flex-1">
                  <CardTitle>{s.title}</CardTitle>
                  <div class="text-xs text-gray-400 wrap-anywhere">
                    {[
                      s.channel_name,
                      s.new_only ? 'New episodes' : 'Every airing',
                      s.keep_last > 0 ? `keeps the last ${s.keep_last}` : '',
                      `${s.recordings} recorded`,
                      scheduledBy(s),
                    ]
                      .filter(Boolean)
                      .join(' · ')}
                  </div>
                  {s.problem && (
                    <div class="text-xs text-amber-200" data-testid="series-problem">
                      {SERIES_PROBLEMS[s.problem]}
                    </div>
                  )}
                </div>
                {s.can_delete === true && (
                  <button type="button" class="recording-actions btn btn-sm btn-danger" onClick={() => askStop(s)}>
                    Cancel rule
                  </button>
                )}
              </li>
            ))}
          </ul>
        </section>
      )}
      </div>
    </div>
  );
}

function RecordingRow({
  r,
  now,
  mayRecord,
  canStop,
  stopping = false,
  onStop,
  onDelete,
}: {
  r: Recording;
  now: number;
  mayRecord: boolean;
  canStop: boolean;
  stopping?: boolean;
  onStop: (r: Recording) => void;
  onDelete: (r: Recording) => void;
}) {
  const stopKeeps = canStop && r.state === 'recording';
  const upcoming = r.state === 'scheduled' || r.state === 'recording';
  const expires = expiresLabel(r.expires_at, now);
  const line = [
    r.channel_name,
    day(r.programme_start),
    timeRange(Date.parse(r.programme_start), Date.parse(r.programme_stop)),
    !upcoming && r.bytes ? bytes(r.bytes) : '',
    scheduledBy(r),
    !r.shared ? 'private' : '',
  ]
    .filter(Boolean)
    .join(' · ');
  const pct = r.duration_ms ? Math.min(100, ((r.position_ms ?? 0) / r.duration_ms) * 100) : 0;
  return (
    <li class={PANEL + ' card recording-card px-3 py-2.5 flex flex-wrap items-center gap-3'}
      tabIndex={r.item || (mayRecord && r.can_delete === true) ? undefined : 0} data-testid="recording-row" data-state={r.state}>
      <span class="relative w-[min(24%,8rem,128px)] aspect-video flex-shrink-0 rounded-md overflow-hidden bg-white/5">
        <Artwork src={r.channel_image} title={r.channel_name || r.title} named={false} class="object-contain p-[5%]" />
        {pct > 0 && <span class="absolute left-0 bottom-0 h-1 bg-white" style={{ width: pct + '%' }} />}
      </span>
      <div class="min-w-0 flex-1">
        <CardTitle>{r.title}</CardTitle>
        {r.subtitle && <CardTitle>{r.subtitle}</CardTitle>}
        <div class="text-xs text-gray-400 wrap-anywhere">{line}</div>
        <div class="flex flex-wrap items-center gap-1.5 mt-1">
          {r.state !== 'completed' && (
            <Badge tone={r.state === 'recording' ? 'red' : r.state === 'failed' ? 'yellow' : 'gray'} class="text-[11px]">
              {stateLabel(r.state)}
            </Badge>
          )}
          {r.series && <Badge class="text-[11px]">Recurring</Badge>}
          {r.conflict && (
            <Badge tone="yellow" class="text-[11px]" title="More recordings overlap than the source can record at once">
              Conflict
            </Badge>
          )}
          {expires && <span class="text-[11px] text-gray-400">{expires}</span>}
        </div>
      </div>
      <div class="recording-actions flex flex-wrap justify-end gap-2">
        {r.item && (
          <Link {...NAV} data-return-key={'recording/' + r.id} href={playHref(r.item, r.played ? 0 : (r.position_ms ?? 0))} class={BTN_SMALL}>
            Play
          </Link>
        )}
        {mayRecord && r.can_delete === true && stopKeeps && (
          <button type="button" class={BTN_SMALL} disabled={stopping} onClick={() => onStop(r)}>
            {stopping ? 'Stopping…' : 'Stop recording'}
          </button>
        )}
        {mayRecord && r.can_delete === true && (
          <button type="button" class="btn btn-sm btn-danger" onClick={() => onDelete(r)}>
            {removalAction(r.state)}
          </button>
        )}
      </div>
    </li>
  );
}
