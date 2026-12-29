// Color Tiles is the default. A palette chosen on this device is kept
// in localStorage like its quality limit, and applied as <html data-theme>,
// which picks a block of brand/tokens.css. It is applied before the first
// paint (main.tsx), so a page never flashes the other theme.

import { useEffect, useState } from 'preact/hooks';
import tokens from './reeltinee.json';

/** The name people see. */
export const APP_NAME = 'Reeltinee';
export const TAGLINE = "Every day's a matinee.";
/** The help pages on the project's website: short answers with each device's steps. */
export const HELP_URL = 'https://reeltinee.app/help/';

/** A page's document title: "<page> - Reeltinee", or the name alone. */
export function pageTitle(page?: string): string {
  return page ? `${page} - ${APP_NAME}` : APP_NAME;
}

export type Theme = keyof typeof tokens.themes;

export const THEMES: { id: Theme; label: string; wordmark: string; wordmarkSmall: string; scenery: string }[] = [
  { id: 'colorTiles', label: 'Color Tiles', wordmark: '/brand/wordmark-dark.svg', wordmarkSmall: '/brand/wordmark-dark-small.svg', scenery: '/brand/drive-in-mid-century.svg' },
  { id: 'midCenturyModern', label: 'Mid-Century Modern', wordmark: '/brand/wordmark-dark.svg', wordmarkSmall: '/brand/wordmark-dark-small.svg', scenery: '/brand/drive-in-mid-century.svg' },
  { id: 'sunsetMatinee', label: 'Sunset Matinee', wordmark: '/brand/wordmark-sunset.svg', wordmarkSmall: '/brand/wordmark-sunset-small.svg', scenery: '/brand/drive-in-sunset.svg' },
];

export const DEFAULT_THEME: Theme = 'colorTiles';
export const THEME_KEY = 'reeltinee.theme';

const isTheme = (v: unknown): v is Theme => typeof v === 'string' && Object.hasOwn(tokens.themes, v);

/** A theme's color tokens. */
export function themeTokens(t: Theme) {
  return tokens.themes[t];
}

/** This device's theme. */
export function storedTheme(): Theme {
  try {
    const v = localStorage.getItem(THEME_KEY);
    return isTheme(v) ? v : DEFAULT_THEME;
  } catch {
    return DEFAULT_THEME;
  }
}

/** Puts a theme on the page: <html data-theme> and the browser's theme color. */
export function applyTheme(t: Theme, doc: Document = document) {
  doc.documentElement.dataset.theme = t;
  doc.querySelector('meta[name="theme-color"]')?.setAttribute('content', tokens.themes[t].background);
}

const listeners = new Set<(t: Theme) => void>();

/** Chooses this device's theme, applies it and tells whoever listens. */
export function setTheme(t: Theme) {
  try {
    if (t === DEFAULT_THEME) localStorage.removeItem(THEME_KEY);
    else localStorage.setItem(THEME_KEY, t);
  } catch {
    // Private browsing: it lasts this page.
  }
  applyTheme(t);
  for (const l of listeners) l(t);
}

export function onTheme(l: (t: Theme) => void): () => void {
  listeners.add(l);
  return () => listeners.delete(l);
}

/** A theme's entry in THEMES. */
export function themeOf(t: Theme) {
  return THEMES.find((x) => x.id === t) ?? THEMES[0]!;
}

/** The theme in force, following changes. */
export function useTheme(): Theme {
  const [t, setT] = useState(storedTheme);
  useEffect(() => onTheme(setT), []);
  return t;
}
