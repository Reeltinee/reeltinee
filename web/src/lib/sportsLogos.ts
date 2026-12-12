// Team logos for Sports (GET /api/v1/sports/logos/{dir}/{name}.png?size=).
// The server answers a logo it can't have with a 404 and a transparent
// placeholder (X-Reeltinee-Placeholder: 1). A browser would draw that
// placeholder rather than fire an <img>'s error, which would leave an empty
// circle, so logos are fetched here and handed to the badge as object URLs;
// a team with none keeps its initials on its color.

import { useEffect, useState } from 'preact/hooks';
import type { Client } from '../api/client';

/** The sizes the server scales logos to. */
export const LOGO_SIZES = [64, 128, 256] as const;

/** The logo's address at the smallest size the server has that covers px CSS pixels on this screen. */
export function logoHref(logo: string, px: number, dpr = typeof window === 'undefined' ? 1 : window.devicePixelRatio || 1): string {
  const want = px * Math.max(1, dpr);
  const size = LOGO_SIZES.find((s) => s >= want) ?? LOGO_SIZES[LOGO_SIZES.length - 1];
  return logo + (logo.includes('?') ? '&' : '?') + 'size=' + size;
}

// What each address came to: an object URL, or null for a placeholder. A
// request that failed on the way isn't kept, so the next badge asks again.
const loaded = new Map<string, string | null>();
const pending = new Map<string, Promise<string | null>>();

/** The object URL of a logo already fetched; null for none; undefined when not yet asked. */
export function cachedLogo(href: string): string | null | undefined {
  return loaded.get(href);
}

/** Fetches a logo once per address, however many badges show it. */
export function loadLogo(href: string, client: Client): Promise<string | null> {
  if (loaded.has(href)) return Promise.resolve(loaded.get(href)!);
  let p = pending.get(href);
  if (!p) {
    p = client
      .image(href)
      .then((blob) => {
        const u = blob && typeof URL.createObjectURL === 'function' ? URL.createObjectURL(blob) : null;
        loaded.set(href, u);
        return u;
      })
      .catch(() => null)
      .finally(() => pending.delete(href));
    pending.set(href, p);
  }
  return p;
}

/** Forgets every logo (tests). */
export function forgetLogos(): void {
  loaded.clear();
  pending.clear();
}

/**
 * The object URL of a team's logo at px CSS pixels, once it has come; null
 * while it loads, and for a team with none.
 */
export function useLogo(logo: string | undefined, px: number, client: Client | null): string | null {
  const href = logo && client ? logoHref(logo, px) : '';
  const [got, setGot] = useState<{ href: string; url: string | null } | null>(null);
  useEffect(() => {
    if (!href || !client || loaded.has(href)) return;
    let live = true;
    void loadLogo(href, client).then((url) => {
      if (live) setGot({ href, url });
    });
    return () => {
      live = false;
    };
  }, [href, client]);
  if (!href) return null;
  const known = cachedLogo(href);
  if (known !== undefined) return known;
  return got?.href === href ? got.url : null;
}
