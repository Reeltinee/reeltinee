import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { Client } from '../api/client';
import { cancelSwitch, prepareSwitch } from '../api/profiles';
import { ALEX, MIA, SAM } from '../test/profiles';
import { type Loss, SwitchServer } from '../test/switchServer';
import { gateFor, holdOtherTabs, onHeld, type PendingSwitch, pendingSwitch, rememberSwitch, settleSwitch, switchingElsewhere, switchSettledElsewhere } from './switching';

beforeEach(() => vi.useFakeTimers({ toFake: ['Date'] }));
afterEach(() => {
  vi.useRealTimers();
  localStorage.clear();
  sessionStorage.clear();
});

/** Sleeping passes the time at once. */
const sleep = async (ms: number) => {
  vi.setSystemTime(Date.now() + ms);
};

async function setup(from = SAM, to = MIA, pin?: string) {
  const server = new SwitchServer(from);
  const client = new Client({ fetch: server.fetch as typeof fetch });
  const s = await prepareSwitch(to, pin, client);
  const who = (id: string) => server.profiles.find((p) => p.id === id)!;
  const p: PendingSwitch = { token: s.switch_token, from: who(from), to: who(to), at: Date.now(), phase: 'confirming' };
  return { server, client, p };
}

describe('settleSwitch', () => {
  it.each<[Loss]>([['request'], ['answer'], ['body']])('confirms again when the %s is lost, and ends on the new profile', async (loss) => {
    const { server, client, p } = await setup();
    server.lose = (path, n) => (path.endsWith('/confirm') && n <= 2 ? loss : null);
    const ask = vi.fn();
    const o = await settleSwitch(p, 'confirm', { client, ask, sleep });
    expect(o).toMatchObject({ late: false, me: { profile: { id: MIA } } });
    expect(ask).not.toHaveBeenCalled();
    expect(server.on).toBe(MIA);
    expect(server.live).toEqual([MIA]);
  });

  it('takes an answer after a long sleep as late, though nobody was asked', async () => {
    const { server, client, p } = await setup();
    server.lose = (path) => {
      if (path.endsWith('/confirm')) vi.setSystemTime(Date.now() + 3_600_000);
      return null;
    };
    expect(await settleSwitch(p, 'confirm', { client, ask: vi.fn(), sleep })).toMatchObject({ late: true, me: { profile: { id: MIA } } });
  });

  it('takes the new profile from /me as late when the answer was lost before a long sleep', async () => {
    const { server, client, p } = await setup(MIA, ALEX, '4821');
    server.lose = (path, n) => (path.endsWith('/confirm') && n === 1 ? 'body' : null);
    const asleep = async (ms: number) => {
      vi.setSystemTime(Date.now() + ms + 60_000);
    };
    expect(await settleSwitch(p, 'confirm', { client, ask: vi.fn(async () => 'stay' as const), sleep: asleep })).toMatchObject({ late: true, me: { profile: { id: ALEX } } });
  });

  it('takes staying as late when the refusal came after a long sleep, or the attempt waited that long for other tabs', async () => {
    const { server, client, p } = await setup();
    await cancelSwitch(p.token, client);
    server.lose = (path) => {
      if (path.endsWith('/confirm')) vi.setSystemTime(Date.now() + 3_600_000);
      return null;
    };
    expect(await settleSwitch(p, 'confirm', { client, ask: vi.fn(), sleep })).toMatchObject({ late: true, me: { profile: { id: SAM } } });
    const waited = await setup();
    waited.p.at -= 31_000;
    expect(await settleSwitch(waited.p, 'confirm', { client: waited.client, ask: vi.fn(), sleep })).toMatchObject({ late: true, me: { profile: { id: MIA } } });
  });

  it('asks after about 20 seconds without an answer, and trying again counts as someone else', async () => {
    const { server, client, p } = await setup();
    let down = true;
    server.lose = () => (down ? 'request' : null);
    const began = Date.now();
    const ask = vi.fn(async () => {
      expect(Date.now() - began).toBeLessThanOrEqual(20_000);
      expect(Date.now() - began).toBeGreaterThan(14_000);
      down = false;
      return 'again' as const;
    });
    expect(await settleSwitch(p, 'confirm', { client, ask, sleep })).toMatchObject({ late: true, me: { profile: { id: MIA } } });
  });

  it('goes back to the old profile only once the switch can’t happen, so a confirm that arrives late does nothing', async () => {
    const { server, client, p } = await setup();
    let down = true;
    server.lose = () => (down ? 'request' : null);
    const o = await settleSwitch(p, 'confirm', {
      client,
      sleep,
      ask: async () => {
        down = false;
        return 'stay';
      },
    });
    expect(o).toMatchObject({ late: true, me: { profile: { id: SAM } } });
    // /me alone, still answering for Sam, was never enough: the cancel came first.
    expect(server.calls.slice(-2)).toEqual(['POST /profiles/switch/cancel', 'GET /me']);
    await expect(client.post('/profiles/switch/confirm', { switch_token: p.token }, { noAuthRetry: true })).rejects.toMatchObject({ code: 'switch_not_found' });
    expect(server.on).toBe(SAM);
  });

  it('asked to stay when the switch had happened, says so and brings its cookies', async () => {
    const { server, client, p } = await setup();
    let down = true;
    server.lose = (path) => (!down ? null : path.endsWith('/confirm') ? 'answer' : 'request');
    const o = await settleSwitch(p, 'confirm', { client, sleep, ask: async () => ((down = false), 'stay') });
    expect(o).toMatchObject({ late: true, me: { profile: { id: MIA } } });
    expect(server.on).toBe(MIA);
  });

  it('keeps asking while the cancel gets no answer either', async () => {
    const { server, client, p } = await setup();
    let asked = 0;
    server.lose = () => (asked < 3 ? 'request' : null);
    const o = await settleSwitch(p, 'confirm', { client, sleep, ask: async () => (asked++, 'stay') });
    expect(asked).toBe(3);
    expect(o).toMatchObject({ me: { profile: { id: SAM } } });
  });

  it('past the 30 seconds, uses the session whose cookies arrived, or finds the browser signed out', async () => {
    for (const loss of ['body', 'answer'] as const) {
      const { server, client, p } = await setup();
      let down = true;
      server.lose = (path, n) => (!down ? null : path.endsWith('/confirm') && n === 1 ? loss : 'request');
      const o = await settleSwitch(p, 'confirm', {
        client,
        sleep,
        ask: async () => {
          down = false;
          await sleep(60_000);
          return 'again';
        },
      });
      if (loss === 'body') expect(o).toMatchObject({ late: true, me: { profile: { id: MIA } } });
      else expect(o).toEqual({ me: null });
    }
  });

  it('a refusal that isn’t the server’s (a proxy’s 403) decides nothing', async () => {
    const { server, p } = await setup();
    let blocked = true;
    const proxied = async (...a: Parameters<typeof server.fetch>) => (blocked ? new Response('<html>', { status: 403 }) : server.fetch(...a));
    const client = new Client({ fetch: proxied as typeof fetch });
    let asked = 0;
    const o = await settleSwitch(p, 'confirm', { client, sleep, ask: async () => (++asked === 2 && (blocked = false), 'stay') });
    expect(asked).toBe(2);
    expect(o).toMatchObject({ me: { profile: { id: SAM } } });
  });

  it.each(['again', 'stay', 'nobody asked'] as const)('collects a switch that happened though a proxy refused in between (%s)', async (how) => {
    const { server, p } = await setup();
    let portal = false;
    let refused = 0;
    const flaky = async (...a: Parameters<typeof server.fetch>) => {
      if (portal) {
        // Gone by itself after the confirm's refusal, or only once someone is asked.
        if (++refused && how === 'nobody asked') portal = false;
        return new Response('<html>', { status: 403 });
      }
      return server.fetch(...a);
    };
    server.lose = (path, n) => (path.endsWith('/confirm') && n === 1 ? ((portal = true), 'answer') : null);
    const client = new Client({ fetch: flaky as typeof fetch });
    const ask = vi.fn(async () => ((portal = false), how === 'again' ? ('again' as const) : ('stay' as const)));
    expect(await settleSwitch(p, 'confirm', { client, sleep, ask })).toMatchObject({ late: how !== 'nobody asked', me: { profile: { id: MIA } } });
    expect(ask).toHaveBeenCalledTimes(how === 'nobody asked' ? 0 : 1);
  });

  it.each([403, 401])('a cancel refused with %d settles nothing', async (status) => {
    const { server, p } = await setup();
    let refused = 0;
    const once = async (...a: Parameters<typeof server.fetch>) =>
      String(a[0]).endsWith('/cancel') && !refused++ ? new Response('{"error":{"code":"csrf_required"}}', { status }) : server.fetch(...a);
    const client = new Client({ fetch: once as typeof fetch });
    expect(await settleSwitch(p, 'cancel', { client, sleep, ask: async () => 'stay' })).toMatchObject({ me: { profile: { id: SAM } } });
    // The first confirm, arriving only now, finds nothing.
    await expect(client.post('/profiles/switch/confirm', { switch_token: p.token }, { noAuthRetry: true })).rejects.toMatchObject({ code: 'switch_not_found' });
  });

  it('says why when the server refuses', async () => {
    const { client, p } = await setup();
    await cancelSwitch(p.token, client);
    expect(await settleSwitch(p, 'confirm', { client, ask: vi.fn(), sleep })).toMatchObject({ late: false, why: { code: 'switch_not_found' }, me: { profile: { id: SAM } } });
  });
});

describe('gateFor', () => {
  const who = (id: string) => new SwitchServer(SAM).profiles.find((p) => p.id === id)!;
  it('asks what the kids lock and the PINs would', () => {
    expect(gateFor(who(MIA), who(SAM))).toBe('profile');
    expect(gateFor(who(MIA), who(ALEX))).toBe('grown_up');
    expect(gateFor(who(ALEX), who(SAM))).toBe('profile');
    expect(gateFor(who(SAM), who(ALEX))).toBeNull();
    expect(gateFor(who(SAM), who(MIA))).toBeNull();
  });
});

describe('other tabs', () => {
  it('leave a switch to the tab that makes it, but not forever', async () => {
    const { p } = await setup();
    rememberSwitch(p);
    expect(switchingElsewhere()).toBe(false); // it's this tab's
    p.token = 'ks_other'; // now another's
    localStorage.setItem('reeltinee.switching', JSON.stringify(p));
    expect(switchingElsewhere()).toBe(true);
    const began = Date.now();
    await switchSettledElsewhere(sleep);
    expect(Date.now() - began).toBeGreaterThanOrEqual(30_000);
    expect(pendingSwitch()?.token).toBe(p.token);
  });

  it('are covered, and a refresh of theirs ends before the switch goes on', async () => {
    // Two tabs in one page: the channel's words carry who said them, so the module is loaded twice.
    vi.useRealTimers();
    vi.resetModules();
    const other = await import('./switching');
    let answer!: () => void;
    const slow = new Client({ fetch: (() => new Promise((r) => (answer = () => r(new Response('{"expires_in":0}'))))) as unknown as typeof fetch });
    const cover = vi.fn();
    const stop = other.onHeld(slow, cover);
    void slow.refresh();
    await vi.waitFor(() => expect(slow.refreshingNow).toBe(true));
    let held = false;
    const holding = holdOtherTabs(new Client()).then(() => (held = true));
    await vi.waitFor(() => expect(cover).toHaveBeenCalledWith(true));
    await new Promise((r) => setTimeout(r, 400));
    expect(held).toBe(false);
    answer();
    await holding;
    expect(held).toBe(true);
    stop();
    onHeld(slow, cover)();
  });
});

describe('Client.refresh', () => {
  it('waits for hold to end, except the switch’s own', async () => {
    const server = new SwitchServer(SAM);
    const c = new Client({ fetch: server.fetch as typeof fetch });
    c.hold();
    const waiting = c.refresh();
    await Promise.resolve();
    expect(server.calls).toEqual([]);
    expect(await c.refresh(true)).toBe(true);
    expect(server.calls).toHaveLength(1);
    c.free();
    expect(await waiting).toBe(true);
    expect(server.calls).toHaveLength(2);
  });

  it('finding that the browser has switched isn’t a sign-out', async () => {
    const c = new Client({ fetch: (async (u: string) => new Response(JSON.stringify({ error: { code: u.endsWith('/refresh') ? 'session_switched' : 'invalid_token' } }), { status: 401 })) as unknown as typeof fetch });
    c.onUnauthorized = vi.fn();
    c.onSwitched = vi.fn();
    await expect(c.get('/me')).rejects.toMatchObject({ status: 401 });
    expect(c.onSwitched).toHaveBeenCalledOnce();
    expect(c.onUnauthorized).not.toHaveBeenCalled();
  });
});
