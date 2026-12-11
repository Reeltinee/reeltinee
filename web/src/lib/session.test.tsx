import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '../api/client';
import { logoutFromServer, restoreSession } from './session';

afterEach(() => {
  vi.restoreAllMocks();
  localStorage.clear();
});

describe('signing out', () => {
  it('asks the server again at the next start when the logout never reached it', async () => {
    const logout = vi.spyOn(api, 'logout').mockRejectedValueOnce(new TypeError('Failed to fetch'));
    const refresh = vi.spyOn(api, 'refresh').mockResolvedValue(true);
    await logoutFromServer();
    logout.mockResolvedValueOnce(undefined);
    // The refresh cookie still works, but the session isn't reopened: it is ended first.
    expect(await restoreSession()).toBeNull();
    expect(logout).toHaveBeenCalledTimes(2);
    expect(refresh).not.toHaveBeenCalled();
    vi.spyOn(api, 'get').mockResolvedValue({ id: 'u1' });
    expect(await restoreSession()).toEqual({ id: 'u1' });
  });

  it('takes a 4xx answer as already signed out', async () => {
    vi.spyOn(api, 'logout').mockRejectedValueOnce(new ApiError(401, 'unauthorized', 'signed out'));
    const refresh = vi.spyOn(api, 'refresh').mockResolvedValue(false);
    await logoutFromServer();
    expect(await restoreSession()).toBeNull();
    expect(refresh).toHaveBeenCalled();
  });
});
