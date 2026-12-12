// The app shell, one header rule on every root screen, as the Apple TV and
// iPhone apps have it (owner, 2026-12-11): on a computer or TV a top bar
// (the wordmark, Home, Live TV, Movies and Shows, then search, the person
// and the gear for Settings on their own at the right; the person, the
// active profile's avatar and first name, only when the server has profiles
// switched on); on a phone the same wordmark, search and gear at the top
// (PhoneHeader) and a bottom tab bar of Home, Live TV, Movies and Shows. The
// main area scrolls between them. Home, the Movies and Shows landings and
// title pages run full bleed under a see-through top bar, which turns solid
// once they scroll; those landings and Home draw PhoneHeader themselves.
//
// Installed to a home screen the page also covers the status bar and the
// notch (viewport-fit=cover), so the shell keeps clear of them with the
// safe-area insets, which are zero in a browser tab: a full-bleed page's
// picture runs under the status bar, and everything else starts below it.

import type { ComponentChildren, JSX } from 'preact';
import { useState } from 'preact/hooks';
import { isLanding } from '../lib/browse';
import { Link, match, rememberScroll, useLocation } from '../lib/router';
import { useSession } from '../lib/session';
import { useReadyCount } from '../lib/ready';
import type { Client } from '../api/client';
import { APP_NAME, themeOf, useTheme } from '../brand/theme';
import { profilesOn } from '../lib/profiles';
import { ProfileMenu } from './Profiles';
import { HomeIcon, LiveTVIcon, MoviesIcon, SearchIcon, SettingsIcon, ShowsIcon } from './Icons';
import { GUTTER } from './ui';

interface NavItem {
  href: string;
  title: string;
  icon: (p: { class?: string }) => JSX.Element;
  active: (path: string) => boolean;
}

const under = (p: string, root: string) => p === root || p.startsWith(root + '/');

/** The tabs: the top bar's links, and a phone's bottom tab bar. Search and Settings are icons. */
const NAV: NavItem[] = [
  // Favorites is where Home's row leads.
  { href: '/', title: 'Home', icon: HomeIcon, active: (p) => p === '/' || p === '/favorites' },
  // Sports is part of Live TV on every screen size, beside Guide and Recordings.
  { href: '/channels', title: 'Live TV', icon: LiveTVIcon, active: (p) => p === '/channels' || p === '/recordings' || p === '/sports' },
  // A collection is a set of films.
  { href: '/movies', title: 'Movies', icon: MoviesIcon, active: (p) => under(p, '/movies') || p.startsWith('/collections/') },
  { href: '/series', title: 'Shows', icon: ShowsIcon, active: (p) => under(p, '/series') },
];

const SETTINGS = '/settings';
const inSettings = (p: string) => p.startsWith(SETTINGS) || p === '/pair';
const SEARCH = '/search';

/** The root screens with no full-bleed picture, which get a phone's header from the shell. */
const phoneHeader = (p: string) => p === '/channels' || p === '/recordings' || p === '/sports' || p === '/favorites' || p === SEARCH || inSettings(p);

/**
 * The gear, which opens Settings on every screen size. The person beside it
 * (ProfileMenu) comes only with the server's profiles capability; without it
 * the signed-in name is in the gear's tooltip and in Settings.
 */
function SettingsLink({ path, small = false }: { path: string; small?: boolean }) {
  const { me } = useSession();
  const name = me?.display_name || me?.username || '';
  const on = inSettings(path);
  return (
    <Link
      href={SETTINGS}
      aria-label="Settings"
      aria-current={on ? 'page' : undefined}
      title={name ? `Settings (${name})` : 'Settings'}
      class={
        'flex items-center justify-center rounded-full ' +
        (small ? 'w-10 h-10 bg-white/16 backdrop-blur-sm ' : 'w-11 h-11 ') +
        (on ? 'text-accent' + (small ? '' : ' bg-white/10') : small ? 'text-white' : 'text-gray-200 hover:text-white')
      }
    >
      <SettingsIcon class={small ? 'w-[20px] h-[20px]' : 'w-[22px] h-[22px]'} />
    </Link>
  );
}

/**
 * The Home tab's badge: how many things became ready for the person since
 * they last opened Home (lib/ready.ts). Not drawn on Home itself.
 */
function ReadyBadge({ count, class: cls = '' }: { count: number; class?: string }) {
  if (count <= 0) return null;
  return (
    <span
      class={'inline-flex items-center justify-center min-w-[18px] h-[18px] px-1 rounded-full bg-accent text-ink text-[11px] font-bold leading-none ' + cls}
      aria-hidden="true"
    >
      {count > 9 ? '9+' : count}
    </span>
  );
}

/** The Home link's name for assistive tech, with the badge's count. */
const navLabel = (n: NavItem, count: number) => (n.href === '/' && count > 0 ? `${n.title}, ${count} new for you` : undefined);

/** Pages drawn edge to edge, under the top bar: Home, the Movies and Shows landings, and title pages. */
export function fullBleed(path: string, query: URLSearchParams = new URLSearchParams()): boolean {
  if (path === '/movies' || path === '/series') return isLanding(query);
  return path === '/' || !!match('/movies/:ref', path) || !!match('/series/:ref', path);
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

/** On a phone, the top of every root screen: the wordmark, then search and the avatar (Settings), which have no tab. */
export function PhoneHeader({ class: cls = '' }: { class?: string }) {
  const { path } = useLocation();
  const profiles = profilesOn(useSession().server);
  return (
    <div class={'flex items-center gap-2 ' + cls}>
      <Link href="/" class="rounded-lg mr-auto" aria-label={`${APP_NAME}, Home`}>
        <Wordmark class="h-7" />
      </Link>
      <Link
        href={SEARCH}
        aria-label="Search"
        aria-current={path === SEARCH ? 'page' : undefined}
        class="flex items-center justify-center w-10 h-10 rounded-full bg-white/16 text-white backdrop-blur-sm"
      >
        <SearchIcon class="w-[18px] h-[18px]" />
      </Link>
      {profiles && <ProfileMenu small />}
      <SettingsLink path={path} small />
    </div>
  );
}

/** The see-through top bar's box: the bar's 4rem below the status bar, taking no room in the page. */
const SAFE_TOP_BAR =
  'h-[calc(4rem+env(safe-area-inset-top))] pt-[env(safe-area-inset-top)] -mb-[calc(4rem+env(safe-area-inset-top))]';

function TopBar({ path, overlay, solid, ready }: { path: string; overlay: boolean; solid: boolean; ready: number }) {
  const searching = path === SEARCH;
  const profiles = profilesOn(useSession().server);
  return (
    <header
      class={
        'hidden sm:flex items-center gap-6 lg:gap-9 px-6 lg:px-12 flex-shrink-0 z-30 transition-colors duration-200 ' +
        (overlay ? 'sticky top-0 ' + SAFE_TOP_BAR + ' ' : 'h-16 ') +
        (solid ? 'bg-ink/95 backdrop-blur border-b border-white/8' : 'bg-gradient-to-b from-ink/70 to-transparent')
      }
    >
      <Link href="/" class="rounded-lg" aria-label={`${APP_NAME}, Home`}>
        <Wordmark class="h-9" />
      </Link>
      <nav aria-label="Main" class="flex flex-1 min-w-0 items-center gap-5 lg:gap-9">
        {NAV.map((n) => {
          const on = n.active(path);
          return (
            <Link
              key={n.href}
              href={n.href}
              aria-current={on ? 'page' : undefined}
              aria-label={navLabel(n, on ? 0 : ready)}
              class={
                'inline-flex items-center gap-1.5 text-[15px] font-semibold whitespace-nowrap py-1.5 border-b-2 ' +
                (on ? 'text-accent border-accent' : 'text-gray-300 border-transparent hover:text-white')
              }
            >
              {n.title}
              {n.href === '/' && !on && <ReadyBadge count={ready} />}
            </Link>
          );
        })}
        <span class="ml-auto flex items-center gap-2 lg:gap-4">
          <Link
            href={SEARCH}
            aria-label="Search"
            aria-current={searching ? 'page' : undefined}
            class={'flex items-center justify-center w-11 h-11 rounded-full ' + (searching ? 'text-accent bg-white/10' : 'text-gray-200 hover:text-white')}
          >
            <SearchIcon class="w-[22px] h-[22px]" />
          </Link>
          {profiles && <ProfileMenu />}
          <SettingsLink path={path} />
        </span>
      </nav>
    </header>
  );
}

function TabBar({ path, ready }: { path: string; ready: number }) {
  return (
    <nav
      aria-label="Main"
      class="sm:hidden flex-shrink-0 flex justify-around items-start pt-1.5 pb-[max(0.375rem,env(safe-area-inset-bottom))] bg-ink/95 border-t border-white/8"
    >
      {NAV.map((n) => {
        const on = n.active(path);
        const Icon = n.icon;
        return (
          <Link
            key={n.href}
            href={n.href}
            aria-current={on ? 'page' : undefined}
            aria-label={navLabel(n, on ? 0 : ready)}
            class={
              'flex flex-col items-center justify-center gap-0.5 min-w-16 min-h-11 rounded-lg text-[11px] font-medium ' +
              (on ? 'text-accent' : 'text-gray-400')
            }
          >
            <span class="relative">
              <Icon class="w-[22px] h-[22px]" />
              {n.href === '/' && !on && <ReadyBadge count={ready} class="absolute -top-1.5 left-3.5" />}
            </span>
            {n.title}
          </Link>
        );
      })}
    </nav>
  );
}

export function Shell({ path, children, client }: { path: string; children: ComponentChildren; client?: Client }) {
  const { query } = useLocation();
  const bleed = fullBleed(path, query);
  const [scrolled, setScrolled] = useState(false);
  const ready = useReadyCount(client);
  return (
    <div
      class={
        'flex flex-col h-full min-w-0 overflow-hidden bg-ink pl-[env(safe-area-inset-left)] pr-[env(safe-area-inset-right)] ' +
        (bleed ? '' : 'pt-[env(safe-area-inset-top)]')
      }
    >
      <a href="#main" class="skip-link">
        Skip to content
      </a>
      {!bleed && <TopBar path={path} overlay={false} solid ready={ready} />}
      {!bleed && phoneHeader(path) && (
        <header class={'sm:hidden flex-shrink-0 pt-3 ' + GUTTER}>
          <PhoneHeader />
        </header>
      )}
      <main
        id="main"
        tabIndex={-1}
        onScroll={(e) => {
          rememberScroll(e.currentTarget.scrollTop);
          // Every page's scroll: a page without the overlay can leave the scroll at the top
          // without another event, and the next full-bleed page must start clear.
          setScrolled(e.currentTarget.scrollTop > 24);
        }}
        class={'flex-1 min-h-0 min-w-0 overflow-x-hidden overflow-y-auto ' + (bleed ? 'relative' : 'pt-3 pb-4 sm:pt-5 sm:pb-6 ' + GUTTER)}
      >
        {bleed && (
          // On a phone, where there is no top bar: the status bar's strip, solid once the picture has scrolled away
          <div
            aria-hidden="true"
            class={
              'sm:hidden sticky top-0 z-30 h-[env(safe-area-inset-top)] -mb-[env(safe-area-inset-top)] ' +
              (scrolled ? 'bg-ink' : '')
            }
          />
        )}
        {bleed && <TopBar path={path} overlay solid={scrolled} ready={ready} />}
        {children}
      </main>
      <TabBar path={path} ready={ready} />
    </div>
  );
}
