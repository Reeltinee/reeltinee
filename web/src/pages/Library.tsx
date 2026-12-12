// Movies and Shows, "what do I have?", complete and with no recommendations.
//
// /movies and /series with no filter are each kind's landing (owner,
// 2026-12-11: the old /library landing is gone; Home holds collections and
// the library's featured lists): a search box, a sort and filter chips
// (Unwatched, Favorites, Decade), then the caller's genres, what is coming
// soon (titles yet to come out, to favorite ahead of time), Stream now (what
// the libraries stream rather than hold: top rated and by genre) and decades,
// from GET /library/landing?kind=. A tile, a filter or All movies opens the
// grid: /movies and /series with ?genre=, ?decade=, ?unwatched=true and
// ?sort= (vod.html, series.html "Browse All"), infinite scroll by cursor.
// ?favorites=1 lists every favorite of the kind (GET /favorites?kind=).
// Old /library addresses lead to these (libraryRedirect). Live TV is the
// guide (Guide.tsx).

import { pageTitle } from '../brand/theme';
import { useEffect, useMemo, useState } from 'preact/hooks';
import { api, type Client } from '../api/client';
import { type Kind, listPath } from '../api/catalog';
import type { Category, Collection, Genres, HomeRow, Landing, LandingDecade, LandingGenre, Sort } from '../api/types';
import { Chip, GUTTER, PosterShelf } from '../components/Shelf';
import { PhoneHeader } from '../components/Shell';
import { Artwork, BTN_SECONDARY, ErrorBox, INPUT, NAV, PageTitle, POSTER_GRID, PosterCard, SELECT, tint } from '../components/ui';
import { useCursorList, useGet } from '../lib/hooks';
import { Link, navigate } from '../lib/router';
import { isLanding } from '../lib/browse';
import { arrowNav } from '../lib/spatial';

export const SORTS: { value: Sort; label: string }[] = [
  { value: 'title', label: 'A-Z' },
  { value: 'rating', label: 'Rating' },
  { value: 'added', label: 'Newest' },
  { value: 'year', label: 'Year' },
];

const TITLE: Record<Kind, string> = { movie: 'Movies', series: 'Shows' };
const PLURAL: Record<Kind, string> = { movie: 'movies', series: 'shows' };

/** The ?sort= of a grid, or the default. */
export function sortParam(q: URLSearchParams, fallback: Sort = 'title'): Sort {
  const s = q.get('sort') as Sort | null;
  return SORTS.some((x) => x.value === s) ? s! : fallback;
}

/** The ?decade= of a page: a decade's first year, "0" for before 1970 ("older" too), or "". */
export function decadeParam(q: URLSearchParams): string {
  const d = (q.get('decade') ?? '').trim().toLowerCase();
  if (d === 'older') return '0';
  return /^\d{1,4}$/.test(d) ? String(Number(d)) : '';
}

/** "1990s", or "Older" for decade 0. */
export function decadeLabel(decade: string | number): string {
  return Number(decade) === 0 ? 'Older' : `${decade}s`;
}

/** The decades a grid offers before the landing has said which there are: this one back to the 1970s, then Older. */
function defaultDecades(): LandingDecade[] {
  const out: LandingDecade[] = [];
  for (let d = Math.floor(new Date().getFullYear() / 10) * 10; d >= 1970; d -= 10) out.push({ decade: d, label: decadeLabel(d), count: 0 });
  out.push({ decade: 0, label: 'Older', count: 0 });
  return out;
}

/** "[Source] Category" when more than one source has categories, as settings.html labels them. */
export function categoryLabel(c: Category, multiSource: boolean): string {
  return multiSource ? `[${c.source.name}] ${c.name}` : c.name;
}

export interface Filters {
  genre?: string;
  decade?: string;
  unwatched?: boolean;
  sort?: string;
  category?: string;
}

/** Where a filter leads: a kind's grid (/movies?genre=Comedy); with none, the kind's landing. */
export function gridHref(kind: Kind, f: Filters): string {
  const q = new URLSearchParams();
  if (f.genre) q.set('genre', f.genre);
  if (f.decade) q.set('decade', f.decade);
  if (f.unwatched) q.set('unwatched', 'true');
  if (f.category) q.set('category', f.category);
  if (f.sort) q.set('sort', f.sort);
  const s = q.toString();
  return listPath(kind) + (s ? '?' + s : '');
}

/** "3 films", "1 show", "12 titles". */
function count(n: number, kind: Kind | undefined): string {
  const [one, many] = kind === 'movie' ? ['film', 'films'] : kind === 'series' ? ['show', 'shows'] : ['title', 'titles'];
  return `${n} ${n === 1 ? one : many}`;
}

/** "3 films · 2 owned". */
export function collectionLine(c: Collection): string {
  return `${c.count} ${c.count === 1 ? 'film' : 'films'} · ${c.owned_count} owned`;
}

/**
 * Every film or series matching a filter, as posters, loading more as the
 * end comes into view.
 */
export function TitleGrid({
  kind,
  sort,
  genre = '',
  category = '',
  decade = '',
  unwatched = false,
  client = api,
}: {
  kind: Kind;
  sort: Sort;
  genre?: string;
  category?: string;
  decade?: string;
  unwatched?: boolean;
  client?: Client;
}) {
  const list = useCursorList(
    listPath(kind),
    { category: category || undefined, genre: genre || undefined, decade: decade || undefined, unwatched: unwatched ? 'true' : undefined, sort },
    60,
    client,
  );
  const filtered = !!(category || genre || decade || unwatched);
  const empty = !list.loading && !list.error && list.items.length === 0;
  return (
    <>
      {list.items.length === 0 && list.loading ? (
        <div class={POSTER_GRID} role="status" aria-label={`Loading ${PLURAL[kind]}`}>
          {Array.from({ length: 12 }, (_, i) => (
            <div key={i} class="aspect-[2/3] rounded-lg bg-white/5 animate-pulse" />
          ))}
        </div>
      ) : (
        <ul class={POSTER_GRID}>
          {list.items.map((it) => (
            <li key={it.ref}>
              <PosterCard item={it} />
            </li>
          ))}
        </ul>
      )}
      {empty && (
        <div class="text-center text-gray-400 py-12">
          <p class="text-xl mb-2">
            No {PLURAL[kind]} {filtered ? 'here' : 'yet'}
          </p>
          {!filtered && <p>Sources are indexed after an admin adds them in Settings.</p>}
        </div>
      )}
      <ErrorBox class="mb-4" retry={list.retry}>{list.error}</ErrorBox>
      {list.items.length > 0 && list.loading && (
        <p class="text-center text-gray-400 py-4" role="status">
          Loading more…
        </p>
      )}
      <div ref={list.sentinel} aria-hidden="true" class="h-px" />
    </>
  );
}

/** A select of decades that leads somewhere when one is chosen. */
function DecadeSelect({ id, value, decades, onChange }: { id: string; value: string; decades: LandingDecade[]; onChange: (d: string) => void }) {
  const list = value && !decades.some((d) => String(d.decade) === value) ? [...decades, { decade: Number(value), label: decadeLabel(value), count: 0 }] : decades;
  return (
    <>
      <label class="sr-only" for={id}>
        Decade
      </label>
      <select id={id} class={SELECT} value={value} onChange={(e) => onChange((e.target as HTMLSelectElement).value)}>
        <option value="">Any decade</option>
        {list.map((d) => (
          <option key={d.decade} value={String(d.decade)}>
            {d.label}
          </option>
        ))}
      </select>
    </>
  );
}

/** The Movies or Series grid, filtered by genre, category, decade and unwatched, in a sort. */
export function Library({ kind, query, client = api }: { kind: Kind; query: URLSearchParams; client?: Client }) {
  const title = TITLE[kind];
  const category = query.get('category') ?? '';
  const genre = query.get('genre') ?? '';
  const decade = decadeParam(query);
  const unwatched = query.get('unwatched') === 'true';
  const sort = sortParam(query);
  const heading = [genre, decade ? decadeLabel(decade) : '', title].filter(Boolean).join(' · ');

  useEffect(() => {
    document.title = pageTitle(heading);
  }, [heading]);

  const cats = useGet<{ categories: Category[] }>('/categories', { kind }, client);
  const genres = useGet<Genres>('/genres', { kind }, client);

  const categories = cats.data?.categories ?? [];
  const multi = useMemo(() => new Set(categories.map((c) => c.source.id)).size > 1, [categories]);
  const sorted = useMemo(
    () => [...categories].sort((a, b) => categoryLabel(a, multi).localeCompare(categoryLabel(b, multi))),
    [categories, multi],
  );
  const genreNames = useMemo(() => {
    const names = (genres.data?.genres ?? []).map((g) => g.name).sort((a, b) => a.localeCompare(b));
    return genre && !names.includes(genre) ? [genre, ...names] : names;
  }, [genres.data, genre]);
  const decades = useMemo(defaultDecades, []);

  function setParam(name: string, value: string) {
    const q = new URLSearchParams(query);
    if (value) q.set(name, value);
    else q.delete(name);
    const s = q.toString();
    navigate(listPath(kind) + (s ? '?' + s : ''), { replace: true });
  }

  const toggled = new URLSearchParams(query);
  if (unwatched) toggled.delete('unwatched');
  else toggled.set('unwatched', 'true');
  const unwatchedHref = listPath(kind) + (toggled.toString() ? '?' + toggled.toString() : '');

  return (
    <div class="min-w-0" onKeyDown={arrowNav}>
      <div class="flex flex-wrap items-center justify-between gap-2 mb-4">
        <PageTitle>{heading}</PageTitle>
        <div class="flex gap-2">
          <Link {...NAV} href={`/search?kinds=${kind}`} class={BTN_SECONDARY}>
            Search
          </Link>
        </div>
      </div>

      <div class="mb-4 flex flex-wrap items-center gap-2">
        {genreNames.length > 0 && (
          <>
            <label class="sr-only" for="genre-select">
              Genre
            </label>
            <select id="genre-select" class={SELECT} value={genre} onChange={(e) => setParam('genre', (e.target as HTMLSelectElement).value)}>
              <option value="">All genres</option>
              {genreNames.map((g) => (
                <option key={g} value={g}>
                  {g}
                </option>
              ))}
            </select>
          </>
        )}
        <label class="sr-only" for="category-select">
          Category
        </label>
        <select
          id="category-select"
          class={SELECT}
          value={category}
          onChange={(e) => setParam('category', (e.target as HTMLSelectElement).value)}
        >
          <option value="">All categories</option>
          {sorted.map((c) => (
            <option key={c.id} value={c.id}>
              {categoryLabel(c, multi)}
            </option>
          ))}
        </select>
        <DecadeSelect id="decade-select" value={decade} decades={decades} onChange={(d) => setParam('decade', d)} />
        <label class="sr-only" for="sort-select">
          Sort
        </label>
        <select id="sort-select" class={SELECT} value={sort} onChange={(e) => setParam('sort', (e.target as HTMLSelectElement).value)}>
          {SORTS.map((s) => (
            <option key={s.value} value={s.value}>
              {s.label}
            </option>
          ))}
        </select>
        <Chip href={unwatchedHref} on={unwatched}>
          Unwatched
        </Chip>
        <Chip href={favoritesHref(kind)} on={false}>
          Favorites
        </Chip>
      </div>

      <TitleGrid kind={kind} sort={sort} genre={genre} category={category} decade={decade} unwatched={unwatched} client={client} />
    </div>
  );
}

// The landing of each kind, and its favorites.

/** A kind's favorites: every favorite film, or every favorite show. */
export function favoritesHref(kind: Kind): string {
  return listPath(kind) + '?favorites=1';
}

/**
 * Where an address of the old landing goes: /library?show=series&genre=Comedy
 * to /series?genre=Comedy, /library?favorites=1 to /movies?favorites=1, and
 * anything else to Movies.
 */
export function libraryRedirect(query: URLSearchParams): string {
  const show = query.get('show');
  const kind: Kind = show === 'series' ? 'series' : 'movie';
  const q = new URLSearchParams();
  for (const k of ['genre', 'decade', 'unwatched', 'sort', 'category']) {
    const v = query.get(k);
    if (v) q.set(k, v);
  }
  if (query.get('favorites') === '1' || show === 'favorites') q.set('favorites', '1');
  const s = q.toString();
  return listPath(kind) + (s ? '?' + s : '');
}

/**
 * The library's featured lists (curated lists a media server tags as a
 * shelf, such as an MDBList list): the landing's stream_now rows of a
 * source's own catalog. Home shows them; the landing keeps the rest.
 */
export function featuredLists(landing: Landing | undefined): HomeRow[] {
  return (landing?.stream_now ?? []).filter((r) => r.id.startsWith('stream_source_'));
}

const SECTION_TITLE = 'text-[17px] sm:text-xl font-bold text-gray-100 mb-3';
/** How many genre tiles show before "Show all". */
const GENRES_SHOWN = 12;

function GenreTiles({ genres, kind }: { genres: LandingGenre[]; kind: Kind }) {
  const [all, setAll] = useState(false);
  if (!genres.length) return null;
  const shown = all ? genres : genres.slice(0, GENRES_SHOWN);
  return (
    <section aria-labelledby="library-genres" class={GUTTER}>
      <h2 id="library-genres" class={SECTION_TITLE}>
        Genres
      </h2>
      <ul class="grid grid-cols-2 sm:grid-cols-3 gap-2.5 sm:gap-3.5">
        {shown.map((g) => (
          <li key={g.name}>
            <Link
              {...NAV}
              href={gridHref(kind, { genre: g.name })}
              aria-label={`${g.name}, ${count(g.count, kind)}`}
              class="card relative block aspect-[16/9] sm:aspect-[5/2] rounded-xl overflow-hidden"
              style={{ backgroundColor: tint(g.name, 22) }}
            >
              <Artwork src={g.image} title={g.name} named={false} class="object-cover object-[50%_25%] opacity-60" />
              <span class="absolute inset-0 bg-gradient-to-t from-black/85 via-black/40 to-transparent" />
              <span class="absolute left-3 right-3 bottom-2.5 sm:left-4 sm:bottom-3">
                <span class="block text-[15px] sm:text-lg font-bold text-white leading-tight truncate">{g.name}</span>
                {' '}
                <span class="block text-[11px] sm:text-xs text-gray-300">{count(g.count, kind)}</span>
              </span>
            </Link>
          </li>
        ))}
      </ul>
      {genres.length > GENRES_SHOWN && (
        <button type="button" {...NAV} class={BTN_SECONDARY + ' mt-3'} onClick={() => setAll(!all)}>
          {all ? 'Show fewer genres' : `Show all ${genres.length} genres`}
        </button>
      )}
    </section>
  );
}

/** A collection: its first posters fanned out, its name and how many it has (Home's Collections row). */
export function CollectionCard({ c }: { c: Collection }) {
  const posters = (c.images?.length ? c.images : c.image ? [c.image] : []).slice(0, 3);
  return (
    <li class="w-44 sm:w-56 flex-shrink-0">
      <Link {...NAV} href={'/collections/' + encodeURIComponent(c.ref)} class="card block rounded-xl" aria-label={`${c.name}, ${collectionLine(c)}`}>
        <span class="relative block h-40 sm:h-48 rounded-xl overflow-hidden" style={{ backgroundColor: tint(c.name, 18) }}>
          {posters.length ? (
            posters.map((src, i) => (
              <span
                key={src + i}
                class="absolute top-3 bottom-3 aspect-[2/3] rounded-md overflow-hidden shadow-lg shadow-black/60 bg-white/5"
                style={{ left: `${12 + i * 18}%`, zIndex: 3 - i, transform: `rotate(${(i - 1) * 4}deg)` }}
              >
                <Artwork src={src} title={c.name} named={false} />
              </span>
            ))
          ) : (
            <Artwork src={undefined} title={c.name} named={false} />
          )}
        </span>
        <span class="block mt-1.5 text-[13px] sm:text-sm font-semibold text-gray-100 truncate">{c.name}</span>
        <span class="block text-[11px] sm:text-xs text-gray-400">{collectionLine(c)}</span>
      </Link>
    </li>
  );
}

function DecadeTiles({ decades, kind }: { decades: LandingDecade[]; kind: Kind }) {
  if (!decades.length) return null;
  return (
    <section aria-labelledby="library-decades" class={GUTTER}>
      <h2 id="library-decades" class={SECTION_TITLE}>
        Decades
      </h2>
      <ul class="grid grid-cols-3 sm:grid-cols-4 lg:grid-cols-6 gap-2.5 sm:gap-3.5">
        {decades.map((d) => (
          <li key={d.decade}>
            <Link
              {...NAV}
              href={gridHref(kind, { decade: String(d.decade) })}
              aria-label={`${d.label}, ${count(d.count, kind)}`}
              class="card relative flex flex-col justify-end h-20 sm:h-24 px-3 py-2.5 rounded-xl overflow-hidden"
              style={{ backgroundColor: tint(d.label + ' decade', 22) }}
            >
              <span class="absolute inset-0 bg-gradient-to-br from-white/10 to-black/40" />
              <span class="relative text-lg sm:text-2xl font-extrabold tracking-tight text-white">{d.label}</span>
              <span class="relative text-[11px] sm:text-xs text-gray-300">{count(d.count, kind)}</span>
            </Link>
          </li>
        ))}
      </ul>
    </section>
  );
}

/** Every favorite of one kind, or of both (GET /favorites), more as the end scrolls into view. */
export function FavoritesGrid({ kind, client, title = 'Favorites' }: { kind: Kind | undefined; client: Client; title?: string }) {
  const list = useCursorList('/favorites', { kind }, 60, client);
  // Films and series only: favorite channels are Live TV's.
  const items = list.items.filter((it) => it.kind === 'movie' || it.kind === 'series');
  const what = kind === 'movie' ? 'film' : kind === 'series' ? 'show' : 'film or show';
  return (
    <section aria-labelledby="favorites-title">
      <h2 id="favorites-title" class={SECTION_TITLE}>
        {title}
      </h2>
      <ErrorBox class="mb-4" retry={list.retry}>{list.error}</ErrorBox>
      {items.length ? (
        <ul class={POSTER_GRID}>
          {items.map((it) => (
            <li key={it.ref}>
              <PosterCard item={it} />
            </li>
          ))}
        </ul>
      ) : list.loading || !list.done ? (
        <p class="text-gray-400 py-8" role="status">
          Loading…
        </p>
      ) : (
        !list.error && <p class="text-gray-400 py-8">No favorites yet. Favorite a {what} on its page and it shows up here.</p>
      )}
      {items.length > 0 && list.loading && (
        <p class="text-center text-gray-400 py-4" role="status">
          Loading more…
        </p>
      )}
      <div ref={list.sentinel} aria-hidden="true" class="h-px" />
    </section>
  );
}

/** A kind's favorites under its title and filters: /movies?favorites=1, /series?favorites=1. */
function KindFavorites({ kind, client }: { kind: Kind; client: Client }) {
  const title = TITLE[kind];
  useEffect(() => {
    document.title = pageTitle('Favorite ' + PLURAL[kind]);
  }, [kind]);
  return (
    <div class="min-w-0" onKeyDown={arrowNav}>
      <div class="flex flex-wrap items-center justify-between gap-2 mb-4">
        <PageTitle>{title}</PageTitle>
        <Link {...NAV} href={`/search?kinds=${kind}`} class={BTN_SECONDARY}>
          Search
        </Link>
      </div>
      <div class="mb-4 flex flex-wrap items-center gap-2" role="group" aria-label="Filters">
        <Chip href={gridHref(kind, { unwatched: true })} on={false}>
          Unwatched
        </Chip>
        <Chip href={listPath(kind)} on>
          Favorites
        </Chip>
      </div>
      <FavoritesGrid kind={kind} client={client} title={kind === 'movie' ? 'Favorite films' : 'Favorite shows'} />
    </div>
  );
}

/** The landing of a kind: browse, with nothing chosen for the person. */
function KindLanding({ kind, client }: { kind: Kind; client: Client }) {
  const title = TITLE[kind];
  useEffect(() => {
    document.title = pageTitle(title);
  }, [title]);
  const landing = useGet<Landing>('/library/landing', { kind }, client);
  const [text, setText] = useState('');
  const data = landing.data;
  const decades = data?.decades?.length ? data.decades : defaultDecades();
  const streams = (data?.stream_now ?? []).filter((r) => !r.id.startsWith('stream_source_'));

  const search = (e: Event) => {
    e.preventDefault();
    const q = text.trim();
    if (!q) return;
    navigate('/search?' + new URLSearchParams({ q, kinds: kind }).toString());
  };

  let body;
  if (landing.loading)
    body = (
      <div class={GUTTER} role="status">
        <span class="sr-only">Loading…</span>
        <div class="grid grid-cols-2 sm:grid-cols-3 gap-2.5 sm:gap-3.5">
          {Array.from({ length: 6 }, (_, i) => (
            <div key={i} class="aspect-[16/9] sm:aspect-[5/2] rounded-xl bg-white/5 animate-pulse" />
          ))}
        </div>
      </div>
    );
  else if (landing.error)
    body = (
      <div class={GUTTER}>
        <ErrorBox retry={landing.reload}>{landing.error}</ErrorBox>
      </div>
    );
  else if (data && !data.genres?.length && !data.decades?.length && !data.coming_soon?.items.length && !streams.length && !data.favorites_count)
    body = (
      <div class="text-center text-gray-400 py-12 px-4">
        <p class="text-xl mb-2">No {PLURAL[kind]} yet</p>
        <p>Sources are indexed after an admin adds them in Settings.</p>
      </div>
    );
  else
    body = (
      <>
        <GenreTiles genres={data?.genres ?? []} kind={kind} />
        {data?.coming_soon && (
          <PosterShelf id="library-coming-soon" title={data.coming_soon.title || 'Coming soon'} items={data.coming_soon.items} badges />
        )}
        {streams.map((row) => (
          <PosterShelf key={row.id} id={'library-' + row.id.replace(/_/g, '-')} title={row.title} items={row.items} />
        ))}
        <DecadeTiles decades={data?.decades ?? []} kind={kind} />
      </>
    );

  return (
    <div class="min-w-0 pb-8" onKeyDown={arrowNav}>
      <div class={GUTTER + ' pt-[calc(0.875rem+env(safe-area-inset-top))] sm:pt-[calc(5rem+env(safe-area-inset-top))] pb-4 sm:pb-6'}>
        <PhoneHeader class="sm:hidden mb-4" />
        <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <PageTitle>{title}</PageTitle>
          <form role="search" onSubmit={search} class="w-full sm:w-80">
            <input
              type="search"
              class={INPUT + ' w-full'}
              aria-label={`Search ${PLURAL[kind]}`}
              placeholder={`Search ${PLURAL[kind]}`}
              value={text}
              onInput={(e) => setText((e.target as HTMLInputElement).value)}
            />
          </form>
        </div>
        <div class="mt-4 flex flex-wrap items-center gap-2" role="group" aria-label="Filters">
          <Link {...NAV} href={gridHref(kind, { sort: 'title' })} class={BTN_SECONDARY}>
            All {PLURAL[kind]}
          </Link>
          <label class="sr-only" for="library-sort">
            Sort
          </label>
          <select id="library-sort" class={SELECT} value="" onChange={(e) => navigate(gridHref(kind, { sort: (e.target as HTMLSelectElement).value }))}>
            <option value="">Sort</option>
            {SORTS.map((s) => (
              <option key={s.value} value={s.value}>
                {s.label}
              </option>
            ))}
          </select>
          <Chip href={gridHref(kind, { unwatched: true })} on={false}>
            Unwatched
          </Chip>
          <Chip href={favoritesHref(kind)} on={false}>
            Favorites
          </Chip>
          <DecadeSelect id="library-decade" value="" decades={decades} onChange={(d) => navigate(gridHref(kind, { decade: d }))} />
        </div>
      </div>

      <div class="flex flex-col gap-6 sm:gap-9">{body}</div>
    </div>
  );
}

/** /movies and /series: the kind's landing, its favorites, or its grid, by the query. */
export function KindPage({ kind, query, client = api }: { kind: Kind; query: URLSearchParams; client?: Client }) {
  if (query.get('favorites') === '1') return <KindFavorites key={kind + ' favorites'} kind={kind} client={client} />;
  if (isLanding(query)) return <KindLanding key={kind} kind={kind} client={client} />;
  return <Library kind={kind} query={query} client={client} />;
}
