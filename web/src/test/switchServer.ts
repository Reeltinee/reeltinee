// A household's server and the network to it, for the tests of a switch that
// loses its answers: one browser's cookies (every tab's), sessions by
// cookie, and the two steps of server/docs/profiles.md. `lose` drops a
// request on its way there, its answer's body, or all of the answer.

import type { Me, Profile } from '../api/types';
import { json, noContent } from './fakes';
import { fixtures } from './profiles';

export type Loss = 'request' | 'answer' | 'body';

export class SwitchServer {
  readonly profiles: Profile[] = fixtures.profiles().profiles;
  /** What each cookie's session is on. */
  readonly sessions = new Map<string, string>();
  cookie = '';
  private made = 0;
  private prepared: { token: string; parent: string; to: string; successor?: string; at?: number } | null = null;
  readonly calls: string[] = [];
  /** Called for each request; returns what the network does to it. */
  lose: (path: string, n: number) => Loss | null = () => null;
  private counts = new Map<string, number>();

  constructor(on: string) {
    this.cookie = this.session(on);
  }
  get on(): string | undefined {
    return this.sessions.get(this.cookie);
  }
  get live(): string[] {
    return [...this.sessions.values()];
  }
  private session(profile: string): string {
    const c = 'c' + ++this.made;
    this.sessions.set(c, profile);
    return c;
  }
  me(id: string): Me {
    const p = this.profiles.find((x) => x.id === id)!;
    return { ...(p.kind === 'kids' ? fixtures.meKids() : fixtures.meGrownUp()), profile: p, pin_set: p.pin_set };
  }

  fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const path = String(input).split('?')[0]!.replace('/api/v1', '');
    const what = (init?.method ?? 'GET') + ' ' + path;
    this.calls.push(what);
    const n = (this.counts.get(path) ?? 0) + 1;
    this.counts.set(path, n);
    const loss = this.lose(path, n);
    if (loss === 'request') throw new TypeError('network');
    const body = typeof init?.body === 'string' ? JSON.parse(init.body) : {};
    const { res, cookie } = this.answer(what, body);
    if (loss === 'answer') throw new TypeError('network');
    if (cookie !== undefined) this.cookie = cookie;
    if (loss === 'body') throw new TypeError('network');
    return res;
  };

  private answer(what: string, body: Record<string, string>): { res: Response; cookie?: string } {
    const no = (status: number, code: string) => ({ res: json(status, { error: { code, message: code } }) });
    const on = this.on;
    const sw = this.prepared && body.switch_token === this.prepared.token ? this.prepared : null;
    switch (what) {
      case 'GET /server':
        return { res: json(200, fixtures.server()) };
      case 'POST /profiles/switch/confirm':
        if (!sw) return no(404, 'switch_not_found');
        if (this.cookie !== sw.parent && this.cookie !== sw.successor) return no(403, 'switch_not_yours');
        if (!sw.successor) {
          if (!this.sessions.delete(sw.parent)) return no(404, 'switch_not_found');
          sw.successor = this.session(sw.to);
          sw.at = Date.now();
        } else if (Date.now() - sw.at! > 30_000) return no(409, 'switch_committed');
        return { res: json(200, { expires_in: 0, session_id: sw.successor, user: this.me(sw.to) }), cookie: sw.successor };
      case 'POST /profiles/switch/cancel': {
        const status = !sw ? 'unknown' : sw.successor ? 'committed' : 'canceled';
        if (status === 'canceled') this.prepared = null;
        return { res: json(200, { status }) };
      }
    }
    if (!on) return no(401, 'invalid_token');
    const from = this.profiles.find((p) => p.id === on)!;
    const anyPin = body.pin === '4821';
    switch (what) {
      case 'GET /me':
        return { res: json(200, this.me(on)) };
      case 'POST /auth/refresh':
        return { res: json(200, { expires_in: 0 }) };
      case 'GET /profiles':
        return { res: json(200, { ...fixtures.profiles(), active_profile_id: on }) };
      case 'POST /me/pin/verify':
        return from.pin_set && !anyPin ? no(403, 'wrong_pin') : { res: noContent() };
      case 'POST /profiles/grown-up-pin/verify':
        return anyPin ? { res: noContent() } : no(403, 'wrong_pin');
      case 'POST /auth/logout':
        this.sessions.delete(this.cookie);
        return { res: noContent(), cookie: '' };
      case 'POST /profiles/switch': {
        const to = this.profiles.find((p) => p.id === body.profile_id)!;
        if (to.pin_set && !anyPin) return no(403, body.pin ? 'wrong_pin' : 'pin_required');
        if (!to.pin_set && from.kind === 'kids' && !anyPin) return no(403, body.pin ? 'wrong_pin' : 'grown_up_pin_required');
        this.prepared = { token: 'ks_' + ++this.made, parent: this.cookie, to: to.id };
        return { res: json(200, { switch_token: this.prepared.token, expires_in: 120, profile: to }) };
      }
    }
    // The pages' own requests: nothing to show.
    return no(404, 'not_found');
  }
}
