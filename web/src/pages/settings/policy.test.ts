import { describe, expect, it } from 'vitest';
import { describePolicy, formToPolicy, policyToForm } from './policy';

describe('policy form', () => {
  it('round-trips', () => {
    for (const p of [{}, { admin: true, sources: ['*'] }, { sources: ['a', 'b'], prefer: ['jellyfin', 'xtream'] }, { sources: [] }]) {
      expect(formToPolicy(policyToForm(p))).toEqual(p);
    }
  });
  it('cleans the preferred kinds', () => {
    expect(formToPolicy({ admin: false, mode: 'unset', ids: [], prefer: 'Jellyfin, xtream jellyfin' })).toEqual({ prefer: ['jellyfin', 'xtream'] });
  });
  it('describes', () => {
    expect(describePolicy({ admin: true, sources: ['*'] }, (x) => x)).toBe('admins · every source');
    expect(describePolicy({ sources: ['a'] }, () => 'Films')).toBe('Films');
    expect(describePolicy({}, (x) => x)).toBe('sources not set');
  });
});
