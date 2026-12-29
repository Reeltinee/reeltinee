// Small pieces shared by the pages, and the one set of controls they are
// all built from: buttons, chips, inputs, selects, panels, badges and the
// page title, drawn by the component classes in index.css.

import { CardTitle } from './CardTitle';
import type { ComponentChildren, RefObject } from 'preact';
import { useEffect, useLayoutEffect, useRef, useState } from 'preact/hooks';
import type { HomeItem, Item } from '../api/types';
import { comingLabel, episodeNumbers, rating, ratingLabels } from '../lib/format';
import { guidePlayHref, timeRange } from '../lib/guide';
import { imageSizes } from '../lib/images';
import { Link } from '../lib/router';
import { useGet } from '../lib/hooks';
import type { Client } from '../api/client';
import { watchVisibility } from '../lib/visibility';
import { EyeIcon, LiveTVIcon } from './Icons';

/** The page's side margin, which rows scroll into and headings line up with (and the top bar's). */
export const GUTTER = 'px-4 sm:px-12';

/** A page's title, in line with the wordmark. */
export function PageTitle({ children, class: cls = '' }: { children: ComponentChildren; class?: string }) {
  return <h1 class={'text-[28px] sm:text-4xl font-semibold ' + cls}>{children}</h1>;
}

/** Keep the current tab visible on direct visits and after text resizing.
 * Scroll only the tab strip so the page keeps its restored position. */
export function useCurrentTab(key: string | null, count?: number) {
  const ref = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    const bar = ref.current;
    const tab = bar?.querySelector('[aria-current="page"]');
    if (!bar || !tab) return;
    const reveal = () => {
      const bounds = bar.getBoundingClientRect();
      const item = tab.getBoundingClientRect();
      if (item.left < bounds.left || item.right > bounds.right) {
        bar.scrollLeft += item.left - bounds.left - Math.max(0, (bounds.width - item.width) / 2);
      }
    };
    reveal();
    if (typeof ResizeObserver === 'undefined') return;
    const resize = new ResizeObserver(reveal);
    resize.observe(bar);
    resize.observe(tab);
    return () => resize.disconnect();
  }, [key, count]);
  return ref;
}

/**
 * Live TV's parts, Guide, Recordings and Sports, as one segmented control
 * beside the page title, on every screen size. Recordings shows while the
 * DVR is on, and always on the Recordings page itself.
 */
export function LiveTVTabs({ at, recordings = true }: { at: 'channels' | 'guide' | 'recordings' | 'sports'; recordings?: boolean }) {
  return (
    <nav ref={useCurrentTab(at)} aria-label="Live TV" class="words">
      <Link href="/live" aria-current={at === 'channels' ? 'page' : undefined}>Channels</Link>
      <Link href="/channels"  aria-current={at === 'guide' ? 'page' : undefined}>
        Guide
      </Link>
      <Link href="/sports" aria-current={at === 'sports' ? 'page' : undefined}>
        Sports
      </Link>
      {recordings && (
        <Link href="/recordings" aria-current={at === 'recordings' ? 'page' : undefined}>
          Recordings
        </Link>
      )}
    </nav>
  );
}

/** A chip or tab: selected, a white pill. */
export function chip(on: boolean): string {
  return (
    'chip relative flex-shrink-0 flex items-center h-9 px-3.5 sm:px-4 rounded-full text-[13px] sm:text-sm font-semibold whitespace-nowrap transition-colors ' +
    (on ? 'bg-gray-100 text-ink' : 'bg-white/10 text-gray-200 hover:bg-white/20')
  );
}

const TONES = {
  gray: 'bg-white/12 text-gray-200',
  green: 'bg-green-500/20 text-green-300',
  red: 'bg-red-500/20 text-red-300',
  yellow: 'bg-yellow-500/20 text-yellow-200',
  /** On the air: the one solid badge. */
  live: 'bg-live text-live-text text-[10px] font-bold',
};

/** A small pill beside a name: a kind, a role, a state. */
export function Badge({
  tone = 'gray',
  title,
  class: cls = '',
  children,
}: {
  tone?: keyof typeof TONES;
  title?: string;
  class?: string;
  children: ComponentChildren;
}) {
  return (
    <span class={'badge ' + TONES[tone] + (cls ? ' ' + cls : '')} title={title}>
      {children}
    </span>
  );
}

/** A link in running text. */
export const LINK = 'text-gray-200 underline underline-offset-2 hover:text-white';

/** The error box from login.html. */
/** An error, with Try again when the caller can ask again. */
export function ErrorBox({ children, class: cls = '', retry }: { children: ComponentChildren; class?: string; retry?: () => void }) {
  if (!children) return null;
  return (
    <div role="alert" class={'p-3 bg-red-500/15 border border-red-500/40 rounded-lg text-sm text-red-200 ' + cls}>
      {children}
      {retry && (
        <>
          {' '}
          <button type="button" class="inline-flex items-center min-h-6 underline underline-offset-2 hover:text-white" onClick={() => retry()}>
            Try again
          </button>
        </>
      )}
    </div>
  );
}

export function Notice({ children, class: cls = '' }: { children: ComponentChildren; class?: string }) {
  if (!children) return null;
  return (
    <div role="status" class={'p-3 bg-green-500/15 border border-green-500/40 rounded-lg text-sm text-green-200 ' + cls}>
      {children}
    </div>
  );
}

/** The "Loading movies..." page from vod.html; like a skeleton, it shows only after 180 ms. */
export function Loading({ what }: { what: string }) {
  return (
    <div class="flex flex-col h-full items-center justify-center" role="status">
      <p class="appear-late text-xl text-gray-400">Loading {what}...</p>
    </div>
  );
}

export function ChannelMark({ src }: { src?: string }) {
  return <span class="channel-mark">
    <Poster key={src} src={src} alt="" class="object-contain" />
    <LiveTVIcon />
  </span>;
}

/** A poster that hides itself if the image fails, as the Python UI's onerror did. */
export function Poster({ src, alt, class: cls }: { src?: string; alt: string; class: string }) {
  const [failed, setFailed] = useState(false);
  if (!src || failed) return null;
  return <img src={src} alt={alt} class={cls} loading="lazy" decoding="async" onError={() => setFailed(true)} />;
}

/**
 * A title's own color, the same every time: the backdrop of a card with
 * no artwork, so a missing poster still looks meant rather than broken.
 */
export function tint(title: string, lightness = 26): string {
  let h = 0;
  for (let i = 0; i < title.length; i++) h = (h * 31 + title.charCodeAt(i)) | 0;
  return `hsl(${Math.abs(h) % 360} 32% ${lightness}%)`;
}

/** How wide a poster is shown: a row's (POSTER_W) or a grid's, about the same. */
export const POSTER_SIZES = 'auto, (min-width: 640px) 184px, 120px';
/** How wide a 16:9 card in a row is shown. */
export const WIDE_SIZES = 'auto, (min-width: 640px) 300px, 224px';

/**
 * Artwork that fills its (relative) box: the image, or, when there is none
 * or it fails to load, the title on its tinted card. With named, the title
 * is the card's text either way (hidden behind an image), so a link around
 * it is named by it; otherwise the fallback is a plain tint.
 *
 * The image is asked for at about the size it is shown (sizes, see
 * lib/images.ts). It stays hidden over the title's tint until it has
 * decoded, then fades in, so a card never paints in strips; one already
 * in the browser's cache shows at once, and reduced motion skips the fade.
 */
export function Artwork({
  src,
  title,
  named = true,
  big,
  class: cls = 'object-cover',
  sizes = POSTER_SIZES,
}: {
  src?: string;
  title: string;
  named?: boolean;
  big?: boolean;
  class?: string;
  /** How wide it is shown, as an <img> sizes attribute. */
  sizes?: string;
}) {
  const [failed, setFailed] = useState('');
  // The src that is ready to show, and whether it became ready after mounting (and so fades in).
  const [ready, setReady] = useState<{ src: string; fade: boolean } | null>(null);
  const img = useRef<HTMLImageElement>(null);
  useLayoutEffect(() => {
    const el = img.current;
    if (el && src && el.complete && el.naturalWidth > 0) setReady({ src, fade: false });
  }, [src]);
  if (src && failed !== src) {
    const shown = ready?.src === src;
    const fade = shown && ready.fade;
    const onLoad = () => {
      const el = img.current;
      const decoded = el?.decode ? el.decode() : Promise.resolve();
      decoded.catch(() => undefined).then(() => {
        if (img.current?.getAttribute('src') === src) setReady((r) => (r?.src === src ? r : { src, fade: true }));
      });
    };
    return (
      <>
        {!shown && <span class="absolute inset-0" style={{ backgroundColor: tint(title) }} />}
        <img
          ref={img}
          // Before src: an <img> starts loading when src is set, so the
          // size it should pick and its laziness have to be there first.
          loading="lazy"
          {...imageSizes(src, sizes)}
          src={src}
          alt=""
          class={'absolute inset-0 w-full h-full ' + cls + (fade ? ' art-fade' : '')}
          style={shown ? undefined : { opacity: 0 }}
          decoding="async"
          onLoad={onLoad}
          onError={() => setFailed(src)}
        />
        {named && <span class="sr-only">{title}</span>}
      </>
    );
  }
  return (
    <span class="absolute inset-0 flex items-end" style={{ backgroundColor: tint(title) }}>
      {named && (
        <span
          class={
            'relative p-2.5 font-bold leading-tight text-gray-100 line-clamp-4 break-words ' +
            (big ? 'text-base sm:text-lg' : 'text-[13px] sm:text-sm')
          }
        >
          {title}
        </span>
      )}
    </span>
  );
}

/** A thin bar along the bottom of a card, in the theme's progress color: how far through it is. */
export function Progress({ pct, class: cls = 'absolute inset-x-0 bottom-0' }: { pct: number; class?: string }) {
  const p = Math.max(0, Math.min(100, pct));
  return (
    <span
      class={'block h-1 bg-white/25 ' + cls}
      role="progressbar"
      aria-label="Watch progress"
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(p)}
    >
      <span class="block h-full bg-progress" style={{ width: `${p}%` }} />
    </span>
  );
}

export const POSTER_GRID = 'poster-grid grid grid-cols-3 sm:grid-cols-4 md:grid-cols-5 lg:grid-cols-6 xl:grid-cols-7 gap-2.5 sm:gap-3.5 pb-4';

/** Cards and chips that arrow keys move between (lib/spatial.ts). */
export const NAV = { 'data-nav': '' };

/** Where a film or series card goes: its title page. */
export function titleHref(item: Item): string {
  return (item.kind === 'series' ? '/series/' : '/movies/') + item.ref;
}

/** A poster's corner mark, top left: the YOURS and STREAM badges' and the release date's. */
export const POSTER_BADGE =
  'absolute top-1.5 left-1.5 z-10 pointer-events-none px-1.5 py-0.5 rounded text-[12px] font-bold shadow ';

/** A title yet to come out: the day it does ("Dec 12"), in the poster's corner. */
export function ReleaseBadge({ label }: { label: string }) {
  return (
    <span class={POSTER_BADGE + 'bg-highlight text-ink'}>
      <span class="sr-only">Coming </span>
      {label}
    </span>
  );
}

// A parent lookup is only needed for episodes without a season number.
// Start it on first appearance and leave the number in place after scrolling.
export function useEpisodeSeason(item: HomeItem | undefined, ref: RefObject<HTMLElement | null>, client?: Client) {
  const parent = item?.season == null && item?.parent;
  const [seen, setSeen] = useState<string>();
  useEffect(() => {
    if (!parent || seen === parent || !ref.current) return;
    return watchVisibility(ref.current, visible => { if (visible) setSeen(parent); });
  }, [parent, seen, ref]);
  const season = useGet<Item>(parent && seen === parent ? '/items/' + encodeURIComponent(parent) : null, undefined, client);
  return item?.season ?? (season.data?.ref === parent ? season.data?.number : undefined);
}

function EpisodeCaption({ item, client }: { item: HomeItem; client?: Client }) {
  const ref = useRef<HTMLSpanElement>(null);
  const season = useEpisodeSeason(item, ref, client);
  const series = item.series_title === item.title ? '' : item.series_title;
  return <span ref={ref}>{[episodeNumbers(season, item.number), series, item.title].filter(Boolean).join(' · ')}</span>;
}

/**
 * A poster with a title under the picture (its
 * scores in the tooltip), with an optional watch progress bar; one yet to
 * come out carries the day it does (ReleaseBadge).
 */
export function PosterCard({ item, href: dest, progress, client }: { item: HomeItem; href?: string; progress?: number; client?: Client }) {
  const r = rating(item.rating);
  const scores = ratingLabels(item.ratings)
    .map((l) => l.label)
    .join(' · ');
  const coming = comingLabel(item);
  return (
    <Link
      {...NAV}
      href={dest ?? titleHref(item)}
      class="card relative block rounded-lg"
      title={item.title + (coming ? `\nComing ${coming}` : '') + (scores ? `\n${scores}` : r ? `\n★ ${r}` : '')}
    >
      <span class="card-picture relative block aspect-[2/3] rounded-lg overflow-hidden bg-white/5">
        <Artwork src={item.image} title={item.title} named={false} />
        {progress !== undefined && <Progress pct={progress} />}
      </span>
      <CardTitle>
        {item.kind === 'episode' ? <EpisodeCaption item={item} client={client} /> : item.title}
      </CardTitle>
      {coming ? (
        <ReleaseBadge label={coming} />
      ) : (
        item.streams && <span class={POSTER_BADGE + 'bg-black/70 text-gray-100'}>Stream</span>
      )}
    </Link>
  );
}

/**
 * A live channel: its logo, number and name, and what's on now with how far
 * through it is (at now, epoch ms). It plays the channel live, as the guide
 * does; onPlay runs first.
 */
export function ChannelCard({ item, now = Date.now(), onPlay }: { item: Item; now?: number; onPlay?: () => void }) {
  const p = item.now;
  const start = p ? Date.parse(p.start) : NaN;
  const stop = p ? Date.parse(p.stop) : NaN;
  const on = p && start <= now && now < stop ? p : undefined;
  const pct = on ? Math.max(0, Math.min(100, ((now - start) / (stop - start)) * 100)) : 0;
  const name = (item.number ? item.number + ' ' : '') + item.title;
  return (
    <Link
      href={guidePlayHref(item.ref)}
      onClick={onPlay}
      class="card min-w-0 flex flex-col h-full p-2.5 sm:p-4 rounded-lg bg-white/5 text-sm"
      title={
        item.title +
        (item.source ? `\n${item.source.name}` : '') +
        (on ? `\n${on.title}, ${timeRange(start, stop)}` : '')
      }
      aria-label={`${name}${on ? `, ${on.title}, on now` : ''}, play live`}
    >
      <Poster src={item.image} alt="" class="self-center w-16 h-16 object-contain mb-2" />
      <CardTitle>{name}</CardTitle>{' '}
      {on && (
        <>
          <CardTitle>{on.title}</CardTitle>
          <span
            class="block mt-1 h-1 rounded-full bg-white/25 overflow-hidden"
            role="progressbar"
            aria-label="Program progress"
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={Math.round(pct)}
          >
            <span class="block h-full bg-progress" style={{ width: `${pct}%` }} />
          </span>
        </>
      )}
    </Link>
  );
}

/** Where the player opens an item: at startMs, or (none given) where the person left off. */
export function playHref(ref: string, startMs?: number): string {
  return '/play/' + encodeURIComponent(ref) + (startMs === undefined ? '' : '?start=' + Math.max(0, Math.round(startMs)));
}

// Buttons, form controls and panels (index.css's component classes)

export const BTN_PRIMARY = 'btn btn-primary';
export const BTN_SECONDARY = 'btn btn-secondary';
export const BTN_DANGER = 'btn btn-danger';
/** A secondary button for a list row. */
export const BTN_SMALL = 'btn btn-sm btn-secondary';
/** A round button holding an icon; ICON_BTN_PRIMARY is the cream one. */
export const ICON_BTN = 'icon-btn';
export const ICON_BTN_PRIMARY = 'icon-btn icon-btn-primary';
export const INPUT = 'field';
export const SELECT = 'select';
export const CHECKBOX = 'w-4 h-4 flex-shrink-0';
export const PANEL = 'panel';
export const SECTION = 'panel mb-6 p-4 sm:p-5';
/** A section's heading in a panel. */
export const SECTION_TITLE = 'text-lg font-bold mb-3';
/** An expanding row in a panel's list (a <details>), and its summary. */
export const ROW = 'group rounded-lg bg-white/5';
export const ROW_SUMMARY = 'flex items-center justify-between gap-2 min-h-11 px-3 py-2 rounded-lg cursor-pointer hover:bg-white/10';
export const ROW_BODY = 'p-3 border-t border-white/8';

export function Field({
  label,
  htmlFor,
  required,
  hint,
  children,
}: {
  label: string;
  htmlFor?: string;
  required?: boolean;
  hint?: ComponentChildren;
  children: ComponentChildren;
}) {
  return (
    <div>
      <label class="block text-sm font-medium mb-1" for={htmlFor}>
        {label} {required && <span class="text-red-400" aria-hidden="true">*</span>}
      </label>
      {children}
      {hint && <span class="text-xs text-gray-400">{hint}</span>}
    </div>
  );
}

/** A password input with settings.html's show/hide eye. */
export function SecretInput(props: {
  id: string;
  name: string;
  value: string;
  placeholder?: string;
  required?: boolean;
  onInput: (v: string) => void;
}) {
  const [shown, setShown] = useState(false);
  return (
    <div class="relative">
      <input
        id={props.id}
        name={props.name}
        // Preact 11 types an input's attributes per type, and a type that
        // switches between two of them fits none; one element keeps focus.
        type={(shown ? 'text' : 'password') as 'text'}
        autocomplete="new-password"
        value={props.value}
        placeholder={props.placeholder}
        required={props.required}
        onInput={(e) => props.onInput((e.target as HTMLInputElement).value)}
        class={INPUT + ' pr-9'}
      />
      <button
        type="button"
        onClick={() => setShown(!shown)}
        class="chip absolute right-1 top-1/2 -translate-y-1/2 flex items-center justify-center w-8 h-8 text-gray-400 hover:text-white rounded-full"
        aria-label={shown ? 'Hide' : 'Show'}
        aria-pressed={shown}
      >
        <EyeIcon open={shown} />
      </button>
    </div>
  );
}

// Settings: a list of options in a panel, each a row with its control

/** An on/off switch; name it with label, or labelledBy for a visible one. */
export function Toggle({
  checked,
  onChange,
  label,
  labelledBy,
  describedBy,
  disabled,
}: {
  checked: boolean;
  onChange: (on: boolean) => void;
  label?: string;
  labelledBy?: string;
  describedBy?: string;
  disabled?: boolean;
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      aria-labelledby={labelledBy}
      aria-describedby={describedBy}
      disabled={disabled}
      class="switch"
      onClick={() => onChange(!checked)}
    />
  );
}

/** One choice of a few, as a row of chips; the chosen one is the white pill. */
export function Choice<T extends string | number>({
  value,
  options,
  onChange,
  labelledBy,
}: {
  value: T;
  options: { value: T; label: string }[];
  onChange: (v: T) => void;
  labelledBy: string;
}) {
  return (
    <div role="radiogroup" aria-labelledby={labelledBy} class="flex flex-wrap gap-2">
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          role="radio"
          aria-checked={o.value === value}
          class={chip(o.value === value)}
          onClick={() => o.value !== value && onChange(o.value)}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

/** The rows of a settings panel, a hairline between them. */
export const SETTING_ROWS = 'divide-y divide-white/8 -my-1';
/** A select or input in a settings row: one width down the page, the row's on a phone. */
export const SETTING_CONTROL = 'w-full sm:w-64';

/**
 * A setting: its name and a line about it on the left, its control on the
 * right. The label is the element with id; a control names itself by it
 * (labelledBy, or a <label for>). A wide control (a select, a row of
 * chips) goes under the text on a phone; inline (a switch) stays beside.
 */
export function SettingRow({
  id,
  label,
  htmlFor,
  hint,
  inline,
  children,
}: {
  id: string;
  label: string;
  /** The control's id, when it is one a <label> can name. */
  htmlFor?: string;
  hint?: ComponentChildren;
  inline?: boolean;
  children: ComponentChildren;
}) {
  return (
    <div class={'flex justify-between gap-x-6 gap-y-2.5 py-3.5 ' + (inline ? 'items-center' : 'flex-col sm:flex-row sm:items-center')}>
      <div class="min-w-0">
        {htmlFor ? (
          <label id={id} for={htmlFor} class="block text-[15px] font-medium">
            {label}
          </label>
        ) : (
          <div id={id} class="text-[15px] font-medium">
            {label}
          </div>
        )}
        {hint && (
          <p id={id + '-hint'} class="mt-0.5 text-[13px] leading-snug text-gray-400">
            {hint}
          </p>
        )}
      </div>
      <div class="flex-shrink-0 max-w-full">{children}</div>
    </div>
  );
}
