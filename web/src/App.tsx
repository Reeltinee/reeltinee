import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import { api, url } from './api/client';
import { setWebVersion } from './api/playback';
import type { CatchupRequest, Me, ServerInfo } from './api/types';
import { LaunchIntro } from './components/LaunchIntro';
import { Shell } from './components/Shell';
import { ErrorBox, LINK } from './components/ui';
import { MovieDetail, SeriesDetail } from './pages/Detail';
import { Guide } from './pages/Guide';
import { HomePage } from './pages/Home';
import { CollectionPage } from './pages/Collection';
import { Library, LibraryLanding } from './pages/Library';
import { Login } from './pages/Login';
import { Pair } from './pages/Pair';
import { Recordings } from './pages/Recordings';
import { Search } from './pages/Search';
import { SportsPage } from './pages/Sports';
import { guidePlayHref, setLastChannel, stepChannel } from './lib/guide';
import { clearCache } from './lib/hooks';
import { introWanted, markIntroReady, noteIntroShown } from './lib/intro';
import { lazyPage, whenIdle } from './lib/lazy';
import { forgetPrefs, loadPrefs, usePrefs, usePrefsStatus } from './lib/prefs';
import { Link, match, navigate, safeNext, scrollAfter, useLocation } from './lib/router';
import { loginURL, logoutFromServer, restoreSession, type Session, SessionContext } from './lib/session';

function NotFound() {
  return (
    <div class="flex flex-col h-full items-center justify-center gap-4">
      <h1 class="text-xl text-gray-400">Page not found</h1>
      <Link href="/" class={LINK}>
        Go to Home
      </Link>
    </div>
  );
}

/**
 * Where an address of the library from before Home was "/" goes now:
 * "/?show=movies" and the like to "/library?show=movies"; null for any other.
 */
export function oldLibraryHref(path: string, query: URLSearchParams): string | null {
  return path === '/' && (query.has('show') || query.has('genre')) ? '/library?' + query.toString() : null;
}

// The player and the settings pages are their own chunks: members open
// Home, the guide and the library first, and only admins open most of
// settings. The player's chunk is fetched once the first page is idle, so
// pressing play doesn't wait for it.
const PlayerPage = lazyPage(() => import('./pages/Player').then((m) => m.PlayerPage));
const SettingsRoutes = lazyPage(() => import('./pages/settings/routes').then((m) => m.SettingsRoutes));

function Routes({ path, query }: { path: string; query: URLSearchParams }) {
  let m: Record<string, string> | null;
  const old = oldLibraryHref(path, query);
  useEffect(() => {
    if (old) navigate(old, { replace: true });
  }, [old]);
  if (old) return null;
  if (path === '/') return <HomePage />;
  if (path === '/library') return <LibraryLanding query={query} />;
  if (path === '/channels') return <Guide query={query} />;
  if (path === '/recordings') return <Recordings />;
  if (path === '/sports') return <SportsPage />;
  if (path === '/movies') return <Library kind="movie" query={query} />;
  if (path === '/series') return <Library kind="series" query={query} />;
  if ((m = match('/movies/:ref', path))) return <MovieDetail key={m.ref} ref_={m.ref!} />;
  if ((m = match('/series/:ref', path))) return <SeriesDetail key={m.ref} ref_={m.ref!} />;
  if ((m = match('/collections/:ref', path))) return <CollectionPage key={m.ref} ref_={m.ref!} />;
  if (path === '/search') return <Search query={query} />;
  if (path === '/settings' || path.startsWith('/settings/')) return <SettingsRoutes path={path} query={query} notFound={<NotFound />} />;
  if (path === '/pair') return <Pair initialCode={query.get('code') ?? ''} />;
  return <NotFound />;
}

/** The player's ?start= in ms, or null to resume. */
function startParam(q: URLSearchParams): number | null {
  const s = q.get('start');
  if (s === null || s === '') return null;
  const n = Number(s);
  return Number.isFinite(n) && n >= 0 ? n : null;
}

/** The past program a /play link asks for from the channel's archive (?catchup=start&stop=stop), if any. */
function catchupParam(q: URLSearchParams): CatchupRequest | undefined {
  const start = q.get('catchup');
  if (!start) return undefined;
  const stop = q.get('stop');
  const c: CatchupRequest = stop ? { start, stop } : { start };
  if (q.get('start_over') === '1') c.start_over = true;
  return c;
}

/** Channel up and down in a player the guide opened: the next channel replaces this one in history. */
function channelStepper(ref: string): (dir: 1 | -1) => void {
  return (dir) => {
    const to = stepChannel(ref, dir);
    if (!to) return;
    setLastChannel(to);
    navigate(guidePlayHref(to), { replace: true });
  };
}

/** Back to where Play was pressed, or home when the player was opened directly. */
function closePlayer() {
  if (window.history.length > 1) window.history.back();
  else navigate('/', { replace: true });
}

/** Where each start page preference opens the app; home is where it opens anyway. */
const START_PAGES: Record<string, string> = { guide: '/channels', movies: '/movies', series: '/series' };

/**
 * The page to open instead of home, once: when the app (or a sign-in)
 * arrives at "/" and the person prefers another page. After that, Home is
 * somewhere they went on purpose.
 */
export function startPage(path: string, search: string, pref: string): string | null {
  return path === '/' && !search ? (START_PAGES[pref] ?? null) : null;
}

export function App() {
  const loc = useLocation();
  const [server, setServer] = useState<ServerInfo | null>(null);
  const [me, setMe] = useState<Me | null>(null);
  const [ready, setReady] = useState(false);
  const [bootError, setBootError] = useState('');
  const here = loc.path + (loc.query.toString() ? '?' + loc.query.toString() : '');
  const hereRef = useRef(here);
  hereRef.current = here;

  useEffect(() => {
    api.onUnauthorized = () => {
      setMe(null);
      if (window.location.pathname !== '/login') navigate(loginURL(hereRef.current), { replace: true });
    };
    Promise.all([
      api.get<ServerInfo>('/server', { noAuthRetry: true }).catch(() => null),
      restoreSession(),
    ])
      .then(([s, m]) => {
        if (!s) setBootError('The Reeltinee server could not be reached.');
        if (s?.version) setWebVersion(s.version);
        setServer(s);
        setMe(m);
      })
      .finally(() => setReady(true));
  }, []);

  // What the app remembers of the server's answers is one person's.
  const who = me?.id;
  useEffect(() => () => clearCache(), [who]);

  // Their preferences load once per sign-in; the page they open on waits
  // for them (the copy kept in this browser shows at once after the first).
  const prefs = usePrefs();
  const prefsReady = usePrefsStatus().ready;
  const [prefsFor, setPrefsFor] = useState('');
  useEffect(() => {
    if (!who) {
      forgetPrefs();
      setPrefsFor('');
      setOpened(false);
      return;
    }
    setPrefsFor(who);
    void loadPrefs(who);
  }, [who]);
  /** The first page has been chosen: the start page applies no more. */
  const [opened, setOpened] = useState(false);
  const opening = !!me && !opened && loc.path !== '/login';
  const prefsKnown = prefsFor === who && prefsReady;
  useEffect(() => {
    if (!opening || !prefsKnown) return;
    setOpened(true);
    const to = startPage(loc.path, loc.query.toString(), prefs.start_page);
    if (to) navigate(to, { replace: true });
  }, [opening, prefsKnown]);
  // Home isn't drawn only to be replaced a moment later.
  const waiting = opening && loc.path === '/' && !loc.query.toString();

  const session = useMemo<Session>(
    () => ({
      server,
      me,
      setMe,
      signOut: async (next?: string) => {
        // Signed out here either way; a logout the server didn't get is asked again at the next start.
        await logoutFromServer();
        setMe(null);
        navigate(next ? loginURL(next) : '/login', { replace: true });
      },
    }),
    [server, me],
  );

  // The launch intro covers the first load into the app. Home says when
  // its first data has settled; any other page is ready once it opens.
  const [intro, setIntro] = useState(() => introWanted(window.location.pathname));
  useEffect(() => {
    if (intro) noteIntroShown();
  }, []);
  useEffect(() => {
    if (!intro || !ready) return;
    // Signed out, or the server unreachable: no intro before the sign-in page or the error.
    if (!me || bootError) setIntro(false);
    else if (!waiting && loc.path !== '/') markIntroReady();
  }, [intro, ready, me, bootError, waiting, loc.path]);

  // Signed out: everything but the sign-in page goes there.
  const needsLogin = ready && !me && loc.path !== '/login';
  useEffect(() => {
    if (needsLogin) navigate(loginURL(here), { replace: true });
  }, [needsLogin, here]);
  // Signed in: fetch the player's chunk while nothing else is going on.
  const signedIn = !!me;
  useEffect(() => {
    if (signedIn) whenIdle(() => void PlayerPage.preload().catch(() => {}));
  }, [signedIn]);
  // Signed in: the sign-in page moves on.
  useEffect(() => {
    if (ready && me && loc.path === '/login') navigate(safeNext(loc.query.get('next')), { replace: true });
  }, [ready, me, loc.path, loc.query]);

  // Each page starts at the top (or where it was, after Back), and focus
  // moves to its main area. A pushed query on the same page (a chip, a
  // filter) scrolls the same way, without moving the focus.
  const main = useRef<{ path: string; search: string } | null>(null);
  const search = loc.query.toString();
  useEffect(() => {
    const was = main.current;
    main.current = { path: loc.path, search };
    if (!was) return;
    const top = scrollAfter(was.path, was.search, loc.path, search);
    const el = document.getElementById('main');
    if (top === null || !el) return;
    el.scrollTop = top;
    if (was.path !== loc.path) el.focus({ preventScroll: true });
  }, [loc.path, search]);

  let body;
  let play: Record<string, string> | null;
  if (!ready) body = null;
  else if (loc.path === '/login') body = <Login next={loc.query.get('next') ?? '/'} />;
  else if (!me || waiting) body = null;
  else if ((play = match('/play/:ref', loc.path))) {
    const catchup = catchupParam(loc.query);
    body = (
      <PlayerPage
        key={play.ref + ' ' + (catchup?.start ?? '')}
        ref_={play.ref!}
        start={startParam(loc.query)}
        catchup={catchup}
        trailer={loc.query.get('trailer') === '1'}
        live={loc.query.get('live') === '1'}
        onClose={closePlayer}
        onChannelStep={loc.query.get('from') === 'guide' && !catchup ? channelStepper(play.ref!) : undefined}
      />
    );
  } else body = (
    <Shell path={loc.path}>
      <Routes path={loc.path} query={loc.query} />
    </Shell>
  );

  return (
    <SessionContext.Provider value={session}>
      {bootError && (
        <ErrorBox class="m-2">
          {bootError}{' '}
          <a class="underline" href={url('/server')}>
            Check the server
          </a>
        </ErrorBox>
      )}
      {body}
      {intro && <LaunchIntro onDone={() => setIntro(false)} />}
    </SessionContext.Provider>
  );
}
