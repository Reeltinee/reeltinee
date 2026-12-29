import { useEffect, useLayoutEffect, useRef, useState } from 'preact/hooks';
import { getOnScreen } from '../api/playback';
import type { OnScreen as Timeline, Person, Ticket } from '../api/types';
import type { Client } from '../api/client';
import { sizedImage } from '../lib/images';
import type { PictureCue } from '../lib/vtt';

/** The most people shown at once; the row shows as many of them as fit. */
const MOST = 6;

/** Who is in the picture at ms (item time), leading roles first; nobody between scenes. */
export function peopleAt(t: Timeline, ms: number): Person[] {
  const scene = t.scenes.find((s) => ms >= s.start_ms && ms < s.end_ms);
  return scene ? scene.people.flatMap((i) => t.people[i] ?? []) : [];
}

/**
 * Whether a subtitle shows in the upper half of the picture now, where the
 * row is: a picture cue the new player draws, or a cue of the video's own
 * text tracks placed there (one with no place of its own is at the bottom).
 */
export function subtitleAtTop(video: HTMLVideoElement | null, picture: PictureCue | null): boolean {
  if (picture && picture.y < picture.canvas_height / 2) return true;
  return Array.from(video?.textTracks ?? []).some(
    (t) =>
      t.mode === 'showing' &&
      Array.from(t.activeCues ?? []).some((c) => {
        const { line, snapToLines } = c as VTTCue;
        // A line number counts from the top, or from the bottom below 0; a video has some 15.
        return typeof line === 'number' && (snapToLines ? line >= 0 && line < 8 : line < 50);
      }),
  );
}

/**
 * The ticket's timeline, asked for once per ticket and only when the ticket
 * says it may have one. Null until it is here, and when it can't be had: it
 * is a nicety, so a failure shows nothing.
 */
function useOnScreen(ticket: Ticket | null, client?: Client): Timeline | null {
  const [got, setGot] = useState<{ id: string; timeline: Timeline } | null>(null);
  const id = ticket?.on_screen ? ticket.id : null;
  useEffect(() => {
    if (!id) return;
    missing.clear();
    const gone = new AbortController();
    getOnScreen(id, client, gone.signal).then(
      (timeline) => {
        if (!gone.signal.aborted) setGot({ id, timeline });
      },
      () => {},
    );
    return () => gone.abort();
  }, [id, client]);
  return got && got.id === id ? got.timeline : null;
}

/** Draws again as soon as one of the video's own subtitles comes or goes, not at the player's next second. */
function useCueChanges(video: HTMLVideoElement | null) {
  const [, redraw] = useState(0);
  useEffect(() => {
    const tracks = video?.textTracks;
    if (!tracks?.addEventListener) return;
    const changed = () => redraw((n) => n + 1);
    const listen = () => {
      // Adding the same listener again does nothing.
      for (const t of Array.from(tracks)) t.addEventListener('cuechange', changed);
    };
    listen();
    tracks.addEventListener('addtrack', listen);
    tracks.addEventListener('change', changed);
    return () => {
      for (const t of Array.from(tracks)) t.removeEventListener('cuechange', changed);
      tracks.removeEventListener('addtrack', listen);
      tracks.removeEventListener('change', changed);
    };
  }, [video]);
}

/** Marks what in the player the row must never lie over: the subtitle it draws and the controls. */
export const KEEP_CLEAR = { 'data-keep-clear': '' };

/** Hides the row, still laid out, while it would touch something marked KEEP_CLEAR (a sideways phone, large subtitles). */
function useKeepClear() {
  const row = useRef<HTMLUListElement>(null);
  useLayoutEffect(() => {
    const el = row.current;
    if (!el) return;
    const a = el.getBoundingClientRect();
    const touches = Array.from(el.closest('[role=region]')?.querySelectorAll('[data-keep-clear]') ?? []).some((other) => {
      const b = other.getBoundingClientRect();
      return a.top < b.bottom && b.top < a.bottom && a.left < b.right && b.left < a.right;
    });
    el.style.visibility = touches ? 'hidden' : '';
  });
  return row;
}

/**
 * The actors in the picture now: photo, name and role, in one line, or two
 * on an upright phone. Without scenes, the title's cast under that heading,
 * no larger. Nothing in it takes focus, so a remote's keys keep
 * doing what they do. Those who don't fit wrap out of sight. With show off
 * it keeps the timeline for when it is back on. video is given while it
 * draws its own subtitles, picture while the new player draws one.
 */
export function OnScreen(p: {
  ticket: Ticket | null;
  ms: number;
  show: boolean;
  video?: HTMLVideoElement | null;
  picture?: PictureCue | null;
  client?: Client;
  class?: string;
}) {
  const timeline = useOnScreen(p.ticket, p.client);
  const video = p.video ?? null;
  useCueChanges(video);
  const row = useKeepClear();
  // Where a subtitle burned into the video is, nobody can tell.
  const burned = p.ticket?.tracks.subtitles.some((s) => s.selected && s.delivery === 'burn-in');
  const show = p.show && !burned && !subtitleAtTop(video, p.picture ?? null);
  // Without scenes it is the cast, and says so: nobody knows who is in the picture.
  const cast = timeline?.scenes.length === 0;
  const people = timeline && show ? (cast ? (timeline.cast ?? []) : peopleAt(timeline, p.ms)).slice(0, MOST) : [];
  if (people.length === 0) return null;
  return (
    <ul
      ref={row}
      data-testid="on-screen"
      aria-label={cast ? 'Cast' : 'On screen now'}
      class={'flex flex-wrap gap-x-2 gap-y-1 max-h-11 max-sm:portrait:max-h-[92px] overflow-hidden pointer-events-none ' + (p.class ?? '')}
    >
      {cast && (
        <li aria-hidden="true" data-testid="on-screen-cast" class="flex items-center h-11 px-1 text-[13px] font-semibold text-gray-300">
          Cast
        </li>
      )}
      {people.map((who) => (
        <li key={who.name + '\n' + (who.role ?? '')} class="flex items-center gap-2 h-11 max-w-full min-w-0 pl-1 pr-4 rounded-full bg-black/60">
          <Photo person={who} />
          <span class="min-w-0 max-w-44 leading-tight">
            <span class="block truncate text-[13px] font-semibold">{who.name}</span>
            {who.role && <span class="block truncate text-xs text-gray-300">{who.role}</span>}
          </span>
        </li>
      ))}
    </ul>
  );
}

/** Photos that couldn't be had: not asked for again at every scene their person is in, only in the next play. */
const missing = new Set<string>();

/** The person's initial, and their photo over it once it is here: many people have none. */
function Photo({ person }: { person: Person }) {
  const [, setFailed] = useState('');
  const { image } = person;
  return (
    <span aria-hidden="true" class="relative w-9 h-9 flex-shrink-0 overflow-hidden rounded-full bg-gray-800 flex items-center justify-center text-sm font-semibold">
      {Array.from(person.name)[0]?.toUpperCase()}
      {image && !missing.has(image) && (
        <img
          src={sizedImage(image, 160)}
          alt=""
          class="absolute inset-0 w-full h-full object-cover object-top"
          onError={() => {
            missing.add(image);
            setFailed(image);
          }}
        />
      )}
    </span>
  );
}
