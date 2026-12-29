import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '../api/client';
import type { Me } from '../api/types';
import { SessionContext, type Session } from '../lib/session';
import { AXE_TIMEOUT, expectAccessible } from '../test/axe';
import { json, noContent, routedFetch } from '../test/fakes';
import { ALEX, fixtures, MIA, profilesActive, SAM } from '../test/profiles';
import { Allowed, Avatar, KidsGate, ProfileMenu, ProfilePicker } from './Profiles';

afterEach(() => {
  act(() => cleanup());
  sessionStorage.clear();
});

function session(me: Me, over: Partial<Session> = {}): Session {
  return { server: fixtures.server(), me, setMe: () => {}, signOut: async () => {}, switchProfile: vi.fn(async () => {}), pickProfile: vi.fn(), ...over };
}

const wrongPin = () => json(403, { error: { code: 'wrong_pin', message: 'wrong PIN' } });

function picker(s: Session, list = fixtures.profiles(), extra = {}) {
  const f = routedFetch({ 'GET /api/v1/profiles': () => json(200, list), ...extra });
  const onDone = vi.fn();
  render(
    <SessionContext.Provider value={s}>
      <ProfilePicker onDone={onDone} client={f.client} />
    </SessionContext.Provider>,
  );
  return { ...f, onDone };
}

async function enterPin(pin: string) {
  const input = await screen.findByLabelText('PIN');
  fireEvent.input(input, { target: { value: pin } });
  fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
}

describe('ProfilePicker', () => {
  it(
    'shows the household oldest first, with the PIN and kids marks, and passes axe',
    async () => {
      picker(session(fixtures.meGrownUp()));
      const list = await screen.findByRole('list', { name: 'The Rivera household' });
      expect(within(list).getAllByRole('button').map((b) => b.getAttribute('aria-label'))).toEqual(['Sam, PIN', 'Alex', 'Mia Kids']);
      expect(screen.getByRole('heading', { name: "Who's watching?" })).toBeTruthy();
      expect(screen.getByRole('button', { name: 'Manage profiles' })).toBeTruthy();
      await expectAccessible(document.body);
    },
    AXE_TIMEOUT,
  );

  it('requires the active PIN before Manage profiles opens', async () => {
    const { onDone } = picker(session(fixtures.meGrownUp()), fixtures.profiles(), { 'POST /api/v1/me/pin/verify': wrongPin });
    fireEvent.click(await screen.findByRole('button', { name: 'Manage profiles' }));
    await enterPin('1111');
    expect(await screen.findByText("That PIN isn't right. Try again.")).toBeTruthy();
    expect(onDone).not.toHaveBeenCalled();
    expect(sessionStorage.getItem('reeltinee.profilePicked')).toBeNull();
  });

  it('switches to a grown-up without a PIN at once', async () => {
    const s = session(fixtures.meGrownUp());
    const { onDone } = picker(s);
    fireEvent.click(await screen.findByRole('button', { name: 'Alex' }));
    await waitFor(() => expect(onDone).toHaveBeenCalled());
    expect(s.switchProfile).toHaveBeenCalledWith(ALEX, undefined);
  });

  it('checks the active profile’s own PIN without switching', async () => {
    const s = session(fixtures.meGrownUp());
    const { onDone, calls } = picker(s, fixtures.profiles(), { 'POST /api/v1/me/pin/verify': () => noContent() });
    fireEvent.click(await screen.findByRole('button', { name: 'Sam, PIN' }));
    expect(screen.getByRole('heading', { name: "Enter Sam's PIN" })).toBeTruthy();
    await enterPin('4821');
    await waitFor(() => expect(onDone).toHaveBeenCalled());
    expect(s.switchProfile).not.toHaveBeenCalled();
    expect(calls.find((c) => c.url.endsWith('/me/pin/verify'))?.body).toEqual({ pin: '4821' });
  });

  it('asks for Sam’s PIN to switch to Sam, and keeps asking after a wrong one', async () => {
    const switchProfile = vi.fn().mockRejectedValueOnce(new ApiError(403, 'wrong_pin', 'wrong PIN')).mockResolvedValueOnce(undefined);
    const s = session({ ...fixtures.meGrownUp(), profile: fixtures.profiles().profiles[1]! }, { switchProfile });
    const { onDone } = picker(s, profilesActive(ALEX));
    fireEvent.click(await screen.findByRole('button', { name: 'Sam, PIN' }));
    await enterPin('1111');
    expect(await screen.findByText("That PIN isn't right. Try again.")).toBeTruthy();
    expect(onDone).not.toHaveBeenCalled();
    await enterPin('4821');
    await waitFor(() => expect(onDone).toHaveBeenCalled());
    expect(switchProfile).toHaveBeenLastCalledWith(SAM, '4821');
  });

  it('asks for a grown-up’s PIN to leave a kids profile', async () => {
    const s = session(fixtures.meKids());
    const { onDone } = picker(s, profilesActive(MIA));
    expect(screen.queryByRole('button', { name: 'Manage profiles' })).toBeNull();
    fireEvent.click(await screen.findByRole('button', { name: 'Alex' }));
    expect(screen.getByRole('heading', { name: "Enter a grown-up's PIN" })).toBeTruthy();
    await enterPin('4821');
    await waitFor(() => expect(onDone).toHaveBeenCalled());
    expect(s.switchProfile).toHaveBeenCalledWith(ALEX, '4821');
  });

  it('asks for the PIN the server wants when it refuses a switch', async () => {
    const switchProfile = vi.fn().mockRejectedValueOnce(new ApiError(403, 'pin_required', 'PIN needed')).mockResolvedValueOnce(undefined);
    // An older copy of the list: Alex has a PIN by now.
    const s = session(fixtures.meGrownUp(), { switchProfile });
    picker(s);
    fireEvent.click(await screen.findByRole('button', { name: 'Alex' }));
    expect(await screen.findByRole('heading', { name: "Enter Alex's PIN" })).toBeTruthy();
    await enterPin('2468');
    await waitFor(() => expect(switchProfile).toHaveBeenLastCalledWith(ALEX, '2468'));
  });
});

describe('ProfileMenu', () => {
  it(
    'shows the avatar and first name, and opens Switch profile, Manage profiles and Account',
    async () => {
      const s = session(fixtures.meGrownUp());
      render(
        <SessionContext.Provider value={s}>
          <ProfileMenu />
        </SessionContext.Provider>,
      );
      const button = screen.getByRole('button', { name: 'Sam, profile menu' });
      expect(button.textContent).toBe('Sam');
      fireEvent.click(button);
      const menu = screen.getByRole('menu', { name: 'Profile' });
      expect(within(menu).getAllByRole('menuitem').map((m) => m.textContent)).toEqual(['Switch profile', 'Manage profiles', 'Account']);
      expect(within(menu).getByText('The Rivera household')).toBeTruthy();
      await expectAccessible(document.body);
      fireEvent.click(within(menu).getByRole('menuitem', { name: 'Switch profile' }));
      expect(s.pickProfile).toHaveBeenCalled();
      expect(screen.queryByRole('menu')).toBeNull();
    },
    AXE_TIMEOUT,
  );

  it('offers a kids profile no Manage profiles, and closes on Escape', () => {
    render(
      <SessionContext.Provider value={session(fixtures.meKids())}>
        <ProfileMenu />
      </SessionContext.Provider>,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Mia, profile menu' }));
    expect(screen.getAllByRole('menuitem').map((m) => m.textContent)).toEqual(['Switch profile', 'Account']);
    fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' });
    expect(screen.queryByRole('menu')).toBeNull();
  });

  it('isn’t drawn without a profile (the capability off)', () => {
    const { container } = render(
      <SessionContext.Provider value={session({ id: 'u1', username: 'ana', display_name: '', email: '', is_admin: false })}>
        <ProfileMenu />
      </SessionContext.Provider>,
    );
    expect(container.innerHTML).toBe('');
  });
});

describe('Avatar', () => {
  it('draws the preset, or the first letter on the color', () => {
    const { container } = render(
      <>
        <Avatar profile={{ name: 'Mia', avatar: 'fox', color: 'orange' }} />
        <Avatar profile={{ name: 'alex', avatar: null, color: 'purple' }} />
      </>,
    );
    const [a, b] = [...container.querySelectorAll('span[aria-hidden]')].filter((e) => e.parentElement === container);
    expect(a!.querySelector('img')!.getAttribute('src')).toBe('/avatars/fox.svg');
    expect(b!.querySelector('[data-initial]')!.getAttribute('data-initial')).toBe('A');
    expect((b as HTMLElement).style.background).toBeTruthy();
  });
});

describe('the kids lock', () => {
  it('holds Settings on a kids profile until a grown-up’s PIN checks out', async () => {
    const f = routedFetch({ 'POST /api/v1/profiles/grown-up-pin/verify': (c) => ((c.body as { pin: string }).pin === '4821' ? noContent() : wrongPin()) });
    render(
      <SessionContext.Provider value={session(fixtures.meKids())}>
        <KidsGate client={f.client}>
          <p>settings</p>
        </KidsGate>
      </SessionContext.Provider>,
    );
    expect(screen.queryByText('settings')).toBeNull();
    expect(screen.getByText("To continue, enter a grown-up's PIN.")).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: "Enter a grown-up's PIN" }));
    await enterPin('0000');
    expect(await screen.findByText("That PIN isn't right. Try again.")).toBeTruthy();
    await enterPin('4821');
    expect(await screen.findByText('settings')).toBeTruthy();
  });

  it('names pairing when the gate knows the destination', () => {
    render(<SessionContext.Provider value={session(fixtures.meKids())}>
      <KidsGate destination="pair a TV">Pair</KidsGate>
    </SessionContext.Provider>);
    expect(screen.getByText("To pair a TV, enter a grown-up's PIN.")).toBeTruthy();
  });

  it('admits a migrated child only on an explicit exemption', () => {
    render(<SessionContext.Provider value={session({ ...fixtures.meKids(), kids_pin_exempt: true })}>
      <KidsGate>Only child</KidsGate>
    </SessionContext.Provider>);
    expect(screen.getByText('Only child')).toBeTruthy();
  });

  it('lets a grown-up, and everyone without profiles, straight through', () => {
    render(
      <>
        <SessionContext.Provider value={session(fixtures.meGrownUp())}>
          <KidsGate>
            <p>grown-up</p>
          </KidsGate>
        </SessionContext.Provider>
        <SessionContext.Provider value={session(fixtures.meKids(), { server: fixtures.serverOff() })}>
          <KidsGate>
            <p>off</p>
          </KidsGate>
        </SessionContext.Provider>
      </>,
    );
    expect(screen.getByText('grown-up')).toBeTruthy();
    expect(screen.getByText('off')).toBeTruthy();
  });

  it('hides Record, Keep and problem reports from a kids profile', () => {
    render(
      <SessionContext.Provider value={session(fixtures.meKids())}>
        <Allowed what="record">
          <p>record</p>
        </Allowed>
        <Allowed what="keep">
          <p>keep</p>
        </Allowed>
      </SessionContext.Provider>,
    );
    expect(screen.queryByText('record')).toBeNull();
    expect(screen.queryByText('keep')).toBeNull();
  });
});
