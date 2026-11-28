// The player's settings menu: the gear in the controls bar, which opens a
// small menu above the bar, at its right, so the seek bar and its times
// stay in view. Its first page lists what can be set, each with what it is
// now: the source video (for an item with several versions; streamed
// copies of an owned item listed last, under "Streamed copies"), the audio,
// the subtitles, low data mode (Off, Auto, On: this device's, for the
// next video) and the new player's switch; a row opens its choices on a
// page of their own, with a way back. With one thing to set (besides low
// data mode), the menu opens on its choices. Keyboard and TV-remote friendly: the menu takes
// focus on its checked item, the arrow keys move between items (right
// opens a row, left goes back), Enter or OK picks one, and Escape or Back
// goes back a page, then closes the menu, back on the button.

import { Fragment } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import type { AudioTrack, MediaVersion, SubtitleTrack } from '../api/types';
import { LOW_DATA_SETTINGS, type LowDataSetting } from '../lib/lowData';
import { audioDetail, subtitleDetail } from '../lib/tracks';
import { SettingsIcon } from './Icons';

const BACK_KEYS = new Set(['Escape', 'Backspace', 'BrowserBack', 'GoBack', 'XF86Back']);
const BACK_KEYCODES = new Set([461, 10009]);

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
  /** The item's versions; a Source video row when there are several. */
  versions?: MediaVersion[];
  onVersion?: (id: string) => void;
  /** The button's class, the controls bar's. */
  buttonClass: string;
  /** Opens or closes the menu from outside (a key), on the subtitles if there are any; bumped to toggle. */
  toggle?: number;
  onOpenChange?: (open: boolean) => void;
  /** The new player's switch, where it can run. */
  newPlayer?: { on: boolean; onChange: (on: boolean) => void };
  /** Low data mode (lib/lowData.ts): this device's setting, whether it is on now, and a change to it. */
  lowData?: { setting: LowDataSetting; on: boolean; onChange: (s: LowDataSetting) => void };
}

const ITEMS = '[role=menuitem],[role=menuitemradio],[role=menuitemcheckbox]';

type Page = 'root' | 'version' | 'audio' | 'subtitles' | 'lowdata';
const PAGE_TITLE: Record<Exclude<Page, 'root'>, string> = {
  version: 'Source video',
  audio: 'Audio',
  subtitles: 'Subtitles',
  lowdata: 'Low data',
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
  const button = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const openChange = useRef(p.onOpenChange);
  openChange.current = p.onOpenChange;

  const close = (refocus: boolean) => {
    setOpen(false);
    if (refocus) button.current?.focus();
  };

  // A key in the player toggles the menu.
  const first = useRef(true);
  useEffect(() => {
    if (first.current) {
      first.current = false;
      return;
    }
    if (p.disabled) return;
    if (!open) setPage(pages.includes('subtitles') ? 'subtitles' : home);
    setOpen((o) => !o);
  }, [p.toggle]);

  useEffect(() => {
    openChange.current?.(open);
    if (!open) return;
    const outside = (e: Event) => {
      const t = e.target as Node;
      if (!menu.current?.contains(t) && !button.current?.contains(t)) setOpen(false);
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
        if (page !== home) setPage('root');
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
          if (page !== home) setPage('root');
          else close(true);
          break;
        }
        return;
    }
    e.preventDefault();
    e.stopPropagation();
    if (next >= 0) items[next]?.focus();
  };

  // The library's own versions first, then the streamed copies.
  const versions = p.versions && p.versions.length > 1 ? [...p.versions.filter((v) => !v.streamed), ...p.versions.filter((v) => v.streamed)] : [];
  const pages: Page[] = [];
  if (versions.length > 0) pages.push('version');
  if (p.audio.length > 1) pages.push('audio');
  if (p.subtitles.length > 0) pages.push('subtitles');
  if (p.lowData) pages.push('lowdata');
  // With one thing to set, its choices are the menu (low data mode alone
  // keeps its row, the new player's switch may join it).
  const home: Page = pages.length === 1 && !p.newPlayer && pages[0] !== 'lowdata' ? pages[0]! : 'root';
  const label = 'Settings';

  const pick = (fn: () => void) => {
    close(true);
    fn();
  };

  const audioNow = p.audio.find((a) => a.index === p.audioIndex);
  const subtitleNow = p.subtitles.find((x) => x.index === p.subtitleIndex);
  const now: Record<Exclude<Page, 'root'>, string> = {
    version: versions.find((v) => v.selected)?.label ?? '',
    audio: audioNow?.label ?? '',
    subtitles: subtitleNow?.label ?? 'Off',
    lowdata: p.lowData ? LOW_DATA_WORDS[p.lowData.setting] + (p.lowData.setting === 'auto' ? (p.lowData.on ? ' (on)' : ' (off)') : '') : '',
  };

  return (
    // Not positioned: the menu places itself against the controls bar.
    <div class="flex flex-shrink min-w-8">
      <button
        ref={button}
        type="button"
        class={p.buttonClass}
        disabled={p.disabled}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={label}
        title={pages.includes('subtitles') ? 'Settings (c for subtitles)' : label}
        onClick={() => {
          setPage(home);
          setOpen((o) => !o);
        }}
      >
        <SettingsIcon class="w-[22px] h-[22px]" />
      </button>
      {open && (
        <div
          ref={menu}
          role="menu"
          aria-label={page === 'root' ? label : PAGE_TITLE[page]}
          class="popover absolute bottom-full right-3 w-72 max-w-[calc(100%-1.5rem)] max-h-[60vh] overflow-y-auto p-2 text-sm flex flex-col gap-1"
          onKeyDown={onKey}
        >
          {page === 'root' &&
            pages.map((to) => (
              <button
                key={to}
                type="button"
                role="menuitem"
                aria-haspopup="menu"
                data-page={to}
                class={ITEM}
                onClick={() => setPage(to as Page)}
              >
                <span class="shrink-0">{PAGE_TITLE[to as Exclude<Page, 'root'>]}</span>
                <span class="ml-auto min-w-0 truncate text-xs text-gray-400">{now[to as Exclude<Page, 'root'>]}</span>
                <span class="shrink-0 text-gray-400" aria-hidden="true">
                  ›
                </span>
              </button>
            ))}
          {page !== 'root' && (
            <div class="flex items-center gap-1 px-1 pb-1 border-b border-white/10">
              {home === 'root' && (
                <button
                  type="button"
                  role="menuitem"
                  aria-label="Back to settings"
                  class="w-8 h-8 shrink-0 rounded-lg text-lg leading-none hover:bg-white/10 focus:bg-white/15 focus-visible:-outline-offset-2"
                  onClick={() => setPage('root')}
                >
                  ‹
                </button>
              )}
              <p class="px-2 py-1 text-xs uppercase tracking-wide text-gray-400" aria-hidden="true">
                {PAGE_TITLE[page]}
              </p>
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
          {page === 'audio' && (
            <div role="group" aria-label="Audio">
              {p.audio.map((a) => (
                <button
                  key={'a' + a.index}
                  type="button"
                  role="menuitemradio"
                  aria-checked={a.index === p.audioIndex}
                  class={ITEM}
                  onClick={() => pick(() => p.onAudio(a.index))}
                >
                  <Check on={a.index === p.audioIndex} />
                  <span class="truncate">{a.label}</span>
                  <span class="ml-auto shrink-0 text-xs text-gray-400">{audioDetail(a)}</span>
                </button>
              ))}
            </div>
          )}
          {page === 'subtitles' && (
            <div role="group" aria-label="Subtitles">
              <button
                type="button"
                role="menuitemradio"
                aria-checked={p.subtitleIndex === null}
                class={ITEM}
                onClick={() => pick(() => p.onSubtitle(null))}
              >
                <Check on={p.subtitleIndex === null} />
                <span>Off</span>
              </button>
              {p.subtitles.map((x) => (
                <button
                  key={'s' + x.index}
                  type="button"
                  role="menuitemradio"
                  aria-checked={x.index === p.subtitleIndex}
                  class={ITEM}
                  onClick={() => pick(() => p.onSubtitle(x.index))}
                >
                  <Check on={x.index === p.subtitleIndex} />
                  <span class="truncate">{x.label}</span>
                  <span class="ml-auto shrink-0 text-xs text-gray-400">{subtitleDetail(x)}</span>
                </button>
              ))}
            </div>
          )}
          {page === 'lowdata' && p.lowData && (
            <div role="group" aria-label="Low data">
              {LOW_DATA_SETTINGS.map((v) => (
                <button
                  key={'l' + v}
                  type="button"
                  role="menuitemradio"
                  aria-checked={p.lowData!.setting === v}
                  class={ITEM}
                  onClick={() => pick(() => p.lowData!.onChange(v))}
                >
                  <Check on={p.lowData!.setting === v} />
                  <span class="shrink-0">{LOW_DATA_WORDS[v]}</span>
                  <span class="ml-auto min-w-0 text-right text-xs leading-snug text-gray-400">{LOW_DATA_HINTS[v]}</span>
                </button>
              ))}
              <p class="px-3 pt-1 text-xs leading-snug text-gray-400">Applies the next time a video starts or changes.</p>
            </div>
          )}
          {page === 'root' && p.newPlayer && (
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
        </div>
      )}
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
