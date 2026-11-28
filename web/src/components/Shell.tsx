// The app shell: on a computer or TV a top bar (the wordmark, Home, Live
// TV and Library, search and settings); on a phone a bottom tab bar (Home,
// Live TV, Library, Settings), with search a button at the top of Home
// and Library (PhoneHeader). The main area scrolls between them. Home,
// Library and title pages run full bleed under a see-through top bar,
// which turns solid once they scroll.
//
// Installed to a home screen the page also covers the status bar and the
// notch (viewport-fit=cover), so the shell keeps clear of them with the
// safe-area insets, which are zero in a browser tab: a full-bleed page's
// picture runs under the status bar, and everything else starts below it.

import type { ComponentChildren, JSX } from 'preact';
import { useState } from 'preact/hooks';
import { Link, match, rememberScroll } from '../lib/router';
import { useSession } from '../lib/session';
import { APP_NAME, themeOf, useTheme } from '../brand/theme';
import { HomeIcon, LiveTVIcon, SearchIcon, SettingsIcon, WatchIcon } from './Icons';
import { GUTTER, tint } from './ui';

interface NavItem {
  href: string;
  title: string;
  icon: (p: { class?: string }) => JSX.Element;
  active: (path: string) => boolean;
}

const inLibrary = (p: string) => p === '/library' || p.startsWith('/movies') || p.startsWith('/series') || p.startsWith('/collections/');

const NAV: NavItem[] = [
  { href: '/', title: 'Home', icon: HomeIcon, active: (p) => p === '/' },
  { href: '/channels', title: 'Live TV', icon: LiveTVIcon, active: (p) => p === '/channels' || p === '/recordings' },
  { href: '/library', title: 'Library', icon: WatchIcon, active: inLibrary },
  { href: '/settings', title: 'Settings', icon: SettingsIcon, active: (p) => p.startsWith('/settings') || p === '/pair' },
];

const SEARCH = '/search';

/** Pages drawn edge to edge, under the top bar: Home, Library and title pages. */
export function fullBleed(path: string): boolean {
  return path === '/' || path === '/library' || !!match('/movies/:ref', path) || !!match('/series/:ref', path);
}

/**
 * The brand's wordmark, the theme's artwork (the marquee R and "eeltinee";
 * never live text). Its height comes from the class; the motif's minimum
 * is 28px.
 */
export function Wordmark({ class: cls = 'h-8' }: { class?: string }) {
  const theme = useTheme();
  return <img src={themeOf(theme).wordmark} alt={APP_NAME} width={754} height={245} class={'block w-auto ' + cls} />;
}

/** On a phone, the top of Home and Library: the wordmark, and search (which has no tab). */
export function PhoneHeader({ class: cls = '' }: { class?: string }) {
  return (
    <div class={'flex items-center justify-between gap-4 ' + cls}>
      <Wordmark class="h-7" />
      <Link
        href={SEARCH}
        aria-label="Search"
        class="flex items-center justify-center w-10 h-10 rounded-full bg-white/16 text-white backdrop-blur-sm"
      >
        <SearchIcon class="w-[18px] h-[18px]" />
      </Link>
    </div>
  );
}

/** The see-through top bar's box: the bar's 4rem below the status bar, taking no room in the page. */
const SAFE_TOP_BAR =
  'h-[calc(4rem+env(safe-area-inset-top))] pt-[env(safe-area-inset-top)] -mb-[calc(4rem+env(safe-area-inset-top))]';

function TopBar({ path, overlay, solid }: { path: string; overlay: boolean; solid: boolean }) {
  const { me } = useSession();
  const name = me?.display_name || me?.username || '';
  const [home, live, library, settings] = NAV as [NavItem, NavItem, NavItem, NavItem];
  const searching = path === SEARCH;
  return (
    <header
      class={
        'hidden sm:flex items-center gap-9 px-12 flex-shrink-0 z-30 transition-colors duration-200 ' +
        (overlay ? 'sticky top-0 ' + SAFE_TOP_BAR + ' ' : 'h-16 ') +
        (solid ? 'bg-ink/95 backdrop-blur border-b border-white/8' : 'bg-gradient-to-b from-ink/70 to-transparent')
      }
    >
      <Link href="/" class="rounded-lg" aria-label={`${APP_NAME}, Home`}>
        <Wordmark class="h-9" />
      </Link>
      <nav aria-label="Main" class="flex flex-1 items-center gap-9">
        {[home, live, library].map((n) => {
          const on = n.active(path);
          return (
            <Link
              key={n.href}
              href={n.href}
              aria-current={on ? 'page' : undefined}
              class={'text-[15px] font-semibold py-1.5 border-b-2 ' + (on ? 'text-accent border-accent' : 'text-gray-300 border-transparent hover:text-white')}
            >
              {n.title}
            </Link>
          );
        })}
        <span class="ml-auto flex items-center gap-4">
          <Link
            href={SEARCH}
            aria-label="Search"
            aria-current={searching ? 'page' : undefined}
            class={'flex items-center justify-center w-11 h-11 rounded-full ' + (searching ? 'text-accent bg-white/10' : 'text-gray-200 hover:text-white')}
          >
            <SearchIcon class="w-[22px] h-[22px]" />
          </Link>
          <Link
            href={settings.href}
            aria-label={settings.title}
            aria-current={settings.active(path) ? 'page' : undefined}
            title={name ? `Settings (${name})` : 'Settings'}
            class={'flex items-center justify-center w-11 h-11 rounded-full ' + (settings.active(path) ? 'ring-2 ring-accent' : '')}
          >
            {name ? (
              <span
                class="flex items-center justify-center w-[34px] h-[34px] rounded-full text-sm font-bold text-white"
                style={{ backgroundColor: tint(name, 38) }}
                aria-hidden="true"
              >
                {name.slice(0, 1).toUpperCase()}
              </span>
            ) : (
              <SettingsIcon class="w-[22px] h-[22px]" />
            )}
          </Link>
        </span>
      </nav>
    </header>
  );
}

function TabBar({ path }: { path: string }) {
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
            class={
              'flex flex-col items-center justify-center gap-0.5 min-w-16 min-h-11 rounded-lg text-[11px] font-medium ' +
              (on ? 'text-accent' : 'text-gray-400')
            }
          >
            <Icon class="w-[22px] h-[22px]" />
            {n.title}
          </Link>
        );
      })}
    </nav>
  );
}

export function Shell({ path, children }: { path: string; children: ComponentChildren }) {
  const bleed = fullBleed(path);
  const [scrolled, setScrolled] = useState(false);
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
      {!bleed && <TopBar path={path} overlay={false} solid />}
      <main
        id="main"
        tabIndex={-1}
        onScroll={(e) => {
          rememberScroll(e.currentTarget.scrollTop);
          if (bleed) setScrolled(e.currentTarget.scrollTop > 24);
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
        {bleed && <TopBar path={path} overlay solid={scrolled} />}
        {children}
      </main>
      <TabBar path={path} />
    </div>
  );
}
