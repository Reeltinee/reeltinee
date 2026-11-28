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
  it('sends the library chips that were on "/" to /library', () => {
    expect(oldLibraryHref('/', new URLSearchParams('show=movies&genre=Comedy'))).toBe('/library?show=movies&genre=Comedy');
    expect(oldLibraryHref('/', new URLSearchParams('genre=Drama'))).toBe('/library?genre=Drama');
  });
  it('leaves Home and other pages alone', () => {
    expect(oldLibraryHref('/', new URLSearchParams())).toBeNull();
    expect(oldLibraryHref('/library', new URLSearchParams('show=movies'))).toBeNull();
  });
});
