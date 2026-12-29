import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api/client';
import type { Item } from '../../api/types';
import { forgetPrefs, prefs } from '../../lib/prefs';
import { json, noContent, routedFetch } from '../../test/fakes';
import { givePrefs } from '../../test/prefs';
import { HomeRowsPanel, LiveSection, matchChannels } from './Live';
import { AXE_TIMEOUT, expectAccessible } from '../../test/axe';

const source = { id: 'src', name: 'Tuner', kind: 'hdhr' };
const chan = (n: number, title: string): Item => ({ ref: `src:c${n}`, kind: 'channel', title, number: n, source });
const CHANNELS = [chan(2, 'CBS'), chan(4, 'NBC'), chan(7, 'ABC'), chan(40, 'News 40')];

function setup(homeRows = false) {
  const f = routedFetch({
    'GET /api/v1/categories': () => json(200, { categories: [{ id: 'src:news', kind: 'channel', name: 'News', items: 2, source }] }),
    'GET /api/v1/channels': () => json(200, { items: CHANNELS }),
    'GET /api/v1/favorites': () => json(200, { items: [CHANNELS[2]] }),
    'PUT /api/v1/items/*': () => noContent(),
    'DELETE /api/v1/items/*': () => noContent(),
  });
  const patch = vi.spyOn(api, 'patch').mockImplementation(async (_p, body) => ({ ...prefs(), ...(body as object) }));
  render(homeRows ? <HomeRowsPanel /> : <LiveSection client={f.client} />);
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
  vi.unstubAllGlobals();
  forgetPrefs();
  localStorage.clear();
});

describe('Settings, Live TV & Home', () => {
  it('finds channels by name or number', () => {
    expect(matchChannels(CHANNELS, '')).toBe(CHANNELS);
    expect(matchChannels(CHANNELS, ' news').map((c) => c.number)).toEqual([40]);
    expect(matchChannels(CHANNELS, '4').map((c) => c.number)).toEqual([4, 40]);
  });

  it('has no accessibility violations axe can find', async () => {
    await givePrefs();
    setup();
    await expectAccessible();
  }, AXE_TIMEOUT);

  it('keeps the Live TV shortcut on this TV and starts with Guide', async () => {
    vi.stubGlobal('matchMedia', (q: string) => ({ matches: q.includes('pointer: none') }));
    await givePrefs();
    const { patch } = setup();
    const group = within(screen.getByRole('radiogroup', { name: 'Open Live TV On' }));
    expect(group.getByRole('radio', { name: 'Guide' }).getAttribute('aria-checked')).toBe('true');
    fireEvent.click(group.getByRole('radio', { name: 'Channels' }));
    fireEvent.click(group.getByRole('radio', { name: 'Last channel' }));
    expect(localStorage.getItem('reeltinee.liveStart')).toBe('last');
    expect(patch).not.toHaveBeenCalled();
  });

  it('saves the start page, clock and guide category as they are chosen', async () => {
    await givePrefs();
    const { patch } = setup();
    expect(screen.getByRole('radio', { name: 'Home' }).getAttribute('aria-checked')).toBe('true');
    fireEvent.click(screen.getByRole('radio', { name: 'Live TV guide' }));
    expect(patch).toHaveBeenLastCalledWith('/me/preferences', { start_page: 'guide' });
    fireEvent.click(screen.getByRole('radio', { name: '24-hour' }));
    // Sent once the change before it has been answered.
    await waitFor(() => expect(patch).toHaveBeenLastCalledWith('/me/preferences', { clock: '24' }));
    const cat = screen.getByLabelText('Guide opens on') as HTMLSelectElement;
    await waitFor(() => expect(within(cat).getByRole('option', { name: 'News' })).toBeTruthy());
    fireEvent.change(cat, { target: { value: 'src:news' } });
    // Sent once the change before it has been answered.
    await waitFor(() => expect(patch).toHaveBeenLastCalledWith('/me/preferences', { guide_category: 'src:news' }));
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
    // Sent once the change before it has been answered.
    await waitFor(() => expect(patch).toHaveBeenLastCalledWith('/me/preferences', { hidden_channels: ['src:c2'] }));
    fireEvent.click(screen.getByRole('button', { name: 'Show all' }));
    // Sent once the change before it has been answered.
    await waitFor(() => expect(patch).toHaveBeenLastCalledWith('/me/preferences', { hidden_channels: [] }));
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

  it('stars a favorite channel, whether or not favorites come first', async () => {
    await givePrefs();
    const { f, patch } = setup();
    await waitFor(() => expect(screen.getByRole('button', { name: '7 ABC: save' }).getAttribute('aria-pressed')).toBe('true'));
    const cbs = screen.getByRole('button', { name: '2 CBS: save' });
    expect(cbs.getAttribute('aria-pressed')).toBe('false');
    fireEvent.click(cbs);
    expect(cbs.getAttribute('aria-pressed')).toBe('true');
    await waitFor(() => expect(f.calls.at(-1)).toMatchObject({ method: 'PUT', url: '/api/v1/items/src%3Ac2/favorite' }));
    fireEvent.click(screen.getByRole('button', { name: '7 ABC: save' }));
    await waitFor(() => expect(f.calls.at(-1)).toMatchObject({ method: 'DELETE', url: '/api/v1/items/src%3Ac7/favorite' }));
    fireEvent.click(screen.getByRole('switch', { name: 'Saved channels first' }));
    expect(patch).toHaveBeenLastCalledWith('/me/preferences', { favorites_first: false });
    expect(screen.getByRole('button', { name: '2 CBS: save' }).getAttribute('aria-pressed')).toBe('true');
  });
});

describe('Settings, Home rows', () => {
  const names = () => within(screen.getByRole('list', { name: 'Home rows' })).getAllByRole('listitem').map((li) => li.querySelector('span')!.textContent);

  it('lists every row in order with Move and Show/Hide controls, the ends unable to move off the list', async () => {
    await givePrefs();
    setup(true);
    expect(names()).toEqual(['Continue watching', 'Ready for you', 'Games on now', 'Recent channels', 'Saved channels', 'New movies', 'New episodes', 'Because you watched', 'Featured lists', 'Trending movies', 'Trending shows', 'Unfinished shows', 'Your channels', 'Collections', "Top rated you haven't seen", "Today's pick"]);
    expect((screen.getByRole('button', { name: 'Move Continue watching up' }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole('button', { name: "Move Today's pick down" }) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByRole('switch', { name: 'Ready for you: show row' }).getAttribute('aria-checked')).toBe('true');
    expect((screen.getByRole('button', { name: 'Reset to default' }) as HTMLButtonElement).disabled).toBe(true);
  });

  it('moves a row, hides one and saves the whole list each time', async () => {
    await givePrefs();
    const { patch } = setup(true);
    fireEvent.click(screen.getByRole('button', { name: 'Move Continue watching down' }));
    const moved = prefs().home_rows.map((r) => r.id);
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Saved'));
    expect(moved.slice(0, 3)).toEqual(['ready_for_you', 'favorites', 'continue_watching']);
    expect(patch).toHaveBeenLastCalledWith('/me/preferences', { home_rows: expect.arrayContaining([{ id: 'continue_watching', hidden: false }]) });
    await waitFor(() => expect(names().slice(0, 2)).toEqual(['Ready for you', 'Continue watching']));

    fireEvent.click(screen.getByRole('switch', { name: 'Ready for you: show row' }));
    expect(patch.mock.calls.at(-1)![1]).toMatchObject({ home_rows: expect.arrayContaining([{ id: 'ready_for_you', hidden: true }]) });
    await waitFor(() => expect(screen.getByRole('switch', { name: 'Ready for you: show row' }).getAttribute('aria-checked')).toBe('false'));
  });

  it('puts the default order back', async () => {
    await givePrefs({ home_rows: [{ id: 'new_films', hidden: true }, { id: 'favorites', hidden: false }] });
    const { patch } = setup(true);
    fireEvent.click(screen.getByRole('button', { name: 'Reset to default' }));
    expect(patch.mock.calls.at(-1)![1]).toMatchObject({ home_rows: expect.arrayContaining([{ id: 'continue_watching', hidden: false }]) });
    await waitFor(() => expect(names()[0]).toBe('Continue watching'));
    expect(prefs().home_rows).toHaveLength(17);
  });

  it("keeps what another device chose for rows this app doesn't draw, saving the list whole", async () => {
    await givePrefs({
      home_rows: [
        { id: 'trending_shows', hidden: true },
        { id: 'from_a_newer_server', hidden: true },
        { id: 'continue_watching', hidden: false },
        { id: 'ready_for_you', hidden: false },
      ],
    });
    const { patch } = setup(true);
    expect(names()).toEqual(['Trending shows', 'Continue watching', 'Ready for you']);
    expect(screen.queryByText('On Apple TV and iPhone')).toBeNull();
    expect(screen.getByRole('switch', { name: 'Trending shows: show row' }).getAttribute('aria-checked')).toBe('false');
    fireEvent.click(screen.getByRole('switch', { name: 'Ready for you: show row' }));
    expect(patch.mock.calls.at(-1)![1]).toEqual({
      home_rows: [
        { id: 'trending_shows', hidden: true },
        { id: 'from_a_newer_server', hidden: true },
        { id: 'continue_watching', hidden: false },
        { id: 'ready_for_you', hidden: true },
      ],
    });
    await waitFor(() => expect(screen.getByRole('switch', { name: 'Ready for you: show row' }).getAttribute('aria-checked')).toBe('false'));
    // Moving skips the row it can't name, which keeps its place.
    fireEvent.click(screen.getByRole('button', { name: 'Move Trending shows down' }));
    expect((patch.mock.calls.at(-1)![1] as { home_rows: { id: string }[] }).home_rows.map((r) => r.id)).toEqual(['continue_watching', 'from_a_newer_server', 'trending_shows', 'ready_for_you']);
  });

  it('hides, moves and resets guide categories, all saved as one list', async () => {
    await givePrefs({ guide_categories: [] });
    const all = [
      { id: 'src:sports', kind: 'channel', name: 'Sports', items: 3, source, hidden: false },
      { id: 'src:news', kind: 'channel', name: 'News', items: 2, source, hidden: false },
    ];
    const f = routedFetch({
      'GET /api/v1/categories': (c) => json(200, { categories: c.url.includes('all=true') ? all : all.slice(0, 1) }),
      'GET /api/v1/channels': () => json(200, { items: CHANNELS }),
      'GET /api/v1/home': () => json(200, { rows: [] }),
    });
    const patch = vi.spyOn(api, 'patch').mockImplementation(async (_p, body) => ({ ...prefs(), ...(body as object) }));
    render(<LiveSection client={f.client} />);
    const list = await screen.findByRole('list', { name: 'Guide categories' });
    // Nothing saved yet: by name, as the guide lists them.
    expect(within(list).getAllByRole('listitem').map((li) => li.querySelector('span')!.textContent)).toEqual(['News', 'Sports']);
    fireEvent.click(within(list).getByRole('button', { name: 'Move Sports to the top' }));
    await waitFor(() => expect(patch).toHaveBeenLastCalledWith('/me/preferences', {
      guide_categories: [
        { id: 'src:sports', hidden: false },
        { id: 'src:news', hidden: false },
      ],
    }));
    fireEvent.click(within(list).getByRole('switch', { name: 'News: show in the guide' }));
    await waitFor(() => expect(patch).toHaveBeenLastCalledWith('/me/preferences', {
      guide_categories: [
        { id: 'src:sports', hidden: false },
        { id: 'src:news', hidden: true },
      ],
    }));
    await waitFor(() => expect(screen.getByText('1 category hidden')).toBeTruthy());
    fireEvent.click(within(screen.getByRole('region', { name: 'Guide categories' })).getByRole('button', { name: 'Reset to default' }));
    await waitFor(() => expect(patch).toHaveBeenLastCalledWith('/me/preferences', { guide_categories: [] }));
  });

  it('has no guide categories editor on a server without the preference', async () => {
    await givePrefs();
    setup();
    await waitFor(() => expect(rowOf('CBS')).toBeTruthy());
    expect(screen.queryByRole('list', { name: 'Guide categories' })).toBeNull();
  });
});
