import { describe, expect, it, vi } from 'vitest';
import { ApiError, Client, errorMessage, REFRESH_RETRY_MS, url } from './client';

function json(status: number, body: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

type Call = { url: string; init: RequestInit };

function fakeFetch(...responses: Response[]) {
  const calls: Call[] = [];
  const fn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(input), init: init ?? {} });
    const r = responses.shift();
    if (!r) throw new Error('unexpected request ' + String(input));
    return r;
  });
  return { fn: fn as unknown as typeof fetch, calls };
}

const header = (c: Call, name: string) => (c.init.headers as Record<string, string>)[name];

describe('url', () => {
  it('adds the prefix and leaves out empty query values', () => {
    expect(url('/movies', { sort: 'title', category: '', cursor: undefined, limit: 60 })).toBe('/api/v1/movies?sort=title&limit=60');
    expect(url('/me')).toBe('/api/v1/me');
  });
});

describe('Client', () => {
  it('sends the CSRF header on everything but GET', async () => {
    const f = fakeFetch(json(200, { ok: 1 }), json(200, { ok: 2 }), new Response(null, { status: 204 }));
    const c = new Client({ fetch: f.fn });
    await c.get('/me');
    await c.post('/auth/pair/lookup', { code: 'ABCD' });
    await c.delete('/admin/sources/x');
    expect(header(f.calls[0]!, 'X-Reeltinee-CSRF')).toBeUndefined();
    expect(header(f.calls[1]!, 'X-Reeltinee-CSRF')).toBe('1');
    expect(header(f.calls[1]!, 'Content-Type')).toBe('application/json');
    expect(f.calls[1]!.init.body).toBe('{"code":"ABCD"}');
    expect(header(f.calls[2]!, 'X-Reeltinee-CSRF')).toBe('1');
    expect(f.calls[0]!.init.credentials).toBe('same-origin');
  });

  it('throws the server error as ApiError', async () => {
    const f = fakeFetch(json(400, { error: { code: 'secrets_required', message: 'enter the password again' } }));
    const c = new Client({ fetch: f.fn });
    const err = await c.patch('/admin/sources/x', {}).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).code).toBe('secrets_required');
    expect((err as ApiError).status).toBe(400);
    expect((err as ApiError).message).toBe('enter the password again');
  });

  it('copes with an error that is not JSON', async () => {
    const f = fakeFetch(new Response('bad gateway', { status: 502, statusText: 'Bad Gateway' }));
    const err = (await new Client({ fetch: f.fn }).get('/movies').catch((e: unknown) => e)) as ApiError;
    expect(err.code).toBe('http_502');
    expect(err.message).toContain('502');
  });

  it('refreshes once on 401 and retries', async () => {
    const f = fakeFetch(
      json(401, { error: { code: 'invalid_token', message: 'expired' } }),
      json(200, { expires_in: 900, refresh_expires_in: 1, session_id: 's' }),
      json(200, { items: [] }),
    );
    const onUnauthorized = vi.fn();
    const c = new Client({ fetch: f.fn, onUnauthorized });
    expect(await c.get('/movies')).toEqual({ items: [] });
    expect(f.calls.map((x) => x.url)).toEqual(['/api/v1/movies', '/api/v1/auth/refresh', '/api/v1/movies']);
    expect(header(f.calls[1]!, 'X-Reeltinee-CSRF')).toBe('1');
    expect(onUnauthorized).not.toHaveBeenCalled();
    c.stopRefreshing();
  });

  it('gives up when the refresh fails', async () => {
    const f = fakeFetch(
      json(401, { error: { code: 'invalid_token', message: 'expired' } }),
      json(401, { error: { code: 'invalid_token', message: 'gone' } }),
    );
    const onUnauthorized = vi.fn();
    const c = new Client({ fetch: f.fn, onUnauthorized });
    const err = (await c.get('/movies').catch((e: unknown) => e)) as ApiError;
    expect(err.status).toBe(401);
    expect(onUnauthorized).toHaveBeenCalledOnce();
  });

  it('tries a timed refresh again when it fails on the way, not when the session is over', async () => {
    vi.useFakeTimers();
    try {
      const f = fakeFetch(
        json(503, { error: { code: 'unavailable', message: 'busy' } }),
        json(200, { expires_in: 900, refresh_expires_in: 1, session_id: 's' }),
        json(401, { error: { code: 'invalid_token', message: 'gone' } }),
      );
      const c = new Client({ fetch: f.fn });
      c.scheduleRefresh(100);
      await vi.advanceTimersByTimeAsync(80_000);
      expect(f.calls).toHaveLength(1);
      await vi.advanceTimersByTimeAsync(REFRESH_RETRY_MS);
      expect(f.calls).toHaveLength(2);
      // The next timed refresh finds the session over: no more tries.
      await vi.advanceTimersByTimeAsync(720_000);
      expect(f.calls).toHaveLength(3);
      await vi.advanceTimersByTimeAsync(10 * REFRESH_RETRY_MS);
      expect(f.calls).toHaveLength(3);
      c.stopRefreshing();
    } finally {
      vi.useRealTimers();
    }
  });

  it('does not refresh a session that ended', async () => {
    const f = fakeFetch(json(401, { error: { code: 'token_reused', message: 'used elsewhere' } }));
    const onUnauthorized = vi.fn();
    const c = new Client({ fetch: f.fn, onUnauthorized });
    await c.get('/movies').catch(() => {});
    expect(f.calls).toHaveLength(1);
    expect(onUnauthorized).toHaveBeenCalledOnce();
  });

  it('shares one refresh between concurrent requests', async () => {
    const f = fakeFetch(
      json(401, { error: { code: 'invalid_token', message: '' } }),
      json(401, { error: { code: 'invalid_token', message: '' } }),
      json(200, { expires_in: 900 }),
      json(200, { a: 1 }),
      json(200, { a: 2 }),
    );
    const c = new Client({ fetch: f.fn });
    await Promise.all([c.get('/a'), c.get('/b')]);
    expect(f.calls.filter((x) => x.url.endsWith('/auth/refresh'))).toHaveLength(1);
    c.stopRefreshing();
  });

  it('signs in with cookies and never retries a failed sign-in', async () => {
    const f = fakeFetch(json(401, { error: { code: 'invalid_credentials', message: 'wrong username or password' } }));
    const onUnauthorized = vi.fn();
    const c = new Client({ fetch: f.fn, onUnauthorized });
    const err = (await c.login('admin', 'x').catch((e: unknown) => e)) as ApiError;
    expect(err.code).toBe('invalid_credentials');
    expect(JSON.parse(f.calls[0]!.init.body as string)).toMatchObject({ username: 'admin', password: 'x', cookie: true });
    expect(header(f.calls[0]!, 'X-Reeltinee-CSRF')).toBe('1');
    expect(onUnauthorized).not.toHaveBeenCalled();
  });
});

describe('errorMessage', () => {
  it("keeps the server's own message when it says something", () => {
    expect(errorMessage(new ApiError(409, 'conflict', 'That username is taken.'))).toBe('That username is taken.');
  });
  it("puts the server's bare internal error and a proxy's page in words", () => {
    expect(errorMessage(new ApiError(500, 'internal', 'internal error'))).toBe('Something went wrong on the server. Try again in a moment.');
    expect(errorMessage(new ApiError(502, 'http_502', 'The server answered 502 Bad Gateway.'))).toBe(
      "Reeltinee's server isn't answering right now. Try again in a moment.",
    );
  });
  it('says what a bare not found means', () => {
    expect(errorMessage(new ApiError(404, 'not_found', 'not found'))).toBe("This isn't here. It may have been removed from its library.");
  });
  it('names an unreachable server for a failed fetch', () => {
    expect(errorMessage(new TypeError('Failed to fetch'))).toMatch(/can't be reached/);
  });
});
