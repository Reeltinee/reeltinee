import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, expect, it } from 'vitest';
import { SessionContext } from '../../lib/session';
import { json, noContent, routedFetch } from '../../test/fakes';
import { fixtures } from '../../test/profiles';
import { Join } from '../Join';
import { Households } from './Households';

afterEach(cleanup);

const kept = { id: 'first', name: 'Rivera', profiles: 1, logins: [{ id: 'adult', username: 'sam' }] };
const joining = { id: 'second', name: 'Park', profiles: 1, logins: [{ id: 'other', username: 'alex' }] };
const request = { household_id: 'first', merge_ids: ['second'], sources: 'intersection' };
async function setup(on: boolean, stale = false) {
  const preview = {
    profiles_on: on, digest: 'snapshot', can_merge: true, household: { ...kept, sources: null },
    logins: [{ ...joining.logins[0], default_profile_id: 'alex-id', from_household_id: 'second', downloads: 2, devices: [], sources_gained: [], sources_lost: [] }],
    profiles: [{ ...fixtures.meGrownUp().profile, name: 'Alex', id: 'alex-id', from_household_id: 'second', history: 8, favorites: 3 }],
    recordings: { total: 1, newly_visible: 1, private: 1, in_progress: 0, series: 0, items: [{ id: 'dvr', title: 'Saturday film', from_household_id: 'second', private: true, newly_visible: true }], rules: [] },
    ends: { sessions: 2, paired: 1, pairings: 0, push_devices: 1, invitations: 2 }, blockers: [], warnings: [],
  };
  const f = routedFetch({
    'GET /api/v1/admin/households': () => json(200, { items: [kept, joining] }),
    'GET /api/v1/admin/sources': () => json(200, { sources: [] }),
    'GET /api/v1/admin/households/first/invitations': () => json(200, { items: [] }),
    'POST /api/v1/admin/households/first/invitations': () => json(201, { id: 'invite', token: 'example' }),
    'POST /api/v1/admin/households/merge/preview': () => json(200, preview),
    'POST /api/v1/admin/households/merge': () => stale ? json(409, { error: { code: 'preview_changed', message: 'Preview again' } }) : json(200, { sessions_ended: 2 }),
  });
  render(<SessionContext.Provider value={{ server: on ? fixtures.server() : fixtures.serverOff(), me: null, setMe: () => {}, signOut: async () => {} }}>
    <Households client={f.client} />
  </SessionContext.Provider>);
  await screen.findByRole('option', { name: /Rivera/ });
  fireEvent.change(screen.getByLabelText('Household to keep'), { target: { value: 'first' } });
  return f;
}

async function preview() {
  fireEvent.click(await screen.findByRole('checkbox', { name: /Park/ }));
  fireEvent.click(screen.getByRole('button', { name: 'Preview merge' }));
  await screen.findByText(/Saturday film/);
}

it('previews with profiles off and offers no write', async () => {
  const f = await setup(false);
  await preview();
  expect(screen.getByText(/2 unused invitations/)).toBeTruthy();
  expect(screen.getByText(/Apple TV may remove/)).toBeTruthy();
  expect(screen.getByText(/Saturday film.*Newly visible/)).toBeTruthy();
  expect(screen.getByText(/2 downloads/)).toBeTruthy();
  expect(screen.getByText(/8 history entries and 3 saved items/)).toBeTruthy();
  expect(screen.getByText(/0 recording rules/)).toBeTruthy();
  expect(screen.queryByText('Merge households')).toBeNull();
  expect(screen.queryByText('Create invitation')).toBeNull();
  expect(f.calls.filter((c) => c.method === 'POST').map((c) => c.body)).toEqual([request]);
});

it('invalidates a preview on edits and requires confirmation of a fresh digest', async () => {
  const f = await setup(true, true);
  await preview();
  expect((screen.getByText('Merge households') as HTMLButtonElement).disabled).toBe(true);
  fireEvent.change(screen.getByLabelText('Sources after merge'), { target: { value: 'all' } });
  expect(screen.queryByText('Merge households')).toBeNull();
  fireEvent.click(screen.getByText('Preview merge'));
  fireEvent.click(await screen.findByRole('checkbox', { name: /I reviewed/ }));
  fireEvent.click(screen.getByText('Merge households'));
  await screen.findByText('Preview again');
  expect(screen.queryByText('Merge households')).toBeNull();
  expect(f.calls.at(-1)?.body).toEqual({ ...request, sources: 'all', digest: 'snapshot' });
});

it('puts the credential in the fragment only', async () => {
  await setup(true);
  fireEvent.click(screen.getByText('Create invitation'));
  const field = await screen.findByLabelText(/Private link/) as HTMLInputElement;
  expect(field.value).toBe(location.origin + '/join#example');
});

it('joins with a new password without putting the token in the request URL', async () => {
  const f = routedFetch({ 'POST /api/v1/auth/invitations/accept': () => noContent() });
  render(<Join token="example" client={f.client} />);
  fireEvent.input(screen.getByLabelText('New username'), { target: { value: 'river' } });
  fireEvent.input(screen.getByLabelText(/New password/), { target: { value: 'example-password' } });
  fireEvent.click(screen.getByText('Create my login'));
  await waitFor(() => expect(screen.getByText(/Your login is ready/)).toBeTruthy());
  expect(f.calls[0]?.url).toBe('/api/v1/auth/invitations/accept');
});
