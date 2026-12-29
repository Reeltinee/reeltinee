import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { ServerInfo } from '../api/types';
import { SessionContext } from '../lib/session';
import { AXE_TIMEOUT, expectAccessible } from '../test/axe';
import { json, routedFetch } from '../test/fakes';
import { fixtures, MIA } from '../test/profiles';
import { Pair } from './Pair';

afterEach(() => {
  act(() => cleanup());
  vi.unstubAllGlobals();
});

function setup(server: ServerInfo, profiles = fixtures.profiles(), me = fixtures.meGrownUp()) {
  const f = routedFetch({
    'GET /api/v1/profiles': () => json(200, profiles),
    'POST /api/v1/auth/pair/lookup': () => json(200, { device_name: 'Living room', device_kind: 'tv', expires_in: 300 }),
    'POST /api/v1/auth/pair/approve': () => json(200, { device_name: 'Living room', device_kind: 'tv', expires_in: 300 }),
  });
  // The page uses the app's one client, which calls the global fetch.
  vi.stubGlobal('fetch', f.fetch);
  render(
    <SessionContext.Provider value={{ server, me, setMe: () => {}, signOut: async () => {} }}>
      <Pair initialCode="K7M2QX" />
    </SessionContext.Provider>,
  );
  return f;
}

const approved = (calls: { url: string; body: unknown }[]) => calls.find((c) => c.url.endsWith('/auth/pair/approve'))?.body;

describe('Pair with profiles', () => {
  it(
    'approves a TV for the kids only, starting on a kids profile (the contract’s pair-approve-request.json)',
    async () => {
      const { calls } = setup(fixtures.server());
      fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
      const kids = await screen.findByRole('radio', { name: /Kids only/ });
      await waitFor(() => expect((kids as HTMLInputElement).disabled).toBe(false));
      expect((screen.getByRole('radio', { name: /Everyone in the household/ }) as HTMLInputElement).checked).toBe(true);
      fireEvent.click(kids);
      await expectAccessible(document.body);
      fireEvent.click(screen.getByRole('button', { name: 'Approve' }));
      await waitFor(() => expect(approved(calls)).toEqual({ code: 'K7M2QX', grant: 'kids', profile_id: MIA }));
    },
    AXE_TIMEOUT,
  );

  it('approves for the whole household by default, and can’t pick kids without a kids profile', async () => {
    const list = fixtures.profiles();
    list.profiles = list.profiles.filter((p) => p.kind === 'grown_up');
    const { calls } = setup(fixtures.server(), list);
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
    expect(((await screen.findByRole('radio', { name: /Kids only/ })) as HTMLInputElement).disabled).toBe(true);
    expect(screen.getByText('Add a kids profile in Settings, Profiles first.')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }));
    await waitFor(() => expect(approved(calls)).toEqual({ code: 'K7M2QX', grant: 'household' }));
  });

  it.each([
    [true, 'It starts on Sam without asking for Sam’s PIN.'],
    [false, 'It starts on Sam.'],
  ])('says which profile the TV opens as, from the household as it is now (PIN set: %s)', async (pin, text) => {
    // The page's own sign-in says the opposite: the PIN changed on another device since.
    const me = fixtures.meGrownUp();
    me.profile!.pin_set = !pin;
    const list = fixtures.profiles();
    list.profiles.find((p) => p.id === list.active_profile_id)!.pin_set = pin;
    setup(fixtures.server(), list, me);
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
    const household = await screen.findByRole('radio', { name: /Everyone in the household/ });
    expect(household.closest('label')!.textContent).toContain(text);
  });

  it('approves nothing once another tab has switched this browser’s profile', async () => {
    const list = fixtures.profiles();
    list.active_profile_id = MIA;
    const { calls } = setup(fixtures.server(), list);
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
    expect(await screen.findByText(/switched to another profile/)).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Approve' })).toBeNull();
    expect(approved(calls)).toBeUndefined();
  });

  it('asks nothing new, and sends no grant, with the capability off', async () => {
    const { calls } = setup(fixtures.serverOff());
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
    await screen.findByRole('button', { name: 'Approve' });
    expect(screen.queryByRole('radio')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }));
    await waitFor(() => expect(approved(calls)).toEqual({ code: 'K7M2QX' }));
    expect(calls.some((c) => c.url.includes('/profiles'))).toBe(false);
  });
});
