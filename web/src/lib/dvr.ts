// The DVR's marks in the guide and its words: what a program's record
// button does, what a recording's state and remaining time read as.

import type { Programme, ProgrammeRecording, Recording, RecordingSeries } from '../api/types';

/**
 * Changes made on this page since the guide was loaded, so a mark shows at
 * once without reloading the guide: by channel ref and program start (one
 * recording; null for canceled), and by channel ref and title (a series
 * rule; null for removed).
 */
export interface MarkChanges {
  airings: ReadonlyMap<string, ProgrammeRecording | null>;
  series: ReadonlyMap<string, string | null>;
}

export const NO_CHANGES: MarkChanges = { airings: new Map(), series: new Map() };

const airingKey = (channel: string, start: string) => channel + '|' + Date.parse(start);
const seriesKey = (channel: string, title: string) => channel + '|' + title.toLowerCase();

/** The mark a program shows: the guide's, unless changed on this page. */
export function markOf(changes: MarkChanges, channel: string, p: Programme): ProgrammeRecording | undefined {
  const a = changes.airings.get(airingKey(channel, p.start));
  if (a !== undefined) return a ?? undefined;
  const sk = seriesKey(channel, p.title);
  if (changes.series.has(sk)) {
    const id = changes.series.get(sk);
    if (id) return p.recording ?? { state: 'series', series: id };
    // The rule is gone: its scheduled airings with it, what it recorded stays.
    if (p.recording?.id && p.recording.state !== 'scheduled') return p.recording;
    return undefined;
  }
  return p.recording;
}

/** What onChange of RecordControls reports. */
export type MarkChange =
  | { kind: 'airing'; channel: string; start: string; mark: ProgrammeRecording | null }
  | { kind: 'series'; channel: string; title: string; id: string | null };

export function applyChange(c: MarkChanges, ch: MarkChange): MarkChanges {
  if (ch.kind === 'airing') {
    const airings = new Map(c.airings);
    airings.set(airingKey(ch.channel, ch.start), ch.mark);
    return { ...c, airings };
  }
  const series = new Map(c.series);
  series.set(seriesKey(ch.channel, ch.title), ch.id);
  return { ...c, series };
}

/** Whether a program can still be recorded: it hasn't ended. */
export function recordableAt(p: Programme, now: number): boolean {
  return Date.parse(p.stop) > now;
}

/** Whether a mark is something that will record or is recording. */
export function upcoming(m: ProgrammeRecording | undefined): boolean {
  return !!m && (m.state === 'scheduled' || m.state === 'recording' || m.state === 'series');
}

export function stateLabel(state: Recording['state'] | 'series'): string {
  switch (state) {
    case 'series':
      return 'Series';
    case 'scheduled':
      return 'Scheduled';
    case 'recording':
      return 'Recording';
    case 'completed':
      return 'Recorded';
    case 'stopped':
      return 'Stopped early';
    case 'interrupted':
      return 'Interrupted';
    case 'failed':
      return 'Failed';
  }
}

/** "Deletes in 3 days", "Deletes in 5 hours", "Deletes soon", or "" for kept. */
export function expiresLabel(expiresAt: string | null, now: number): string {
  if (!expiresAt) return '';
  const left = Date.parse(expiresAt) - now;
  if (left <= 60 * 60_000) return 'Deletes soon';
  const hours = Math.round(left / (60 * 60_000));
  if (hours < 48) return `Deletes in ${hours} hours`;
  return `Deletes in ${Math.round(hours / 24)} days`;
}

type DVRPermission = Pick<Recording | RecordingSeries, 'mine' | 'owner' | 'can_delete'>;

export function scheduledBy(entry?: DVRPermission): string {
  return entry && !entry.mine && entry.owner ? `Scheduled by ${entry.owner.username}` : '';
}

export function sharedDVRConfirmation(entry: DVRPermission, action: 'Cancel' | 'Delete'): string {
  return entry.mine ? '' : `${entry.owner?.username ?? 'Another member'} scheduled this. ${action} it for everyone?`;
}
