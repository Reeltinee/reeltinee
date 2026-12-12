// Film and series title pages: the backdrop, the title and what it is, a
// large Resume (or Play) with how far through it is (for a title yet to
// come out, when it does and a big Favorite instead), the story and who's
// in it, review scores, Favorite, Mark played and the trailer, Keep in the
// library for a streamed title (components/Keep.tsx); for a series,
// season chips over that season's episodes; then more like it (the server's
// suggestions, else more of the same genre).

import { pageTitle } from '../brand/theme';
import { type ComponentChildren, Fragment } from 'preact';
import { useCallback, useEffect, useMemo, useState } from 'preact/hooks';
import { ApiError, errorMessage } from '../api/client';
import { setFavorite, setPlayed } from '../api/playback';
import type { Detail as DetailT, Home, HomeItem, Item, Items } from '../api/types';
import { BackIcon, CheckIcon, PlayIcon, PlusIcon } from '../components/Icons';
import { KeepBlock } from '../components/Keep';
import { ReportIssue } from '../components/ReportIssue';
import { percent, SimilarShelf } from '../components/Shelf';
import { TrailerDialog } from '../components/Trailer';
import { Artwork, Badge, chip, ErrorBox, GUTTER, Loading, NAV, playHref, Progress, tint } from '../components/ui';
import { comingLabel, rating, ratingLabels, runtime, span, youtubeID } from '../lib/format';
import { useGet } from '../lib/hooks';
import { Link } from '../lib/router';
import { arrowNav } from '../lib/spatial';
import { Allowed } from '../components/Profiles';

type Kind = 'movie' | 'series';

const PRIMARY = 'flex items-center justify-center gap-2 h-12 px-8 rounded-[14px] bg-action text-action-text hover:brightness-110 text-base font-bold';
const SECONDARY = 'btn-outline flex items-center justify-center h-11 px-6 rounded-[14px] text-[15px] font-semibold';

/** Back where the page was opened from, or to Home when it was opened directly. */
function BackButton() {
  return (
    <Link
      href="/"
      aria-label="Back"
      onClick={(e) => {
        if (window.history.length > 1) {
          e.preventDefault();
          window.history.back();
        }
      }}
      class="sm:hidden absolute top-[calc(0.75rem+env(safe-area-inset-top))] left-3 w-11 h-11 rounded-full bg-ink/60 flex items-center justify-center text-white"
    >
      <BackIcon />
    </Link>
  );
}

/**
 * A title that can't be shown: not found (gone from its library, or an old
 * link), or not loaded (the server failed), with Try again and a way back.
 */
function Unavailable({ kind, failure, error, retry }: { kind: Kind; failure: unknown; error: string; retry: () => void }) {
  const missing = !error || (failure instanceof ApiError && failure.status === 404);
  const what = kind === 'movie' ? 'movie' : 'series';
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

/** The backdrop, or with none the poster's colors blurred over the title's tint. */
function Backdrop({ d }: { d: DetailT }) {
  const [failed, setFailed] = useState('');
  const wide = d.backdrop && failed !== d.backdrop ? d.backdrop : undefined;
  return (
    <div class="relative h-[280px] sm:h-[clamp(380px,60svh,560px)] overflow-hidden" style={{ backgroundColor: tint(d.title, 20) }}>
      {wide ? (
        <img src={wide} alt="" class="absolute inset-0 w-full h-full object-cover object-[50%_20%]" decoding="async" onError={() => setFailed(wide)} />
      ) : (
        d.image && <img src={d.image} alt="" class="absolute inset-0 w-full h-full object-cover scale-125 blur-2xl opacity-50" decoding="async" />
      )}
      <div class="detail-shade absolute inset-0" />
      <BackButton />
    </div>
  );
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
    <p class="flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px] sm:text-[15px] text-gray-300">
      {parts.map((p, i) => (
        <Fragment key={i}>
          {i > 0 && <span aria-hidden="true">·</span>}
          {p}
        </Fragment>
      ))}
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
      <Link {...NAV} href={href} class={PRIMARY}>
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

const ACTION = 'flex flex-col items-center gap-1.5 min-w-16 min-h-11 px-2 py-1.5 rounded-lg text-[11px] sm:text-xs disabled:opacity-50 hover:bg-white/10 ';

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
  busy,
  onClick,
  icon,
  children,
}: {
  pressed: boolean;
  busy: boolean;
  onClick: () => void;
  icon: ComponentChildren;
  children: ComponentChildren;
}) {
  return (
    <button
      {...NAV}
      type="button"
      aria-pressed={pressed}
      disabled={busy}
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
  const [fav, setF] = useState(!!d.favorite);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const toggle = async () => {
    setBusy(true);
    setError('');
    try {
      await setFavorite(d.ref, !fav);
      setF(!fav);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div class="flex flex-col gap-3 sm:max-w-md">
      <p class="text-lg sm:text-xl font-bold text-amber-200">Coming {when}</p>
      <button
        {...NAV}
        type="button"
        aria-pressed={fav}
        disabled={busy}
        onClick={() => void toggle()}
        class={PRIMARY + ' sm:self-start disabled:opacity-60'}
      >
        {fav ? <CheckIcon class="w-5 h-5" /> : <PlusIcon class="w-5 h-5" />}
        Favorite
      </button>
      {fav && <p class="text-xs sm:text-sm text-gray-400">In your favorites, for when it comes out.</p>}
      {error && (
        <p role="alert" class="text-sm text-red-300">
          {error}
        </p>
      )}
    </div>
  );
}

/**
 * Favorite (and for a film, Mark played), each starting from the details;
 * for a title yet to come out (coming), only the trailer: its Favorite is
 * ComingBlock's.
 */
function Marks({ d, kind, coming }: { d: DetailT; kind: Kind; coming: boolean }) {
  const [played, setP] = useState(!!d.played);
  const [fav, setF] = useState(!!d.favorite);
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const run = async (what: string, fn: () => Promise<void>, done: () => void) => {
    setBusy(what);
    setError('');
    try {
      await fn();
      done();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy('');
    }
  };
  return (
    <div>
      <div class="flex justify-around sm:justify-start sm:gap-6">
        {!coming && (
          <Action
            pressed={fav}
            busy={busy === 'fav'}
            onClick={() => void run('fav', () => setFavorite(d.ref, !fav), () => setF(!fav))}
            icon={fav ? <CheckIcon class="w-[22px] h-[22px]" /> : <PlusIcon class="w-[22px] h-[22px]" />}
          >
            Favorite
          </Action>
        )}
        {kind === 'movie' && !coming && (
          <Action
            pressed={played}
            busy={busy === 'played'}
            onClick={() => void run('played', () => setPlayed(d.ref, !played), () => setP(!played))}
            icon={<CheckIcon class={'w-[22px] h-[22px]' + (played ? ' text-green-400' : '')} />}
          >
            {played ? 'Played' : 'Mark played'}
          </Action>
        )}
        <TrailerAction d={d} />
      </div>
      {error && (
        <p role="alert" class="mt-2 text-sm text-red-300">
          {error}
        </p>
      )}
    </div>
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
  // Not out yet: when it is, and Favorite, where Play would be.
  const when = comingLabel(d);
  return (
    <article class="min-w-0 pb-10" onKeyDown={arrowNav}>
      <Backdrop d={d} />
      <div class={'relative -mt-9 sm:-mt-48 flex gap-8 ' + GUTTER}>
        {d.image && (
          <div class="hidden md:block relative w-48 lg:w-56 flex-shrink-0 self-start aspect-[2/3] rounded-lg overflow-hidden shadow-2xl shadow-black/60">
            <Artwork src={d.image} title={d.title} named={false} />
          </div>
        )}
        <div class="flex flex-col gap-3 sm:gap-4 min-w-0 max-w-2xl">
          <h1 class="text-[32px] sm:text-5xl font-bold leading-[1.02] break-words">{d.title}</h1>
          <Meta d={d} kind={kind} />
          <Scores d={d} />
          {/* Keyed on the details' values: an answer newer than a remembered one shows, not the remembered one. */}
          {when ? <ComingBlock key={`${d.ref}|${!!d.favorite}`} d={d} when={when} /> : play}
          {d.overview && <p class="text-sm sm:text-base leading-normal text-gray-300">{d.overview}</p>}
          <People d={d} />
          {d.also_in && d.also_in.length > 0 && (
            <p class="text-xs sm:text-sm text-gray-400">
              <span class="text-gray-500">Also in</span> {d.also_in.map((c) => c.source.name).join(', ')}
            </p>
          )}
          {d.partial && (
            <p class="text-sm text-yellow-300" role="status">
              {d.source.name} couldn't be reached, so only some details are shown.
            </p>
          )}
          <Marks key={`${d.ref}|${!!d.favorite}|${!!d.played}`} d={d} kind={kind} coming={!!when} />
          {d.keep && (
            <Allowed what="keep">
              <KeepBlock itemRef={d.ref} />
            </Allowed>
          )}
          {d.report_issue && (
            <Allowed what="report_problems">
              <ReportIssue key={d.ref} itemRef={d.ref} />
            </Allowed>
          )}
        </div>
      </div>
      {children}
      <div class="mt-8">
        <SimilarShelf id="more-like-this" title="More like this" kind={kind} itemRef={d.ref} genre={genre} />
      </div>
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
  useTitle(d.data?.title ?? 'Series');

  const list = useMemo(() => seasons.data?.items ?? [], [seasons.data]);
  const offer = playOf(home.data, ref_, list);
  const [picked, setPicked] = useState('');
  // Until one is picked, the season of the episode being watched or next, else the first.
  const season = list.find((s) => s.ref === picked) ?? list.find((s) => s.ref === offer?.item.parent) ?? list[0];
  const eps = useGet<Items>(season ? `/series/${enc}/seasons/${encodeURIComponent(season.ref)}/episodes` : null);
  const episodes = eps.data?.items ?? [];

  if (d.loading) return <Loading what="series" />;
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
      label={`Resume ${resume.number ? `E${resume.number} ` : ''}from ${span(at)}`}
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
              <ul class="grid gap-3 lg:grid-cols-2" aria-label={season ? seasonName(season) : undefined}>
                {episodes.map((ep) => (
                  <li key={ep.ref}>
                    <Episode ep={ep} series={s.title} resume={resume?.ref === ep.ref ? resume : undefined} />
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

function Episode({ ep, series, resume }: { ep: Item; series: string; resume?: HomeItem }) {
  const left = resume?.duration_ms ? span(resume.duration_ms - (resume.position_ms ?? 0), true) : '';
  return (
    <Link
      {...NAV}
      href={playHref(ep.ref)}
      class="card flex gap-3 items-center rounded-lg p-1 -m-1 hover:bg-white/5"
      title={`${series} — ${ep.title}`}
    >
      <span class="relative flex-shrink-0 w-[132px] aspect-video rounded-lg overflow-hidden bg-white/5">
        <Artwork src={ep.image} title={ep.title} named={false} />
        {resume && <Progress pct={percent(resume)} />}
      </span>
      <span class="min-w-0">
        <span class="block text-sm font-semibold line-clamp-2">
          {ep.number !== undefined ? `${ep.number}. ` : ''}
          {ep.title}
        </span>
        {left && <span class="block text-xs text-gray-400 mt-0.5">{left} left</span>}
      </span>
    </Link>
  );
}
