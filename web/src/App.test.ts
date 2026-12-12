import { describe, expect, it } from 'vitest';
import { oldLibraryHref, startPage } from './App';

describe('start page', () => {
  it('opens the preferred page in place of home', () => {
    expect(startPage('/', '', 'guide')).toBe('/channels');
    expect(startPage('/', '', 'movies')).toBe('/movies');
    expect(startPage('/', '', 'series')).toBe('/series');
  });
  it('leaves home, and any other address, alone', () => {
    expect(startPage('/', '', 'home')).toBeNull();
    expect(startPage('/', '', 'nonsense')).toBeNull();
    expect(startPage('/movies', '', 'guide')).toBeNull();
    expect(startPage('/', 'q=1', 'guide')).toBeNull();
  });
});

describe('old library addresses', () => {
  it('sends the library chips that were on "/" to Movies or Shows', () => {
    expect(oldLibraryHref('/', new URLSearchParams('show=movies&genre=Comedy'))).toBe('/movies?genre=Comedy');
    expect(oldLibraryHref('/', new URLSearchParams('show=series&genre=Drama'))).toBe('/series?genre=Drama');
    expect(oldLibraryHref('/', new URLSearchParams('genre=Drama'))).toBe('/movies?genre=Drama');
  });
  it('leaves Home and other pages alone', () => {
    expect(oldLibraryHref('/', new URLSearchParams())).toBeNull();
  });

  it('sends the old /library landing to Movies, or Shows, keeping its filters and favorites', () => {
    expect(oldLibraryHref('/library', new URLSearchParams())).toBe('/movies');
    expect(oldLibraryHref('/library', new URLSearchParams('show=movies'))).toBe('/movies');
    expect(oldLibraryHref('/library', new URLSearchParams('show=series'))).toBe('/series');
    expect(oldLibraryHref('/library', new URLSearchParams('show=series&favorites=1'))).toBe('/series?favorites=1');
    expect(oldLibraryHref('/library', new URLSearchParams('favorites=1'))).toBe('/movies?favorites=1');
    expect(oldLibraryHref('/library', new URLSearchParams('decade=1990&unwatched=true'))).toBe('/movies?decade=1990&unwatched=true');
    expect(oldLibraryHref('/movies', new URLSearchParams('genre=Comedy'))).toBeNull();
  });
});
