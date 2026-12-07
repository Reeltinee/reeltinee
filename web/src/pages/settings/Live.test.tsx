import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api/client';
import type { Item } from '../../api/types';
import { forgetPrefs, prefs } from '../../lib/prefs';
import { json, noContent, routedFetch } from '../../test/fakes';
import { givePrefs } from '../../test/prefs';
import { LiveSection, matchChannels } from './Live';

const source = { id: 'src', name: 'Tuner', kind: 'hdhr' };
const chan = (n: number, title: string): Item => ({ ref: `src:c${n}`, kind: 'channel', title, number: n, source });
const CHANNELS = [chan(2, 'CBS'), chan(4, 'NBC'), chan(7, 'ABC'), chan(40, 'News 40')];

function setup() {
  const f = routedFetch({
    'GET /api/v1/categories': () => json(200, { categories: [{ id: 'src:news', kind: 'channel', name: 'News', items: 2, source }] }),
    'GET /api/v1/channels': () => json(200, { items: CHANNELS }),
    'GET /api/v1/home': () => json(200, { rows: [{ id: 'favorites', title: 'Favorites', items: [CHANNELS[2]] }] }),
    'PUT /api/v1/items/*': () => noContent(),
    'DELETE /api/v1/items/*': () => noContent(),
  });
  const patch = vi.spyOn(api, 'patch').mockImplementation(async (_p, body) => ({ ...prefs(), ...(body as object) }));
  render(<LiveSection client={f.client} />);
  return { f, patch };
}

const rowOf = (title: string) => screen.getByText(title, { selector: 'li span' }).closest('li') as HTMLElement;

beforeEach(() => {
  localStorage.clear();
  forgetPrefs();
});
afterEach(() => {
  act(() => cleanup());
  vi.restoreAllMocks();
  forgetPrefs();
  localStorage.clear();
});

describe('Settings, Live TV & Home', () => {
  it('finds channels by name or number', () => {
    expect(matchChannels(CHANNELS, '')).toBe(CHANNELS);
    expect(matchChannels(CHANNELS, ' news').map((c) => c.number)).toEqual([40]);
    expect(matchChannels(CHANNELS, '4').map((c) => c.number)).toEqual([4, 40]);
  });

  it('saves the start page, clock and guide category as they are chosen', async () => {
    await givePrefs();
    const { patch } = setup();
    expect(screen.getByRole('radio', { name: 'Home' }).getAttribute('aria-checked')).toBe('true');
    fireEvent.click(screen.getByRole('radio', { name: 'Live TV guide' }));
    expect(patch).toHaveBeenLastCalledWith('/me/preferences', { start_page: 'guide' });
    fireEvent.click(screen.getByRole('radio', { name: '24-hour' }));
    expect(patch).toHaveBeenLastCalledWith('/me/preferences', { clock: '24' });
    const cat = screen.getByLabelText('Guide opens on') as HTMLSelectElement;
    await waitFor(() => expect(within(cat).getByRole('option', { name: 'News' })).toBeTruthy());
    fireEvent.change(cat, { target: { value: 'src:news' } });
    expect(patch).toHaveBeenLastCalledWith('/me/preferences', { guide_category: 'src:news' });
  });

  it('lists the channels with how many are hidden, hides one and shows all again', async () => {
    await givePrefs({ hidden_channels: ['src:c4'] });
    const { patch } = setup();
    await waitFor(() => expect(rowOf('CBS')).toBeTruthy());
    expect(screen.getByText('1 hidden')).toBeTruthy();
    expect(screen.getByRole('switch', { name: '4 NBC: show in guide' }).getAttribute('aria-checked')).toBe('false');
    fireEvent.click(screen.getByRole('switch', { name: '2 CBS: show in guide' }));
    expect(patch).toHaveBeenLastCalledWith('/me/preferences', { hidden_channels: ['src:c4', 'src:c2'] });
    await waitFor(() => expect(screen.getByText('2 hidden')).toBeTruthy());
    fireEvent.click(screen.getByRole('switch', { name: '4 NBC: show in guide' }));
    expect(patch).toHaveBeenLastCalledWith('/me/preferences', { hidden_channels: ['src:c2'] });
    fireEvent.click(screen.getByRole('button', { name: 'Show all' }));
    expect(patch).toHaveBeenLastCalledWith('/me/preferences', { hidden_channels: [] });
    await waitFor(() => expect(screen.getByText('None hidden')).toBeTruthy());
    expect(screen.queryByRole('button', { name: 'Show all' })).toBeNull();
  });

  it('narrows the list with the search box', async () => {
    await givePrefs();
    setup();
    await waitFor(() => expect(rowOf('CBS')).toBeTruthy());
    fireEvent.input(screen.getByLabelText('Find a channel'), { target: { value: 'news' } });
    expect(within(screen.getByRole('list', { name: 'Channels' })).getAllByRole('listitem')).toHaveLength(1);
    fireEvent.input(screen.getByLabelText('Find a channel'), { target: { value: 'zzz' } });
    expect(screen.getByText('No channel matches "zzz".')).toBeTruthy();
  });

  it('stars a favorite channel, and has no stars when favorites do not come first', async () => {
    await givePrefs();
    const { f, patch } = setup();
    await waitFor(() => expect(screen.getByRole('button', { name: '7 ABC: favorite' }).getAttribute('aria-pressed')).toBe('true'));
    const cbs = screen.getByRole('button', { name: '2 CBS: favorite' });
    expect(cbs.getAttribute('aria-pressed')).toBe('false');
    fireEvent.click(cbs);
    expect(cbs.getAttribute('aria-pressed')).toBe('true');
    await waitFor(() => expect(f.calls.at(-1)).toMatchObject({ method: 'PUT', url: '/api/v1/items/src%3Ac2/favorite' }));
    fireEvent.click(screen.getByRole('button', { name: '7 ABC: favorite' }));
    await waitFor(() => expect(f.calls.at(-1)).toMatchObject({ method: 'DELETE', url: '/api/v1/items/src%3Ac7/favorite' }));
    fireEvent.click(screen.getByRole('switch', { name: 'Favorite channels first' }));
    expect(patch).toHaveBeenLastCalledWith('/me/preferences', { favorites_first: false });
    await waitFor(() => expect(screen.queryByRole('button', { name: '2 CBS: favorite' })).toBeNull());
  });
});

describe('Settings, Home rows', () => {
  const names = () => within(screen.getByRole('list', { name: 'Home rows' })).getAllByRole('listitem').map((li) => li.querySelector('span')!.textContent);

  it('lists every row in order with Move and Show/Hide controls, the ends unable to move off the list', async () => {
    await givePrefs();
    setup();
    expect(names()).toEqual(['Continue watching', 'Unfinished series', 'Your channels', 'Favorites', "Top rated you haven't seen", 'New films', 'New episodes']);
    expect((screen.getByRole('button', { name: 'Move Continue watching up' }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole('button', { name: 'Move New episodes down' }) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByRole('switch', { name: 'Favorites: show on Home' }).getAttribute('aria-checked')).toBe('true');
    expect((screen.getByRole('button', { name: 'Reset to default' }) as HTMLButtonElement).disabled).toBe(true);
  });

  it('moves a row, hides one and saves the whole list each time', async () => {
    await givePrefs();
    const { patch } = setup();
    fireEvent.click(screen.getByRole('button', { name: 'Move Continue watching down' }));
    const moved = prefs().home_rows.map((r) => r.id);
    expect(moved.slice(0, 2)).toEqual(['unfinished_series', 'continue_watching']);
    expect(patch).toHaveBeenLastCalledWith('/me/preferences', { home_rows: expect.arrayContaining([{ id: 'continue_watching', hidden: false }]) });
    await waitFor(() => expect(names().slice(0, 2)).toEqual(['Unfinished series', 'Continue watching']));

    fireEvent.click(screen.getByRole('switch', { name: 'Favorites: show on Home' }));
    expect(patch.mock.calls.at(-1)![1]).toMatchObject({ home_rows: expect.arrayContaining([{ id: 'favorites', hidden: true }]) });
    await waitFor(() => expect(screen.getByRole('switch', { name: 'Favorites: show on Home' }).getAttribute('aria-checked')).toBe('false'));
  });

  it('puts the default order back', async () => {
    await givePrefs({ home_rows: [{ id: 'new_films', hidden: true }, { id: 'favorites', hidden: false }] });
    const { patch } = setup();
    fireEvent.click(screen.getByRole('button', { name: 'Reset to default' }));
    expect(patch.mock.calls.at(-1)![1]).toMatchObject({ home_rows: expect.arrayContaining([{ id: 'continue_watching', hidden: false }]) });
    await waitFor(() => expect(names()[0]).toBe('Continue watching'));
    expect(prefs().home_rows).toHaveLength(7);
  });
});
