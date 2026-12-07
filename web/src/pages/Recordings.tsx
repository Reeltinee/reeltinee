// Recordings (/recordings): the DVR's recordings the caller sees. Under
// way and scheduled first (soonest first), then the finished ones, newest
// first, each with Play (when there is something to play), Delete when the
// caller may (theirs, or any for an admin) and how long until the server's
// retention deletes it; then the series rules, with Stop. Recording is done
// from the guide (and the player's now/next).

import { pageTitle } from '../brand/theme';
import { useEffect, useState } from 'preact/hooks';
import { api, type Client, errorMessage } from '../api/client';
import { deleteRecording, deleteSeries, listRecordings, listSeries } from '../api/dvr';
import type { Recording, RecordingSeries } from '../api/types';
import { ChoiceDialog } from '../components/ChoiceDialog';
import { useDVR } from '../components/Record';
import { Artwork, Badge, BTN_SMALL, ErrorBox, LINK, LiveTVTabs, NAV, PageTitle, PANEL, playHref } from '../components/ui';
import { expiresLabel, scheduledBy, sharedDVRConfirmation, stateLabel } from '../lib/dvr';
import { bytes, day } from '../lib/format';
import { timeRange } from '../lib/guide';
import { useClock } from '../lib/hooks';
import { Link } from '../lib/router';

/** How often the lists are asked for again while the page is open (a recording's state moves on its own). */
const REFRESH_MS = 60_000;

// Why a series rule records nothing new now (RecordingSeries.problem).
const SERIES_PROBLEMS: Record<NonNullable<RecordingSeries['problem']>, string> = {
  channel_gone: 'Channel gone: nothing new is recorded until it is back',
  no_guide: 'No guide for this channel: nothing new is recorded until it has one',
};

export function Recordings({ client = api }: { client?: Client }) {
  const dvr = useDVR(client);
  const [recs, setRecs] = useState<Recording[] | null>(null);
  const [series, setSeries] = useState<RecordingSeries[]>([]);
  const [confirm, setConfirm] = useState<{ title: string; action: string; run: () => void }>();
  const [error, setError] = useState('');
  const [tick, setTick] = useState(0);
  const [now] = useClock(REFRESH_MS);

  useEffect(() => {
    document.title = pageTitle('Recordings');
  }, []);

  useEffect(() => {
    const ac = new AbortController();
    Promise.all([listRecordings(undefined, client, ac.signal), listSeries(client, ac.signal)])
      .then(([r, s]) => {
        if (ac.signal.aborted) return;
        setRecs(r);
        setSeries(s);
        setError('');
      })
      .catch((e: unknown) => {
        if (!ac.signal.aborted) setError(errorMessage(e));
      });
    return () => ac.abort();
  }, [client, tick, now]);

  const remove = async (r: Recording) => {
    try {
      await deleteRecording(r.id, client);
      setRecs((list) => list?.filter((x) => x.id !== r.id) ?? null);
      setTick((t) => t + 1);
    } catch (e) {
      setError(errorMessage(e));
    }
  };
  const stop = async (s: RecordingSeries) => {
    try {
      await deleteSeries(s.id, client);
      setSeries((list) => list.filter((x) => x.id !== s.id));
      setTick((t) => t + 1);
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  const askRemove = (r: Recording) => {
    const upcoming = r.state === 'scheduled' || r.state === 'recording';
    const action = upcoming ? 'Cancel' : 'Delete';
    const title = sharedDVRConfirmation(r, action);
    if (title) setConfirm({ title, action: upcoming ? 'Cancel recording' : 'Delete recording', run: () => void remove(r) });
    else if (upcoming || window.confirm(`Delete the recording of ${r.title}? It can't be brought back.`)) void remove(r);
  };

  const askStop = (s: RecordingSeries) => {
    const title = sharedDVRConfirmation(s, 'Cancel');
    if (title) setConfirm({ title, action: 'Stop series', run: () => void stop(s) });
    else void stop(s);
  };

  const ahead = (recs ?? []).filter((r) => r.state === 'scheduled' || r.state === 'recording');
  ahead.sort((a, b) => Date.parse(a.start) - Date.parse(b.start));
  const done = (recs ?? []).filter((r) => r.state !== 'scheduled' && r.state !== 'recording');
  done.sort((a, b) => Date.parse(b.programme_start) - Date.parse(a.programme_start));

  return (
    <div class="pb-8">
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
      <div class="flex items-center gap-3 mb-3 min-w-0">
        <PageTitle class="truncate mr-auto">Live TV</PageTitle>
        <LiveTVTabs at="recordings" />
      </div>
      <div class="max-w-4xl">
      <h2 class="sr-only">Recordings</h2>
      {dvr && !dvr.enabled && <p class="text-gray-400 mb-4">The DVR is off. An admin can turn it on in Settings, under DVR.</p>}
      {dvr?.enabled && (
        <p class="text-sm text-gray-400 mb-4">
          Record from the{' '}
          <Link href="/channels" class={LINK}>
            guide
          </Link>
          .{dvr.retention_days > 0 && ` Recordings are deleted ${dvr.retention_days} days after they finish.`}
          {dvr.quota_recordings > 0 && ` You have ${dvr.scheduled} of ${dvr.quota_recordings} recordings scheduled.`}
        </p>
      )}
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
              <RecordingRow key={r.id} r={r} now={now} onDelete={askRemove} />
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
                <RecordingRow key={r.id} r={r} now={now} onDelete={askRemove} />
              ))}
            </ul>
          ) : (
            <p class="text-gray-400">Nothing recorded yet.</p>
          )}
        </section>
      )}

      {series.length > 0 && (
        <section aria-labelledby="rec-series">
          <h2 id="rec-series" class="text-lg font-semibold mb-2">
            Series
          </h2>
          <ul class="space-y-2">
            {series.map((s) => (
              <li key={s.id} class={PANEL + ' px-4 py-3 flex items-center gap-3'} data-testid="series-row">
                <div class="min-w-0 flex-1">
                  <div class="font-medium truncate">{s.title}</div>
                  <div class="text-xs text-gray-400 truncate">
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
                {s.can_delete && (
                  <button type="button" class={BTN_SMALL} onClick={() => askStop(s)}>
                    Stop series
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

function RecordingRow({ r, now, onDelete }: { r: Recording; now: number; onDelete: (r: Recording) => void }) {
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
    <li class={PANEL + ' px-3 py-2.5 flex items-center gap-3'} data-testid="recording-row" data-state={r.state}>
      <span class="relative w-24 sm:w-32 aspect-video flex-shrink-0 rounded-md overflow-hidden bg-white/5">
        <Artwork src={r.channel_image} title={r.channel_name || r.title} named={false} class="object-contain p-2" />
        {pct > 0 && <span class="absolute left-0 bottom-0 h-1 bg-white" style={{ width: pct + '%' }} />}
      </span>
      <div class="min-w-0 flex-1">
        <div class="flex items-center gap-2 min-w-0">
          <span class="font-medium truncate">{r.title}</span>
          {r.subtitle && <span class="text-sm text-gray-300 truncate hidden sm:inline">{r.subtitle}</span>}
        </div>
        <div class="text-xs text-gray-400 truncate">{line}</div>
        <div class="flex flex-wrap items-center gap-1.5 mt-1">
          {r.state !== 'completed' && (
            <Badge tone={r.state === 'recording' ? 'red' : r.state === 'failed' ? 'yellow' : 'gray'} class="text-[11px]">
              {stateLabel(r.state)}
            </Badge>
          )}
          {r.series && <Badge class="text-[11px]">Series</Badge>}
          {r.conflict && (
            <Badge tone="yellow" class="text-[11px]" title="More recordings overlap than the source can record at once">
              Conflict
            </Badge>
          )}
          {expires && <span class="text-[11px] text-gray-400">{expires}</span>}
        </div>
      </div>
      <div class="flex flex-col sm:flex-row gap-2 flex-shrink-0">
        {r.item && (
          <Link {...NAV} href={playHref(r.item, r.played ? 0 : (r.position_ms ?? 0))} class={BTN_SMALL}>
            Play
          </Link>
        )}
        {r.can_delete && (
          <button type="button" class={BTN_SMALL} onClick={() => onDelete(r)}>
            {r.state === 'recording' ? 'Stop' : r.state === 'scheduled' ? 'Cancel' : 'Delete'}
          </button>
        )}
      </div>
    </li>
  );
}
