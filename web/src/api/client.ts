// A small typed fetch wrapper for /api/v1, in cookie mode.
//
// - The server sets HttpOnly access and refresh cookies; this code never
//   sees a token.
// - Every request that changes something sends X-Reeltinee-CSRF: 1, which the
//   server requires of cookie-authenticated unsafe requests.
// - A 401 tries one refresh (POST /auth/refresh) and retries the request
//   once; if that fails too, onUnauthorized runs (the app sends the person
//   to the sign-in page). A refresh that fails on the way (offline, a 5xx)
//   doesn't: the request fails as unavailable and the refresh is tried
//   again, as only a 401 means the session is over.
// - Errors come back as {"error": {"code", "message"}} and are thrown as
//   ApiError.

import type { Me, TokenResponse } from './types';

export const API = '/api/v1';
export const CSRF_HEADER = 'X-Reeltinee-CSRF';

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  /** The answer's Retry-After in seconds, when it gave one as a number. */
  readonly retryAfter?: number;
  constructor(status: number, code: string, message: string, retryAfter?: number) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    if (retryAfter !== undefined) this.retryAfter = retryAfter;
  }
}

/** The message to show a person for any error. */
export function errorMessage(err: unknown): string {
  if (err instanceof ApiError) return memberMessage(err);
  // fetch rejects with a TypeError when the network or the server is gone.
  if (err instanceof TypeError) return UNREACHABLE;
  if (err instanceof Error) return err.message;
  return String(err);
}

const UNREACHABLE = "Reeltinee's server can't be reached. Check the connection and try again.";

/**
 * An API error in words for the person in front of it. The server's own
 * message is kept when it says something; its bare "internal error" and
 * "not found", and a proxy's page in place of an answer (502, 503, 504),
 * become a sentence that says what happened.
 */
function memberMessage(e: ApiError): string {
  const generic = e.code.startsWith('http_') || e.message === 'internal error' || e.message === 'not found';
  if (!generic) return e.message;
  if (e.status === 502 || e.status === 503 || e.status === 504) return "Reeltinee's server isn't answering right now. Try again in a moment.";
  if (e.status >= 500) return 'Something went wrong on the server. Try again in a moment.';
  if (e.status === 404) return "This isn't here. It may have been removed from its library.";
  return e.message;
}

type Method = 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';

export interface RequestOptions {
  /** JSON body; sent with Content-Type: application/json. */
  body?: unknown;
  query?: Record<string, string | number | undefined | null>;
  signal?: AbortSignal;
  /** Let the request outlive the page (fetch keepalive), for a last report on close. */
  keepalive?: boolean;
  /** Don't try a refresh, or call onUnauthorized, on 401 (sign-in, refresh, logout). */
  noAuthRetry?: boolean;
}

export interface ClientOptions {
  fetch?: typeof fetch;
  /** Runs when the session is gone for good (refresh failed). */
  onUnauthorized?: () => void;
  /** Awaited before every refresh: none may cross a profile switch in another tab. */
  beforeRefresh?: () => Promise<void>;
}

/** Codes of a 401 that a refresh may cure. */
const REFRESHABLE = new Set(['invalid_token', 'unauthenticated']);
/** How soon a timed refresh that couldn't reach the server (or found it failing) is tried again. */
export const REFRESH_RETRY_MS = 30_000;

export class Client {
  private readonly fetchFn: typeof fetch;
  onUnauthorized: () => void;
  beforeRefresh: () => Promise<void>;
  /** Runs when a refresh finds that another tab switched profiles meanwhile. */
  onSwitched: () => void = () => {};
  /** A refresh is on its way to the server. */
  refreshingNow = false;
  /** hold() is on: refreshes wait. */
  private held: Promise<void> | null = null;
  private release: () => void = () => {};
  private refreshing: Promise<boolean> | null = null;
  private refreshTimer: ReturnType<typeof setTimeout> | null = null;
  /** The last refresh failed on the way (offline, a 5xx), not because the session is over. */
  private refreshFailedOnTheWay = false;
  /** The last refresh failed on the way (offline, a 5xx), not because the session is over. */
  get refreshUnavailable(): boolean {
    return this.refreshFailedOnTheWay;
  }
  /** Aborts every request sent since the last cancelPending (a profile switch). */
  private pending = new AbortController();

  constructor(opts: ClientOptions = {}) {
    this.fetchFn = opts.fetch ?? ((input, init) => fetch(input, init));
    this.onUnauthorized = opts.onUnauthorized ?? (() => {});
    this.beforeRefresh = opts.beforeRefresh ?? (async () => {});
  }

  get<T>(path: string, opts: RequestOptions = {}): Promise<T> {
    return this.request<T>('GET', path, opts);
  }
  post<T>(path: string, body?: unknown, opts: RequestOptions = {}): Promise<T> {
    return this.request<T>('POST', path, { ...opts, body });
  }
  put<T>(path: string, body?: unknown, opts: RequestOptions = {}): Promise<T> {
    return this.request<T>('PUT', path, { ...opts, body });
  }
  patch<T>(path: string, body?: unknown, opts: RequestOptions = {}): Promise<T> {
    return this.request<T>('PATCH', path, { ...opts, body });
  }
  delete<T = void>(path: string, opts: RequestOptions = {}): Promise<T> {
    return this.request<T>('DELETE', path, opts);
  }

  /**
   * GETs a URL the server handed out (a signed media URL, already absolute
   * on this origin) as text, such as a WebVTT subtitle file.
   */
  async text(href: string, signal?: AbortSignal): Promise<string> {
    const res = await this.fetchFn(href, { method: 'GET', credentials: 'same-origin', signal });
    if (!res.ok) throw new ApiError(res.status, 'http_' + res.status, `The server answered ${res.status}.`);
    return res.text();
  }

  /**
   * GETs an image path the server handed out (a team logo) as a Blob, or
   * null when it answered with anything but the image itself: an error, or
   * a placeholder (X-Reeltinee-Placeholder) standing in for one it can't have.
   */
  async image(href: string, signal?: AbortSignal): Promise<Blob | null> {
    const res = await this.fetchFn(href, { method: 'GET', credentials: 'same-origin', signal });
    if (!res.ok || res.headers.get('X-Reeltinee-Placeholder')) return null;
    return res.blob();
  }

  /**
   * GETs a file the server writes as it goes (a WebVTT subtitle read from
   * a film), handing onText the body so far each time more arrives.
   */
  async readText(href: string, onText: (soFar: string) => void, signal?: AbortSignal): Promise<void> {
    const res = await this.fetchFn(href, { method: 'GET', credentials: 'same-origin', signal });
    if (!res.ok) throw new ApiError(res.status, 'http_' + res.status, `The server answered ${res.status}.`);
    const reader = res.body?.getReader();
    if (!reader) {
      onText(await res.text());
      return;
    }
    const dec = new TextDecoder();
    let text = '';
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      text += dec.decode(value, { stream: true });
      onText(text);
    }
    text += dec.decode();
    onText(text);
  }

  async request<T>(method: Method, path: string, opts: RequestOptions = {}): Promise<T> {
    let res = await this.send(method, path, opts);
    if (res.status === 401 && !opts.noAuthRetry) {
      const code = await peekCode(res);
      if (REFRESHABLE.has(code)) {
        if (await this.refresh()) {
          res = await this.send(method, path, opts);
        } else if (this.switchedAway) {
          // The session goes on, on another profile: not signed out.
          this.onSwitched();
          return parse<T>(res);
        } else if (this.refreshFailedOnTheWay) {
          // The server is restarting or out of reach: still signed in.
          if (!this.refreshTimer) this.refreshAfter(REFRESH_RETRY_MS);
          throw new ApiError(503, 'http_503', 'The server is not answering.');
        }
      }
      if (res.status === 401) {
        this.onUnauthorized();
      }
    }
    return parse<T>(res);
  }

  /**
   * Aborts every request still on its way, as switching profiles does: an
   * answer for the profile being left must not land in the next one's pages.
   * A refresh goes on: the server may have rotated the cookie already.
   */
  cancelPending(): void {
    this.pending.abort();
    this.pending = new AbortController();
  }

  private send(method: Method, path: string, opts: RequestOptions): Promise<Response> {
    const headers: Record<string, string> = { Accept: 'application/json' };
    if (method !== 'GET') headers[CSRF_HEADER] = '1';
    let body: string | undefined;
    if (opts.body !== undefined) {
      headers['Content-Type'] = 'application/json';
      body = JSON.stringify(opts.body);
    }
    return this.fetchFn(url(path, opts.query), {
      method,
      headers,
      body,
      credentials: 'same-origin',
      // A keepalive report outlives the page, and a switch too.
      signal: opts.keepalive || path === '/auth/refresh' ? opts.signal : opts.signal ? AbortSignal.any([opts.signal, this.pending.signal]) : this.pending.signal,
      ...(opts.keepalive ? { keepalive: true } : {}),
    });
  }

  /**
   * Swaps the refresh cookie for new tokens. Concurrent callers share one
   * request. Resolves false when there is no session to refresh. `now` goes
   * ahead during hold(), for the switch that asked for it.
   */
  refresh(now = false): Promise<boolean> {
    // One that waits for hold() to end mustn't keep back the one that ends it.
    if (now && !this.refreshingNow) return this.sendRefresh();
    if (!this.refreshing) {
      this.refreshing = this.refreshWhenFree().finally(() => {
        this.refreshing = null;
      });
    }
    return this.refreshing;
  }

  private async refreshWhenFree(): Promise<boolean> {
    do {
      await this.held;
      await this.beforeRefresh();
    } while (this.held);
    return this.sendRefresh();
  }

  private async sendRefresh(): Promise<boolean> {
    this.refreshingNow = true;
    this.switchedAway = false;
    try {
      const res = await this.send('POST', '/auth/refresh', {});
      this.refreshFailedOnTheWay = res.status >= 500;
      if (!res.ok) {
        this.switchedAway = res.status === 401 && (await peekCode(res)) === 'session_switched';
        return false;
      }
      const t = (await res.json()) as TokenResponse;
      this.scheduleRefresh(t.expires_in);
      return true;
    } catch {
      this.refreshFailedOnTheWay = true;
      return false;
    } finally {
      this.refreshingNow = false;
      for (const done of this.drained.splice(0)) done();
    }
  }

  /** The last refresh found the browser on another profile. */
  switchedAway = false;
  private drained: (() => void)[] = [];

  /** Resolves when no refresh is on its way. */
  refreshDone(): Promise<void> {
    return this.refreshingNow ? new Promise((resolve) => this.drained.push(resolve)) : Promise.resolve();
  }

  /** Keeps refreshes from starting until free(). */
  hold(): void {
    if (!this.held) this.held = new Promise((resolve) => (this.release = resolve));
  }
  free(): void {
    this.held = null;
    this.release();
  }

  /**
   * Refreshes a little before the access cookie expires, so images (which
   * can't retry) and requests keep working while the app is open.
   */
  scheduleRefresh(expiresIn: number): void {
    if (this.refreshTimer) clearTimeout(this.refreshTimer);
    this.refreshTimer = null;
    if (!(expiresIn > 0)) return;
    this.refreshAfter(Math.max(10, expiresIn * 0.8) * 1000);
  }

  /** A timed refresh in ms; one that fails on the way is tried again every REFRESH_RETRY_MS. */
  private refreshAfter(ms: number): void {
    const timer = setTimeout(() => {
      void this.refresh().then((ok) => {
        if (!ok && this.switchedAway) this.onSwitched();
        if (!ok && this.refreshFailedOnTheWay && this.refreshTimer === timer) this.refreshAfter(REFRESH_RETRY_MS);
      });
    }, ms);
    this.refreshTimer = timer;
  }

  stopRefreshing(): void {
    if (this.refreshTimer) clearTimeout(this.refreshTimer);
    this.refreshTimer = null;
  }

  // Sign-in

  async login(username: string, password: string): Promise<Me | undefined> {
    const t = await this.post<TokenResponse>(
      '/auth/login',
      { username, password, cookie: true, device_name: deviceName(), device_kind: 'web' },
      { noAuthRetry: true },
    );
    this.scheduleRefresh(t.expires_in);
    return t.user;
  }

  /** POST /auth/logout; leaving a kids profile sends a grown-up's PIN (server/docs/profiles.md). */
  async logout(grownUpPin?: string): Promise<void> {
    try {
      await this.post('/auth/logout', grownUpPin ? { grown_up_pin: grownUpPin } : undefined, { noAuthRetry: true });
    } catch (e) {
      // A kids profile without the right PIN stays signed in, and refreshed.
      if (e instanceof ApiError && (e.status === 403 || e.status === 429)) throw e;
      this.stopRefreshing();
      throw e;
    }
    this.stopRefreshing();
  }
}

/** Builds /api/v1 + path + query, leaving out empty query values. */
export function url(path: string, query?: RequestOptions['query']): string {
  let u = API + path;
  if (query) {
    const q = new URLSearchParams();
    for (const [k, v] of Object.entries(query)) {
      if (v !== undefined && v !== null && v !== '') q.set(k, String(v));
    }
    const s = q.toString();
    if (s) u += (u.includes('?') ? '&' : '?') + s;
  }
  return u;
}

async function peekCode(res: Response): Promise<string> {
  try {
    const b = (await res.clone().json()) as { error?: { code?: string } };
    return b.error?.code ?? '';
  } catch {
    return '';
  }
}

async function parse<T>(res: Response): Promise<T> {
  if (res.status === 204 || res.status === 202) return undefined as T;
  const text = await res.text();
  let body: unknown;
  try {
    body = text ? JSON.parse(text) : undefined;
  } catch {
    body = undefined;
  }
  if (!res.ok) {
    const e = (body as { error?: { code?: string; message?: string } } | undefined)?.error;
    const after = res.headers?.get('Retry-After')?.trim() ?? '';
    throw new ApiError(
      res.status,
      e?.code ?? 'http_' + res.status,
      e?.message ?? `The server answered ${res.status}${res.statusText ? ' ' + res.statusText : ''}.`,
      /^\d+$/.test(after) ? Number(after) : undefined,
    );
  }
  return body as T;
}

export function deviceName(): string {
  const ua = navigator.userAgent;
  const browser = /Firefox\//.test(ua)
    ? 'Firefox'
    : /Edg\//.test(ua)
      ? 'Edge'
      : /Chrome\//.test(ua)
        ? 'Chrome'
        : /Safari\//.test(ua)
          ? 'Safari'
          : 'Browser';
  return `${browser} (web)`;
}

/** The app's one client. */
export const api = new Client();
