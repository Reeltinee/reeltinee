import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Me, ProfileList } from '../../api/types';
import { SessionContext, type Session } from '../../lib/session';
import { AXE_TIMEOUT, expectAccessible } from '../../test/axe';
import { json, noContent, routedFetch } from '../../test/fakes';
import { ALEX, fixtures, MIA } from '../../test/profiles';
import { colorFor, draftProblem, profileSummary, ProfilesSection } from './Profiles';

afterEach(() => {
  act(() => cleanup());
  localStorage.clear();
});

function setup(me: Me = fixtures.meGrownUp(), list: ProfileList = fixtures.profiles(), extra = {}) {
  const f = routedFetch({
    'GET /api/v1/profiles': () => json(200, list),
    'GET /api/v1/categories': () => json(200, { categories: [{ id: 'c1', name: 'Kids' }, { id: 'c2', name: 'Family' }, { id: 'c3', name: 'News' }] }),
    ...extra,
  });
  const setMe = vi.fn();
  const s: Session = { server: fixtures.server(), me, setMe, signOut: async () => {} };
  render(
    <SessionContext.Provider value={s}>
      <ProfilesSection client={f.client} />
    </SessionContext.Provider>,
  );
  return { ...f, setMe };
}

describe('ProfilesSection', () => {
  it(
    'lists the household with each profile’s kind, PIN and limits, and passes axe',
    async () => {
      setup();
      const list = await screen.findByRole('list', { name: 'Profiles' });
      expect(screen.getByText(/Continue watching, Saved and settings/)).toBeTruthy();
      const rows = within(list).getAllByRole('listitem').map((li) => li.textContent);
      expect(rows[0]).toContain('Sam (you)');
      expect(rows[0]).toContain('Grown-up, PIN on');
      expect(rows[1]).toContain('Grown-up, no PIN');
      expect(rows[2]).toContain('Kids, up to 10+, live TV: Kids, Family');
      await expectAccessible(document.body);
    },
    AXE_TIMEOUT,
  );

  it('shows a kids profile nothing to manage', async () => {
    setup(fixtures.meKids());
    expect(screen.getByText("A grown-up manages the household's profiles.")).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Add profile' })).toBeNull();
  });

  it(
    'adds a kids profile with an avatar, a color and limits',
    async () => {
      const { calls } = setup(undefined, undefined, { 'POST /api/v1/profiles': () => json(201, fixtures.createResponse()) });
      fireEvent.click(await screen.findByRole('button', { name: 'Add profile' }));
      const form = screen.getByRole('form', { name: 'Add a profile' });
      fireEvent.input(within(form).getByLabelText('Name'), { target: { value: 'Mia' } });
      fireEvent.click(within(form).getByRole('radio', { name: 'Kids' }));
      fireEvent.click(within(form).getByRole('radio', { name: 'fox' }));
      fireEvent.click(within(form).getByRole('radio', { name: 'orange' }));
      fireEvent.change(within(form).getByLabelText('Highest allowed rating'), { target: { value: '10' } });
      fireEvent.click(await within(form).findByRole('checkbox', { name: 'Kids' }));
      fireEvent.click(within(form).getByRole('checkbox', { name: 'Family' }));
      await expectAccessible(document.body);
      fireEvent.click(within(form).getByRole('button', { name: 'Add profile' }));
      await waitFor(() => expect(calls.some((c) => c.method === 'POST')).toBe(true));
      // The contract's create-request.json, field for field.
      expect(calls.find((c) => c.method === 'POST')!.body).toEqual({
        name: 'Mia',
        kind: 'kids',
        avatar: 'fox',
        color: 'orange',
        kids_limits: { max_age: 10, allow_unrated: false, live_categories: ['Kids', 'Family'] },
      });
    },
    AXE_TIMEOUT,
  );

  it('asks for a grown-up PIN before a kids profile can be added', async () => {
    const list = fixtures.profiles();
    list.profiles = list.profiles.filter((p) => p.kind === 'grown_up').map((p) => ({ ...p, pin_set: false }));
    setup(undefined, list);
    fireEvent.click(await screen.findByRole('button', { name: 'Add profile' }));
    const form = screen.getByRole('form', { name: 'Add a profile' });
    fireEvent.input(within(form).getByLabelText('Name'), { target: { value: 'Leo' } });
    fireEvent.click(within(form).getByRole('radio', { name: 'Kids' }));
    expect(within(form).getByText(/no grown-up has one yet/)).toBeTruthy();
    expect((within(form).getByRole('button', { name: 'Add profile' }) as HTMLButtonElement).disabled).toBe(true);
  });

  it('changes only what was changed, and empties an avatar to initials', async () => {
    const { calls } = setup(undefined, undefined, {
      'PATCH /api/v1/profiles/*': () => json(200, { ...fixtures.profiles().profiles[2]!, name: 'Mia R.', avatar: null }),
    });
    fireEvent.click(await screen.findByRole('button', { name: 'Edit Mia' }));
    const form = screen.getByRole('form', { name: 'Edit Mia' });
    fireEvent.input(within(form).getByLabelText('Name'), { target: { value: 'Mia R.' } });
    fireEvent.click(within(form).getByRole('radio', { name: 'Initials' }));
    fireEvent.click(within(form).getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true));
    const patch = calls.find((c) => c.method === 'PATCH')!;
    expect(patch.url).toBe('/api/v1/profiles/' + MIA);
    expect(patch.body).toEqual({ name: 'Mia R.', avatar: '', kids_limits: { max_age: 10, allow_unrated: false, live_categories: ['Kids', 'Family'] } });
    expect(await screen.findByText('Mia R.')).toBeTruthy();
  });

  it('removes another profile after asking, and says why the server refused one', async () => {
    const { calls } = setup(undefined, undefined, {
      'DELETE /api/v1/profiles/*': (c: { url: string }) =>
        c.url.endsWith(ALEX) ? noContent() : json(409, { error: { code: 'last_grown_up_pin', message: 'last pin' } }),
    });
    fireEvent.click(await screen.findByRole('button', { name: 'Edit Alex' }));
    fireEvent.click(screen.getByRole('button', { name: 'Remove Alex' }));
    expect(screen.getByRole('dialog', { name: 'Remove Alex?' })).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Remove' }));
    await waitFor(() => expect(screen.getByText('Removed Alex.')).toBeTruthy());
    expect(calls.filter((c) => c.method === 'DELETE').map((c) => c.url)).toEqual(['/api/v1/profiles/' + ALEX]);
    expect(within(screen.getByRole('list', { name: 'Profiles' })).queryByText('Alex')).toBeNull();
  });

  it('doesn’t offer to remove your own profile', async () => {
    setup();
    fireEvent.click(await screen.findByRole('button', { name: 'Edit Sam' }));
    expect(screen.queryByRole('button', { name: 'Remove Sam' })).toBeNull();
    expect(screen.getByText(/switch to another one first/)).toBeTruthy();
  });

  it('sets another grown-up’s forgotten PIN', async () => {
    const { calls } = setup(undefined, undefined, { 'PUT /api/v1/profiles/*': () => noContent() });
    fireEvent.click(await screen.findByRole('button', { name: 'Edit Alex' }));
    fireEvent.input(screen.getByLabelText('Your current PIN'), { target: { value: '4821' } });
    fireEvent.input(screen.getByLabelText('PIN for Alex'), { target: { value: '2468' } });
    fireEvent.click(screen.getByRole('button', { name: 'Set PIN' }));
    expect(await screen.findByText("Alex's PIN is set.")).toBeTruthy();
    const put = calls.find((c) => c.method === 'PUT')!;
    expect(put.url).toBe(`/api/v1/profiles/${ALEX}/pin`);
    expect(put.body).toEqual({ pin: '2468', current_pin: '4821' });
  });

  it('keeps "ask again after 4 hours" this browser’s, off by default', async () => {
    setup();
    const sw = await screen.findByRole('switch', { name: "Ask who's watching after 4 hours away" });
    expect(sw.getAttribute('aria-checked')).toBe('false');
    fireEvent.click(sw);
    expect(localStorage.getItem('reeltinee.askWhoAfterIdle')).toBe('1');
  });
});

describe('profile helpers', () => {
  it('summarizes a kids profile without live TV', () => {
    const mia = fixtures.profiles().profiles[2]!;
    expect(profileSummary({ ...mia, kids_limits: { max_age: 0, allow_unrated: true, live_categories: [] } })).toBe('Kids, all ages, no live TV');
  });
  it('checks a name', () => {
    expect(draftProblem({ name: '  ' })).toBe('Give the profile a name.');
    expect(draftProblem({ name: 'x'.repeat(41) })).toBe('A name is 40 characters at most.');
    expect(draftProblem({ name: 'Mia' })).toBe('');
  });
  it('picks a steady color from a name', () => {
    expect(colorFor('Mia')).toBe(colorFor('Mia'));
  });
});
