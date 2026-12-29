/// <reference types="node" />
import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
// @ts-expect-error: a plain .mjs script, untyped
import { tokensCSS } from '../../scripts/brand-tokens.mjs';
import tokens from './reeltinee.json';
import { applyTheme, DEFAULT_THEME, setTheme, storedTheme, THEME_KEY, THEMES } from './theme';

describe('brand tokens', () => {
  it('tokens.css is generated from reeltinee.json (run node scripts/brand-tokens.mjs)', () => {
    const css = readFileSync('src/brand/tokens.css', 'utf8') // vitest runs in web/;
    expect(css).toBe(tokensCSS(tokens));
  });

  it('offers every theme in the tokens, Color Tiles first and by default', () => {
    expect(THEMES.map((t) => t.id).sort()).toEqual(Object.keys(tokens.themes).sort());
    expect(THEMES[0]!.id).toBe(DEFAULT_THEME);
    expect(tokens.themes[DEFAULT_THEME]).toHaveProperty('default', true);
  });
});

describe('theme', () => {
  it('defaults, keeps a choice on this device and applies it to the page', () => {
    document.head.innerHTML = '<meta name="theme-color" content="#000">';
    expect(storedTheme()).toBe('colorTiles');
    setTheme('sunsetMatinee');
    expect(localStorage.getItem(THEME_KEY)).toBe('sunsetMatinee');
    expect(storedTheme()).toBe('sunsetMatinee');
    expect(document.documentElement.dataset.theme).toBe('sunsetMatinee');
    expect(document.querySelector('meta[name="theme-color"]')!.getAttribute('content')).toBe('#201521');
    setTheme('midCenturyModern');
    expect(storedTheme()).toBe('midCenturyModern');
    setTheme('colorTiles');
    expect(localStorage.getItem(THEME_KEY)).toBeNull();
    localStorage.setItem(THEME_KEY, 'neon');
    expect(storedTheme()).toBe('colorTiles');
    applyTheme('midCenturyModern');
    expect(document.querySelector('meta[name="theme-color"]')!.getAttribute('content')).toBe('#102B2D');
  });
});
