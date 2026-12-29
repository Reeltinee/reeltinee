import { backKey } from '../lib/liveTV';
import { Preview } from './Preview';
import type { ComponentChildren } from 'preact';
import { returnOrigin } from '../lib/passage';
import { api } from '../api/client';
import { homeRowOrder } from '../lib/homeRows';
import type { Page, Home } from '../api/types';
import { DockPlaces, hasRecordings, hasResume, usePreview } from '../lib/dock';
import { usePrefs } from '../lib/prefs';
import { useWide } from '../lib/useWide';
import { useEffect, useLayoutEffect, useRef, useState } from 'preact/hooks';
import { Link, back, rememberScroll } from '../lib/router';
import { places, tileRows, type Place } from '../lib/tiles';
import { reduced, spring } from '../lib/motion';
import { timeOfDay } from '../lib/format';
import { useClock, useGet } from '../lib/hooks';
import { useSession } from '../lib/session';
import { APP_NAME, themeOf, useTheme } from '../brand/theme';
import { profilesOn } from '../lib/profiles';
import { ProfileMenu } from './Profiles';
import { HomeIcon, LiveTVIcon, MoviesIcon, SearchIcon, SettingsIcon, ShowsIcon, ChevronIcon, SavedIcon } from './Icons';
import { GUTTER } from './ui';

const icons = { home: HomeIcon, live: LiveTVIcon, movies: MoviesIcon, shows: ShowsIcon, saved: SavedIcon, search: SearchIcon };
const dock = ['home', 'live', 'movies', 'shows', 'saved', 'search'] as const;
const current = (path: string) => {
  if (path === '/') return 'home';
  if (path === '/live' || path === '/sports' || path === '/recordings') return 'live';
  if (path.startsWith('/collections/')) return 'movies';
  return (Object.keys(places) as Place[]).find((k) => path === places[k][1] || path.startsWith(places[k][1] + '/'));
};

const SETTINGS = '/settings';
const inSettings = (p: string) => p.startsWith(SETTINGS) || p === '/pair';
/**
 * The gear, which opens Settings on every screen size. The person beside it
 * (ProfileMenu) comes only with the server's profiles capability; without it
 * the signed-in name is in the gear's tooltip and in Settings.
 */
function SettingsLink({ path }: { path: string }) {
  const { me } = useSession();
  const name = me?.display_name || me?.username || '';
  const on = inSettings(path);
  return (
    <Link
      href={SETTINGS}
      aria-label="Settings"
      aria-current={on ? 'page' : undefined}
      title={name ? `Settings (${name})` : 'Settings'}
      class="flex items-center justify-center w-11 h-11 rounded-full"
    >
      <SettingsIcon class="size-6" />
    </Link>
  );
}

/**
 * The brand's wordmark, the theme's artwork (the marquee R and "eeltinee";
 * never live text). Its height comes from the class; the motif's minimum
 * is 28px. Bar sizes use the small-size R (fewer, larger bulbs); `large`
 * (sign-in) uses the full one, as reeltinee-ios Branding/UI-MOTIF.md says.
 */
export function Wordmark({ class: cls = 'h-8', large = false }: { class?: string; large?: boolean }) {
  const theme = useTheme();
  const t = themeOf(theme);
  return <img src={large ? t.wordmark : t.wordmarkSmall} alt={APP_NAME} width={754} height={245} class={'block w-auto ' + cls} />;
}

export function PhoneHeader({ class: cls = '' }: { class?: string }) {
  const [now] = useClock(15000);
  const profiles = profilesOn(useSession().server);
  return <header class={'masthead ' + cls}>
    <Link href="/" aria-label={APP_NAME + ', Home'} class="mr-auto"><Wordmark /></Link>
    {profiles && <ProfileMenu />}
    <SettingsLink path={location.pathname} />
    <time>{timeOfDay(now)}</time>
  </header>;
}

// A phone can open a bookmark or a preferred start page before Home.
// Probe just the dock destinations once, deferring landing requests
// until a kind has no catalog items. Wide layouts have no dock.
function DirectDock({ path }: { path: string }) {
  const { me } = useSession();
  const { hidden_channels: hidden, home_rows } = usePrefs();
  const channels = useGet<Page>('/channels', { limit: Math.min(500, hidden.length + 1) });
  const movies = usePreview('movie', api, true);
  const shows = usePreview('series', api, true);
  const live = channels.loading || !!channels.error || !!channels.data?.next || !!channels.data?.items?.some(c => !hidden.includes(c.ref));
  const films = me?.library !== 'not_connected' && movies.available;
  const series = me?.library !== 'not_connected' && shows.available;
  const order = homeRowOrder(home_rows);
  // Saved already has a place with any source. Only a recording-only
  // account needs a Home lookup on a direct visit.
  const checkHome = !live && !films && !series;
  const home = useGet<Home>(checkHome ? '/home' : null);
  const rows = tileRows({
    live, movies: films, shows: series,
    recordings: hasRecordings(home), resume: checkHome && hasResume(order, home), suggestions: false,
  });
  return <Dock path={path} available={rows.flat()} />;
}

function Dock({ path, available }: { path: string; available?: Place[] }) {
  const nav = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    const el = nav.current!;
    const app = el.closest<HTMLElement>('#app');
    if (!app || typeof ResizeObserver === 'undefined') return;
    // The player is a sibling of the screen. Include wrapped rows and safe
    // area padding in the clearance for both bottom corners.
    const measure = () => app.style.setProperty('--dock-height', el.offsetHeight + 'px');
    const observer = new ResizeObserver(measure);
    observer.observe(el, { box: 'border-box' });
    measure();
    return () => {
      observer.disconnect();
      app.style.removeProperty('--dock-height');
    };
  }, []);
  return <nav ref={nav} class="dock" aria-label="Main">
    {dock.filter(key => key === 'home' || !available || available.includes(key)).map((key) => {
      const [name, href] = key === 'home' ? ['Home', '/'] : key === 'live' ? ['Live TV', '/live'] : places[key];
      const Icon = icons[key];
      return <Link key={key} href={href} aria-current={key === current(path) ? 'page' : undefined}>
        <span class={'place-' + key}><Icon class="size-5" /></span>
        {name}
      </Link>;
    })}
  </nav>;
}

export function ClosePlace() {
  return <button class="close-place" aria-label="Back" onClick={back}><ChevronIcon class="size-6" /></button>;
}

export function Shell({ path, children }: { path: string; children: ComponentChildren }) {
  const [available, setAvailable] = useState<Place[]>();
  const wide = useWide();
  const place = current(path);
  const title = /^\/(movies|series)\//.test(path);
  const home = place === 'home';
  const wall = !title && (place === 'movies' || place === 'shows' || place === 'saved' || place === 'suggestions' || place === 'continue');
  const main = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    const from = returnOrigin();
    if (from && main.current) main.current.scrollTop = from.scroll;
  }, [path, location.search]);
  useEffect(() => {
    const el = main.current;
    if (!el || home) return;
    let x = 0, start = 0, distance = 0, allowed = false;
    const reset = spring(0, .3, (y) => { el.style.translate = y ? '0 ' + y + 'px' : ''; });
    function begin(e: TouchEvent) {
      const target = e.target as HTMLElement;
      allowed = !el!.scrollTop && !target.closest('input,dialog,[role=dialog],[data-scroll]');
      for (let node: HTMLElement | null = target; node && node !== el; node = node.parentElement) {
        if (node.scrollTop || (node.scrollWidth > node.clientWidth && /auto|scroll/.test(getComputedStyle(node).overflowX))) allowed = false;
      }
      x = e.touches[0]!.clientX;
      start = e.touches[0]!.clientY;
      distance = 0;
    }
    function drag(e: TouchEvent) {
      if (!allowed) return;
      distance = Math.max(0, e.touches[0]!.clientY - start);
      if (!distance && e.touches[0]!.clientY < start - 5 || Math.abs(e.touches[0]!.clientX - x) > distance + 5) {
        allowed = false;
        distance = 0;
        reset.to(0);
        return;
      }
      if (distance && e.cancelable) e.preventDefault();
      if (!reduced()) reset.to(distance, undefined, true);
    }
    function end() {
      if (allowed && distance > 96) back();
      reset.to(0);
    }
    const abort = () => { allowed = false; reset.to(0); };
    el.addEventListener('touchcancel', abort);
    el.addEventListener('touchstart', begin);
    el.addEventListener('touchmove', drag, { passive: false });
    el.addEventListener('touchend', end);
    return () => {
      reset.stop();
      el.style.translate = '';
      el.removeEventListener('touchcancel', abort);
      el.removeEventListener('touchstart', begin);
      el.removeEventListener('touchmove', drag);
      el.removeEventListener('touchend', end);
    };
  }, [path]);
  useLayoutEffect(() => {
    if (home) return;
    // A deep link or a guide refresh can leave focus on the body.
    const key = (e: KeyboardEvent) => {
      if (!backKey(e) || e.defaultPrevented || e.isComposing || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
      const target = e.target;
      if (!(target instanceof Element) || (target !== document.body && !main.current?.parentElement?.contains(target))) return;
      // Chromium otherwise clears the search field on Escape.
      if (e.key === 'Escape' && target.matches('input[type=search]')) e.preventDefault();
      if (target.closest('dialog,[role=dialog],[role=menu],[role=menuitem],input,textarea,select,[contenteditable]')) return;
      e.preventDefault();
      if (e.repeat) return;
      const details = target.closest('details');
      if (details?.open) {
        details.open = false;
        details.querySelector('summary')?.focus();
        return;
      }
      if (!target.closest('summary')) back();
    };
    window.addEventListener('keydown', key);
    return () => window.removeEventListener('keydown', key);
  }, [home]);
  return <div class={'screen ' + (title ? 'title-screen' : 'place-' + (place ?? 'home'))}>
    <a href="#main" class="skip-link">Skip to content</a>
    {(home || inSettings(path)) && <PhoneHeader />}
    <main ref={main} id="main" tabIndex={-1} onScroll={(e) => rememberScroll(e.currentTarget.scrollTop)}
      class={(wall ? 'wall ' : '') + 'min-h-0 min-w-0 flex-1 overflow-x-hidden overflow-y-auto ' + (!place ? GUTTER + ' pb-6' : '')}>
      {!home && !title && !inSettings(path) && <ClosePlace />}
      {(place === 'suggestions' || place === 'continue') && <h1 class="place-name display">{places[place][0]}</h1>}
      <DockPlaces.Provider value={setAvailable}>{children}</DockPlaces.Provider>
      {wall && place !== 'continue' && <Preview key={path} />}
    </main>
    {!wide && !home && !available ? <DirectDock path={path} /> : <Dock path={path} available={available} />}
  </div>;
}
