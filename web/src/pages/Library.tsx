// The wall and its filters share a URL. Old links open the same selection.
import { CardTitle } from '../components/CardTitle';
import { pageTitle } from '../brand/theme';
import { useEffect, useMemo, useState } from 'preact/hooks';
import { api, type Client } from '../api/client';
import { type Kind, listPath } from '../api/catalog';
import type { Category, Collection, Genres, HomeRow, Landing, LandingDecade, Sort } from '../api/types';
import { Chip, Shelf, PosterShelf } from '../components/Shelf';
import { Artwork, ErrorBox, INPUT, NAV, POSTER_GRID, PosterCard, SELECT, tint, useCurrentTab } from '../components/ui';
import { useCursorList, useGet } from '../lib/hooks';
import { Link, navigate } from '../lib/router';
import { arrowNav } from '../lib/spatial';

export const SORTS: { value: Sort; label: string }[] = [
  { value: 'title', label: 'A-Z' },
  { value: 'rating', label: 'Rating' },
  { value: 'added', label: 'Recently added' },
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
  const [one, many] = kind === 'movie' ? ['movie', 'movies'] : kind === 'series' ? ['show', 'shows'] : ['title', 'titles'];
  return `${n} ${n === 1 ? one : many}`;
}

/** "3 films · 2 owned". */
export function collectionLine(c: Collection): string {
  return `${c.count} ${c.count === 1 ? 'movie' : 'movies'} · ${c.owned_count} owned`;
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
  savedRefs,
  client = api,
}: {
  kind: Kind;
  sort: Sort;
  genre?: string;
  category?: string;
  decade?: string;
  unwatched?: boolean;
  savedRefs?: ReadonlySet<string>;
  client?: Client;
}) {
  const list = useCursorList(
    listPath(kind),
    { category: category || undefined, genre: genre || undefined, decade: decade || undefined, unwatched: unwatched ? 'true' : undefined, sort },
    savedRefs ? 500 : 60,
    client,
  );
  // The catalog owns ordering and filter semantics. A saved copy may
  // be folded into a different source's entry in the catalog.
  const { items, complete } = useMemo(() => {
    if (!savedRefs) return { items: list.items, complete: list.done };
    const remaining = new Set(savedRefs);
    const items = list.items.filter(it => {
      let keep = remaining.delete(it.ref);
      for (const copy of it.also_in ?? []) if (remaining.delete(copy.ref)) keep = true;
      return keep;
    });
    return { items, complete: list.done || !remaining.size };
  }, [list.items, list.done, savedRefs]);
  const filtered = !!(savedRefs || category || genre || decade || unwatched);
  const empty = complete && !list.error && !items.length;
  return (
    <>
      {/* The placeholders can fill the screen. Above them, the sentinel still
          asks for the next page when the ones so far had nothing to show. */}
      {!items.length && !complete && <div key="more" ref={list.sentinel} aria-hidden="true" class="h-px" />}
      {!items.length && !complete && !list.error ? (
        <div class={POSTER_GRID} role="status" aria-label={`Loading ${PLURAL[kind]}`}>
          {Array.from({ length: 12 }, (_, i) => (
            <div key={i} class="aspect-[2/3] rounded-lg skeleton" />
          ))}
        </div>
      ) : (
        <ul class={POSTER_GRID}>
          {items.map((it) => (
            <li key={it.ref}>
              <PosterCard client={client} item={it} />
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
      {items.length > 0 && list.loading && (
        <p class="text-center text-gray-400 py-4" role="status">
          Loading more…
        </p>
      )}
      {items.length > 0 && !complete && <div ref={list.sentinel} aria-hidden="true" class="h-px" />}
    </>
  );
}

// /favorites pages by save date, with only a kind filter. Collect the
// membership once, then request catalog pages only as the wall needs them.
function SavedTitles(props: Parameters<typeof TitleGrid>[0]) {
  const list = useCursorList('/favorites', { kind: props.kind }, 500, props.client, true);
  const refs = useMemo(() => new Set(list.items.map(it => it.ref)), [list.items]);
  return <>
    <h2 class={SECTION_TITLE}>Saved {PLURAL[props.kind]}</h2>
    {list.error ? <ErrorBox retry={list.retry}>{list.error}</ErrorBox>
      : !list.done ? <p role="status">Loading saved titles…</p>
      : !refs.size ? <p>Nothing saved yet.</p>
      : <TitleGrid {...props} savedRefs={refs} />}
  </>;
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

  const requestedTab = query.get('tab');
  const saved = query.get('favorites') === '1';
  const landing = useGet<Landing>('/library/landing', { kind }, client);
  const data = landing.data;
  const [text, setText] = useState('');
  const streams = (data?.stream_now ?? []).filter((r) => r.items.length && !r.id.startsWith('stream_source_'));
  // Bookmarked shelves can disappear between visits. Wait for the landing
  // response before falling back so a failure still offers the right retry.
  const missing = data && !landing.loading && !landing.error &&
    ((requestedTab === 'soon' && !data.coming_soon?.items.length) || (requestedTab === 'stream' && !streams.length));
  const tab = missing ? null : requestedTab;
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
  const decades = data?.decades?.length ? data.decades : defaultDecades();
  const options = data?.genres?.length ? data.genres : genreNames.map((name) => ({ name, count: 0 }));

  function filteredHref(name: string, value: string) {
    const q = new URLSearchParams(query);
    q.delete('tab');
    if (value) q.set(name, value);
    else q.delete(name);
    const search = q.toString();
    return listPath(kind) + (search ? '?' + search : '');
  }

  function setParam(name: string, value: string) {
    navigate(filteredHref(name, value), { replace: true });
  }

  // Genres and streaming shelves arrive after the initial render.
  const tabs = useCurrentTab(tab ?? genre, options.length + Number(!!streams.length) + Number(!!data?.coming_soon?.items.length));
  const Grid = saved ? SavedTitles : TitleGrid;
  return (
    <div class="min-w-0" onKeyDown={arrowNav}>
      <header class="wall-head">
        <h1 class="place-name">{title}</h1>
        <nav ref={tabs} class="words" aria-label="Genres">
          <Link href={filteredHref('genre', '')} aria-current={!tab && !genre ? 'page' : undefined}>All</Link>
          {options.map((g) => <Link key={g.name} href={filteredHref('genre', g.name)}
            aria-label={g.count ? g.name + ', ' + count(g.count, kind) : g.name} aria-current={g.name === genre ? 'page' : undefined}>
            {g.name}
          </Link>)}
          {!!streams.length && <Link href={listPath(kind) + '?tab=stream'} aria-current={tab === 'stream' ? 'page' : undefined}>Stream now</Link>}
          {!!data?.coming_soon?.items.length && <Link href={listPath(kind) + '?tab=soon'} aria-current={tab === 'soon' ? 'page' : undefined}>Coming soon</Link>}
          {kind === 'movie' && <Link href="/movies?tab=collections" aria-current={tab === 'collections' ? 'page' : undefined}>Collections</Link>}
        </nav>
        <details class="filters">
          <summary>Filter</summary>
          <div class="filter-body" role="group" aria-label="Filters">
            <form onSubmit={(e) => {
              e.preventDefault();
              if (text.trim()) navigate('/search?' + new URLSearchParams({ q: text.trim(), kinds: kind }));
            }}>
              <input type="search" class={INPUT} value={text} aria-label={'Search ' + PLURAL[kind]} placeholder={'Search ' + PLURAL[kind]}
                onInput={(e) => setText(e.currentTarget.value)} />
            </form>
        {options.length > 0 && (
          <>
            <label class="sr-only" for="genre-select">
              Genre
            </label>
            <select id="genre-select" class={SELECT} value={genre} onChange={(e) => setParam('genre', (e.target as HTMLSelectElement).value)}>
              <option value="">All genres</option>
              {options.map(({ name: g }) => (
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
        <Chip href={filteredHref('unwatched', unwatched ? '' : 'true')} on={unwatched}>
          Unwatched
        </Chip>
        <Chip href={filteredHref('favorites', saved ? '' : '1')} on={saved}>Saved</Chip>
        {!!data?.decades?.length && <nav class="flex flex-wrap gap-2" aria-label="Decades">
          {data.decades.map((d) => <Link key={d.decade} href={filteredHref('decade', String(d.decade))}
            aria-label={d.label + ', ' + count(d.count, kind)}>{d.label}</Link>)}
        </nav>}
          </div>
        </details>
      </header>
      <div class="wall-body">
        {landing.error && tab && <ErrorBox retry={landing.reload}>{landing.error}</ErrorBox>}
        {tab === 'collections' ? data?.collections?.length ?
            <Shelf id="collections" title="Collections">{data.collections.map((c) => <CollectionCard key={c.ref} c={c} />)}</Shelf>
            : !landing.loading && !landing.error && <p>No collections yet.</p>
          : tab === 'soon' ? <PosterShelf client={client} id="library-coming-soon" title="Coming soon" items={data?.coming_soon?.items ?? []} badges />
          : tab === 'stream' ? streams.map((row) => <PosterShelf client={client} key={row.id} id={row.id} title={row.title} items={row.items} />)
          : <Grid key={query.toString()} kind={kind} sort={sort} genre={genre} category={category} decade={decade} unwatched={unwatched} client={client} />}
      </div>
    </div>
  );
}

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
                class="absolute top-3 bottom-3 aspect-[2/3] rounded-md overflow-hidden bg-white/5"
                style={{ left: `${12 + i * 18}%`, zIndex: 3 - i, transform: `rotate(${(i - 1) * 4}deg)` }}
              >
                <Artwork src={src} title={c.name} named={false} />
              </span>
            ))
          ) : (
            <Artwork src={undefined} title={c.name} named={false} />
          )}
        </span>
        <CardTitle>{c.name}</CardTitle>
        <span class="block text-[11px] sm:text-xs text-gray-400">{collectionLine(c)}</span>
      </Link>
    </li>
  );
}

/** Every favorite of one kind, or of both (GET /favorites), more as the end scrolls into view. */
export function FavoritesGrid({ kind, client, title = 'Saved' }: { kind: Kind | undefined; client: Client; title?: string }) {
  const list = useCursorList('/favorites', { kind }, 60, client);
  // Films and series only: favorite channels are Live TV's.
  const items = list.items.filter((it) => it.kind === 'movie' || it.kind === 'series');
  const what = kind === 'movie' ? 'movie' : kind === 'series' ? 'show' : 'movie or show';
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
              <PosterCard client={client} item={it} />
            </li>
          ))}
        </ul>
      ) : !list.error && (list.loading || !list.done) ? (
        <p class="text-gray-400 py-8" role="status">
          Loading…
        </p>
      ) : (
        !list.error && <p class="text-gray-400 py-8">Nothing saved yet. Save a {what} on its page and it shows up here.</p>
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

export const KindPage = Library;
