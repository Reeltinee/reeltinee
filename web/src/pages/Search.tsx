// Search, from templates/search.html. The new API searches titles (no regex)
// and returns at most 100 results. The page asks for 50; when that many came
// back, each kind shown offers "Show more", which asks again for that kind
// alone, up to the API's 100, and shows those in its place. There is no
// "Limit" picker. Live channels are found by name, by
// number and by what's on now; their cards play the channel live, as the
// guide does, with channel up and down moving along the channels found.
//
// As on Now in the guide, the cards follow the clock: when what is on now
// ends, the same search is fetched again quietly (the results stay put and
// no loading shows), once for each earliest stop. The clock stops while the
// tab is hidden, so a stop that passed meanwhile is fetched on coming back.

import { pageTitle } from '../brand/theme';
import { useEffect, useRef, useState } from 'preact/hooks';
import type { Item, Items } from '../api/types';
import { BTN_PRIMARY, BTN_SECONDARY, ChannelCard, chip, ErrorBox, INPUT, PageTitle, POSTER_GRID, PosterCard } from '../components/ui';
import { MINUTE, setChannelOrder } from '../lib/guide';
import { useClock, useGet } from '../lib/hooks';
import { usePrefs } from '../lib/prefs';
import { navigate } from '../lib/router';

const KINDS = [
  { value: 'channel', label: 'Live TV', heading: 'Live TV', id: 'live-results', short: 'Live TV' },
  { value: 'movie', label: 'Movies', heading: 'Movies', id: 'vod-results', short: 'Movies' },
  { value: 'series', label: 'Series', heading: 'Series', id: 'series-results', short: 'Series' },
] as const;

/** How many results a search asks for, and how many "Show more" asks for one kind. */
export const SEARCH_LIMIT = 50;
export const SEARCH_MORE_LIMIT = 100;

/** How often, and how far apart, an incomplete search is asked again. */
const SEARCH_RETRIES = 3;
const SEARCH_RETRY_MS = 3000;

/** Reads ?kinds=movie,series; none (or all) means every kind. */
export function parseKinds(raw: string | null): Set<string> {
  const valid = new Set<string>(KINDS.map((k) => k.value));
  const ks = (raw ?? '').split(',').filter((k) => valid.has(k));
  return new Set(ks.length ? ks : valid);
}

export function Search({ query }: { query: URLSearchParams }) {
  const q = (query.get('q') ?? '').trim();
  const kinds = parseKinds(query.get('kinds'));
  const limit = SEARCH_LIMIT;
  const [text, setText] = useState(q);
  const [checked, setChecked] = useState(kinds);

  useEffect(() => setText(q), [q]);
  useEffect(() => {
    document.title = pageTitle('Search');
  }, []);

  const res = useGet<Items>(q ? '/search' : null, { q, kinds: kindsParam(kinds), limit });
  // The kinds "Show more" was pressed for, for this search only.
  const searchKey = q + '|' + kindsParam(kinds);
  const [shown, setShown] = useState<{ key: string; kinds: Set<string> }>({ key: '', kinds: new Set() });
  const expanded = shown.key === searchKey ? shown.kinds : new Set<string>();
  const moreOf = (k: string) => ({ q, kinds: k, limit: SEARCH_MORE_LIMIT });
  const moreRes: Record<string, ReturnType<typeof useGet<Items>>> = {
    channel: useGet<Items>(q && expanded.has('channel') ? '/search' : null, moreOf('channel')),
    movie: useGet<Items>(q && expanded.has('movie') ? '/search' : null, moreOf('movie')),
    series: useGet<Items>(q && expanded.has('series') ? '/search' : null, moreOf('series')),
  };
  const { hidden_channels: hidden } = usePrefs();
  const [now] = useClock(MINUTE);

  // The earliest program end among the live results shown. Once it has
  // passed, fetch the same query again without disturbing what is on screen.
  // refetched remembers every stop tried for the query, so an ended
  // program the server keeps returning doesn't make a loop.
  const key = '/search?' + JSON.stringify({ q, kinds: kindsParam(kinds), limit });
  const refetched = useRef<{ key: string; stops: Set<number> }>({ key: '', stops: new Set() });
  const stop = earliestNowStop(res.data, moreRes.channel!.data);
  const { loadedKey, loading } = res;
  const reloadMain = res.reload;
  const reloadChannels = moreRes.channel!.reload;
  const channelsExpanded = expanded.has('channel');
  useEffect(() => {
    if (!q || loadedKey !== key || loading || stop === undefined || now < stop) return;
    if (document.visibilityState === 'hidden') return;
    if (refetched.current.key !== loadedKey) refetched.current = { key: loadedKey, stops: new Set() };
    if (refetched.current.stops.has(stop)) return;
    refetched.current.stops.add(stop);
    reloadMain(true);
    if (channelsExpanded) reloadChannels(true);
  }, [q, key, loadedKey, loading, stop, now, reloadMain, reloadChannels, channelsExpanded]);

  // A source that hadn't answered in time (a cold streaming catalog) goes on searching on the
  // server: ask again a few times, a few seconds apart, without clearing what is shown
  // ("Blade Runner" showed "No results").
  const [retried, setRetried] = useState<{ key: string; n: number }>({ key: '', n: 0 });
  const tries = retried.key === key ? retried.n : 0;
  const searching = !!res.data?.incomplete && loadedKey === key && tries < SEARCH_RETRIES;
  useEffect(() => {
    if (!q || loading || !searching) return;
    const t = setTimeout(() => {
      setRetried({ key, n: tries + 1 });
      reloadMain(true);
    }, SEARCH_RETRY_MS);
    return () => clearTimeout(t);
  }, [q, key, loading, searching, tries, reloadMain]);

  function go(t: string, ks: Set<string>) {
    const p = new URLSearchParams();
    if (t.trim()) p.set('q', t.trim());
    const k = kindsParam(ks);
    if (k) p.set('kinds', k);
    navigate('/search' + (p.toString() ? '?' + p : ''), { replace: !!q });
  }

  const byKind: Record<string, Item[]> = { channel: [], movie: [], series: [] };
  // Channels the person hid from the guide stay out of the results too.
  const visible = (it: Item) => it.kind !== 'channel' || !hidden.includes(it.ref);
  const found = (res.data?.items ?? []).filter(visible);
  for (const it of found) byKind[it.kind]?.push(it);
  // A kind shown in full, once its "Show more" answer is in, takes the place of its first results.
  const capped = (res.data?.items.length ?? 0) >= limit;
  const hasMore: Record<string, boolean> = {};
  const moreLoading: Record<string, boolean> = {};
  for (const k of KINDS) {
    const m = moreRes[k.value]!;
    const full = expanded.has(k.value) && m.data && !m.loading ? m.data : undefined;
    if (full) byKind[k.value] = full.items.filter((it) => it.kind === k.value && visible(it));
    hasMore[k.value] = full ? full.items.length >= SEARCH_MORE_LIMIT : capped;
    moreLoading[k.value] = expanded.has(k.value) && m.loading;
  }
  const total = KINDS.reduce((n, k) => n + byKind[k.value]!.length, 0);

  return (
    <div class="flex flex-col h-full min-h-0 min-w-0">
      <PageTitle class="mb-4">Search</PageTitle>

      <form
        role="search"
        class="mb-6"
        onSubmit={(e) => {
          e.preventDefault();
          go(text, checked);
        }}
      >
        <div class="flex items-center gap-2 max-w-xl mb-3">
          <label for="search-q" class="sr-only">
            Search
          </label>
          <input
            id="search-q"
            type="search"
            name="q"
            value={text}
            onInput={(e) => setText((e.target as HTMLInputElement).value)}
            placeholder="Search..."
            maxLength={200}
            autofocus
            class={INPUT + ' flex-1 h-11'}
          />
          <button type="submit" class={BTN_PRIMARY + ' h-11'}>
            Search
          </button>
        </div>
        <fieldset class="flex flex-wrap items-center gap-2 text-sm">
          <legend class="sr-only">Search in</legend>
          {KINDS.map((k) => (
            // A filter chip: the checkbox is still there (hidden, focusable), the label draws its state.
            <label key={k.value} class={chip(checked.has(k.value)) + ' cursor-pointer has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-white has-[:focus-visible]:outline-offset-2'}>
              <input
                type="checkbox"
                class="sr-only"
                checked={checked.has(k.value)}
                onChange={(e) => {
                  const next = new Set(checked);
                  if ((e.target as HTMLInputElement).checked) next.add(k.value);
                  else next.delete(k.value);
                  if (next.size === 0) return;
                  setChecked(next);
                  if (q) go(text, next);
                }}
              />
              {k.label}
            </label>
          ))}
        </fieldset>
      </form>

      <div class="flex-1 min-h-0 overflow-auto scroll-ring-safe">
        <ErrorBox class="mb-4" retry={res.reload}>{res.error}</ErrorBox>
        {q && res.loading && (
          <p class="text-gray-400" role="status">
            Searching…
          </p>
        )}
        {q && !res.loading && res.data && (
          <>
            {total > 0 && (
              <div class="flex gap-4 mb-4 text-sm font-semibold">
                {KINDS.filter((k) => byKind[k.value]!.length).map((k) => (
                  <a key={k.value} href={'#' + k.id} class="py-2 -my-2 text-gray-400 hover:text-white">
                    {k.short} ({byKind[k.value]!.length})
                  </a>
                ))}
              </div>
            )}
            {KINDS.filter((k) => byKind[k.value]!.length).map((k) => (
              <section key={k.value} id={k.id} class="mb-8" aria-label={k.heading}>
                <h2 class="text-[17px] sm:text-xl font-bold mb-3">
                  {k.heading} ({byKind[k.value]!.length}
                  {hasMore[k.value] ? '+' : ''})
                </h2>
                {k.value === 'channel' ? (
                  <div class="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 xl:grid-cols-6 gap-2.5 sm:gap-3.5">
                    {byKind[k.value]!.map((it) => (
                      <ChannelCard
                        key={it.ref}
                        item={it}
                        now={now}
                        onPlay={() => setChannelOrder(byKind.channel!.map((c) => c.ref))}
                      />
                    ))}
                  </div>
                ) : (
                  <div class={POSTER_GRID}>
                    {byKind[k.value]!.map((it) => (
                      <PosterCard key={it.ref} item={it} />
                    ))}
                  </div>
                )}
                <ErrorBox class="mt-3" retry={moreRes[k.value]!.reload}>
                  {expanded.has(k.value) ? moreRes[k.value]!.error : ''}
                </ErrorBox>
                {hasMore[k.value] && !expanded.has(k.value) && (
                  <button
                    type="button"
                    class={BTN_SECONDARY + ' mt-3'}
                    aria-label={'Show more ' + k.heading}
                    onClick={() => setShown({ key: searchKey, kinds: new Set([...expanded, k.value]) })}
                  >
                    Show more
                  </button>
                )}
                {moreLoading[k.value] && (
                  <p class="mt-3 text-gray-400" role="status">
                    Loading more {k.heading}…
                  </p>
                )}
              </section>
            ))}
            {searching && (
              <p class="text-gray-400" role="status">
                Still searching…
              </p>
            )}
            {total === 0 && !searching && <p class="text-gray-400">No results found for "{q}"</p>}
          </>
        )}
      </div>
    </div>
  );
}

/** The earliest now.stop among live channel results, if there are any. */
function earliestNowStop(...data: (Items | undefined)[]): number | undefined {
  let earliest: number | undefined;
  for (const it of data.flatMap((d) => d?.items ?? [])) {
    if (it.kind !== 'channel' || !it.now) continue;
    const stop = Date.parse(it.now.stop);
    if (!Number.isFinite(stop)) continue;
    if (earliest === undefined || stop < earliest) earliest = stop;
  }
  return earliest;
}

function kindsParam(ks: Set<string>): string {
  return ks.size === KINDS.length ? '' : [...ks].join(',');
}
