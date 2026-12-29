import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'preact/hooks';
import { api, url } from './api/client';
import { setWebVersion } from './api/playback';
import type { CatchupRequest, Me, ServerInfo, SwitchPrepared } from './api/types';
import { PlayerFrame } from './components/PlayerFrame';
import { LaunchIntro } from './components/LaunchIntro';
import { KidsGate, leavePlayback, ProfilePicker } from './components/Profiles';
import { cancelSwitch, prepareSwitch } from './api/profiles';
import { Shell } from './components/Shell';
import { type Cover, SwitchCover } from './components/SwitchCover';
import { Channels } from './pages/Channels';
import { ErrorBox, LINK } from './components/ui';
import { MovieDetail, SeriesDetail } from './pages/Detail';
import { Guide } from './pages/Guide';
import { HomePage, HomeRows } from './pages/Home';
import { CollectionPage } from './pages/Collection';
import { KindPage, libraryRedirect } from './pages/Library';
import { FavoritesPage } from './pages/Favorites';
import { Login } from './pages/Login';
import { Pair } from './pages/Pair';
import { Recordings } from './pages/Recordings';
import { Search } from './pages/Search';
import { SportsPage } from './pages/Sports';
import { setChannelOrder, setLastChannel } from './lib/guide';
import { useChannelStepper } from './lib/channelStepper';
import { clearPassage, currentOrigin, type Origin } from './lib/passage';
import { clearCache } from './lib/hooks';
import { introWanted, markIntroReady, noteIntroShown } from './lib/intro';
import { lazyPage, whenIdle } from './lib/lazy';
import { forgetPrefs, loadPrefs, usePrefs, usePrefsStatus } from './lib/prefs';
import { announceSwitch, askAfterIdle, forgetPicked, noteActive, notePicked, onSwitchElsewhere, personKey, profilesOn, idleExpired } from './lib/profiles';
import { back, Link, match, navigate, safeNext, scrollAfter, useLocation } from './lib/router';
import { forgetSwitch, freeOtherTabs, gateFor, gateToStay, holdOtherTabs, LEAVE_ALONE_MS, onHeld, onSwitchRecord, type Outcome, pendingSwitch, type PendingSwitch, rememberSwitch, settleSwitch, switchSettledElsewhere, type Who } from './lib/switching';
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
 * before Movies and Shows) and, from before Home was "/",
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
  if (path === '/continue' || path === '/suggestions') {
    const place = path === '/continue' ? 'continue' : 'suggestions';
    return <HomeRows key={place} include={[place]} />;
  }
  if (path === '/favorites') return <FavoritesPage query={query} />;
  if (path === '/live') return <Channels />;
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
      <KidsGate destination="open Settings">
        <SettingsRoutes path={path} query={query} notFound={<NotFound />} />
      </KidsGate>
    );
  if (path === '/pair')
    return (
      <KidsGate destination="pair a TV">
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
  const [admitted, setAdmitted] = useState(false);
  const [menu, setMenu] = useState(false);
  const profiles = profilesOn(server);
  // Block even the first render while the list or a PIN check is pending.
  const launch = !!me && profiles && !admitted;
  function resetViewer() {
    forgetPicked();
    setAdmitted(false);
    setMenu(false);
    setMe(null);
  }
  /** What stands in front of every page until a profile switch is settled. */
  const [cover, setCover] = useState<Cover | null>(null);
  /** A PIN is asked for before the profile a late switch ended on opens; no picker comes up beside that. */
  const [gated, setGated] = useState(false);
  /** Another tab is switching: nothing of either profile shows here. */
  const [elsewhere, setElsewhere] = useState(false);
  const [ready, setReady] = useState(false);
  const [bootError, setBootError] = useState('');
  /** The server couldn't say whether anyone is signed in: the page stays, and start-up tries again. */
  const [unreachable, setUnreachable] = useState(false);
  const here = loc.path + (loc.query.toString() ? '?' + loc.query.toString() : '');
  const hereRef = useRef(here);
  hereRef.current = here;

  useEffect(() => {
    api.onUnauthorized = () => {
      resetViewer();
      if (window.location.pathname !== '/login') navigate(loginURL(hereRef.current), { replace: true });
    };
    api.beforeRefresh = () => switchSettledElsewhere();
    api.onSwitched = () => {
      resetViewer();
      window.location.reload();
    };
    let stopped = false;
    let retry: ReturnType<typeof setTimeout> | undefined;
    const boot = () =>
      Promise.all([
        api.get<ServerInfo>('/server', { noAuthRetry: true }).catch(() => null),
        settleUnfinished()
          .then(restoreSession)
          .catch((e: unknown) => {
            if (e instanceof ServerUnavailable) return e;
            throw e;
          }),
      ])
        .then(([s, m]) => {
          if (stopped) return;
          if (s?.version) setWebVersion(s.version);
          setServer(s);
          if (!s || m instanceof ServerUnavailable || (profilesOn(s) && m && !m.profile)) {
            // Not signed out: keep the page they came to and ask again.
            setUnreachable(true);
            setBootError("Reeltinee's server isn't answering right now. Trying again…");
            retry = setTimeout(() => void boot(), BOOT_RETRY_MS);
            return;
          }
          setUnreachable(false);
          setBootError('');
          setMe(m);
          const p = pendingSwitch();
          if (!p || p.phase !== 'gate') return;
          if (m?.profile?.id === p.to.id) void gate(p, m).catch(() => {});
          else forgetSwitch(p.token);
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
  const who = launch ? undefined : personKey(me) || undefined;
  useEffect(() => () => {
    clearCache();
    clearPassage();
    if (who) {
      setChannelOrder([]);
      setLastChannel(null);
    }
  }, [who]);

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
  const ask = (p: PendingSwitch) =>
    new Promise<'again' | 'stay'>((resolve) => {
      setCover({
        kind: 'ask',
        from: p.from,
        to: p.to,
        answer: (a) => {
          setCover({ kind: 'working', to: p.to });
          resolve(a);
        },
      });
    });

  /** Opens the profile that the browser's session is on now, in every tab. */
  const open = (next: Me, token: string) => {
    forgetSwitch(token);
    setGated(false);
    if (next.profile) notePicked(next.profile.id, next.session?.id);
    adopt(next);
    setCover(null);
    if (next.profile) announceSwitch(next.profile.id);
  };

  /**
   * The switch p has happened, and whoever is here may not be who asked for
   * it: next opens after a PIN (gateFor), or the browser goes back to the
   * kids profile it left. A reload comes back here.
   */
  const gate = async (p: PendingSwitch, next: Me): Promise<void> => {
    const to: Who = next.profile ?? p.to;
    const asks = gateFor(p.from, to);
    if (!asks) return open(next, p.token);
    rememberSwitch({ ...p, to, phase: 'gate' });
    setGated(true);
    const back = await new Promise<SwitchPrepared | null>((resolve) => {
      setCover({
        kind: 'gate',
        asks,
        to,
        stayed: p.from.id === to.id,
        opened: () => resolve(null),
        ...(p.from.kind === 'kids' ? { back: { to: p.from, go: async () => resolve(await prepareSwitch(p.from.id)) } } : {}),
        signOut: async () => {
          await logoutFromServer();
          forgetSwitch(p.token);
          setGated(false);
          setCover(null);
          resetViewer();
          navigate('/login', { replace: true });
          freeOtherTabs();
        },
      });
    });
    if (back) return change(to, back, Date.now(), { gate: p, me: next }); // The gate is behind it, late or not.
    open(next, p.token);
  };

  /**
   * Makes a prepared switch, whatever is lost on the way, and shows how it
   * came out. Throws when it didn't happen. undoing: this is the way back
   * from a gate to that kids profile, and the gate stays if it fails.
   * began: before it was prepared, so that a sleep since then makes it late.
   */
  const change = async (from: Who, prepared: SwitchPrepared, began: number, undoing?: { gate: PendingSwitch; me: Me }): Promise<void> => {
    const p: PendingSwitch = { token: prepared.switch_token, from, to: prepared.profile, at: began, phase: 'confirming', ...(undoing ? { undoing: undoing.gate.from } : {}) };
    /** Not confirmed, so nothing can have changed; the server lets it lapse should this not arrive. */
    const giveUp = (why: string): Promise<void> => {
      void cancelSwitch(p.token).catch(() => {});
      if (undoing) return gate(undoing.gate, undoing.me);
      forgetSwitch(p.token);
      setCover(null);
      throw new Error(why);
    };
    // Kept with the time now, which other tabs count from (switchingElsewhere).
    if (!rememberSwitch({ ...p, at: Date.now() })) return giveUp("This browser couldn't save the switch. Free up its storage for this site, then try again.");
    setCover({ kind: 'working', to: p.to });
    leavePlayback();
    api.cancelPending();
    api.hold();
    let o: Outcome | undefined;
    try {
      if (await holdOtherTabs(api)) {
        rememberSwitch({ ...p, at: Date.now() });
        o = await settleSwitch(p, 'confirm', { client: api, ask: () => ask(p) });
      }
    } finally {
      api.free();
    }
    if (!o) {
      // After free(): a gate that comes back may need a refresh to check its PIN.
      freeOtherTabs();
      return giveUp('Another tab is still waiting for the server. Try again in a moment.');
    }
    if (o.me && o.me.profile?.id === p.to.id) return o.late ? gate(p, o.me) : open(o.me, p.token);
    const again = gateToStay(p, o.me, !!o.me && o.late);
    if (again && o.me) return gate(again, o.me);
    forgetSwitch(p.token);
    setGated(false);
    if (o.me && o.me.profile?.id !== from.id) {
      // Someone signed in or switched elsewhere meanwhile.
      window.location.reload();
      return;
    }
    freeOtherTabs();
    setCover(null);
    if (!o.me) {
      api.onUnauthorized();
      throw new Error('This browser has been signed out.');
    }
    throw o.why ?? new Error(`Nothing changed: this is still ${from.name}.`);
  };

  /** At start: a switch this browser didn't finish is canceled or, when it had happened, collected. */
  const settleUnfinished = async (): Promise<void> => {
    await switchSettledElsewhere();
    const p = pendingSwitch();
    if (!p || p.phase !== 'confirming') return;
    setCover({ kind: 'working', to: p.to });
    api.hold();
    try {
      const o = await settleSwitch(p, 'cancel', { client: api, ask: () => ask(p) });
      forgetPicked();
      if (o.me?.profile?.id === p.to.id && gateFor(p.from, o.me.profile)) rememberSwitch({ ...p, phase: 'gate' });
      else {
        const again = gateToStay(p, o.me, true);
        if (again) rememberSwitch(again);
        else forgetSwitch(p.token);
      }
    } finally {
      api.free();
      setCover(null);
    }
  };

  const switchTo = async (profileId: string, pin?: string) => {
    if (!me?.profile) throw new Error("Switching isn't available here.");
    // A missing or wrong PIN throws here, with nothing changed.
    const began = Date.now();
    await change(me.profile, await prepareSwitch(profileId, pin), began);
  };
  // Both from the page's first moment: its first refresh is already one that a switch in another tab must wait for.
  // Another tab switched: the cookies are shared, so this one follows.
  useEffect(
    () =>
      onSwitchElsewhere(() => {
        leavePlayback();
        api.cancelPending();
        resetViewer();
        window.location.reload();
      }),
    [],
  );
  // Another tab is about to switch: cover this one, whatever it shows, until that is settled.
  useEffect(() => onHeld(api, setElsewhere), []);
  const behind = useRef(false);
  behind.current = elsewhere || gated;
  useEffect(() => {
    if (!profiles || !me) return;
    return onSwitchRecord((what) => {
      if (what === 'over') {
        // Unless that tab says that nothing changed, or this one opened the gate itself: see who it is now.
        setTimeout(() => behind.current && window.location.reload(), 500);
        return;
      }
      setElsewhere(true);
      // This tab can ask for the PIN too.
      if (what === 'gate') window.location.reload();
    });
  }, [profiles, me?.id]);
  useEffect(() => {
    if (!elsewhere) return;
    // That tab may be gone: start again, which settles what it left.
    const t = setTimeout(() => window.location.reload(), LEAVE_ALONE_MS);
    return () => clearTimeout(t);
  }, [elsewhere]);

  useEffect(() => {
    if (!profiles || !admitted) return;
    const onVisible = () => {
      if (!askAfterIdle()) return;
      if (document.visibilityState === 'hidden') noteActive();
      else if (idleExpired()) {
        setMenu(false);
        setAdmitted(false);
      }
    };
    document.addEventListener('visibilitychange', onVisible);
    return () => document.removeEventListener('visibilitychange', onVisible);
  }, [profiles, admitted]);

  const session = useMemo<Session>(
    () => ({
      server,
      me,
      setMe,
      signOut: async (next?: string, grownUpPin?: string) => {
        // Signed out here either way; a logout the server didn't get is asked again at the next start.
        // A kids profile's sign-out without a grown-up's PIN throws, and nothing changes.
        await logoutFromServer(grownUpPin);
        resetViewer();
        navigate(next ? loginURL(next) : '/login', { replace: true });
      },
      switchProfile: switchTo,
      pickProfile: () => setMenu(true),
    }),
    [server, me, launch],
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
    if (!me || launch || bootError) setIntro(false);
    else if (!waiting && loc.path !== '/') markIntroReady();
  }, [intro, ready, me, launch, bootError, waiting, loc.path]);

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
    if (was.path !== loc.path && !el.contains(document.activeElement) && !document.activeElement?.closest('.mini')) el.focus({ preventScroll: true });
  }, [loc.path, search]);

  // Minimizing changes the browsing route, keeping the keyed PlayerPage mounted.
  const [mini, setMini] = useState<{ owner: string; location: typeof loc; origin?: Origin }>();
  const playing = match('/play/:ref', loc.path);
  const allowed = ready && !unreachable && !cover && !elsewhere && !!me && !waiting && !launch && loc.path !== '/login';
  const small = !playing && !!mini && mini.owner === who;
  // A full player claims the ticket even when the channel is the same.
  // Only react to navigation here. Minimizing stores mini before Back lands.
  useLayoutEffect(() => {
    if (mini && (!allowed || mini.owner !== who || playing)) setMini(undefined);
  }, [allowed, who, loc]);
  let body;
  if (ready && !unreachable && !cover && !elsewhere && loc.path === '/login') body = <Login next={loc.query.get('next') ?? '/'} />;
  else if (allowed && !playing) body = (
    <Shell key={who} path={loc.path}>
      <Routes path={loc.path} query={loc.query} />
    </Shell>
  );

  const source = small ? mini.location : loc;
  const play = match('/play/:ref', source.path);
  const catchup = catchupParam(source.query);
  // Expanding carries the original request unchanged. A link that asks
  // for a different start must not inherit the minimized controller.
  const start = startParam(source.query);
  const stopMini = () => setMini(undefined);
  const close = small ? stopMini : () => { stopMini(); back(); };
  const [confirmedLive, setConfirmedLive] = useState<typeof source>();
  const tune = !catchup && source.query.get('trailer') !== '1' &&
    (source.query.get('from') === 'guide' || confirmedLive === source);
  const { step, skipping, failed, retry, dismiss } = useChannelStepper(
    allowed && prefsKnown && tune && !small ? play?.ref : undefined,
  );
  const player = allowed && prefsKnown && play && (
    <PlayerFrame channel={source.query.get('from') === 'guide' ? play.ref : undefined} small={small} minimize={() => {
      if (document.fullscreenElement) void document.exitFullscreen?.();
      setMini({ owner: who!, location: loc, origin: currentOrigin() });
      back();
    }} expand={() => {
      stopMini();
      navigate(source.path + '?' + source.query.toString(), { origin: mini?.origin, link: document.querySelector<HTMLElement>('#app .mini') ?? undefined });
    }} replacePlay={(href) => {
      const url = new URL(href, window.location.href);
      setMini((old) => old && { ...old, location: { path: url.pathname, query: url.searchParams } });
    }} stop={close}>
      {failed && !small && (
        <div role="alert" class="absolute inset-x-4 top-16 z-50 mx-auto w-fit p-3 bg-black/90 text-white rounded-xl">
          Channels couldn’t load.
          <button class="p-3 underline" onClick={retry}>Try again</button>
          <button class="p-3" onClick={dismiss}>Dismiss</button>
        </div>
      )}
      {skipping ? <div data-tuning="" class="fixed inset-0 fill-screen bg-black" /> : <PlayerPage
        key={who + ' ' + play.ref + ' ' + (catchup?.start ?? '') + ' ' + start}
        ref_={play.ref!}
        newSelection={!!playing && !!mini && mini.location !== loc}
        start={start}
        catchup={catchup}
        trailer={source.query.get('trailer') === '1'}
        live={source.query.get('live') === '1'}
        onClose={close}
        onChannelStep={tune ? step : undefined}
        onLive={tune ? undefined : () => setConfirmedLive(source)}
      />}
    </PlayerFrame>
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
      {player}
      {launch && loc.path !== '/login' && !gated && <ProfilePicker launch onDone={() => setAdmitted(true)} />}
      {menu && me && !launch && <ProfilePicker onDone={() => setMenu(false)} onClose={() => setMenu(false)} />}
      {(cover || elsewhere) && <SwitchCover cover={cover} />}
      {intro && !cover && <LaunchIntro onDone={() => setIntro(false)} />}
    </SessionContext.Provider>
  );
}
