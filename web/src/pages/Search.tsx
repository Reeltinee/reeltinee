// Search, from templates/search.html. The new API searches titles (no regex)
// and returns at most 100 results. The page asks for 50, shared by the kinds;
// a kind the server says has more (its "more" list) offers "Show more", which
// asks again for that kind alone, up to the API's 100, and shows those in its
// place. A full page alone doesn't mean every kind on it has more. There is no
// "Limit" picker. Live channels are found by name, by
// number and by what's on now; their cards play the channel live, as the
// guide does, with channel up and down moving along the channels found.
//
// A search a source hadn't finished (the server's "incomplete": a cold streaming
// catalog) is asked again a few times, quietly, saying so meanwhile; so is a kind's
// "Show more". The server keeps "more" for the kinds that source serves, so the "+"
// and Show more stay. If it is still incomplete after the last try, the page says
// results may be missing and offers to search again, rather than presenting a short
// list as all there is (a cold "man" showed 7 films; 44 match).
//
// With the server's dialogue_search capability, a search of 3 characters or
// more (2 of them letters) also asks for lines spoken in films and episodes
// (components/DialogueLines.tsx), shown as Lines under the titles. Like the
// title search it is asked after a pause in typing:
// a line matches whole words only, so a half-typed word would find nothing.
//
// With the server's assistant capability, a "Describe it" switch beside the
// title shows components/DescribeIt.tsx in place of the title search: the
// person describes what they want and picks Play or Open from the answer.
//
// As on Now in the guide, the cards follow the clock: when what is on now
// ends, the same search is fetched again quietly (the results stay put and
// no loading shows), once for each earliest stop. The clock stops while the
// tab is hidden, so a stop that passed meanwhile is fetched on coming back.

import { pageTitle } from '../brand/theme';
import { useEffect, useRef, useState } from 'preact/hooks';
import type { DialogueHits, Item, Items } from '../api/types';
import type { Loaded } from '../lib/hooks';
import { assistantOn, DescribeIt } from '../components/DescribeIt';
import { DialogueLines, dialogueOn, dialogueQuery } from '../components/DialogueLines';
import { BTN_PRIMARY, BTN_SECONDARY, ChannelCard, chip, ErrorBox, INPUT, PageTitle, POSTER_GRID, PosterCard } from '../components/ui';
import { MINUTE, setNumberedLineup } from '../lib/guide';
import { useClock, useGet } from '../lib/hooks';
import { returnOrigin } from '../lib/passage';
import { usePrefs } from '../lib/prefs';
import { navigate } from '../lib/router';
import { useSession } from '../lib/session';

const KINDS = [
  { value: 'channel', label: 'Live TV', heading: 'Live TV', id: 'live-results', short: 'Live TV' },
  { value: 'movie', label: 'Movies', heading: 'Movies', id: 'vod-results', short: 'Movies' },
  { value: 'series', label: 'Shows', heading: 'Shows', id: 'series-results', short: 'Shows' },
] as const;

/** How many results a search asks for, and how many "Show more" asks for one kind. */
export const SEARCH_LIMIT = 50;
export const SEARCH_MORE_LIMIT = 100;

/** How often, and how far apart, an incomplete search is asked again. */
const SEARCH_RETRIES = 4;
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

  const pending = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const filter = query.get('kinds');
  useEffect(() => {
    clearTimeout(pending.current);
    if (text.trim() !== q) setText(q);
    setChecked(parseKinds(filter));
    return () => clearTimeout(pending.current);
  }, [q, filter]);

  function edit(next: string) {
    next = next.slice(0, 200);
    setText(next);
    clearTimeout(pending.current);
    pending.current = setTimeout(() => go(next, checked), 250);
  }
  useEffect(() => {
    document.title = pageTitle('Search');
  }, []);

  const res = useGet<Items>(q ? '/search' : null, { q, kinds: kindsParam(kinds), limit });
  // Lines spoken in films and episodes; an error (an older server) shows none.
  const { server } = useSession();
  const describable = assistantOn(server);
  const [describing, setDescribing] = useState(false);
  const lines = useGet<DialogueHits>(dialogueOn(server) && dialogueQuery(q) ? '/search/dialogue' : null, { q });
  const hits = lines.loadedKey === '/search/dialogue?' + JSON.stringify({ q }) ? (lines.data?.hits ?? []) : [];
  // The kinds "Show more" was pressed for, for this search only.
  const searchKey = q + '|' + kindsParam(kinds);
  const [shown, setShown] = useState(() => {
    const saved = history.state?.expandedSearch;
    return { key: searchKey, kinds: new Set<string>(saved?.key === searchKey ? saved.kinds : []) };
  });
  function expand(kind: string) {
    const kinds = [...expanded, kind];
    history.replaceState({ ...history.state, expandedSearch: { key: searchKey, kinds } }, '');
    setShown({ key: searchKey, kinds: new Set(kinds) });
  }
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
  // (it showed "No results"). A kind's Show more alike.
  // Not once every kind asked for is shown from its own Show more.
  const main = useRetryIncomplete(res, key, !!q && [...kinds].some((k) => !expanded.has(k)));
  const moreRetry: Record<string, Retry> = {
    channel: useRetryIncomplete(moreRes.channel!, '/search?' + JSON.stringify(moreOf('channel')), !!q && expanded.has('channel')),
    movie: useRetryIncomplete(moreRes.movie!, '/search?' + JSON.stringify(moreOf('movie')), !!q && expanded.has('movie')),
    series: useRetryIncomplete(moreRes.series!, '/search?' + JSON.stringify(moreOf('series')), !!q && expanded.has('series')),
  };
  const retries = [main, ...KINDS.map((k) => moreRetry[k.value]!)];
  const searching = retries.some((r) => r.searching);
  // Still incomplete after the last try: some results may be missing.
  const partial = !retries.some((r) => r.searching) && retries.some((r) => r.partial);
  const searchAgain = () => retries.forEach((r) => r.partial && r.again());

  function go(t: string, ks: Set<string>) {
    clearTimeout(pending.current);
    const p = new URLSearchParams();
    if (t.trim()) p.set('q', t.trim());
    const k = kindsParam(ks);
    if (k) p.set('kinds', k);
    navigate('/search' + (p.toString() ? '?' + p : ''), { replace: true });
  }

  const byKind: Record<string, Item[]> = { channel: [], movie: [], series: [] };
  // Channels the person hid from the guide stay out of the results too.
  const visible = (it: Item) => it.kind !== 'channel' || !hidden.includes(it.ref);
  const found = loadedKey === key ? (res.data?.items ?? []).filter(visible) : [];
  for (const it of found) byKind[it.kind]?.push(it);
  // A kind shown in full, once its "Show more" answer is in, takes the place of its first results.
  const hasMore: Record<string, boolean> = {};
  const moreLoading: Record<string, boolean> = {};
  for (const k of KINDS) {
    const m = moreRes[k.value]!;
    const full = expanded.has(k.value) && m.loadedKey === '/search?' + JSON.stringify(moreOf(k.value)) && m.data && !m.loading ? m.data : undefined;
    if (full) {
      const items = full.items.filter((it) => it.kind === k.value && visible(it));
      // An incomplete answer may hold fewer than the first page found: keep those, and add its others.
      if (full.incomplete) {
        const shown = new Set(byKind[k.value]!.map((it) => it.ref));
        byKind[k.value] = [...byKind[k.value]!, ...items.filter((it) => !shown.has(it.ref))];
      } else byKind[k.value] = items;
    }
    // The server says which kinds have more: a full page alone doesn't.
    hasMore[k.value] = !!(full ?? res.data)?.more?.includes(k.value);
    moreLoading[k.value] = expanded.has(k.value) && (m.loading || moreRetry[k.value]!.searching);
  }
  // A kind with nothing found yet that may have more (a source still searching) is listed too, with Show more.
  const listed = KINDS.filter((k) => byKind[k.value]!.length || hasMore[k.value] || moreLoading[k.value]);
  const total = KINDS.reduce((n, k) => n + byKind[k.value]!.length, 0);

  const modes = describable && (
    <div class="flex flex-wrap gap-2 mb-4 text-sm" role="group" aria-label="Search by">
      <button type="button" class={chip(!describing)} aria-pressed={!describing} onClick={() => setDescribing(false)}>
        Titles
      </button>
      <button type="button" class={chip(describing)} aria-pressed={describing} onClick={() => { clearTimeout(pending.current); setDescribing(true); }}>
        Describe it
      </button>
    </div>
  );
  if (describable && describing) {
    return (
      <div class="search-page">
        <PageTitle class="place-name">Search</PageTitle>
        {modes}
        <div class="flex-1 min-h-0 overflow-auto scroll-ring-safe">
          <DescribeIt />
        </div>
      </div>
    );
  }

  return (
    <div class="search-page">
      <PageTitle class="place-name">Search</PageTitle>
      <div class="search-columns">
      <form
        role="search"
        class="min-w-0"
        onSubmit={(e) => {
          e.preventDefault();
          go(text, checked);
        }}
      >
        <div class="flex flex-wrap items-center gap-2 max-w-xl mb-3">
          <label for="search-q" class="sr-only">
            Search
          </label>
          <input
            id="search-q"
            type="search"
            name="q"
            value={text}
            onInput={(e) => edit(e.currentTarget.value)}
            placeholder="Movies, shows and channels"
            maxLength={200}
            autofocus={!returnOrigin()}
            class={INPUT + ' grow basis-32 h-11'}
          />
          <button type="submit" class={BTN_PRIMARY + ' h-11'}>
            Search
          </button>
        </div>
        <div class="letters" aria-label="Keyboard" role="group">
          {Array.from('ABCDEFGHIJKLMNOPQRSTUVWXYZ1234567890').map((letter) =>
            <button key={letter} type="button" onClick={() => edit(text + letter)}>{letter}</button>)}
          <button type="button" onClick={() => edit(text + ' ')}>Space</button>
          <button type="button" onClick={() => edit(Array.from(text).slice(0, -1).join(''))} aria-label="Backspace">⌫</button>
          <button type="button" onClick={() => edit('')}>Clear</button>
        </div>
        {modes}
        <fieldset class="flex flex-wrap items-center gap-2 text-sm">
          <legend class="sr-only">Search in</legend>
          {KINDS.map((k) => (
            // A filter chip: the checkbox is still there (hidden, focusable), the label draws its state.
            <label key={k.value} class={chip(checked.has(k.value)) + ' cursor-pointer'}>
              <input
                type="checkbox"
                class="absolute inset-0 w-full h-full opacity-0 cursor-pointer"
                checked={checked.has(k.value)}
                onChange={(e) => {
                  const next = new Set(checked);
                  if ((e.target as HTMLInputElement).checked) next.add(k.value);
                  else next.delete(k.value);
                  if (next.size === 0) return;
                  setChecked(next);
                  if (text || q) go(text, next);
                }}
              />
              {k.label}
            </label>
          ))}
        </fieldset>
      </form>

      <div class="search-results" aria-live="polite">
        {q && <ErrorBox class="mb-4" retry={res.reload}>{res.error}</ErrorBox>}
        {q && res.loading && (
          <p class="text-gray-400" role="status">
            Searching…
          </p>
        )}
        {q && loadedKey === key && !res.loading && res.data && (
          <>
            {total + hits.length > 0 && (
              <div class="flex flex-wrap gap-4 mb-4 text-sm font-semibold">
                {listed.map((k) => (
                  <a key={k.value} href={'#' + k.id} class="py-2 -my-2 text-gray-400 hover:text-white">
                    {k.short} ({byKind[k.value]!.length})
                  </a>
                ))}
                {hits.length > 0 && (
                  <a href="#lines-results" class="py-2 -my-2 text-gray-400 hover:text-white">
                    Lines ({hits.length})
                  </a>
                )}
              </div>
            )}
            {listed.map((k) => (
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
                        onPlay={() => setNumberedLineup(byKind.channel!)}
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
                    onClick={() => expand(k.value)}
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
            {hits.length > 0 && <DialogueLines hits={hits} q={q} />}
            {searching && (
              <p class="text-gray-400" role="status">
                {SEARCHING_TEXT}
              </p>
            )}
            {total === 0 && hits.length === 0 && !searching && !lines.loading && (
              <p class="text-gray-400">No results found for "{q}"</p>
            )}
            {partial && (
              <div class="flex flex-wrap items-center gap-3 text-gray-400" role="status">
                <p>{PARTIAL_TEXT}</p>
                <button type="button" class={BTN_SECONDARY} onClick={searchAgain}>
                  Search again
                </button>
              </div>
            )}
          </>
        )}
      </div>
      </div>
    </div>
  );
}

/** What the page says while it asks an incomplete search again. */
export const SEARCHING_TEXT = 'Still searching…';
/** What it says if the search is still incomplete after the last try. */
export const PARTIAL_TEXT = 'Some results may be missing.';

interface Retry {
  /** Asking again: the answer was incomplete, and tries are left. */
  searching: boolean;
  /** Incomplete after the last try. */
  partial: boolean;
  /** Asks again, with every try back. */
  again: () => void;
}

/**
 * Asks res (whose key is key) again, quietly, while its answer is incomplete, up to
 * SEARCH_RETRIES times SEARCH_RETRY_MS apart; only while active.
 */
function useRetryIncomplete(res: Loaded<Items>, key: string, active: boolean): Retry {
  // tries made for key, and the answer each was asked from: until another arrives, it is in flight.
  const [retried, setRetried] = useState<{ key: string; n: number; from?: Items }>({ key: '', n: 0 });
  const tries = retried.key === key ? retried.n : 0;
  const waiting = retried.key === key && retried.from !== undefined && retried.from === res.data && !res.error;
  const incomplete = active && !!res.data?.incomplete && res.loadedKey === key && !res.loading && !res.error;
  const searching = incomplete && (tries < SEARCH_RETRIES || waiting);
  const { reload, data } = res;
  useEffect(() => {
    if (!searching || waiting) return;
    const t = setTimeout(() => {
      setRetried({ key, n: tries + 1, from: data });
      reload(true);
    }, SEARCH_RETRY_MS);
    return () => clearTimeout(t);
  }, [key, searching, waiting, tries, reload, data]);
  return {
    searching,
    partial: incomplete && !searching,
    again: () => {
      setRetried({ key, n: 0, from: data });
      reload(true);
    },
  };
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
