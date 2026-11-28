import { beforeEach, describe, expect, it } from 'vitest';
import { adoptLegacyStorage } from './legacyStorage';

describe('adoptLegacyStorage', () => {
  beforeEach(() => {
    localStorage.clear();
    sessionStorage.clear();
  });

  it('moves klieg keys to their reeltinee names', () => {
    localStorage.setItem('klieg.theme', 'sunsetMatinee');
    localStorage.setItem('klieg:last-user', 'ana');
    localStorage.setItem('klieg.volume', '0.4');
    localStorage.setItem('reeltinee.volume', '0.9');
    localStorage.setItem('kliegish', 'kept');
    sessionStorage.setItem('klieg.tracks.x', '{}');
    adoptLegacyStorage();
    expect(localStorage.getItem('reeltinee.theme')).toBe('sunsetMatinee');
    expect(localStorage.getItem('reeltinee:last-user')).toBe('ana');
    expect(localStorage.getItem('reeltinee.volume')).toBe('0.9');
    expect(localStorage.getItem('klieg.theme')).toBeNull();
    expect(localStorage.getItem('klieg.volume')).toBeNull();
    expect(localStorage.getItem('kliegish')).toBe('kept');
    expect(sessionStorage.getItem('reeltinee.tracks.x')).toBe('{}');
  });
});
