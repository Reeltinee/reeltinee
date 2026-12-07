import { describe, expect, it } from 'vitest';
import { describePolicy, formToPolicy, policyToForm } from './policy';

describe('policy form', () => {
  it('round-trips', () => {
    for (const p of [{}, { admin: true, sources: ['*'] }, { sources: ['a', 'b'], prefer: ['jellyfin', 'xtream'] }, { sources: [] }, { kids: { max_age: 10, allow_unrated: false, live_categories: ['Kids'] } }, { kids: { max_age: 0, allow_unrated: true, live_categories: [] } }]) {
      expect(formToPolicy(policyToForm(p))).toEqual(p);
    }
  });
  it('cleans the preferred kinds', () => {
    expect(formToPolicy({ admin: false, mode: 'unset', ids: [], prefer: 'Jellyfin, xtream jellyfin', kids: false, maxAge: 0, allowUnrated: false, liveCategories: [] })).toEqual({ prefer: ['jellyfin', 'xtream'] });
  });
  it('omits kids while the switch is off', () => {
    const f = { ...policyToForm({ kids: { max_age: 7, allow_unrated: true, live_categories: ['Kids'] } }), kids: false };
    expect(formToPolicy(f)).toEqual({});
  });
  it('describes', () => {
    expect(describePolicy({ admin: true, sources: ['*'] }, (x) => x)).toBe('admins · every source');
    expect(describePolicy({ sources: ['a'] }, () => 'Films')).toBe('Films');
    expect(describePolicy({}, (x) => x)).toBe('sources not set');
    expect(describePolicy({ sources: ['*'], kids: { max_age: 10, allow_unrated: false, live_categories: [] } }, (x) => x)).toBe('every source · kids 10+');
  });
});
