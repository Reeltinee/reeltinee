import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '../api/client';
import { logoutFromServer, RESTORE_RETRY_MS, restoreSession, ServerUnavailable } from './session';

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

describe('restoring a session', () => {
  const wait = RESTORE_RETRY_MS.reduce((a, b) => a + b, 0);

  it('tries a refresh that fails on the way again, and restores once the server answers', async () => {
    vi.useFakeTimers();
    try {
      let tries = 0;
      vi.spyOn(api, 'refresh').mockImplementation(async () => ++tries === 3);
      vi.spyOn(api, 'refreshUnavailable', 'get').mockImplementation(() => tries < 3);
      vi.spyOn(api, 'get').mockResolvedValue({ id: 'u1' });
      const got = restoreSession();
      await vi.advanceTimersByTimeAsync(wait);
      expect(await got).toEqual({ id: 'u1' });
      expect(tries).toBe(3);
    } finally {
      vi.useRealTimers();
    }
  });

  it('says the server is unavailable, not signed out, when it never answers', async () => {
    vi.useFakeTimers();
    try {
      const refresh = vi.spyOn(api, 'refresh').mockResolvedValue(false);
      vi.spyOn(api, 'refreshUnavailable', 'get').mockReturnValue(true);
      vi.spyOn(api, 'get').mockRejectedValue(new ApiError(503, 'http_503', 'busy'));
      const got = restoreSession().catch((e: unknown) => e);
      await vi.advanceTimersByTimeAsync(wait);
      expect(await got).toBeInstanceOf(ServerUnavailable);
      expect(refresh).toHaveBeenCalledTimes(RESTORE_RETRY_MS.length + 1);
    } finally {
      vi.useRealTimers();
    }
  });

  it('is signed out only when the server says so', async () => {
    const refresh = vi.spyOn(api, 'refresh').mockResolvedValue(false);
    vi.spyOn(api, 'refreshUnavailable', 'get').mockReturnValue(false);
    vi.spyOn(api, 'get').mockRejectedValue(new ApiError(401, 'invalid_token', 'expired'));
    expect(await restoreSession()).toBeNull();
    expect(refresh).toHaveBeenCalledOnce();
  });

  it('says the server is unavailable when /me fails with a 5xx after a refresh', async () => {
    vi.spyOn(api, 'refresh').mockResolvedValue(true);
    vi.spyOn(api, 'get').mockRejectedValue(new ApiError(502, 'http_502', 'bad gateway'));
    await expect(restoreSession()).rejects.toBeInstanceOf(ServerUnavailable);
  });
});
