import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, expect, it, vi } from 'vitest';
import { channelOrder, MINUTE, setChannelOrder } from '../lib/guide';
import { forgetPrefs } from '../lib/prefs';
import { json, routedFetch } from '../test/fakes';
import { givePrefs } from '../test/prefs';
import { BROWSE_MS, MiniGuide } from './MiniGuide';

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  setChannelOrder([]);
  forgetPrefs();
  localStorage.clear();
});

function setup(direction: -1 | 1) {
  const now = Date.now();
  const time = (n: number) => new Date(now + n * MINUTE).toISOString();
  const guide = (ref: string) => ({
    channel: { ref, kind: 'channel', title: 'Station ' + ref },
    programmes: [
      { title: 'Now on ' + ref, start: time(-20), stop: time(20) },
      { title: 'Later on ' + ref, start: time(20), stop: time(110) },
      { title: 'Beyond the window', start: time(180), stop: time(240) },
    ],
  });
  const f = routedFetch({
    'GET /api/v1/categories': () => json(200, { categories: [] }),
    'GET /api/v1/favorites': () => json(200, { items: [{ kind: 'channel', ref: 'c' }] }),
    'GET /api/v1/guide': c => json(200, c.url.includes('cursor=more')
      ? { channels: ['a', 'c', 'd'].map(guide) } : { channels: ['b', 'hidden'].map(guide), next: 'more' }),
  });
  setChannelOrder(['a', 'b', 'hidden', 'c', 'd']);
  const watch = vi.fn(), close = vi.fn();
  render(<MiniGuide item="b" direction={direction} client={f.client} watch={watch} close={close} />);
  return { watch, close };
}

const press = (key: string) => fireEvent.keyDown(document.activeElement!, { key });

it('uses three visible channels in lineup order and carries the selected time between them', async () => {
  await givePrefs({ hidden_channels: ['hidden'] });
  const { watch, close } = setup(1);
  await waitFor(() => expect(document.activeElement?.textContent).toContain('Now on c'));
  const rows = document.querySelectorAll('.mini-row');
  expect(Array.from(rows, row => row.querySelector('.mini-station')?.textContent)).toEqual(['Station b', 'Station c', 'Station d']);
  press('ArrowRight');
  expect(document.activeElement?.textContent).toContain('Later on c');
  press('ArrowRight');
  expect(screen.queryByText('Beyond the window')).toBeNull();
  press('ArrowUp');
  expect(document.activeElement?.textContent).toContain('Later on b');
  press('ArrowLeft');
  press('ArrowUp');
  expect(document.activeElement?.textContent).toContain('Now on a');
  expect(watch).not.toHaveBeenCalled();
  press('Select');
  expect(watch).toHaveBeenCalledWith('a');
  expect(close).not.toHaveBeenCalled();
});

it('starts one row above and times out only after fifteen seconds without input', async () => {
  vi.useFakeTimers();
  const { watch, close } = setup(-1);
  // Flush the first response, then the page containing the channel above.
  await act(async () => { await vi.advanceTimersByTimeAsync(500); });
  await act(async () => { await vi.advanceTimersByTimeAsync(500); });
  expect(document.activeElement?.textContent).toContain('Now on a');
  press('ArrowRight');
  await act(async () => { await vi.advanceTimersByTimeAsync(BROWSE_MS - 1); });
  expect(close).not.toHaveBeenCalled();
  await act(async () => { await vi.advanceTimersByTimeAsync(1); });
  expect(close).toHaveBeenCalledOnce();
  expect(watch).not.toHaveBeenCalled();
});

it('opens groups above the first row without changing the playing order until Select', async () => {
  const { watch } = setup(-1);
  await waitFor(() => expect(document.activeElement?.textContent).toContain('Now on a'));
  const order = channelOrder();
  press('ArrowUp');
  expect(document.activeElement?.textContent).toBe('Current list');
  press('ArrowRight');
  press('ArrowRight');
  expect(document.activeElement?.textContent).toBe('Saved');
  press('Enter');
  await waitFor(() => expect(document.querySelector('.mini-station')?.textContent).toBe('Station c'));
  expect(channelOrder()).toEqual(order);
  expect(watch).not.toHaveBeenCalled();
  press('ArrowDown');
  press('Enter');
  expect(watch).toHaveBeenCalledWith('c');
  expect(channelOrder()).toEqual(['c']);
});
