// A person's preferences for the home page and live TV: the page Reeltinee
// opens on, the clock times are written in, the category the guide opens
// on, and their channels: which come first (their favorites) and which
// are left out of the guide, and the order of their Home rows and which are
// hidden. Each change is saved as it is made.
//
// A favorite channel is an item favorited (PUT /items/{ref}/favorite), as
// a film is; which ones are comes from the home page's favorites row.

import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import { api, type Client, errorMessage } from '../../api/client';
import { setFavorite } from '../../api/playback';
import type { Category, Item, Page, Preferences } from '../../api/types';
import { StarIcon } from '../../components/Icons';
import {
  BTN_SMALL,
  Choice,
  ErrorBox,
  INPUT,
  Poster,
  SECTION,
  SECTION_TITLE,
  SELECT,
  SETTING_CONTROL,
  SETTING_ROWS,
  SettingRow,
  Toggle,
} from '../../components/ui';
import { useGet } from '../../lib/hooks';
import { type CategoryRow, categoryPrefs, editorRows, moveCategory } from '../../lib/guideCategories';
import { DEFAULT_HOME_ROWS, homeRowAppOnly, homeRowLabel, homeRowListed, moveHomeRow } from '../../lib/homeRows';
import { savePrefs, usePrefs } from '../../lib/prefs';
import { categoryLabel } from '../Library';
import { useFavoriteChannels } from '../Guide';
import { PrefsIntro } from './common';

/** Channels per request, and the most asked for: a list longer than this is searched, not scrolled. */
const PAGE = 500;
const MOST = 5000;
/** The most rows drawn at once. */
const ROWS = 200;

/** Every channel the person may see, in channel-number order. */
export function useChannels(client: Client = api): { channels: Item[]; loading: boolean; error: string } {
  const [channels, setChannels] = useState<Item[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  useEffect(() => {
    const ac = new AbortController();
    (async () => {
      let all: Item[] = [];
      let cursor: string | undefined;
      do {
        const p = await client.get<Page>('/channels', { query: { sort: 'number', limit: PAGE, cursor }, signal: ac.signal });
        all = all.concat(p.items ?? []);
        cursor = p.next;
        if (!ac.signal.aborted) setChannels(all);
      } while (cursor && all.length < MOST);
    })()
      .catch((e: unknown) => {
        if (!ac.signal.aborted) setError(errorMessage(e));
      })
      .finally(() => {
        if (!ac.signal.aborted) setLoading(false);
      });
    return () => ac.abort();
  }, [client]);
  return { channels, loading, error };
}

/** The channels whose number or name has text in it. */
export function matchChannels(channels: Item[], text: string): Item[] {
  const t = text.trim().toLowerCase();
  if (!t) return channels;
  return channels.filter((c) => c.title.toLowerCase().includes(t) || String(c.number ?? '').startsWith(t));
}

const START_PAGES: { value: Preferences['start_page']; label: string }[] = [
  { value: 'home', label: 'Home' },
  { value: 'guide', label: 'Live TV guide' },
  { value: 'movies', label: 'Movies' },
  { value: 'series', label: 'Series' },
];

const CLOCKS: { value: Preferences['clock']; label: string }[] = [
  { value: '', label: 'Same as this device' },
  { value: '12', label: '12-hour' },
  { value: '24', label: '24-hour' },
];

export function LiveSection({ client = api }: { client?: Client }) {
  const p = usePrefs();
  const save = (patch: Partial<Preferences>) => void savePrefs(patch);
  const cats = useGet<{ categories: Category[] }>('/categories', { kind: 'channel' }, client);
  const categories = cats.data?.categories ?? [];
  const multi = useMemo(() => new Set(categories.map((c) => c.source.id)).size > 1, [categories]);
  const sorted = useMemo(
    () => [...categories].sort((a, b) => categoryLabel(a, multi).localeCompare(categoryLabel(b, multi))),
    [categories, multi],
  );

  return (
    <div id="live">
      <PrefsIntro>How the home page and live TV look for you, on every device you sign in on.</PrefsIntro>

      <section class={SECTION} aria-labelledby="opening-title">
        <h2 id="opening-title" class={SECTION_TITLE}>
          Home and clock
        </h2>
        <div class={SETTING_ROWS}>
          <SettingRow id="start-page-label" label="Open Reeltinee on" hint="The page you see first when you open Reeltinee.">
            <Choice labelledBy="start-page-label" value={p.start_page} options={START_PAGES} onChange={(v) => save({ start_page: v })} />
          </SettingRow>
          <SettingRow id="clock-label" label="Clock" hint="How times are written in the guide and elsewhere.">
            <Choice labelledBy="clock-label" value={p.clock} options={CLOCKS} onChange={(v) => save({ clock: v })} />
          </SettingRow>
        </div>
      </section>

      <HomeRowsPanel />

      <section class={SECTION} aria-labelledby="guide-title">
        <h2 id="guide-title" class={SECTION_TITLE}>
          TV guide
        </h2>
        <div class={SETTING_ROWS}>
          <SettingRow id="guide-category-label" htmlFor="guide-category-pref" label="Guide opens on" hint="The group of channels the guide shows first.">
            <select
              id="guide-category-pref"
              class={SELECT + ' ' + SETTING_CONTROL}
              value={p.guide_category}
              onChange={(e) => save({ guide_category: (e.target as HTMLSelectElement).value })}
            >
              <option value="">All channels</option>
              {/* Kept while the list loads, or if the category has since gone. */}
              {p.guide_category && !sorted.some((c) => c.id === p.guide_category) && (
                <option value={p.guide_category}>{cats.loading ? 'Loading…' : 'A category no longer here'}</option>
              )}
              {sorted.map((c) => (
                <option key={c.id} value={c.id}>
                  {categoryLabel(c, multi)}
                </option>
              ))}
            </select>
          </SettingRow>
          <SettingRow
            id="favorites-first-label"
            inline
            label="Favorite channels first"
            hint="Channels you star below come first in the guide."
          >
            <Toggle labelledBy="favorites-first-label" checked={p.favorites_first} onChange={(on) => save({ favorites_first: on })} />
          </SettingRow>
        </div>
      </section>

      {p.guide_categories && <GuideCategoriesPanel client={client} />}

      <ChannelsPanel client={client} />
    </div>
  );
}

/** The channels: a star for a favorite (when favorites come first), a switch to leave one out of the guide. */
function ChannelsPanel({ client }: { client: Client }) {
  const p = usePrefs();
  const { channels, loading, error } = useChannels(client);
  const [text, setText] = useState('');
  const known = useFavoriteChannels(p.favorites_first, client);
  // Stars changed here, over what the server last said.
  const [starred, setStarred] = useState<Record<string, boolean>>({});
  const [starError, setStarError] = useState('');
  const hidden = useMemo(() => new Set(p.hidden_channels), [p.hidden_channels]);
  const found = useMemo(() => matchChannels(channels, text), [channels, text]);
  const isFavorite = (ref: string) => starred[ref] ?? !!known?.has(ref);

  function show(ref: string, on: boolean) {
    const next = new Set(hidden);
    if (on) next.delete(ref);
    else next.add(ref);
    void savePrefs({ hidden_channels: [...next] });
  }

  function star(ref: string, on: boolean) {
    setStarred((s) => ({ ...s, [ref]: on }));
    setStarError('');
    setFavorite(ref, on, client).catch((e: unknown) => {
      setStarred((s) => ({ ...s, [ref]: !on }));
      setStarError(errorMessage(e));
    });
  }

  return (
    <section class={SECTION} aria-labelledby="channels-title">
      <div class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 mb-1">
        <h2 id="channels-title" class={SECTION_TITLE + ' !mb-0'}>
          Channels
        </h2>
        <div class="flex items-center gap-3 min-h-9 text-sm text-gray-400">
          <span role="status">{hidden.size === 0 ? 'None hidden' : `${hidden.size} hidden`}</span>
          {hidden.size > 0 && (
            <button type="button" class={BTN_SMALL} onClick={() => void savePrefs({ hidden_channels: [] })}>
              Show all
            </button>
          )}
        </div>
      </div>
      <p class="text-[13px] leading-snug text-gray-400 mb-3">
        Switch off a channel you never watch and it stays out of the guide and search.
        {p.favorites_first && ' Star the ones you watch most.'}
      </p>
      <ErrorBox class="mb-3">{error || starError}</ErrorBox>
      <label class="sr-only" for="channel-search">
        Find a channel
      </label>
      <input
        id="channel-search"
        type="search"
        class={INPUT + ' mb-2'}
        placeholder="Find a channel by name or number"
        value={text}
        onInput={(e) => setText((e.target as HTMLInputElement).value)}
      />
      {loading && channels.length === 0 && (
        <p class="py-3 text-sm text-gray-400" role="status">
          Loading channels...
        </p>
      )}
      {!loading && !error && channels.length === 0 && <p class="py-3 text-sm text-gray-400">No channels yet.</p>}
      {channels.length > 0 && found.length === 0 && <p class="py-3 text-sm text-gray-400">No channel matches "{text.trim()}".</p>}
      {found.length > 0 && (
        <ul class="max-h-[26rem] overflow-y-auto -mx-1 px-1 divide-y divide-white/8" aria-label="Channels">
          {found.slice(0, ROWS).map((c) => {
            const name = (c.number !== undefined ? c.number + ' ' : '') + c.title;
            const fav = isFavorite(c.ref);
            const shown = !hidden.has(c.ref);
            return (
              <li key={c.ref} class="flex items-center gap-3 min-h-14 py-1.5">
                <span class="w-8 flex-shrink-0 text-right text-xs text-gray-400 tabular-nums">{c.number}</span>
                <span class="w-9 h-9 flex-shrink-0 flex items-center justify-center">
                  <Poster src={c.image} alt="" class="max-w-full max-h-full object-contain" />
                </span>
                <span class={'flex-1 min-w-0 truncate text-[15px] ' + (shown ? '' : 'text-gray-500')}>{c.title}</span>
                {p.favorites_first && (
                  <button
                    type="button"
                    class={'chip relative flex-shrink-0 flex items-center justify-center w-9 h-9 rounded-full hover:bg-white/10 ' + (fav ? 'text-white' : 'text-gray-500')}
                    aria-pressed={fav}
                    aria-label={`${name}: favorite`}
                    title={fav ? 'A favorite: first in the guide' : 'Make it a favorite'}
                    onClick={() => star(c.ref, !fav)}
                  >
                    <StarIcon on={fav} />
                  </button>
                )}
                <Toggle label={`${name}: show in guide`} checked={shown} onChange={(on) => show(c.ref, on)} />
              </li>
            );
          })}
        </ul>
      )}
      {found.length > ROWS && (
        <p class="pt-3 text-[13px] text-gray-400">
          Showing the first {ROWS} of {found.length}. Search to find another.
        </p>
      )}
    </section>
  );
}

/** More categories than this get a filter field above the list. */
const FILTER_FROM = 12;

/**
 * The guide's channel categories: each with buttons to move it and a switch
 * to show or hide it, and a way back to the default (by name, none hidden).
 * The server applies the list to every device's guide.
 */
function GuideCategoriesPanel({ client }: { client: Client }) {
  const saved = usePrefs().guide_categories;
  const savedKey = saved ? JSON.stringify(saved) : '';
  const [all, setAll] = useState<Category[] | null>(null);
  const [error, setError] = useState('');
  const [text, setText] = useState('');
  const section = useRef<HTMLElement>(null);
  useEffect(() => {
    const ac = new AbortController();
    client
      .get<{ categories: Category[] }>('/categories', { query: { kind: 'channel', all: 'true' }, signal: ac.signal })
      .then((d) => {
        setAll(d.categories ?? []);
        setError('');
      })
      .catch((e: unknown) => {
        if (!ac.signal.aborted) setError(errorMessage(e));
      });
    return () => ac.abort();
  }, [client, savedKey]);
  // Opened from the guide's Edit categories: bring it into view.
  useEffect(() => {
    if (all && window.location.hash === '#guide-categories') section.current?.scrollIntoView({ block: 'start' });
  }, [all !== null]);

  const cats = all ?? [];
  const multi = useMemo(() => new Set(cats.map((c) => c.source.id)).size > 1, [cats]);
  const label = (c: Category) => categoryLabel(c, multi);
  // Shown at once; the server's list follows the save.
  const [rows, setRows] = useState<CategoryRow[]>([]);
  useEffect(() => setRows(editorRows(cats, saved, label)), [all, multi]);
  const save = (next: CategoryRow[]) => {
    setRows(next);
    void savePrefs({ guide_categories: categoryPrefs(next) });
  };
  const hiddenCount = rows.filter((r) => r.hidden).length;
  const isDefault = !saved || saved.length === 0;
  const t = text.trim().toLowerCase();
  const shown = rows.map((r, i) => ({ r, i })).filter(({ r }) => !t || label(r.cat).toLowerCase().includes(t));

  return (
    <section ref={section} id="guide-categories" class={SECTION} aria-labelledby="guide-categories-title">
      <div class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 mb-1">
        <h2 id="guide-categories-title" class={SECTION_TITLE + ' !mb-0'}>
          Guide categories
        </h2>
        <div class="flex items-center gap-3 min-h-9 text-sm text-gray-400">
          <span role="status">{hiddenCount === 0 ? 'No categories hidden' : `${hiddenCount} ${hiddenCount === 1 ? 'category' : 'categories'} hidden`}</span>
          <button
            type="button"
            class={BTN_SMALL}
            disabled={isDefault}
            onClick={() => {
              setRows(editorRows(cats.map((c) => ({ ...c, hidden: false })), [], label));
              void savePrefs({ guide_categories: [] });
            }}
          >
            Reset to default
          </button>
        </div>
      </div>
      <p class="text-[13px] leading-snug text-gray-400 mb-3">
        Choose which categories the guide lists and in what order, on every device you sign in on. A hidden category's channels stay in All
        channels and Search.
      </p>
      {error && <ErrorBox>{error}</ErrorBox>}
      {!all && !error && <p class="text-sm text-gray-400">Loading…</p>}
      {all && rows.length === 0 && <p class="text-sm text-gray-400">No categories yet.</p>}
      {rows.length > FILTER_FROM && (
        <input
          type="search"
          class={INPUT + ' mb-2 w-full sm:max-w-xs'}
          placeholder="Filter categories"
          aria-label="Filter categories"
          value={text}
          onInput={(e) => setText((e.target as HTMLInputElement).value)}
        />
      )}
      {rows.length > 0 && (
        <ul aria-label="Guide categories" class="max-h-[32rem] overflow-y-auto -mx-1 px-1 divide-y divide-white/8">
          {shown.map(({ r, i }) => {
            const name = label(r.cat);
            return (
              <li key={r.cat.id} class="flex flex-wrap items-center gap-x-3 gap-y-1 min-h-14 py-1.5">
                <span class={'flex-1 min-w-[8rem] truncate text-[15px] ' + (r.hidden ? 'text-gray-500' : '')}>{name}</span>
                <span class="flex items-center gap-2">
                  <button type="button" class={BTN_SMALL} aria-label={`Move ${name} to the top`} disabled={i === 0} onClick={() => save(moveCategory(rows, i, 0))}>
                    Top
                  </button>
                  <button type="button" class={BTN_SMALL} aria-label={`Move ${name} up`} disabled={i === 0} onClick={() => save(moveCategory(rows, i, i - 1))}>
                    Up
                  </button>
                  <button
                    type="button"
                    class={BTN_SMALL}
                    aria-label={`Move ${name} down`}
                    disabled={i === rows.length - 1}
                    onClick={() => save(moveCategory(rows, i, i + 1))}
                  >
                    Down
                  </button>
                  <Toggle label={`${name}: show in the guide`} checked={!r.hidden} onChange={(on) => save(rows.map((x, k) => (k === i ? { ...x, hidden: !on } : x)))} />
                </span>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}

/** The Home rows: each with buttons to move it and a switch to show or hide it, and a way back to the default. */
function HomeRowsPanel() {
  const rows = usePrefs().home_rows;
  const save = (next: Preferences['home_rows']) => void savePrefs({ home_rows: next });
  // Rows from a newer server that this app can't name stay in the list it saves, unlisted.
  const listed = rows.map((r, i) => ({ r, i })).filter(({ r }) => homeRowListed(r.id));
  const isDefault = rows.length === DEFAULT_HOME_ROWS.length && rows.every((r, i) => r.id === DEFAULT_HOME_ROWS[i]!.id && !r.hidden);
  return (
    <section class={SECTION} aria-labelledby="home-rows-title">
      <div class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 mb-1">
        <h2 id="home-rows-title" class={SECTION_TITLE + ' !mb-0'}>
          Home rows
        </h2>
        <button type="button" class={BTN_SMALL} disabled={isDefault} onClick={() => save(DEFAULT_HOME_ROWS)}>
          Reset to default
        </button>
      </div>
      <p class="text-[13px] leading-snug text-gray-400 mb-3">Choose which rows Home shows and in what order, on every device you sign in on.</p>
      <ul aria-label="Home rows" class="divide-y divide-white/8">
        {listed.map(({ r, i }, k) => {
          const name = homeRowLabel(r.id);
          return (
            <li key={r.id} class="flex items-center gap-3 min-h-14 py-1.5">
              <div class="flex-1 min-w-0 flex flex-col">
                <span class={'truncate text-[15px] ' + (r.hidden ? 'text-gray-500' : '')}>{name}</span>
                {homeRowAppOnly(r.id) && <span class="text-[12px] leading-tight text-gray-400">On Apple TV and iPhone</span>}
              </div>
              <button type="button" class={BTN_SMALL} aria-label={`Move ${name} up`} disabled={k === 0} onClick={() => save(moveHomeRow(rows, i, -1))}>
                Move up
              </button>
              <button type="button" class={BTN_SMALL} aria-label={`Move ${name} down`} disabled={k === listed.length - 1} onClick={() => save(moveHomeRow(rows, i, 1))}>
                Move down
              </button>
              <Toggle label={`${name}: show on Home`} checked={!r.hidden} onChange={(on) => save(rows.map((x) => (x.id === r.id ? { ...x, hidden: !on } : x)))} />
            </li>
          );
        })}
      </ul>
    </section>
  );
}
