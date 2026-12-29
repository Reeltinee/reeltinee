import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, expect, it, vi } from 'vitest';
import type { ComponentChildren } from 'preact';
import { SessionContext } from '../lib/session';
import { json, routedFetch } from '../test/fakes';
import { fixtures } from '../test/profiles';
import { PlayerFrame } from './PlayerFrame';
import { ProfilePicker } from './Profiles';
import { SwitchCover } from './SwitchCover';
import { TrailerDialog } from './Trailer';

afterEach(cleanup);

it('owns the pointer gesture, snaps to a corner, expands on tap and stops at the edge', () => {
  const expand = vi.fn(), stop = vi.fn();
  render(<PlayerFrame small minimize={vi.fn()} expand={expand} stop={stop}><video /></PlayerFrame>);
  const handle = screen.getByRole('button', { name: 'Expand player' });
  handle.setPointerCapture = vi.fn();
  handle.hasPointerCapture = () => true;
  function drag(x: number, y: number, pointerType = 'mouse') {
    expect(fireEvent.pointerDown(handle, { pointerType, pointerId: 1, clientX: 300, clientY: 500, cancelable: true })).toBe(pointerType === 'touch');
    fireEvent.pointerMove(handle, { pointerId: 1, clientX: x, clientY: y });
    fireEvent.pointerUp(handle, { pointerId: 1, clientX: x, clientY: y });
  }
  drag(50, 50);
  fireEvent.click(handle, { detail: 1 });
  expect(handle.parentElement?.classList.contains('left')).toBe(true);
  expect(handle.parentElement?.classList.contains('top')).toBe(true);
  expect(expand).not.toHaveBeenCalled();
  expect(stop).not.toHaveBeenCalled();
  drag(300, 500, 'touch');
  expect(expand).not.toHaveBeenCalled();
  fireEvent.click(handle, { detail: 1 });
  expect(expand).toHaveBeenCalledOnce();
  drag(2, 100);
  expect(stop).toHaveBeenCalledOnce();
});

function setup() {
  const stop = vi.fn();
  const view = (surface?: ComponentChildren) => <div>
    <PlayerFrame small expand={vi.fn()} minimize={vi.fn()} stop={stop}>
      <video />
    </PlayerFrame>
    {surface}
  </div>;
  const { rerender } = render(view());
  return { stop, open: (surface: ComponentChildren) => rerender(view(surface)) };
}

it('keeps playing through menus, ordinary dialogs and native sheets', async () => {
  const { stop, open } = setup();
  open(<div><div role="menu" /><div role="dialog" /><dialog open /></div>);
  // Let the mutation observer run before checking that nothing stopped.
  await Promise.resolve();
  expect(stop).not.toHaveBeenCalled();
});

it.each(['trailer', 'picker', 'switch', 'player'])('stops only once for the %s surface', async (surface) => {
  const { stop, open } = setup();
  const f = routedFetch({ 'GET /api/v1/profiles': () => json(200, fixtures.profiles()) });
  if (surface === 'trailer') open(<div><TrailerDialog title="Movie" id="fixture" onClose={vi.fn()} /></div>);
  if (surface === 'picker') open(
    <SessionContext.Provider value={{ me: fixtures.meGrownUp(), server: fixtures.server(), setMe: vi.fn(), signOut: vi.fn() }}>
      <ProfilePicker client={f.client} onDone={vi.fn()} />
    </SessionContext.Provider>,
  );
  if (surface === 'switch') open(<SwitchCover cover={null} />);
  if (surface === 'player') open(<PlayerFrame small={false} minimize={vi.fn()} expand={vi.fn()} stop={vi.fn()}><video /></PlayerFrame>);
  await waitFor(() => expect(stop).toHaveBeenCalledOnce());
});

it('lets Back leave a loading channel before the player owns the remote', () => {
  const stop = vi.fn();
  const view = (loading: boolean) => <PlayerFrame small={false} minimize={vi.fn()} expand={vi.fn()} stop={stop}>
    {loading ? <div data-tuning="" /> : <div class="watch-player" />}
  </PlayerFrame>;
  const { rerender } = render(view(true));
  fireEvent.keyDown(document.body, { key: 'Escape' });
  expect(stop).toHaveBeenCalledOnce();
  rerender(view(false));
  fireEvent.keyDown(document.body, { key: 'Escape' });
  expect(stop).toHaveBeenCalledOnce();
});
