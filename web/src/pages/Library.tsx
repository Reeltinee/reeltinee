// The library, "what do I have?", complete and with no recommendations.
//
// /library is the landing: a search box, an All / Movies / Shows switch, a
// sort and filter chips (Unwatched, Favorites, Decade), then the caller's
// genres, collections, what is coming soon (titles yet to come out, to
// favorite ahead of time), Stream now (what the libraries stream rather
// than hold, by genre) and decades and their favorites, from GET
// /library/landing. A tile opens the grid: /movies and /series with
// ?genre=, ?decade=, ?unwatched=true and ?sort= (vod.html, series.html
// "Browse All"), infinite scroll by cursor. Under All, a filter shows the
// first of both kinds on /library itself, each with "See all" to its grid.
// Live TV is the guide (Guide.tsx).

import { pageTitle } from '../brand/theme';
import { useEffect, useMemo, useState } from 'preact/hooks';
import { api, type Client } from '../api/client';
import { type Kind, listPath } from '../api/catalog';
import type { Category, Collection, Genres, Landing, LandingDecade, LandingGenre, Page, Sort } from '../api/types';
import { Chip, GUTTER, PosterShelf, Shelf } from '../components/Shelf';
import { PhoneHeader } from '../components/Shell';
import { Artwork, BTN_SECONDARY, ErrorBox, INPUT, NAV, PageTitle, POSTER_GRID, PosterCard, SELECT, tint } from '../components/ui';
import { useCursorList, useGet } from '../lib/hooks';
import { Link, navigate } from '../lib/router';
import { arrowNav } from '../lib/spatial';

export const SORTS: { value: Sort; label: string }[] = [
  { value: 'title', label: 'A-Z' },
  { value: 'rating', label: 'Rating' },
  { value: 'added', label: 'Newest' },
  { value: 'year', label: 'Year' },
];

const TITLE: Record<Kind, string> = { movie: 'Movies', series: 'Series' };
const PLURAL: Record<Kind, string> = { movie: 'movies', series: 'series' };

export const LIBRARY = '/library';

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

/**
 * Where a filter leads: a kind's grid (/movies?genre=Comedy), or under
 * All the library's own page of both kinds (/library?genre=Comedy).
 */
export function gridHref(kind: Kind | 'all', f: Filters): string {
  const q = new URLSearchParams();
  if (f.genre) q.set('genre', f.genre);
  if (f.decade) q.set('decade', f.decade);
  if (f.unwatched) q.set('unwatched', 'true');
  if (f.category) q.set('category', f.category);
  if (f.sort) q.set('sort', f.sort);
  const s = q.toString();
  return (kind === 'all' ? LIBRARY : listPath(kind)) + (s ? '?' + s : '');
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
          <Link {...NAV} href={libraryHref(kind === 'movie' ? 'movies' : 'series')} class={BTN_SECONDARY}>
            Library
          </Link>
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
      </div>

      <TitleGrid kind={kind} sort={sort} genre={genre} category={category} decade={decade} unwatched={unwatched} client={client} />
    </div>
  );
}

// The landing.

type Show = 'all' | 'movies' | 'series';
const KIND_OF: Record<Show, Kind | undefined> = { all: undefined, movies: 'movie', series: 'series' };
const SHOW_LABEL: Record<Show, string> = { all: 'All', movies: 'Movies', series: 'Shows' };

/** The landing's own address: a kind and maybe its favorites. */
export function libraryHref(show: Show, favorites = false): string {
  const q = new URLSearchParams();
  if (show !== 'all') q.set('show', show);
  if (favorites) q.set('favorites', '1');
  const s = q.toString();
  return LIBRARY + (s ? '?' + s : '');
}

const SECTION_TITLE = 'text-[17px] sm:text-xl font-bold text-gray-100 mb-3';
/** How many genre tiles show before "Show all". */
const GENRES_SHOWN = 12;

function GenreTiles({ genres, kind }: { genres: LandingGenre[]; kind: Kind | undefined }) {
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
              href={gridHref(kind ?? 'all', { genre: g.name })}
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

/** A collection: its first posters fanned out, its name and how many it has. */
function CollectionCard({ c }: { c: Collection }) {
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

function DecadeTiles({ decades, kind }: { decades: LandingDecade[]; kind: Kind | undefined }) {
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
              href={gridHref(kind ?? 'all', { decade: String(d.decade) })}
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

function FavoritesLink({ n, show, kind }: { n: number; show: Show; kind: Kind | undefined }) {
  if (n <= 0) return null;
  return (
    <section aria-labelledby="library-favorites" class={GUTTER}>
      <h2 id="library-favorites" class={SECTION_TITLE}>
        Favorites
      </h2>
      <Link
        {...NAV}
        href={libraryHref(show, true)}
        class="card flex items-center justify-between gap-4 max-w-md px-4 py-3.5 rounded-xl bg-white/8 hover:bg-white/12"
      >
        <span>
          <span class="block text-[15px] font-semibold text-gray-100">Your favorites</span>
          <span class="block text-xs text-gray-400">{count(n, kind)}</span>
        </span>
        <span aria-hidden="true" class="text-gray-400 text-xl">
          ›
        </span>
      </Link>
    </section>
  );
}

/** Every favorite film or series (GET /favorites), of the kind chosen, more as the end scrolls into view. */
function FavoritesGrid({ kind, client }: { kind: Kind | undefined; client: Client }) {
  const list = useCursorList('/favorites', { kind }, 60, client);
  // Under All, the films and series: favorite channels are the guide's.
  const items = kind ? list.items : list.items.filter((it) => it.kind === 'movie' || it.kind === 'series');
  return (
    <section aria-labelledby="favorites-title" class={GUTTER}>
      <h2 id="favorites-title" class={SECTION_TITLE}>
        Favorites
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
        !list.error && <p class="text-gray-400 py-8">No favorites yet. Favorite a film or series on its page and it shows up here.</p>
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

/** Under All with a filter: the first of each kind that matches, each with "See all" to its grid. */
function Sample({ kind, f, client }: { kind: Kind; f: Filters; client: Client }) {
  const sort = (SORTS.some((s) => s.value === f.sort) ? f.sort : 'rating') as Sort;
  const page = useGet<Page>(
    listPath(kind),
    { genre: f.genre || undefined, decade: f.decade || undefined, unwatched: f.unwatched ? 'true' : undefined, sort, limit: 18 },
    client,
  );
  const items = page.data?.items ?? [];
  if (page.loading || !items.length) return null;
  const id = 'sample-' + kind;
  return (
    <section aria-labelledby={id} class="mb-6">
      <div class="flex items-baseline justify-between gap-4 mb-3">
        <h2 id={id} class="text-[17px] sm:text-xl font-bold">
          {kind === 'movie' ? 'Movies' : 'Shows'}
        </h2>
        <Link
          href={gridHref(kind, f)}
          class="text-[13px] sm:text-sm font-semibold text-gray-400 hover:text-white py-2 -my-2"
          aria-label={`See all ${PLURAL[kind]}`}
        >
          See all <span aria-hidden="true">›</span>
        </Link>
      </div>
      <ul class={POSTER_GRID}>
        {items.map((it) => (
          <li key={it.ref}>
            <PosterCard item={it} />
          </li>
        ))}
      </ul>
    </section>
  );
}

export function LibraryLanding({ query, client = api }: { query: URLSearchParams; client?: Client }) {
  const raw = query.get('show');
  const favorites = query.get('favorites') === '1' || raw === 'favorites';
  const show: Show = raw === 'movies' || raw === 'series' ? raw : 'all';
  const kind = KIND_OF[show];
  const sortRaw = query.get('sort') ?? '';
  const f: Filters = {
    genre: query.get('genre') ?? '',
    decade: decadeParam(query),
    unwatched: query.get('unwatched') === 'true',
    sort: SORTS.some((s) => s.value === sortRaw) ? sortRaw : '',
  };
  const filtered = !favorites && !!(f.genre || f.decade || f.unwatched || f.sort);
  // A kind with a filter is its grid (and older addresses such as /library?show=movies&genre=Comedy lead there).
  const redirect = filtered && kind ? gridHref(kind, f) : null;
  useEffect(() => {
    if (redirect) navigate(redirect, { replace: true });
  }, [redirect]);

  useEffect(() => {
    document.title = pageTitle('Library');
  }, []);

  const landing = useGet<Landing>(redirect ? null : '/library/landing', kind ? { kind } : undefined, client);
  const [text, setText] = useState('');
  if (redirect) return null;
  const data = landing.data;
  const decades = data?.decades?.length ? data.decades : defaultDecades();

  const search = (e: Event) => {
    e.preventDefault();
    const q = text.trim();
    if (!q) return;
    navigate('/search?' + new URLSearchParams({ q, kinds: kind ?? 'movie,series' }).toString());
  };
  const go = (next: Filters) => navigate(gridHref(kind ?? 'all', next));

  let body;
  if (favorites) body = <FavoritesGrid kind={kind} client={client} />;
  else if (filtered) {
    const label = [f.genre, f.decade ? decadeLabel(f.decade) : '', f.unwatched ? 'Unwatched' : ''].filter(Boolean).join(' · ');
    body = (
      <div class={GUTTER}>
        {label && <p class="text-gray-300 mb-3 text-[15px] font-semibold">{label}</p>}
        <Sample kind="movie" f={f} client={client} />
        <Sample kind="series" f={f} client={client} />
      </div>
    );
  } else if (landing.loading)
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
  else if (
    data &&
    !data.genres?.length &&
    !data.decades?.length &&
    !data.collections?.length &&
    !data.favorites_count &&
    !data.coming_soon?.items.length &&
    !data.stream_now?.length
  )
    body = (
      <div class="text-center text-gray-400 py-12 px-4">
        <p class="text-xl mb-2">Nothing here yet</p>
        <p>Sources are indexed after an admin adds them in Settings.</p>
      </div>
    );
  else
    body = (
      <>
        <GenreTiles genres={data?.genres ?? []} kind={kind} />
        {!!data?.collections?.length && (
          <Shelf id="library-collections" title="Collections">
            {data.collections.map((c) => (
              <CollectionCard key={c.ref} c={c} />
            ))}
          </Shelf>
        )}
        {data?.coming_soon && (
          <PosterShelf id="library-coming-soon" title={data.coming_soon.title || 'Coming soon'} items={data.coming_soon.items} badges />
        )}
        {data?.stream_now?.map((row) => (
          <PosterShelf key={row.id} id={'library-' + row.id.replace(/_/g, '-')} title={row.title} items={row.items} />
        ))}
        <DecadeTiles decades={data?.decades ?? []} kind={kind} />
        <FavoritesLink n={data?.favorites_count ?? 0} show={show} kind={kind} />
      </>
    );

  return (
    <div class="min-w-0 pb-8" onKeyDown={arrowNav}>
      <div class={GUTTER + ' pt-[calc(0.875rem+env(safe-area-inset-top))] sm:pt-[calc(5rem+env(safe-area-inset-top))] pb-4 sm:pb-6'}>
        <PhoneHeader class="sm:hidden mb-4" />
        <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <PageTitle>Library</PageTitle>
          <form role="search" onSubmit={search} class="w-full sm:w-80">
            <input
              type="search"
              class={INPUT + ' w-full'}
              aria-label="Search the library"
              placeholder="Search your library"
              value={text}
              onInput={(e) => setText((e.target as HTMLInputElement).value)}
            />
          </form>
        </div>
        <nav aria-label="Kind" class="mt-4">
          <ul class="flex gap-2 sm:gap-2.5 overflow-x-auto py-1">
            {(['all', 'movies', 'series'] as const).map((s) => (
              <li key={s}>
                <Chip href={libraryHref(s, favorites)} on={show === s}>
                  {SHOW_LABEL[s]}
                </Chip>
              </li>
            ))}
          </ul>
        </nav>
        <div class="mt-3 flex flex-wrap items-center gap-2" role="group" aria-label="Filters">
          <label class="sr-only" for="library-sort">
            Sort
          </label>
          <select id="library-sort" class={SELECT} value={f.sort} onChange={(e) => go({ ...f, sort: (e.target as HTMLSelectElement).value })}>
            <option value="">Sort</option>
            {SORTS.map((s) => (
              <option key={s.value} value={s.value}>
                {s.label}
              </option>
            ))}
          </select>
          <Chip href={gridHref(kind ?? 'all', { ...f, unwatched: !f.unwatched })} on={!!f.unwatched}>
            Unwatched
          </Chip>
          <Chip href={libraryHref(show, !favorites)} on={favorites}>
            Favorites
          </Chip>
          <DecadeSelect id="library-decade" value={f.decade ?? ''} decades={decades} onChange={(d) => go({ ...f, decade: d })} />
        </div>
      </div>

      <div class="flex flex-col gap-6 sm:gap-9">{body}</div>
    </div>
  );
}
