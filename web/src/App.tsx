import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import { api, url } from './api/client';
import { setWebVersion } from './api/playback';
import type { CatchupRequest, Me, ServerInfo } from './api/types';
import { LaunchIntro } from './components/LaunchIntro';
import { KidsGate, leavePlayback, ProfilePicker } from './components/Profiles';
import { getProfiles, switchProfile } from './api/profiles';
import { Shell } from './components/Shell';
import { ErrorBox, LINK } from './components/ui';
import { MovieDetail, SeriesDetail } from './pages/Detail';
import { Guide } from './pages/Guide';
import { HomePage } from './pages/Home';
import { CollectionPage } from './pages/Collection';
import { KindPage, libraryRedirect } from './pages/Library';
import { FavoritesPage } from './pages/Favorites';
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
import { announceSwitch, askAfterIdle, forgetPicked, noteActive, onSwitchElsewhere, personKey, profilesOn, wantsPicker } from './lib/profiles';
import { Link, match, navigate, safeNext, scrollAfter, useLocation } from './lib/router';
import { loginURL, logoutFromServer, restoreSession, ServerUnavailable, type Session, SessionContext } from './lib/session';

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
 * Where an old address of the library goes now: "/library" (the landing
 * before Movies and Shows, owner 2026-12-11) and, from before Home was "/",
 * "/?show=movies" and the like, to Movies or Shows; null for any other.
 */
export function oldLibraryHref(path: string, query: URLSearchParams): string | null {
  if (path === '/library') return libraryRedirect(query);
  return path === '/' && (query.has('show') || query.has('genre')) ? libraryRedirect(query) : null;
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
  if (path === '/favorites') return <FavoritesPage query={query} />;
  if (path === '/channels') return <Guide query={query} />;
  if (path === '/recordings') return <Recordings />;
  if (path === '/sports') return <SportsPage />;
  if (path === '/movies') return <KindPage kind="movie" query={query} />;
  if (path === '/series') return <KindPage kind="series" query={query} />;
  if ((m = match('/movies/:ref', path))) return <MovieDetail key={m.ref} ref_={m.ref!} />;
  if ((m = match('/series/:ref', path))) return <SeriesDetail key={m.ref} ref_={m.ref!} />;
  if ((m = match('/collections/:ref', path))) return <CollectionPage key={m.ref} ref_={m.ref!} />;
  if (path === '/search') return <Search query={query} />;
  // On a kids profile, Settings and pairing wait for a grown-up's PIN.
  if (path === '/settings' || path.startsWith('/settings/'))
    return (
      <KidsGate>
        <SettingsRoutes path={path} query={query} notFound={<NotFound />} />
      </KidsGate>
    );
  if (path === '/pair')
    return (
      <KidsGate>
        <Pair initialCode={query.get('code') ?? ''} />
      </KidsGate>
    );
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

/** How soon start-up asks again when the server couldn't say whether anyone is signed in, in ms. */
const BOOT_RETRY_MS = 15_000;

export function App() {
  const loc = useLocation();
  const [server, setServer] = useState<ServerInfo | null>(null);
  const [me, setMe] = useState<Me | null>(null);
  const [ready, setReady] = useState(false);
  const [bootError, setBootError] = useState('');
  /** The server couldn't say whether anyone is signed in: the page stays, and start-up tries again. */
  const [unreachable, setUnreachable] = useState(false);
  const here = loc.path + (loc.query.toString() ? '?' + loc.query.toString() : '');
  const hereRef = useRef(here);
  hereRef.current = here;

  useEffect(() => {
    api.onUnauthorized = () => {
      setMe(null);
      if (window.location.pathname !== '/login') navigate(loginURL(hereRef.current), { replace: true });
    };
    let stopped = false;
    let retry: ReturnType<typeof setTimeout> | undefined;
    const boot = () =>
      Promise.all([
        api.get<ServerInfo>('/server', { noAuthRetry: true }).catch(() => null),
        restoreSession().catch((e: unknown) => {
          if (e instanceof ServerUnavailable) return e;
          throw e;
        }),
      ])
        .then(([s, m]) => {
          if (stopped) return;
          if (s?.version) setWebVersion(s.version);
          setServer(s);
          if (m instanceof ServerUnavailable) {
            // Not signed out: keep the page they came to and ask again.
            setUnreachable(true);
            setBootError("Reeltinee's server isn't answering right now. Trying again…");
            retry = setTimeout(() => void boot(), BOOT_RETRY_MS);
            return;
          }
          setUnreachable(false);
          setBootError(s ? '' : 'The Reeltinee server could not be reached.');
          setMe(m);
        })
        .finally(() => setReady(true));
    void boot();
    return () => {
      stopped = true;
      clearTimeout(retry);
    };
  }, []);

  // What the app remembers of the server's answers is one person's: one
  // profile's, with profiles on (lib/profiles.ts personKey).
  const who = personKey(me) || undefined;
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

  // Profiles (server/docs/profiles.md), only with the server's capability.
  const profiles = profilesOn(server);
  const [picking, setPicking] = useState<'launch' | 'menu' | null>(null);
  /**
   * Moves this tab to the profile the browser's session is on now: stops
   * playback, drops every answer still on its way and every remembered
   * one, and reloads as the new profile (its pages remount, keyed by it).
   */
  const adopt = (next: Me) => {
    clearCache();
    forgetPrefs();
    setMe(next);
  };
  const switchTo = async (profileId: string, pin?: string) => {
    leavePlayback();
    api.cancelPending();
    const t = await switchProfile(profileId, pin);
    const next = t.user ?? (await api.get<Me>('/me'));
    adopt(next);
    if (next.profile) announceSwitch(next.profile.id);
  };
  // Another tab switched: the cookies are shared, so this one follows.
  useEffect(() => {
    if (!profiles || !who) return;
    return onSwitchElsewhere((profileId) => {
      if (me?.profile?.id === profileId) return;
      leavePlayback();
      api.cancelPending();
      api
        .get<Me>('/me')
        .then(adopt)
        .catch(() => {});
    });
  }, [profiles, who]);
  // "Who's watching?" at launch (and after a sign-in) when there is a choice.
  useEffect(() => {
    if (!profiles || !me?.profile || loc.path === '/login') return;
    const ac = new AbortController();
    getProfiles(api, ac.signal)
      .then((l) => {
        if (wantsPicker(l.profiles)) setPicking((p) => p ?? 'launch');
      })
      .catch(() => {});
    return () => ac.abort();
  }, [profiles, me?.id]);
  // Asking again after a long time away is this device's choice (off by default).
  useEffect(() => {
    if (!profiles || !me?.profile) return;
    const onVisible = () => {
      if (document.visibilityState === 'hidden') {
        noteActive();
        return;
      }
      if (!askAfterIdle()) return;
      getProfiles()
        .then((l) => {
          if (wantsPicker(l.profiles)) setPicking((p) => p ?? 'launch');
          else noteActive();
        })
        .catch(() => {});
    };
    document.addEventListener('visibilitychange', onVisible);
    return () => document.removeEventListener('visibilitychange', onVisible);
  }, [profiles, me?.id]);

  const session = useMemo<Session>(
    () => ({
      server,
      me,
      setMe,
      signOut: async (next?: string, grownUpPin?: string) => {
        // Signed out here either way; a logout the server didn't get is asked again at the next start.
        // A kids profile's sign-out without a grown-up's PIN throws, and nothing changes.
        await logoutFromServer(grownUpPin);
        forgetPicked();
        setMe(null);
        navigate(next ? loginURL(next) : '/login', { replace: true });
      },
      switchProfile: switchTo,
      pickProfile: () => setPicking('menu'),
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
  const needsLogin = ready && !me && !unreachable && loc.path !== '/login';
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
    // A switch remounts every page, so none keeps the last profile's state.
    <Shell key={who} path={loc.path}>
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
      {picking && me && <ProfilePicker onDone={() => setPicking(null)} onClose={picking === 'menu' ? () => setPicking(null) : undefined} />}
      {intro && <LaunchIntro onDone={() => setIntro(false)} />}
    </SessionContext.Provider>
  );
}
