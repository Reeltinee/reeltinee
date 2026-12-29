import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { channelOrder, lastPlayedChannel, setChannelOrder, setLastChannel } from './lib/guide';
import { App } from './App';
import { api } from './api/client';
import { notePicked } from './lib/profiles';
import { restoreSession } from './lib/session';
import { pendingSwitch } from './lib/switching';
import { ALEX, MIA, SAM } from './test/profiles';
import { SwitchServer } from './test/switchServer';

let server: SwitchServer;

beforeEach(() => vi.useFakeTimers({ shouldAdvanceTime: true, advanceTimeDelta: 40 }));
afterEach(() => {
  act(() => cleanup());
  api.stopRefreshing();
  api.free();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  localStorage.clear();
  sessionStorage.clear();
  window.history.replaceState(null, '', '/');
});

/** Opens the app with `on` watching, already picked in this tab. */
async function start(on: string) {
  server = new SwitchServer(on);
  vi.stubGlobal('fetch', server.fetch);
  notePicked(on, server.me(on).session?.id);
  await open(on);
}

async function open(on: string) {
  render(<App />);
  await watching(on);
}

const name = (id: string) => server.profiles.find((p) => p.id === id)!.name;
const watching = (id: string) => screen.findAllByRole('button', { name: name(id) + ', profile menu' }, { timeout: 4000 });
const isWatching = (id: string) => screen.queryAllByRole('button', { name: name(id) + ', profile menu' }).length > 0;
const click = async (n: string | RegExp) => fireEvent.click(await screen.findByRole('button', { name: n }, { timeout: 4000 }));

async function pick(id: string) {
  fireEvent.click((await screen.findAllByRole('button', { name: /profile menu/ }))[0]!);
  fireEvent.click((await screen.findAllByRole('menuitem', { name: 'Switch profile' }))[0]!);
  await click(new RegExp('^' + name(id)));
}

/** Types in the PIN dialog on top: the picker's stays open below the cover until it hears how the switch came out. */
async function pin(p: string) {
  fireEvent.input((await screen.findAllByLabelText('PIN')).at(-1)!, { target: { value: p } });
  const go = screen.getAllByRole<HTMLButtonElement>('button', { name: 'Continue' }).at(-1)!;
  await waitFor(() => expect(go.disabled).toBe(false));
  fireEvent.click(go);
}

/** A reload: the page goes, the browser's storage and cookies stay. */
function close() {
  act(() => cleanup());
  api.stopRefreshing();
  api.free();
}

const goOn = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));

it.each(['request', 'answer', 'body'] as const)('switches though the confirm’s %s is lost, and shows neither profile meanwhile', async (loss) => {
  await start(SAM);
  let gone = 0;
  server.lose = (path) => (path.endsWith('/confirm') && gone++ < 2 ? loss : null);
  await pick(MIA);
  await screen.findByText('Switching to Mia…');
  expect(isWatching(SAM)).toBe(false);
  await watching(MIA);
  expect(server.live).toEqual([MIA]);
  expect(pendingSwitch()).toBeNull();
});

it('a child who picks up a “Try again” from Mia to Alex, who has no PIN, needs a grown-up’s', async () => {
  await start(MIA);
  let down = false;
  server.lose = () => (down ? 'request' : null);
  await pick(ALEX);
  await screen.findByLabelText('PIN');
  server.lose = (path) => (path.endsWith('/confirm') || down ? ((down = true), 'request') : null);
  await pin('4821');
  await goOn(21_000);
  const cover = (await screen.findByText(/server can't be reached/)).closest('dialog')!;
  // Modal, so the picker's PIN dialog isn't on top of it; and Escape doesn't close it.
  expect(cover.open).toBe(true);
  expect(fireEvent(cover, new Event('cancel', { cancelable: true }))).toBe(false);
  server.lose = () => null;
  await click('Try again');
  await screen.findByText("This is Alex's profile now");
  expect(isWatching(ALEX)).toBe(false);
  await click("Enter a grown-up's PIN");
  await pin('0000');
  await screen.findByText(/That PIN isn't right/);
  expect(isWatching(ALEX)).toBe(false);

  // Nor does a reload get past it.
  close();
  render(<App />);
  await screen.findByText("This is Alex's profile now");
  expect(isWatching(ALEX)).toBe(false);
  await click('Go back to Mia');
  await watching(MIA);
  expect(server.on).toBe(MIA);
});

it.each(['refused', 'reloaded'])('a way back that fails (%s) leaves the gate up', async (how) => {
  await start(MIA);
  await pick(ALEX);
  server.lose = (path) => (path.endsWith('/confirm') ? 'answer' : null);
  await pin('4821');
  await waitFor(() => expect(server.on).toBeUndefined());
  close();
  server.lose = () => null;
  render(<App />);
  await screen.findByText("This is Alex's profile now");
  // The way back's own confirm doesn't get through.
  server.lose = (path) => (path.endsWith('/confirm') ? 'request' : null);
  await click('Go back to Mia');
  await screen.findByText('Switching to Mia…');
  if (how === 'refused') {
    await goOn(21_000);
    await click('Stay on Alex');
  } else {
    await waitFor(() => expect(pendingSwitch()?.phase).toBe('confirming'));
    close();
    server.lose = () => null;
    render(<App />);
  }
  await screen.findByText("This is Alex's profile now");
  expect(isWatching(ALEX)).toBe(false);
  expect(screen.queryByText("Who's watching?")).toBeNull();
  expect(server.on).toBe(ALEX);
});

it('a sleep while the switch is being prepared makes it late: Alex isn’t walked into', async () => {
  await start(MIA);
  await pick(ALEX);
  await screen.findByLabelText('PIN');
  server.lose = (path) => {
    // The grown-up's PIN is on its way when the lid closes.
    if (path === '/profiles/switch') vi.setSystemTime(Date.now() + 45_000);
    return null;
  };
  await pin('4821');
  await screen.findByText("This is Alex's profile now");
  expect(isWatching(ALEX)).toBe(false);
});

it('a sleep while the gate checks a PIN asks for it again', async () => {
  await start(MIA);
  await pick(ALEX);
  await screen.findByLabelText('PIN');
  let nap = true;
  server.lose = (path) => {
    if (path === '/profiles/switch') vi.setSystemTime(Date.now() + 45_000);
    if (path === '/profiles/grown-up-pin/verify' && nap) {
      nap = false;
      vi.setSystemTime(Date.now() + 45_000);
    }
    return null;
  };
  await pin('4821');
  await click("Enter a grown-up's PIN");
  await pin('4821');
  await screen.findByText('That took too long. Enter the PIN again.');
  expect(isWatching(ALEX)).toBe(false);
  await pin('4821');
  await watching(ALEX);
});

it('the right PIN opens the profile a late switch ended on', async () => {
  await start(MIA);
  await pick(SAM);
  server.lose = (path) => (path.endsWith('/confirm') ? 'answer' : null);
  await pin('4821');
  await goOn(21_000);
  await screen.findByText(/server can't be reached/);
  server.lose = () => null;
  await click('Stay on Mia');
  // It had happened: Mia's session is over, and Sam's asks for Sam's PIN.
  await click("Enter Sam's PIN");
  await pin('4821');
  await watching(SAM);
  expect(pendingSwitch()).toBeNull();
});

it('staying cancels, and the old profile is back only then, with its PIN', async () => {
  await start(SAM);
  server.lose = (path) => (path.endsWith('/confirm') || path.endsWith('/cancel') ? 'request' : null);
  await pick(MIA);
  await goOn(21_000);
  await click('Stay on Sam');
  await goOn(11_000);
  // The old session still answers /me, and that proves nothing.
  await screen.findByText(/server can't be reached/);
  expect(isWatching(SAM)).toBe(false);
  server.lose = () => null;
  await click('Stay on Sam');
  // Whoever says so may be the one Sam was handing the screen to.
  await screen.findByText("This is still Sam's profile");
  expect(server.live).toEqual([SAM]);
  expect(isWatching(SAM)).toBe(false);
  await click("Enter Sam's PIN");
  await pin('4821');
  await watching(SAM);
  expect(pendingSwitch()).toBeNull();
});

it('staying on a profile without a PIN says that nothing changed', async () => {
  await start(ALEX);
  server.lose = (path) => (path.endsWith('/confirm') ? 'request' : null);
  await pick(MIA);
  await goOn(21_000);
  await click('Stay on Alex');
  await screen.findByText('Nothing changed: this is still Alex.');
  await watching(ALEX);
});

it.each(['request', 'answer', 'body'] as const)('a reload in the middle settles the switch whose %s was lost', async (loss) => {
  await start(MIA);
  await pick(ALEX);
  server.lose = (path) => (path.endsWith('/confirm') ? loss : null);
  await pin('4821');
  await waitFor(() => expect(server.calls).toContain('POST /profiles/switch/confirm'));
  close();
  server.lose = () => null;
  render(<App />);
  if (loss === 'request') {
    // It hadn't happened, and now can't.
    await waitFor(() => expect(pendingSwitch()).toBeNull());
    await screen.findByText("Who's watching?");
    expect(server.live).toEqual([MIA]);
    return;
  }
  await screen.findByText("This is Alex's profile now");
  expect(isWatching(ALEX)).toBe(false);
  expect(server.on).toBe(ALEX);
});

it('a PIN the server refuses changes nothing and stays in its dialog', async () => {
  await start(MIA);
  await pick(SAM);
  await pin('0000');
  await screen.findByText(/That PIN isn't right/);
  expect(pendingSwitch()).toBeNull();
  expect(server.live).toEqual([MIA]);
});

it('no switch is confirmed that this browser can’t write down', async () => {
  const set = Storage.prototype.setItem;
  const full = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(function (this: Storage, k, v) {
    if (k === 'reeltinee.switching') throw new DOMException('full', 'QuotaExceededError');
    set.call(this, k, v);
  });
  try {
    await start(MIA);
    await pick(ALEX);
    await pin('4821');
    await screen.findByText(/couldn't save the switch/);
    expect(server.calls).not.toContain('POST /profiles/switch/confirm');
    expect(server.on).toBe(MIA);
  } finally {
    full.mockRestore();
  }
});

it('a refresh of another tab that never ends stops the switch before its confirm', async () => {
  await start(SAM);
  const other = new BroadcastChannel('reeltinee.switching');
  other.onmessage = (e) => {
    if (e.data.say === 'hold') other.postMessage({ say: 'busy', from: 'other' });
  };
  try {
    await pick(MIA);
    await screen.findByText('Switching to Mia…');
    await goOn(9_000);
    await screen.findByText(/Another tab is still waiting/);
    expect(server.calls).not.toContain('POST /profiles/switch/confirm');
    await watching(SAM);
  } finally {
    other.close();
  }
});

it.each(['confirming', 'gate'] as const)('a tab that wakes to another’s switch (%s) is covered, without BroadcastChannel too', async (phase) => {
  vi.stubGlobal('BroadcastChannel', undefined);
  await start(MIA);
  localStorage.setItem('reeltinee.switching', JSON.stringify({ token: 'ks_other', from: server.me(MIA).profile, to: server.me(ALEX).profile, at: Date.now(), phase }));
  server.sessions.set(server.cookie, ALEX);
  act(() => void window.dispatchEvent(new Event('pageshow')));
  await screen.findByText('Switching profile…');
  expect(isWatching(MIA)).toBe(false);
});

it.each(['open', 'starting'])('a tab that is %s says that its refresh is on the way, so another waits for it', async (state) => {
  server = new SwitchServer(SAM);
  let hang = state === 'starting';
  let answer = () => {};
  vi.stubGlobal('fetch', async (u: string, i?: RequestInit) => {
    if (hang && u.endsWith('/auth/refresh')) await new Promise<void>((done) => (answer = done));
    return server.fetch(u, i);
  });
  notePicked(SAM, server.me(SAM).session?.id);
  render(<App />);
  if (state === 'open') {
    await watching(SAM);
    hang = true;
    void api.refresh();
  }
  await waitFor(() => expect(api.refreshingNow).toBe(true));
  const said: string[] = [];
  const other = new BroadcastChannel('reeltinee.switching');
  other.onmessage = (e: MessageEvent<{ say: string }>) => said.push(e.data.say);
  other.postMessage({ say: 'hold', from: 'other' });
  await waitFor(() => expect(said).toEqual(['busy']));
  answer();
  await waitFor(() => expect(said).toEqual(['busy', 'ready']));
  other.close();
});

it('a refresh of this tab ends before the switch is confirmed', async () => {
  await start(SAM);
  const log: string[] = [];
  let slow = true;
  vi.stubGlobal('fetch', async (u: string, i?: RequestInit) => {
    if (u.endsWith('/confirm')) log.push('confirm');
    const r = await server.fetch(u, i);
    if (!slow || !u.endsWith('/auth/refresh')) return r;
    slow = false;
    return new Promise<Response>((resolve, reject) => {
      setTimeout(() => (log.push('refreshed'), resolve(r)), 1500);
      i?.signal?.addEventListener('abort', () => (log.push('aborted'), reject(new DOMException('aborted', 'AbortError'))));
    });
  });
  void api.refresh();
  await pick(MIA);
  await watching(MIA);
  expect(log).toEqual(['refreshed', 'confirm']);
});

it('a gate that is back because another tab was busy can still refresh to check its PIN', async () => {
  server = new SwitchServer(ALEX);
  let lapsed = false;
  vi.stubGlobal('fetch', async (u: string, i?: RequestInit) => {
    if (u.endsWith('/auth/refresh')) lapsed = false;
    if (lapsed && u.endsWith('/verify')) return new Response('{"error":{"code":"invalid_token"}}', { status: 401 });
    return server.fetch(u, i);
  });
  localStorage.setItem('reeltinee.switching', JSON.stringify({ token: 'st_old', from: server.me(MIA).profile, to: server.me(ALEX).profile, at: Date.now() - 60_000, phase: 'gate' }));
  render(<App />);
  await screen.findByText("This is Alex's profile now");
  const other = new BroadcastChannel('reeltinee.switching');
  other.onmessage = (e: MessageEvent<{ say: string }>) => {
    if (e.data.say === 'hold') other.postMessage({ say: 'busy', from: 'other' });
  };
  await click('Go back to Mia');
  await screen.findByText('Switching to Mia…');
  await goOn(9_000);
  await screen.findByText("This is Alex's profile now");
  other.close();
  expect(server.calls).not.toContain('POST /profiles/switch/confirm');
  lapsed = true;
  await click("Enter a grown-up's PIN");
  await pin('4821');
  await watching(ALEX);
  expect(pendingSwitch()).toBeNull();
});

it('a start that another tab’s switch overtook is on the new profile, not signed out', async () => {
  const after = new SwitchServer(MIA);
  let switched = false;
  vi.stubGlobal('fetch', async (u: string, i?: RequestInit) => {
    if (!switched && u.endsWith('/auth/refresh')) {
      switched = true;
      return new Response('{"error":{"code":"session_switched"}}', { status: 401 });
    }
    return switched ? after.fetch(u, i) : new Response('{"error":{"code":"invalid_token"}}', { status: 401 });
  });
  expect((await restoreSession())?.profile?.id).toBe(MIA);
});

it('forgets the previous viewer’s guide position and lineup on a profile switch', async () => {
  await start(SAM);
  setChannelOrder(['first', 'second']);
  setLastChannel('second');
  await pick(MIA);
  await watching(MIA);
  expect(channelOrder()).toEqual([]);
  expect(lastPlayedChannel()).toBeNull();
});
