import { CardTitle } from '../components/CardTitle';
import { pageTitle, useTheme, themeTokens } from '../brand/theme';
import { type ComponentChildren } from 'preact';
import { useCallback, useEffect, useMemo, useRef, useState } from 'preact/hooks';
import { ApiError } from '../api/client';
import { setFavorite, setPlayed } from '../api/playback';
import { usePreparePlay } from '../lib/prepare';
import type { Detail as DetailT, Home, HomeItem, Item, Items } from '../api/types';
import { BackIcon, CheckIcon, PlayIcon, PlusIcon } from '../components/Icons';
import { KeepBlock } from '../components/Keep';
import { ReportIssue } from '../components/ReportIssue';
import { SimilarShelf } from '../components/Shelf';
import { TrailerDialog } from '../components/Trailer';
import { Artwork, Badge, chip, ErrorBox, GUTTER, Loading, NAV, playHref, Progress } from '../components/ui';
import { watchVisibility } from '../lib/visibility';
import { airDate, comingLabel, episodeNumbers, rating, ratingLabels, runtime, span, youtubeID } from '../lib/format';
import { useGet, useInstantToggle } from '../lib/hooks';
import { TITLE_SIZES } from '../lib/images';
import { titleGround } from '../lib/titleGround';
import { returnOrigin } from '../lib/passage';
import { back, Link } from '../lib/router';
import { arrowNav } from '../lib/spatial';
import { allowed } from '../lib/profiles';
import { useSession } from '../lib/session';

type Kind = 'movie' | 'series';

const PRIMARY = 'flex items-center justify-center gap-2 h-12 px-8 rounded-[14px] bg-action text-action-text hover:brightness-110 text-base font-bold';
const SECONDARY = 'btn-outline flex items-center justify-center h-11 px-6 rounded-[14px] text-[15px] font-semibold';

/** Back where the page was opened from, or to Home when it was opened directly. */
function BackButton() {
  return (
    <button class="close-place" aria-label="Back" onClick={back}><BackIcon /></button>
  );
}

/**
 * A title that can't be shown: not found (gone from its library, or an old
 * link), or not loaded (the server failed), with Try again and a way back.
 */
function Unavailable({ kind, failure, error, retry }: { kind: Kind; failure: unknown; error: string; retry: () => void }) {
  const missing = !error || (failure instanceof ApiError && failure.status === 404);
  const what = kind === 'movie' ? 'movie' : 'show';
  return (
    <div class={'pt-[calc(4rem+env(safe-area-inset-top))] sm:pt-[calc(5rem+env(safe-area-inset-top))] ' + GUTTER}>
      <BackButton />
      <h1 class="text-2xl sm:text-3xl font-semibold mb-3">{missing ? `This ${what} isn't here` : `This ${what} couldn't be loaded`}</h1>
      {missing ? (
        <p class="text-gray-400 mb-4">It may have been removed from its library, or the link is out of date.</p>
      ) : (
        <ErrorBox class="mb-4" retry={retry}>
          {error}
        </ErrorBox>
      )}
      <Link href={kind === 'movie' ? '/movies' : '/series'} class="underline underline-offset-2 text-gray-200 hover:text-white">
        {kind === 'movie' ? 'Go to Movies' : 'Go to Shows'}
      </Link>
    </div>
  );
}

function useGround(src?: string) {
  const { text, background } = themeTokens(useTheme());
  const poster = useRef<HTMLDivElement>(null);
  const [color, setColor] = useState(background);
  useEffect(() => {
    setColor(background);
    const img = poster.current?.querySelector('img');
    if (!img) return;
    const sample = () => {
      const canvas = document.createElement('canvas');
      canvas.width = canvas.height = 12;
      const ctx = canvas.getContext('2d');
      if (!ctx) return;
      try {
        ctx.drawImage(img, 0, 0, 12, 12);
        setColor(titleGround(ctx.getImageData(0, 0, 12, 12).data, text) ?? background);
      } catch {
        // If pixels are unavailable, keep this theme's ink.
      }
    };
    if (img.complete && img.naturalWidth) sample();
    else img.addEventListener('load', sample, { once: true });
    return () => img.removeEventListener('load', sample);
  }, [src, text, background]);
  return { color, poster };
}

function Meta({ d, kind }: { d: DetailT; kind: Kind }) {
  // The source's own star rating, unless review sites' scores stand in for it.
  const r = d.ratings?.imdb || d.ratings?.tmdb ? '' : rating(d.rating);
  const rt = runtime(d.runtime_seconds);
  const parts: ComponentChildren[] = [
    d.year ? <span>{d.year}</span> : null,
    rt ? <span>{kind === 'series' ? `${rt} per episode` : rt}</span> : null,
    r ? (
      <span>
        <span aria-hidden="true">★</span>
        <span class="sr-only">Rating</span> {r}
      </span>
    ) : null,
    d.genres?.length ? <span>{d.genres.slice(0, 3).join(', ')}</span> : null,
    <Badge>{d.source.name}</Badge>,
    d.streams ? <span>Streams, may take a few seconds to start</span> : null,
  ].filter(Boolean);
  return (
    <p class="fact-list flex flex-wrap items-center gap-y-1 text-[13px] sm:text-[15px] text-gray-300">
      {parts.map((p, i) => <span key={i}>{p}</span>)}
    </p>
  );
}

/** Review sites' scores as text badges: "IMDb 7.8", "RT 92%". */
function Scores({ d }: { d: DetailT }) {
  const labels = ratingLabels(d.ratings);
  if (!labels.length) return null;
  return (
    <ul class="flex flex-wrap gap-1.5" aria-label="Ratings">
      {labels.map((l) => (
        <li key={l.label}>
          <Badge title={l.name}>
            <span aria-hidden="true">{l.label}</span>
            <span class="sr-only">{l.name}</span>
          </Badge>
        </li>
      ))}
    </ul>
  );
}

/** A big Resume, how far through and how long is left, and Play from the start. */
function ResumeBlock({ href, label, startHref, atMs, totalMs }: { href: string; label: string; startHref: string; atMs: number; totalMs?: number }) {
  const left = totalMs ? span(totalMs - atMs, true) : '';
  return (
    <div class="flex flex-col gap-3 sm:max-w-md">
      <Link {...NAV} href={href} data-return-key="resume" class={PRIMARY}>
        <PlayIcon />
        {label}
      </Link>
      {totalMs ? (
        <div class="flex items-center gap-2.5 text-xs text-gray-400">
          <Progress pct={(atMs / totalMs) * 100} class="flex-1 rounded-full overflow-hidden" />
          {left && <span>{left} left</span>}
        </div>
      ) : null}
      <Link {...NAV} href={startHref} class={SECONDARY}>
        Play from the start
      </Link>
    </div>
  );
}

const ACTION = 'title-action flex items-center gap-1.5 min-w-16 min-h-11 px-2 py-1.5 rounded-lg text-[11px] sm:text-xs disabled:opacity-50 hover:bg-white/10 ';

/**
 * Trailer: the source's own trailer file in Reeltinee's player, else the
 * YouTube trailer in a dialog. Nothing when there is neither.
 */
function TrailerAction({ d }: { d: DetailT }) {
  const [open, setOpen] = useState(false);
  const close = useCallback(() => setOpen(false), []);
  const local = d.local_trailers?.[0];
  const yt = youtubeID(d.trailer);
  const icon = <PlayIcon class="w-[22px] h-[22px]" />;
  if (local)
    return (
      <Link {...NAV} href={playHref(local.ref, 0) + '&trailer=1'} class={ACTION + 'text-gray-300'}>
        {icon}
        Trailer
      </Link>
    );
  if (!yt) return null;
  return (
    <>
      <button {...NAV} type="button" aria-haspopup="dialog" onClick={() => setOpen(true)} class={ACTION + 'text-gray-300'}>
        {icon}
        Trailer
      </button>
      {open && <TrailerDialog id={yt} title={d.title} onClose={close} />}
    </>
  );
}

function Action({
  pressed,
  onClick,
  icon,
  children,
}: {
  pressed: boolean;
  onClick: () => void;
  icon: ComponentChildren;
  children: ComponentChildren;
}) {
  return (
    <button
      {...NAV}
      type="button"
      aria-pressed={pressed}
      onClick={onClick}
      class={ACTION + (pressed ? 'text-white' : 'text-gray-300')}
    >
      {icon}
      {children}
    </button>
  );
}

/**
 * A title yet to come out, where Play would be: when it comes out, and
 * Favorite as the one big button, to keep it for then.
 */
function ComingBlock({ d, when }: { d: DetailT; when: string }) {
  const { on: fav, error, toggle } = useInstantToggle(!!d.favorite, (on) => setFavorite(d.ref, on));
  return (
    <div class="flex flex-col gap-3 sm:max-w-md">
      <p class="text-lg sm:text-xl font-bold text-amber-200">Coming {when}</p>
      <button
        {...NAV}
        type="button"
        aria-pressed={fav}
        onClick={toggle}
        class={PRIMARY + ' sm:self-start'}
      >
        {fav ? <CheckIcon class="w-5 h-5" /> : <PlusIcon class="w-5 h-5" />}
        {fav ? 'Saved' : 'Save'}
      </button>
      {fav && <p class="text-xs sm:text-sm text-gray-400">Saved for when it comes out.</p>}
      {error && (
        <p role="alert" class="text-sm text-red-300">
          {error}
        </p>
      )}
    </div>
  );
}

/**
 * Favorite (and for a film, Mark watched), each starting from the details;
 * for a title yet to come out (coming), only the trailer: its Favorite is
 * ComingBlock's.
 */
function Marks({ d, kind, coming }: { d: DetailT; kind: Kind; coming: boolean }) {
  // Each flips when pressed and is saved behind it, so the page answers at
  // once; a save that fails puts back what the server has and says why.
  const fav = useInstantToggle(!!d.favorite, (on) => setFavorite(d.ref, on));
  const { me } = useSession();
  const keep = d.keep && allowed(me, 'keep');
  const report = d.report_issue && allowed(me, 'report_problems');
  const played = useInstantToggle(!!d.played, (on) => setPlayed(d.ref, on));
  const error = fav.error || played.error;
  return (
    <>
        {!coming && (
          <Action
            pressed={fav.on}
            onClick={fav.toggle}
            icon={fav.on ? <CheckIcon class="w-[22px] h-[22px]" /> : <PlusIcon class="w-[22px] h-[22px]" />}
          >
            {fav.on ? 'Saved' : 'Save'}
          </Action>
        )}
        {((kind === 'movie' && !coming) || d.local_trailers?.length || youtubeID(d.trailer) || keep || report) && (
          <details class="more-actions">
            <summary {...NAV}>More</summary>
            <div class="more-body">
              {kind === 'movie' && !coming && (
                <Action
                  pressed={played.on}
                  onClick={played.toggle}
                  icon={<CheckIcon class={'w-[22px] h-[22px]' + (played.on ? ' text-green-400' : '')} />}
                >
                  {played.on ? 'Mark unwatched' : 'Mark watched'}
                </Action>
              )}
              <TrailerAction d={d} />
              {keep && <KeepBlock itemRef={d.ref} />}
              {report && <ReportIssue key={d.ref} itemRef={d.ref} />}
            </div>
          </details>
        )}
      {error && (
        <p role="alert" class="mt-2 text-sm text-red-300">
          {error}
        </p>
      )}
    </>
  );
}

function People({ d }: { d: DetailT }) {
  if (!d.cast?.length && !d.directors?.length) return null;
  return (
    <p class="text-xs sm:text-sm leading-normal text-gray-400">
      {d.cast && d.cast.length > 0 && (
        <>
          <span class="text-gray-500">Starring</span> {d.cast.slice(0, 6).join(', ')}
        </>
      )}
      {d.cast?.length && d.directors?.length ? <br /> : null}
      {d.directors && d.directors.length > 0 && (
        <>
          <span class="text-gray-500">{d.directors.length > 1 ? 'Directors' : 'Director'}</span> {d.directors.join(', ')}
        </>
      )}
    </p>
  );
}

/**
 * The page around the play block: backdrop, title, details, actions, and
 * below, the series' episodes (children) and more like it.
 */
function TitlePage({ d, kind, play, children }: { d: DetailT; kind: Kind; play: ComponentChildren; children?: ComponentChildren }) {
  const genre = d.genres?.[0];
  const when = comingLabel(d);
  const { color, poster } = useGround(d.image || d.backdrop);
  return (
    <article class="title-page" style={{ backgroundColor: color }} onKeyDown={arrowNav}>
      <BackButton />
      <div ref={poster} class="title-poster">
        <Artwork src={d.image || d.backdrop} title={d.title} named={false} sizes={TITLE_SIZES} class="object-contain" />
      </div>
      <div class="title-facts">
        <h1 class="display">{d.title}</h1>
        <Meta d={d} kind={kind} />
        <Scores d={d} />
      </div>
      {d.overview && <p class="story">{d.overview}</p>}
      <div class="title-actions">
        {when ? <ComingBlock key={d.ref + String(d.favorite)} d={d} when={when} /> : play}
        <Marks key={d.ref + String(d.favorite) + String(d.played)} d={d} kind={kind} coming={!!when} />
      </div>
      {d.partial && <p role="status">{d.source.name} couldn't be reached, so only some details are shown.</p>}
      {children}
      <SimilarShelf id="more-like-this" title="More like this" kind={kind} itemRef={d.ref} genre={genre} />
      <People d={d} />
      {!!d.also_in?.length && <p>Also in {d.also_in.map((c) => c.source.name).join(', ')}</p>}
    </article>
  );
}

function useTitle(t: string | undefined) {
  useEffect(() => {
    document.title = pageTitle(t || undefined);
  }, [t]);
}

export function MovieDetail({ ref_ }: { ref_: string }) {
  const d = useGet<DetailT>('/items/' + encodeURIComponent(ref_));
  useTitle(d.data?.title ?? 'Movie');
  // A moment on the page warms its play (lib/prepare).
  usePreparePlay(d.data ? ref_ : undefined);
  if (d.loading) return <Loading what="movie" />;
  if (!d.data)
    return (
      <Unavailable kind="movie" failure={d.failure} error={d.error} retry={d.reload} />
    );
  const m = d.data;
  const at = (m.resume_seconds ?? 0) * 1000;
  const play =
    at > 0 ? (
      <ResumeBlock
        href={playHref(m.ref, at)}
        label={`Resume from ${span(at)}`}
        startHref={playHref(m.ref, 0)}
        atMs={at}
        totalMs={m.runtime_seconds ? m.runtime_seconds * 1000 : undefined}
      />
    ) : (
      <Link {...NAV} href={playHref(m.ref, 0)} class={PRIMARY + ' sm:self-start'}>
        <PlayIcon />
        Play
      </Link>
    );
  return <TitlePage d={m} kind="movie" play={play} />;
}

/**
 * What the series' Play button offers, in Home's order: the episode being
 * watched (continue_watching, its parent the series or one of its
 * seasons), else the next episode (up_next), else none and the page
 * offers the first episode.
 */
function playOf(home: Home | undefined, series: string, seasons: Item[]): { item: HomeItem; next: boolean } | undefined {
  const mine = new Set([series, ...seasons.map((s) => s.ref)]);
  const ours = (it: HomeItem) => it.kind === 'episode' && (it.series === series || (!!it.parent && mine.has(it.parent)));
  const row = (id: string) => home?.rows.find((r) => r.id === id)?.items.find(ours);
  const resume = row('continue_watching');
  if (resume) return { item: resume, next: false };
  const next = row('up_next');
  return next ? { item: next, next: true } : undefined;
}

/** "S2 E5", or "E5" when the season isn't known. */
function episodeCode(it: HomeItem, season: Item | undefined): string {
  const n = it.season ?? (season && season.ref === it.parent ? season.number : undefined);
  return `${n !== undefined && n !== null ? `S${n} ` : ''}E${it.number ?? ''}`;
}

function seasonName(s: Item): string {
  return s.title || `Season ${s.number ?? ''}`;
}

export function SeriesDetail({ ref_ }: { ref_: string }) {
  const enc = encodeURIComponent(ref_);
  const d = useGet<DetailT>('/items/' + enc);
  const seasons = useGet<Items>('/series/' + enc + '/seasons');
  const home = useGet<Home>('/home');
  useTitle(d.data?.title ?? 'Show');

  const list = useMemo(() => seasons.data?.items ?? [], [seasons.data]);
  const offer = playOf(home.data, ref_, list);
  const [picked, setPicked] = useState(() => returnOrigin()?.scope ?? '');
  // Until one is picked, the season of the episode being watched or next, else the first.
  const offeredSeason = list.find(s => s.ref === offer?.item.parent)
    ?? (offer?.item.season != null ? list.find(s => s.number === offer.item.season) : undefined);
  const season = list.find((s) => s.ref === picked) ?? offeredSeason ?? list[0];
  const episodePath = season ? `/series/${enc}/seasons/${encodeURIComponent(season.ref)}/episodes` : null;
  const eps = useGet<Items>(episodePath);
  const episodes = episodePath && eps.loadedKey === episodePath + '?{}' ? eps.data?.items ?? [] : [];
  // A moment on the page warms the play its Play button starts (lib/prepare).
  usePreparePlay(d.data && !home.loading ? (offer?.item.ref ?? (season?.ref === list[0]?.ref ? episodes[0]?.ref : undefined)) : undefined);

  if (d.loading) return <Loading what="show" />;
  if (!d.data)
    return (
      <Unavailable kind="series" failure={d.failure} error={d.error} retry={d.reload} />
    );
  const s = d.data;
  const first = episodes[0];
  const resume = offer && !offer.next ? offer.item : undefined;
  const next = offer?.next ? offer.item : undefined;
  const at = resume?.position_ms ?? 0;
  const play = resume ? (
    <ResumeBlock
      href={playHref(resume.ref, at)}
      label={`Resume from ${span(at)}${resume.number ? ' · ' + episodeCode(resume, offeredSeason) : ''}`}
      startHref={playHref(resume.ref, 0)}
      atMs={at}
      totalMs={resume.duration_ms || undefined}
    />
  ) : next ? (
    <Link {...NAV} href={playHref(next.ref)} class={PRIMARY + ' sm:self-start'}>
      <PlayIcon />
      Next episode: {episodeCode(next, list.find((x) => x.ref === next.parent))}
    </Link>
  ) : first ? (
    <Link {...NAV} href={playHref(first.ref, 0)} class={PRIMARY + ' sm:self-start'}>
      <PlayIcon />
      Play {season && list.length > 1 ? `${seasonName(season)}, ` : ''}episode {first.number ?? 1}
    </Link>
  ) : null;

  return (
    <TitlePage d={s} kind="series" play={play}>
      <section aria-labelledby="episodes-title" class={'mt-8 pt-5 border-t border-white/8 mx-4 sm:mx-12 px-0'}>
        <h2 id="episodes-title" class="text-[17px] sm:text-xl font-bold mb-3">
          Episodes
        </h2>
        <ErrorBox class="mb-4" retry={seasons.reload}>{seasons.error}</ErrorBox>
        {seasons.loading ? (
          <p class="text-gray-400" role="status">
            Loading episodes...
          </p>
        ) : list.length === 0 ? (
          !seasons.error && <p class="text-gray-400">No episodes available</p>
        ) : (
          <>
            {list.length > 1 && (
              <div role="group" aria-label="Season" class="shelf flex gap-2 overflow-x-auto py-1 mb-3 -mx-4 px-4 sm:mx-0 sm:px-0">
                {list.map((x) => {
                  const on = x.ref === season?.ref;
                  return (
                    <button
                      {...NAV}
                      key={x.ref}
                      type="button"
                      aria-pressed={on}
                      onClick={() => setPicked(x.ref)}
                      class={chip(on)}
                    >
                      {seasonName(x)}
                    </button>
                  );
                })}
              </div>
            )}
            <ErrorBox class="mb-2" retry={eps.reload}>{eps.error}</ErrorBox>
            {eps.loading ? (
              <p class="text-gray-400 text-sm" role="status">
                Loading...
              </p>
            ) : (
              <ul class="episodes" data-return-scope={season?.ref} aria-label={season ? seasonName(season) : undefined}>
                {episodes.map((ep) => (
                  <li key={ep.ref}>
                    <Episode ep={ep} season={season?.number} series={s.title} resume={resume?.ref === ep.ref ? resume : undefined} />
                  </li>
                ))}
              </ul>
            )}
          </>
        )}
      </section>
    </TitlePage>
  );
}

function Episode({ ep, season, series, resume }: { ep: Item; season?: number; series: string; resume?: HomeItem }) {
  // The season list carries the date but not runtime or resume state.
  // Only ask about cards that stay on screen, sharing cached detail GETs.
  const caption = useRef<HTMLSpanElement>(null);
  const [visible, setVisible] = useState(false);
  useEffect(() => {
    if (resume?.duration_ms || !caption.current || visible || typeof IntersectionObserver === 'undefined') return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const stop = watchVisibility(caption.current, shown => {
      clearTimeout(timer);
      if (shown) timer = setTimeout(() => setVisible(true), 180);
    });
    return () => { clearTimeout(timer); stop(); };
  }, [visible, resume?.duration_ms]);
  const detail = useGet<DetailT>(visible ? '/items/' + encodeURIComponent(ep.ref) : null).data;
  const duration = resume?.duration_ms || (detail?.runtime_seconds ?? 0) * 1000;
  const at = resume?.position_ms ?? (detail?.resume_seconds ?? 0) * 1000;
  const left = at > 0 && duration > at ? span(duration - at, true) : '';
  const facts = [airDate(ep.released || detail?.released), runtime(duration / 1000)].filter(Boolean).join(' · ');
  return (
    <Link
      {...NAV}
      data-return-key={'episode/' + ep.ref}
      href={playHref(ep.ref)}
      class="card flex gap-3 items-center rounded-lg p-1 -m-1 hover:bg-white/5"
      onFocus={() => {
        // Older TV browsers without visibility observers can still load the focused episode.
        if (typeof IntersectionObserver === 'undefined' && !resume?.duration_ms) setVisible(true);
      }}
      title={`${series} — ${ep.title}`}
    >
      <span class="relative flex-shrink-0 w-[132px] aspect-video rounded-lg overflow-hidden bg-white/5">
        <Artwork src={ep.image} title={ep.title} named={false} sizes="auto, 132px" />
        {left && <Progress pct={at / duration * 100} />}
      </span>
      <span ref={caption} class="min-w-0">
        <CardTitle>{[episodeNumbers(season, ep.number), ep.title].filter(Boolean).join(' · ')}</CardTitle>
        {facts && <span class="block text-sm mt-0.5">{facts}</span>}
        {left && <span class="block text-sm mt-0.5">{left} left</span>}
      </span>
    </Link>
  );
}
