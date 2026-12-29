// A minimal history router: the app has a dozen routes and needs no more.

import type { AnchorHTMLAttributes, ComponentChildren } from 'preact';
import { useEffect, useState } from 'preact/hooks';

import { canGoBack, popPage, pushPage, type Origin } from './passage';

export function back() {
  if (canGoBack()) history.back();
  else navigate('/', { replace: true });
}

const EVENT = 'reeltinee:navigate';

export interface Location {
  path: string;
  query: URLSearchParams;
}

function current(): Location {
  return { path: window.location.pathname, query: new URLSearchParams(window.location.search) };
}

// How far down each page was scrolled, so Back returns to the same place.
const scrolls = new Map<string, number>();
let restore: number | null = null;
// Whether the latest navigation replaced the address (a filter set in place) rather than pushing one or going Back.
let replaced = false;

function here(): string {
  return window.location.pathname + window.location.search;
}

/** Notes how far the page now shown is scrolled. */
export function rememberScroll(top: number): void {
  scrolls.set(here(), top);
}

/** Where to scroll the page just navigated to: its remembered place after Back or Forward, else the top. */
export function takeScroll(): number {
  const top = restore ?? 0;
  restore = null;
  return top;
}

/**
 * Where to scroll after the address went from one path and query to
 * another: a new page, or a new query pushed (a chip, a filter link) or
 * gone back to, starts at the top or its remembered place (takeScroll);
 * the same address, a query replaced in place, or one that names a place
 * on the page (#match, which the page scrolls to itself) stays put (null).
 */
export function scrollAfter(fromPath: string, fromSearch: string, toPath: string, toSearch: string): number | null {
  if (fromPath === toPath && (fromSearch === toSearch || replaced || window.location.hash)) return null;
  return takeScroll();
}

// Registered before any useLocation listener, so the place is known when the page renders.
window.addEventListener('popstate', () => {
  popPage();
  restore = scrolls.get(here()) ?? null;
  replaced = false;
});

export function navigate(to: string, opts: { replace?: boolean; link?: HTMLElement; origin?: Origin } = {}): void {
  restore = null;
  replaced = !!opts.replace;
  if (opts.replace) window.history.replaceState(history.state, '', to);
  else pushPage(to, opts.link, opts.origin);
  window.dispatchEvent(new Event(EVENT));
}

export function useLocation(): Location {
  const [loc, setLoc] = useState(current);
  useEffect(() => {
    const on = () => setLoc(current());
    window.addEventListener('popstate', on);
    window.addEventListener(EVENT, on);
    return () => {
      window.removeEventListener('popstate', on);
      window.removeEventListener(EVENT, on);
    };
  }, []);
  return loc;
}

/**
 * Matches a path against a pattern such as "/movies/:ref". Returns the
 * decoded parameters, or null.
 */
export function match(pattern: string, path: string): Record<string, string> | null {
  const p = pattern.split('/').filter(Boolean);
  const s = path.split('/').filter(Boolean);
  if (p.length !== s.length) return null;
  const params: Record<string, string> = {};
  for (let i = 0; i < p.length; i++) {
    const want = p[i]!;
    const got = s[i]!;
    if (want.startsWith(':')) {
      try {
        params[want.slice(1)] = decodeURIComponent(got);
      } catch {
        return null;
      }
    } else if (want !== got) {
      return null;
    }
  }
  return params;
}

/** A local path safe to return to after sign-in ("/..." but not "//..."). */
export function safeNext(next: string | null | undefined): string {
  if (!next || !next.startsWith('/') || next.startsWith('//') || next.startsWith('/\\')) return '/';
  return next;
}

type LinkProps = AnchorHTMLAttributes<HTMLAnchorElement> & { href: string; children?: ComponentChildren };

/** An <a> that navigates in-app on a plain left click. */
export function Link({ href, onClick, ...rest }: LinkProps) {
  return (
    <a
      href={href}
      onClick={(e) => {
        if (onClick) (onClick as (e: MouseEvent) => void)(e);
        if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
        e.preventDefault();
        navigate(href, { link: e.currentTarget });
      }}
      {...rest}
    />
  );
}
