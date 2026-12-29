// The player's "Search for subtitles…" panel: a language (the account's
// subtitle language to start with), the results Jellyfin's subtitle
// providers offer for this title, and Download, which has Jellyfin keep
// the chosen one with the title. It takes focus while it is open, keeps Tab
// inside, and Escape or Back closes it. Its keys never reach the player
// behind it (arrows would seek).

import { useEffect, useRef, useState } from 'preact/hooks';
import { api, ApiError, type Client } from '../api/client';
import type { SubtitleResult } from '../api/types';
import { languagesWith } from '../lib/languages';
import { BTN_PRIMARY, BTN_SMALL, SELECT } from './ui';

const BACK_KEYS = new Set(['Escape', 'Backspace', 'BrowserBack', 'GoBack', 'XF86Back']);
const BACK_KEYCODES = new Set([461, 10009]);
const FOCUSABLE = 'button:not([disabled]),select:not([disabled])';

export const NO_RESULTS = "No subtitles found. Your server's Jellyfin may need a subtitle provider plugin.";

/** What a failed search or download says. */
function failure(e: unknown, what: 'search' | 'download'): string {
  if (e instanceof ApiError) {
    if (e.status === 429) return 'Too many requests. Wait a moment and try again.';
    if (e.code === 'subtitle_search_unavailable') return "This title's source can't search for subtitles.";
  }
  return what === 'search' ? "Couldn't search for subtitles. Try again later." : "Couldn't download that subtitle. Try again later.";
}

export interface SubtitleSearchProps {
  itemRef: string;
  /** The language selected to start with (an ISO 639-2 code). */
  language: string;
  client?: Client;
  onClose: () => void;
  /** After a download: play again from here with the item's subtitles as they are now, for this language. */
  onRestart?: (language: string) => void;
}

export function SubtitleSearch({ itemRef, language: first, client = api, onClose, onRestart }: SubtitleSearchProps) {
  const [language, setLanguage] = useState(first);
  const [results, setResults] = useState<SubtitleResult[] | null>(null);
  const [status, setStatus] = useState('');
  const [busy, setBusy] = useState(false);
  /** The result being downloaded, and those downloaded. */
  const [downloading, setDownloading] = useState('');
  const [downloaded, setDownloaded] = useState<string[]>([]);
  const [searchedLanguage, setSearchedLanguage] = useState(first);
  const box = useRef<HTMLDivElement>(null);
  const select = useRef<HTMLSelectElement>(null);
  const gen = useRef(0);
  const base = '/items/' + encodeURIComponent(itemRef) + '/subtitles';

  const search = async (lang: string) => {
    const mine = ++gen.current;
    setBusy(true);
    setStatus('Searching…');
    setResults(null);
    try {
      const res = await client.get<{ subtitles: SubtitleResult[] }>(base + '/search', { query: { language: lang } });
      if (mine !== gen.current) return;
      setResults(res.subtitles);
      setSearchedLanguage(lang);
      setStatus(res.subtitles.length === 0 ? NO_RESULTS : `${res.subtitles.length} ${res.subtitles.length === 1 ? 'subtitle' : 'subtitles'} found.`);
    } catch (e) {
      if (mine !== gen.current) return;
      setStatus(failure(e, 'search'));
    } finally {
      if (mine === gen.current) setBusy(false);
    }
  };

  const download = async (r: SubtitleResult) => {
    setDownloading(r.id);
    setStatus(`Downloading ${r.name}…`);
    try {
      await client.post(base + '/' + encodeURIComponent(r.id));
      setDownloaded((d) => [...d, r.id]);
      setStatus(`Downloaded ${r.name}. Jellyfin keeps it with this title.`);
    } catch (e) {
      setStatus(failure(e, 'download'));
    } finally {
      setDownloading('');
    }
  };

  useEffect(() => {
    select.current?.focus();
    void search(first);
    return () => {
      gen.current++;
    };
  }, []);

  const onKey = (e: KeyboardEvent) => {
    // Nothing here is a player key.
    e.stopPropagation();
    if (BACK_KEYS.has(e.key) || BACK_KEYCODES.has(e.keyCode)) {
      e.preventDefault();
      onClose();
      return;
    }
    if (e.key === 'Tab') {
      const items = Array.from(box.current?.querySelectorAll<HTMLElement>(FOCUSABLE) ?? []);
      if (items.length === 0) return;
      const at = items.indexOf(document.activeElement as HTMLElement);
      const next = e.shiftKey ? (at <= 0 ? items.length - 1 : at - 1) : at === items.length - 1 ? 0 : at + 1;
      e.preventDefault();
      items[next]?.focus();
    }
  };

  const worked = downloaded.length > 0;
  return (
    <div class="fixed inset-0 z-50 flex items-center justify-center p-3 bg-black/60 touch-none" onPointerDown={(e) => e.stopPropagation()} onClick={(e) => e.stopPropagation()}>
      <div
        ref={box}
        role="dialog"
        aria-modal="true"
        aria-labelledby="subtitle-search-title"
        class="popover overscroll-contain w-full max-w-lg max-h-[85%] overflow-y-auto p-4 flex flex-col gap-3 text-sm"
        onKeyDown={onKey}
      >
        <div class="flex items-center gap-2">
          <h2 id="subtitle-search-title" class="text-base font-bold">
            Search for subtitles
          </h2>
          <button type="button" class={BTN_SMALL + ' ml-auto'} onClick={onClose}>
            Close
          </button>
        </div>
        <form
          class="flex flex-wrap items-end gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            if (!busy) void search(language);
          }}
        >
          <label class="flex flex-col gap-1 text-xs text-gray-300">
            Language
            {/* Not disabled while searching: a disabled select loses the focus, and Back would reach the player behind. */}
            <select
              ref={select}
              class={SELECT}
              value={language}
              aria-disabled={busy}
              onChange={(e) => {
                if (busy) e.currentTarget.value = language;
                else setLanguage(e.currentTarget.value);
              }}
            >
              {languagesWith(first).map((l) => (
                <option key={l.code} value={l.code}>
                  {l.name}
                </option>
              ))}
            </select>
          </label>
          <button type="submit" class={BTN_PRIMARY} disabled={busy}>
            Search
          </button>
        </form>
        <p role="status" aria-live="polite" class="text-gray-300 min-h-5">
          {status}
        </p>
        {results && results.length > 0 && (
          <ul aria-label="Subtitle results" class="flex flex-col gap-1">
            {results.map((r) => (
              <li key={r.id} class="flex items-center gap-2 rounded-lg bg-white/5 px-3 py-2">
                <div class="min-w-0 flex-1">
                  <p class="truncate font-medium" title={r.name}>
                    {r.name}
                  </p>
                  <p class="text-xs text-gray-400">
                    {[r.provider, r.format?.toUpperCase(), r.downloads ? `${r.downloads.toLocaleString('en-US')} downloads` : '']
                      .filter(Boolean)
                      .join(' · ')}
                    {r.hash_match && (
                      <span class="ml-2 px-1.5 py-0.5 rounded bg-emerald-900/70 text-emerald-100" title="Matches this video file exactly">
                        Hash match
                      </span>
                    )}
                  </p>
                </div>
                <button
                  type="button"
                  class={BTN_SMALL}
                  aria-label={`Download ${r.name}`}
                  disabled={downloading !== ''}
                  onClick={() => void download(r)}
                >
                  {downloaded.includes(r.id) ? 'Downloaded' : 'Download'}
                </button>
              </li>
            ))}
          </ul>
        )}
        {worked && onRestart && (
          <div class="flex flex-col gap-1 border-t border-white/10 pt-3">
            <button type="button" class={BTN_PRIMARY + ' self-start'} onClick={() => onRestart(searchedLanguage)}>
              Restart with these subtitles
            </button>
            <p class="text-xs text-gray-400">Plays again from where you are, with the title's subtitles as Jellyfin has them now.</p>
          </div>
        )}
      </div>
    </div>
  );
}
