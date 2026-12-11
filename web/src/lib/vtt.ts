// A small WebVTT reader: the cues of a file the server converts as FFmpeg
// runs (server/README.md, Playback), so the player can add the new ones
// to a TextTrack each time it asks again, without reloading a <track>.

export interface Cue {
  /** Seconds. */
  start: number;
  end: number;
  text: string;
}

/**
 * The cue moved by offset seconds (later when positive), or null when it is
 * over before the video starts. A cue that would begin before the start
 * begins at 0, so it still shows while its time lasts.
 */
export function shiftCue<T extends Cue>(cue: T, offset: number): T | null {
  // Whole milliseconds, so 0.1 steps don't leave 10.299999999 behind.
  const ms = (t: number) => Math.round(t * 1000) / 1000;
  const end = ms(cue.end + offset);
  if (end <= 0) return null;
  return { ...cue, start: Math.max(0, ms(cue.start + offset)), end };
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
  return parseBlocks(lines, 1, complete);
}

/**
 * The cues of a growing WebVTT file that are complete past offset from
 * (0 for the whole file), and the offset to read on from next time: for a
 * file read as it grows, so each read parses only what is new, not the
 * file again (a picture subtitle's cues are images, megabytes in all).
 */
export function parseVttFrom(text: string, from = 0): { cues: Cue[]; next: number } {
  // The end of the last complete block: just after the last blank line,
  // looked for only in what is new since from (a blank line may straddle
  // it), never the whole file again: a lastIndexOf that finds nothing
  // (CRLF in an LF file) would read every megabyte before it.
  const end = Math.max(lastEnd(text, '\n\n', from), lastEnd(text, '\r\n\r\n', from));
  if (end <= from) return { cues: [], next: from };
  const lines = text.slice(from, end).replace(/^\uFEFF/, '').replace(/\r\n?/g, '\n').split('\n');
  if (from === 0) {
    if (!lines[0]?.startsWith('WEBVTT')) return { cues: [], next: 0 };
    return { cues: parseBlocks(lines, 1, true), next: end };
  }
  return { cues: parseBlocks(lines, 0, true), next: end };
}

/** Just after the last sep in text that ends past from, or -1; reads only from just before from on. */
function lastEnd(text: string, sep: string, from: number): number {
  let end = -1;
  for (let i = text.indexOf(sep, Math.max(0, from - sep.length + 1)); i >= 0; i = text.indexOf(sep, i + 1)) end = i + sep.length;
  return end;
}

/** The cues of lines from line i on; the last block counts only if complete. */
function parseBlocks(lines: string[], i: number, complete: boolean): Cue[] {
  const cues: Cue[] = [];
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

/**
 * A picture subtitle's cue (server/README.md, delivery "picture"): src, a
 * PNG, drawn at x, y (width by height) on a canvas_width by canvas_height
 * canvas that covers the video's picture, whose display aspect is aspect.
 */
export interface PictureCue {
  x: number;
  y: number;
  width: number;
  height: number;
  canvas_width: number;
  canvas_height: number;
  aspect: number;
  src: string;
}

/** A picture subtitle cue's text read, or null if it isn't one. */
export function pictureCue(text: string): PictureCue | null {
  let v: unknown;
  try {
    v = JSON.parse(text);
  } catch {
    return null;
  }
  if (typeof v !== 'object' || v === null) return null;
  const c = v as Record<string, unknown>;
  const nums = ['x', 'y', 'width', 'height', 'canvas_width', 'canvas_height', 'aspect'] as const;
  if (!nums.every((k) => typeof c[k] === 'number' && Number.isFinite(c[k]))) return null;
  if (typeof c.src !== 'string' || !c.src.startsWith('data:image/png;base64,')) return null;
  if ((c.canvas_width as number) <= 0 || (c.canvas_height as number) <= 0 || (c.aspect as number) <= 0) return null;
  return c as unknown as PictureCue;
}

/**
 * A key that tells a cue read twice (a subtitle file read again from where it
 * got to) from a new one. A picture cue's key holds a hash of its PNG, not the
 * PNG, so its megabytes of base64 aren't kept a second time.
 */
export function cueKey(c: Cue, picture?: PictureCue | null): string {
  if (!picture) return `${c.start}|${c.end}|${c.text}`;
  // FNV-1a over the data URL's characters.
  let h = 0x811c9dc5;
  const s = picture.src;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = Math.imul(h, 0x01000193);
  }
  return `${c.start}|${c.end}|p${picture.x},${picture.y},${picture.width}x${picture.height}|${s.length}|${(h >>> 0).toString(36)}`;
}

const ENTITIES: Record<string, string> = { amp: '&', lt: '<', gt: '>', nbsp: ' ', lrm: '‎', rlm: '‏' };

/** A cue's text as plain text: its tags (<i>, <c.yellow>, <v Ann>…) dropped and its escapes read. */
export function cueText(text: string): string {
  return text.replace(/<[^>]*>/g, '').replace(/&(amp|lt|gt|nbsp|lrm|rlm);/g, (_, e: string) => ENTITIES[e]!);
}
