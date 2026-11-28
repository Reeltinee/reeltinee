// A small WebVTT reader: the cues of a file the server converts as FFmpeg
// runs (server/README.md, Playback), so the player can add the new ones
// to a TextTrack each time it asks again, without reloading a <track>.

export interface Cue {
  /** Seconds. */
  start: number;
  end: number;
  text: string;
}

const TIMING = /^((?:\d+:)?\d{1,2}:\d{2}\.\d{3})\s+-->\s+((?:\d+:)?\d{1,2}:\d{2}\.\d{3})/;

function seconds(t: string): number {
  const parts = t.split(':').map(Number);
  let s = 0;
  for (const p of parts) s = s * 60 + p;
  return s;
}

/**
 * The cues of a WebVTT file, in file order. Cue settings, styles, regions
 * and notes are dropped; a cue cut off at the end of a growing file (no
 * blank line after it yet) is left for the next read.
 */
export function parseVtt(text: string): Cue[] {
  const lines = text.replace(/^\uFEFF/, '').replace(/\r\n?/g, '\n').split('\n');
  if (!lines[0]?.startsWith('WEBVTT')) return [];
  const complete = text.endsWith('\n\n') || text.endsWith('\r\n\r\n');
  const cues: Cue[] = [];
  let i = 1;
  while (i < lines.length) {
    // One block: up to the next blank line.
    const start = i;
    while (i < lines.length && lines[i] !== '') i++;
    const block = lines.slice(start, i);
    const ended = i < lines.length - 1 || complete;
    i++;
    const at = block.findIndex((l) => l.includes('-->'));
    if (at < 0 || at > 1) continue; // NOTE, STYLE, REGION, or not a cue
    const m = TIMING.exec(block[at]!.trim());
    if (!m || !ended) continue;
    const cue = { start: seconds(m[1]!), end: seconds(m[2]!), text: block.slice(at + 1).join('\n') };
    if (cue.end > cue.start && cue.text !== '') cues.push(cue);
  }
  return cues;
}

const ENTITIES: Record<string, string> = { amp: '&', lt: '<', gt: '>', nbsp: ' ', lrm: '‎', rlm: '‏' };

/** A cue's text as plain text: its tags (<i>, <c.yellow>, <v Ann>…) dropped and its escapes read. */
export function cueText(text: string): string {
  return text.replace(/<[^>]*>/g, '').replace(/&(amp|lt|gt|nbsp|lrm|rlm);/g, (_, e: string) => ENTITIES[e]!);
}
