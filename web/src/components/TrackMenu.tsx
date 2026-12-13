// The player's menu (the shared player spec): two buttons
// at the right of the controls bar, Subtitles and Settings, open one small
// menu above the bar, so the scrubber and its times stay in view. Its first
// page is Audio and Subtitles, each with what plays now, then More: Quality,
// Save data (low data mode's Off, Auto and On), Play on
// (this device, Cast, AirPlay), the source video (for an item with several
// versions; streamed copies of an owned item listed last, under "Streamed
// copies") and the playback engine's switch. A row opens its choices on a
// page of their own, with a way back; Subtitles (and the c key) opens on the
// subtitles. Audio and Subtitles start with Reeltinee Preferred, the tracks
// the account's playback languages pick (lib/tracks.ts), then the tracks.
// Keyboard and TV-remote friendly: the menu takes focus on its checked
// item, the arrow keys move between items (right opens a row, left goes
// back), Enter or OK picks one, and Escape or Back goes back a page, then
// closes the menu, back on the button that opened it.

import { Fragment } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import type { AudioTrack, MediaVersion, Quality, SubtitleTrack } from '../api/types';
import { LOW_DATA_SETTINGS, type LowDataSetting } from '../lib/lowData';
import { formatOffset, OFFSET_LIMIT, OFFSET_STEP, stepOffset } from '../lib/subtitleOffset';
import { audioDetail, subtitleDetail, trackLabel } from '../lib/tracks';
import { CaptionsIcon, SettingsIcon } from './Icons';

const BACK_KEYS = new Set(['Escape', 'Backspace', 'BrowserBack', 'GoBack', 'XF86Back']);
const BACK_KEYCODES = new Set([461, 10009]);

/** The name of the choice that follows the account's playback languages. */
export const PREFERRED = 'Reeltinee Preferred';

export interface TrackMenuProps {
  audio: AudioTrack[];
  subtitles: SubtitleTrack[];
  /** The audio stream index playing. */
  audioIndex: number | undefined;
  /** The subtitle stream index shown, or null. */
  subtitleIndex: number | null;
  disabled?: boolean;
  onAudio: (index: number) => void;
  onSubtitle: (index: number | null) => void;
  /**
   * Subtitle timing (lib/subtitleOffset.ts): offered on the subtitles page
   * while the subtitle showing can be moved in time (not a burned-in one);
   * offset is in seconds, later when positive. There is no audio delay: the
   * browser's player and the Reeltinee engine play the sound with the
   * picture and neither can hold it back apart from it.
   */
  subtitleTiming?: { offset: number; onChange: (seconds: number) => void };
  /** "Search for subtitles…" on the subtitles page, where the title's Jellyfin can search; opens the search panel. */
  onSearch?: () => void;
  /**
   * Reeltinee Preferred: the tracks the account's languages pick, whether
   * each follows them now (the viewer picked no track of their own), and
   * going back to them.
   */
  preferred?: {
    audio?: AudioTrack;
    subtitle?: SubtitleTrack;
    audioOn: boolean;
    subtitleOn: boolean;
    onAudio: () => void;
    onSubtitle: () => void;
  };
  /** The item's versions; a Source video row when there are several. */
  versions?: MediaVersion[];
  onVersion?: (id: string) => void;
  /** The buttons' class, the controls bar's. */
  buttonClass: string;
  /** Opens or closes the menu from outside (a key), on the subtitles if there are any; bumped to toggle. */
  toggle?: number;
  onOpenChange?: (open: boolean) => void;
  /** The playback engine's switch, where the new player can run. */
  newPlayer?: { on: boolean; onChange: (on: boolean) => void };
  /** Low data mode (lib/lowData.ts): this device's setting, whether it is on now, and a change to it. */
  lowData?: { setting: LowDataSetting; on: boolean; onChange: (s: LowDataSetting) => void };
  /**
   * The quality: this device's pick (0 for Auto), the sizes the ticket offers
   * below the source's (Ticket.qualities), and a change to it.
   */
  quality?: { height: number; options: Quality[]; onChange: (height: number) => void };
  /** Play on: Cast and AirPlay where the browser offers them (the bar's own buttons do the same). */
  playOn?: {
    cast?: { connected: boolean; device: string; onPick: () => void };
    airplay?: { onPick: () => void };
  };
}

/** What Auto does, for its hint and tooltip (and the docs, docs/quality.md). */
export const AUTO_HINT = "Reeltinee picks the best version this device plays without converting, and converts only what it can't play";

const ITEMS = '[role=menuitem],[role=menuitemradio],[role=menuitemcheckbox]';

type Page = 'root' | 'audio' | 'subtitles' | 'quality' | 'savedata' | 'playon' | 'version';
type Sub = Exclude<Page, 'root'>;
const PAGE_TITLE: Record<Sub, string> = {
  audio: 'Audio',
  subtitles: 'Subtitles',
  quality: 'Quality',
  savedata: 'Save data',
  playon: 'Play on',
  version: 'Source video',
};
const LOW_DATA_WORDS: Record<LowDataSetting, string> = { off: 'Off', auto: 'Auto', on: 'On' };
const LOW_DATA_HINTS: Record<LowDataSetting, string> = {
  off: 'The quality you chose',
  auto: 'On mobile data or when the browser asks to save data',
  on: 'Up to 720p and about 4 Mbps',
};

const ITEM =
  'w-full text-left px-3 py-2 rounded-lg flex items-baseline gap-2 hover:bg-white/10 focus:bg-white/15 focus-visible:-outline-offset-2';

export function TrackMenu(p: TrackMenuProps) {
  const [open, setOpen] = useState(false);
  const [page, setPage] = useState<Page>('root');
  const settingsButton = useRef<HTMLButtonElement>(null);
  const subtitlesButton = useRef<HTMLButtonElement>(null);
  /** The button the menu was opened from, for focus on closing. */
  const opener = useRef<HTMLButtonElement | null>(null);
  const menu = useRef<HTMLDivElement>(null);
  const openChange = useRef(p.onOpenChange);
  openChange.current = p.onOpenChange;

  // The library's own versions first, then the streamed copies.
  const versions = p.versions && p.versions.length > 1 ? [...p.versions.filter((v) => !v.streamed), ...p.versions.filter((v) => v.streamed)] : [];
  const main: Sub[] = [];
  if (p.audio.length > 1) main.push('audio');
  if (p.subtitles.length > 0 || p.onSearch) main.push('subtitles');
  const more: Sub[] = [];
  if (p.quality) more.push('quality');
  if (p.lowData) more.push('savedata');
  if (p.playOn?.cast || p.playOn?.airplay) more.push('playon');
  if (versions.length > 0) more.push('version');
  const hasSubtitles = main.includes('subtitles');

  const close = (refocus: boolean) => {
    setOpen(false);
    if (refocus) (opener.current ?? settingsButton.current)?.focus();
  };
  const openOn = (to: Page, from: HTMLButtonElement | null) => {
    opener.current = from;
    setPage(to);
    setOpen(true);
  };

  // A key in the player toggles the menu, on the subtitles if there are any.
  const first = useRef(true);
  useEffect(() => {
    if (first.current) {
      first.current = false;
      return;
    }
    if (p.disabled) return;
    if (open) setOpen(false);
    else openOn(hasSubtitles ? 'subtitles' : 'root', hasSubtitles ? subtitlesButton.current : settingsButton.current);
  }, [p.toggle]);

  useEffect(() => {
    openChange.current?.(open);
    if (!open) return;
    const outside = (e: Event) => {
      const t = e.target as Node;
      if (!menu.current?.contains(t) && !settingsButton.current?.contains(t) && !subtitlesButton.current?.contains(t)) setOpen(false);
    };
    document.addEventListener('pointerdown', outside);
    return () => document.removeEventListener('pointerdown', outside);
  }, [open]);

  // Focus follows the page: its checked item, or back on the row it came from.
  const from = useRef<Page>('root');
  useEffect(() => {
    if (!open) return;
    const row = page === 'root' ? menu.current?.querySelector<HTMLButtonElement>(`[data-page=${from.current}]`) : null;
    const checked = menu.current?.querySelector<HTMLButtonElement>('[role=menuitemradio][aria-checked=true]');
    (row ?? checked ?? menu.current?.querySelector<HTMLButtonElement>(ITEMS))?.focus();
    from.current = page;
  }, [open, page]);

  useEffect(() => {
    if (p.disabled) setOpen(false);
  }, [p.disabled]);

  const onKey = (e: KeyboardEvent) => {
    const items = Array.from(menu.current?.querySelectorAll<HTMLButtonElement>(ITEMS) ?? []);
    const at = items.indexOf(document.activeElement as HTMLButtonElement);
    let next = -1;
    switch (e.key) {
      case 'ArrowDown':
        next = (at + 1) % items.length;
        break;
      case 'ArrowUp':
        next = at <= 0 ? items.length - 1 : at - 1;
        break;
      case 'Home':
        next = 0;
        break;
      case 'End':
        next = items.length - 1;
        break;
      case 'ArrowLeft':
        // Not a seek while the menu is open.
        if (page !== 'root') setPage('root');
        break;
      case 'ArrowRight': {
        const to = (document.activeElement as HTMLElement | null)?.dataset.page as Page | undefined;
        if (to) setPage(to);
        break;
      }
      case 'Tab':
        close(false);
        return;
      case 'Enter':
      case ' ':
        // The focused item acts on its own; the player doesn't toggle play.
        e.stopPropagation();
        return;
      default:
        if (BACK_KEYS.has(e.key) || BACK_KEYCODES.has(e.keyCode)) {
          if (page !== 'root') setPage('root');
          else close(true);
          break;
        }
        return;
    }
    e.preventDefault();
    e.stopPropagation();
    if (next >= 0) items[next]?.focus();
  };

  const pick = (fn: () => void) => {
    close(true);
    fn();
  };

  // A size the ticket doesn't offer (the source is no taller) is Auto here.
  const qualityPicked = p.quality?.options.find((q) => q.height === p.quality!.height);
  const pref = p.preferred;
  const audioNow = p.audio.find((a) => a.index === p.audioIndex);
  const subtitleNow = p.subtitles.find((x) => x.index === p.subtitleIndex);
  const casting = !!p.playOn?.cast?.connected;
  const now: Record<Sub, string> = {
    audio: pref?.audioOn ? PREFERRED : (audioNow ? trackLabel(audioNow) : ''),
    subtitles: pref?.subtitleOn ? PREFERRED : (subtitleNow ? trackLabel(subtitleNow) : 'Off'),
    quality: qualityPicked?.label ?? 'Auto',
    savedata: p.lowData ? LOW_DATA_WORDS[p.lowData.setting] + (p.lowData.setting === 'auto' && p.lowData.on ? ' · on now' : '') : '',
    playon: casting ? p.playOn!.cast!.device || 'Cast device' : 'This device',
    version: versions.find((v) => v.selected)?.label ?? '',
  };

  const row = (to: Sub) => (
    <button key={to} type="button" role="menuitem" aria-haspopup="menu" data-page={to} class={ITEM} onClick={() => setPage(to)}>
      <span class="shrink-0">{PAGE_TITLE[to]}</span>
      <span class="ml-auto min-w-0 truncate text-xs text-gray-400">{now[to]}</span>
      <span class="shrink-0 text-gray-400" aria-hidden="true">
        ›
      </span>
    </button>
  );
  const heading = (text: string, extra = '') => (
    <p class={'px-3 pt-2 pb-1 text-xs uppercase tracking-wide text-gray-400 ' + extra} aria-hidden="true">
      {text}
    </p>
  );

  return (
    // Not positioned: the menu places itself against the controls bar.
    <div class="flex flex-shrink min-w-8 gap-1 sm:gap-2">
      {hasSubtitles && (
        <button
          ref={subtitlesButton}
          type="button"
          class={p.buttonClass}
          disabled={p.disabled}
          aria-haspopup="menu"
          aria-expanded={open && opener.current === subtitlesButton.current}
          aria-label="Subtitles"
          title="Subtitles (c)"
          onClick={(e) => {
            if (open && opener.current === e.currentTarget) setOpen(false);
            else openOn('subtitles', e.currentTarget);
          }}
        >
          <CaptionsIcon class="w-[22px] h-[22px]" />
        </button>
      )}
      <button
        ref={settingsButton}
        type="button"
        class={p.buttonClass}
        disabled={p.disabled}
        aria-haspopup="menu"
        aria-expanded={open && opener.current === settingsButton.current}
        aria-label="Settings"
        title="Settings"
        onClick={(e) => {
          if (open && opener.current === e.currentTarget) setOpen(false);
          else openOn('root', e.currentTarget);
        }}
      >
        <SettingsIcon class="w-[22px] h-[22px]" />
      </button>
      {open && (
        <div
          ref={menu}
          role="menu"
          aria-label={page === 'root' ? 'Settings' : PAGE_TITLE[page]}
          class="popover absolute bottom-full right-3 w-80 max-w-[calc(100%-1.5rem)] max-h-[60vh] overflow-y-auto p-2 text-sm flex flex-col gap-1"
          onKeyDown={onKey}
        >
          {page === 'root' && (
            <>
              {main.map(row)}
              {(more.length > 0 || p.newPlayer) && heading('More', main.length ? 'mt-1 border-t border-white/10' : '')}
              {more.map(row)}
              {p.newPlayer && (
                <button
                  type="button"
                  role="menuitemcheckbox"
                  aria-checked={p.newPlayer.on}
                  aria-label={`Playback: ${p.newPlayer.on ? 'Reeltinee engine' : "browser's player"}`}
                  class={ITEM}
                  title="Reeltinee decodes in this page with WebGPU; Browser uses the browser's built-in player"
                  onClick={() => {
                    const np = p.newPlayer!;
                    pick(() => np.onChange(!np.on));
                  }}
                >
                  <span>Playback</span>
                  <span class="ml-auto shrink-0 text-xs text-gray-400" aria-hidden="true">
                    {p.newPlayer.on ? 'Reeltinee' : 'Browser'}
                  </span>
                </button>
              )}
            </>
          )}
          {page !== 'root' && (
            <div class="flex items-center gap-1 px-1 pb-1 border-b border-white/10">
              <button
                type="button"
                role="menuitem"
                aria-label="Back to settings"
                class="w-8 h-8 shrink-0 rounded-lg text-lg leading-none hover:bg-white/10 focus:bg-white/15 focus-visible:-outline-offset-2"
                onClick={() => setPage('root')}
              >
                ‹
              </button>
              <p class="px-2 py-1 text-xs uppercase tracking-wide text-gray-400" aria-hidden="true">
                {PAGE_TITLE[page]}
              </p>
            </div>
          )}
          {page === 'audio' && (
            <div role="group" aria-label="Audio">
              {pref && (
                <button
                  type="button"
                  role="menuitemradio"
                  aria-checked={pref.audioOn}
                  class={ITEM}
                  title="Follows your languages in Settings, Playback"
                  onClick={() => pick(pref.onAudio)}
                >
                  <Check on={pref.audioOn} />
                  <span class="shrink-0">{PREFERRED}</span>
                  <span class="ml-auto min-w-0 truncate text-xs text-gray-400">{pref.audio ? trackLabel(pref.audio) : ''}</span>
                </button>
              )}
              {p.audio.map((a) => {
                const on = !pref?.audioOn && a.index === p.audioIndex;
                return (
                  <button key={'a' + a.index} type="button" role="menuitemradio" aria-checked={on} class={ITEM} onClick={() => pick(() => p.onAudio(a.index))}>
                    <Check on={on} />
                    <span class="truncate">{trackLabel(a)}</span>
                    <span class="ml-auto shrink-0 text-xs text-gray-400">{audioDetail(a)}</span>
                  </button>
                );
              })}
            </div>
          )}
          {page === 'subtitles' && (
            <div role="group" aria-label="Subtitles">
              {pref && (
                <button
                  type="button"
                  role="menuitemradio"
                  aria-checked={pref.subtitleOn}
                  class={ITEM}
                  title="Follows your languages in Settings, Playback"
                  onClick={() => pick(pref.onSubtitle)}
                >
                  <Check on={pref.subtitleOn} />
                  <span class="shrink-0">{PREFERRED}</span>
                  <span class="ml-auto min-w-0 truncate text-xs text-gray-400">{pref.subtitle ? trackLabel(pref.subtitle) : 'Off'}</span>
                </button>
              )}
              <button
                type="button"
                role="menuitemradio"
                aria-checked={!pref?.subtitleOn && p.subtitleIndex === null}
                class={ITEM}
                onClick={() => pick(() => p.onSubtitle(null))}
              >
                <Check on={!pref?.subtitleOn && p.subtitleIndex === null} />
                <span>Off</span>
              </button>
              {p.subtitles.map((x) => {
                const on = !pref?.subtitleOn && x.index === p.subtitleIndex;
                return (
                  <button key={'s' + x.index} type="button" role="menuitemradio" aria-checked={on} class={ITEM} onClick={() => pick(() => p.onSubtitle(x.index))}>
                    <Check on={on} />
                    <span class="truncate">{trackLabel(x)}</span>
                    <span class="ml-auto shrink-0 text-xs text-gray-400">{subtitleDetail(x)}</span>
                  </button>
                );
              })}
            </div>
          )}
          {page === 'subtitles' && p.subtitleTiming && <SubtitleTiming timing={p.subtitleTiming} />}
          {page === 'subtitles' && p.onSearch && (
            <button
              type="button"
              role="menuitem"
              class={ITEM + ' mt-1 border-t border-white/10'}
              onClick={() => pick(p.onSearch!)}
            >
              <span>Search for subtitles…</span>
            </button>
          )}
          {page === 'quality' && p.quality && (
            <div role="group" aria-label="Quality">
              <button
                type="button"
                role="menuitemradio"
                aria-checked={!qualityPicked}
                title={AUTO_HINT}
                class={ITEM}
                onClick={() => pick(() => p.quality!.onChange(0))}
              >
                <Check on={!qualityPicked} />
                <span class="shrink-0">Auto</span>
                <span class="ml-auto min-w-0 text-right text-xs leading-snug text-gray-400">Best for this device</span>
              </button>
              {p.quality.options.map((q) => (
                <button
                  key={'q' + q.height}
                  type="button"
                  role="menuitemradio"
                  aria-checked={qualityPicked === q}
                  class={ITEM}
                  onClick={() => pick(() => p.quality!.onChange(q.height))}
                >
                  <Check on={qualityPicked === q} />
                  <span class="shrink-0">Up to {q.label}</span>
                  <span class="ml-auto min-w-0 text-right text-xs leading-snug text-gray-400">Converted on the server if needed</span>
                </button>
              ))}
            </div>
          )}
          {page === 'savedata' && p.lowData && (
            <div role="group" aria-label="Save data">
              {LOW_DATA_SETTINGS.map((v) => (
                <button
                  key={'l' + v}
                  type="button"
                  role="menuitemradio"
                  aria-checked={p.lowData!.setting === v}
                  aria-label={`Save data: ${LOW_DATA_WORDS[v]}`}
                  class={ITEM}
                  onClick={() => pick(() => p.lowData!.onChange(v))}
                >
                  <Check on={p.lowData!.setting === v} />
                  <span class="shrink-0">{LOW_DATA_WORDS[v]}</span>
                  <span class="ml-auto min-w-0 text-right text-xs leading-snug text-gray-400">{LOW_DATA_HINTS[v]}</span>
                </button>
              ))}
              <p class="px-3 pt-1 text-xs leading-snug text-gray-400">Save data applies the next time a video starts or changes.</p>
            </div>
          )}
          {page === 'playon' && p.playOn && (
            <div role="group" aria-label="Play on">
              <button type="button" role="menuitemradio" aria-checked={!casting} class={ITEM} onClick={() => close(true)}>
                <Check on={!casting} />
                <span>This device</span>
              </button>
              {p.playOn.cast && (
                <button type="button" role="menuitemradio" aria-checked={casting} class={ITEM} onClick={() => pick(p.playOn!.cast!.onPick)}>
                  <Check on={casting} />
                  <span>{casting ? p.playOn.cast.device || 'Cast device' : 'Cast…'}</span>
                </button>
              )}
              {p.playOn.airplay && (
                <button type="button" role="menuitemradio" aria-checked={false} class={ITEM} onClick={() => pick(p.playOn!.airplay!.onPick)}>
                  <Check on={false} />
                  <span>AirPlay…</span>
                </button>
              )}
            </div>
          )}
          {page === 'version' && (
            <div role="group" aria-label="Source video">
              {versions.map((v, i) => (
                <Fragment key={'v' + v.id}>
                  {v.streamed && !versions[i - 1]?.streamed && (
                    <p data-testid="streamed-heading" class="px-3 pt-2 pb-1 mt-1 border-t border-white/10 text-xs uppercase tracking-wide text-gray-400" aria-hidden="true">
                      Streamed copies
                    </p>
                  )}
                  <button
                    type="button"
                    role="menuitemradio"
                    aria-checked={!!v.selected}
                    data-streamed={v.streamed ? 'true' : undefined}
                    class={ITEM}
                    onClick={() => pick(() => p.onVersion?.(v.id))}
                  >
                    <Check on={!!v.selected} />
                    <span class="text-xs leading-snug">{v.label}</span>
                  </button>
                </Fragment>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
}

/** The Subtitle timing row: − and + move it a step (0.1 s), Reset puts it back; the menu stays open for repeated presses. */
function SubtitleTiming({ timing }: { timing: { offset: number; onChange: (seconds: number) => void } }) {
  const at = formatOffset(timing.offset);
  const step = 'w-10 h-9 shrink-0 rounded-lg bg-white/10 text-lg leading-none hover:bg-white/20 focus:bg-white/25 focus-visible:-outline-offset-2 disabled:opacity-40';
  return (
    <div role="group" aria-label="Subtitle timing" class="mt-1 border-t border-white/10 px-3 py-2">
      <p class="text-xs text-gray-400">Subtitle timing</p>
      <div class="mt-1 flex items-center gap-2">
        <button
          type="button"
          role="menuitem"
          class={step}
          aria-label="Subtitles earlier by 0.1 seconds"
          disabled={timing.offset <= -OFFSET_LIMIT}
          onClick={() => timing.onChange(stepOffset(timing.offset, -1))}
        >
          −
        </button>
        <output class="min-w-16 text-center tabular-nums" aria-live="polite" aria-label="Subtitle timing">
          {at}
        </output>
        <button
          type="button"
          role="menuitem"
          class={step}
          aria-label="Subtitles later by 0.1 seconds"
          disabled={timing.offset >= OFFSET_LIMIT}
          onClick={() => timing.onChange(stepOffset(timing.offset, 1))}
        >
          +
        </button>
        <button
          type="button"
          role="menuitem"
          class="ml-auto px-3 h-9 rounded-lg hover:bg-white/10 focus:bg-white/15 focus-visible:-outline-offset-2 disabled:opacity-40"
          disabled={timing.offset === 0}
          onClick={() => timing.onChange(0)}
        >
          Reset
        </button>
      </div>
      <p class="mt-1 text-xs leading-snug text-gray-400">
        Moves the subtitle by {OFFSET_STEP.toFixed(1)} s a press, up to {OFFSET_LIMIT} s either way, for this video only.
      </p>
    </div>
  );
}

function Check({ on }: { on: boolean }) {
  return (
    <span class="w-4 shrink-0 text-white font-bold" aria-hidden="true">
      {on ? '✓' : ''}
    </span>
  );
}
