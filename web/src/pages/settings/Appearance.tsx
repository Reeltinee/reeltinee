// The theme is this device's (brand/theme.ts), so it shows at once and
// needs no saving. Below, the typefaces' licenses.

import { useRef } from 'preact/hooks';
import { APP_NAME, setTheme, THEMES, themeTokens, useTheme, type Theme } from '../../brand/theme';
import { SECTION, SECTION_TITLE } from '../../components/ui';

function Check() {
  return (
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
      <path d="M5 12.5l4.5 4.5L19 7.5" />
    </svg>
  );
}

/** A small picture of a theme: its background, a card and a filled button, in its own colors. */
function Swatch({ theme }: { theme: Theme }) {
  const t = themeTokens(theme);
  return (
    <span class="relative block aspect-[16/9] rounded-[10px] overflow-hidden" style={{ backgroundColor: t.background }} aria-hidden="true">
      <span class="absolute inset-[8%] grid grid-cols-4 grid-rows-2 gap-[4%]">
        {[t.tileLive, t.tileContinue, t.tileSuggestions, t.tileMovies, t.tileShows, t.tileSaved, t.tileSearch].map((color, i) => (
          <span key={color} class={'rounded-md ' + (i === 0 ? 'col-span-2' : '')} style={{ background: color }} />
        ))}
      </span>
    </span>
  );
}

export function AppearanceSection() {
  const theme = useTheme();
  const group = useRef<HTMLDivElement>(null);

  // A radio group: the arrow keys move the choice, and focus with it.
  const onKey = (e: KeyboardEvent) => {
    const step = e.key === 'ArrowRight' || e.key === 'ArrowDown' ? 1 : e.key === 'ArrowLeft' || e.key === 'ArrowUp' ? -1 : 0;
    if (!step || (innerWidth >= 640 && (e.key === 'ArrowUp' || e.key === 'ArrowDown'))) return;
    e.preventDefault();
    const i = THEMES.findIndex((t) => t.id === theme);
    const next = THEMES[(i + step + THEMES.length) % THEMES.length]!;
    setTheme(next.id);
    group.current?.querySelector<HTMLElement>(`[data-theme-id="${next.id}"]`)?.focus();
  };

  return (
    <div id="appearance">
      <p class="text-sm text-gray-400 mb-4">How {APP_NAME} looks on this device.</p>
      <section class={SECTION} aria-labelledby="theme-title">
        <h2 id="theme-title" class={SECTION_TITLE}>
          Theme
        </h2>
        <div ref={group} role="radiogroup" aria-labelledby="theme-title" class="grid grid-cols-1 sm:grid-cols-3 gap-3 sm:gap-4" onKeyDown={onKey}>
          {THEMES.map((t) => {
            const on = t.id === theme;
            return (
              <button
                key={t.id}
                type="button"
                role="radio"
                aria-checked={on}
                tabIndex={on ? 0 : -1}
                data-theme-id={t.id}
                onClick={() => setTheme(t.id)}
                class={
                  'relative flex flex-col gap-2.5 p-2.5 sm:p-3 rounded-[14px] text-left bg-white/5 transition-colors ' +
                  (on ? 'outline outline-[3px] outline-offset-2 outline-focus' : 'hover:bg-white/10')
                }
              >
                <Swatch theme={t.id} />
                <span class="flex items-center justify-between gap-2 text-sm font-semibold">
                  {t.label}
                  {on && (
                    <span class="flex items-center justify-center w-6 h-6 rounded-full bg-focus text-ink">
                      <Check />
                    </span>
                  )}
                </span>
              </button>
            );
          })}
        </div>
        <p class="text-[13px] text-gray-400 mt-3">All three use the same layout. Color Tiles is the default.</p>
      </section>
      <section class={SECTION} aria-labelledby="fonts-title">
        <h2 id="fonts-title" class={SECTION_TITLE}>
          Typefaces
        </h2>
        <p class="text-sm text-gray-300">
          This server provides{' '}
          <a href="/licenses/BricolageGrotesque-OFL.txt" class="text-accent underline underline-offset-2">
            Bricolage Grotesque
          </a>{' '}
          under the SIL Open Font License 1.1.
        </p>
      </section>
    </div>
  );
}
