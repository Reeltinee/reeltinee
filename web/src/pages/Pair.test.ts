import { describe, expect, it } from 'vitest';
import { ApiError } from '../api/client';
import { pairError } from './Pair';

describe('pairError', () => {
  // Owner rule 5: an expired code says exactly that, with the steps.
  it('says an expired code expired, and how to get a new one', () => {
    const msg = pairError(new ApiError(410, 'pairing_expired', 'gone'));
    expect(msg).toMatch(/^That code has expired\./);
    expect(msg).toContain('go back and open sign-in again');
  });

  it('keeps a wrong code apart from an expired one', () => {
    expect(pairError(new ApiError(404, 'pairing_not_found', 'nope'))).toMatch(/^No TV is waiting with that code/);
  });
});
