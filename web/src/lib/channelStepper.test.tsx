import { act, cleanup, fireEvent, render, screen } from '@testing-library/preact';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { Client } from '../api/client';
import { json, routedFetch } from '../test/fakes';
import { useChannelStepper } from './channelStepper';
import { channelOrder, setChannelOrder, setLineup } from './guide';

function Remote({ client, channel = 'one' }: { client: Client; channel?: string }) {
  const { step, failed, retry } = useChannelStepper(channel, client);
  return <>
    <div data-tuning="" />
    <button onClick={() => step(1)}>Next</button>
    {failed && <button onClick={retry}>Retry</button>}
  </>;
}

beforeEach(() => {
  vi.useFakeTimers();
  history.replaceState(null, '', '/play/one');
  setChannelOrder(['one']);
});
afterEach(() => {
  cleanup();
  setChannelOrder([]);
  vi.useRealTimers();
});
const page = () => json(200, { items: ['one', 'two'].map(ref => ({ kind: 'channel', ref })) });
const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });

it('never skips a pending tune with an arrow key', async () => {
  setChannelOrder(['one', 'two', 'three']);
  render(<Remote client={routedFetch({}).client} />);
  for (const key of ['ArrowUp', 'ArrowDown']) {
    fireEvent.keyDown(window, { key });
    await advance(300);
    expect(location.pathname).toBe('/play/one');
  }
});

it.each([500, 2100])('holds a channel key during a lookup for at most two seconds (%i ms)', async delay => {
  let reply!: (r: Response) => void;
  const f = routedFetch({ 'GET /api/v1/channels': () => new Promise(resolve => { reply = resolve; }) });
  render(<Remote client={f.client} />);
  fireEvent.keyDown(window, { key: 'PageUp' });
  await advance(delay);
  reply(page());
  await advance(300);
  expect(location.pathname).toBe(delay < 2000 ? '/play/two' : '/play/one');
});

it('offers retry on a failed lineup and drops the old direction', async () => {
  let n = 0;
  const f = routedFetch({ 'GET /api/v1/channels': () => ++n === 1 ? json(500, {}) : page() });
  render(<Remote client={f.client} />);
  fireEvent.click(screen.getByText('Next'));
  await advance(20);
  fireEvent.click(screen.getByText('Retry'));
  await advance(300);
  expect(location.pathname).toBe('/play/one');
  fireEvent.click(screen.getByText('Next'));
  await advance(300);
  expect(location.pathname).toBe('/play/two');
});

function station(ref: string) {
  return { ref, kind: 'channel' as const, title: ref, source: { id: 'tv', name: 'TV', kind: 'm3u' } };
}

it.each([500, 2200])('wraps only at the end of Saved and expires a slow boundary press (%i ms)', async delay => {
  setLineup([station('one'), station('two')], { kind: 'saved', cursor: 'next' });
  let reply!: (r: Response) => void;
  const f = routedFetch({ 'GET /api/v1/favorites': () => new Promise(resolve => { reply = resolve; }) });
  render(<Remote client={f.client} />);
  fireEvent.keyDown(window, { key: 'PageDown' });
  await advance(delay);
  expect(location.pathname).toBe('/play/one');
  expect(f.calls[0]?.url).toContain('kind=channel');
  expect(f.calls[0]?.url).toContain('cursor=next');
  reply(json(200, { items: [station('last')] }));
  await advance(300);
  expect(location.pathname).toBe(delay < 2000 ? '/play/last' : '/play/one');
});

it.each([false, true])('continues the Guide in its original order (saved only %s)', async savedOnly => {
  const favorites = new Set(['one', 'three']);
  setLineup((savedOnly ? ['one'] : ['one', 'two']).map(station), {
    kind: 'guide', category: 'films', from: 0, to: 3600000, limit: 100,
    favorites, savedOnly, cursor: 'more',
  });
  let reply!: (r: Response) => void;
  const f = routedFetch({ 'GET /api/v1/guide': () => new Promise(resolve => { reply = resolve; }) });
  render(<Remote client={f.client} />);
  fireEvent.click(screen.getByText('Next'));
  await advance(400);
  expect(location.pathname).toBe('/play/one');
  expect(f.calls[0]?.url).toContain('category=films');
  expect(f.calls[0]?.url).toContain('cursor=more');
  reply(json(200, { channels: ['three', 'four'].map(ref => ({ channel: station(ref) })) }));
  await advance(300);
  expect(location.pathname).toBe('/play/three');
  expect(channelOrder()).toEqual(savedOnly ? ['one', 'three'] : ['one', 'three', 'two', 'four']);
});

it('keeps a page in flight across an interior channel change', async () => {
  setLineup([station('one'), station('two')], { kind: 'channels', cursor: 'more' });
  let reply!: (r: Response) => void;
  const f = routedFetch({ 'GET /api/v1/channels': () => new Promise(resolve => { reply = resolve; }) });
  const view = render(<Remote client={f.client} />);
  fireEvent.click(screen.getByText('Next'));
  await advance(300);
  expect(location.pathname).toBe('/play/two');
  view.rerender(<Remote client={f.client} channel="two" />);
  fireEvent.click(screen.getByText('Next'));
  await advance(300);
  expect(location.pathname).toBe('/play/two');
  reply(json(200, { items: [station('three')] }));
  await advance(300);
  expect(f.calls).toHaveLength(1);
  expect(location.pathname).toBe('/play/three');
});

it('uses guide order for a direct tune and keeps it across pages', async () => {
  const f = routedFetch({ 'GET /api/v1/channels': ({ url }) => {
    const sorted = url.includes('sort=number');
    return json(200, url.includes('cursor=more')
      ? { items: [station(sorted ? 'three' : 'two')] }
      : { items: [station('one'), station(sorted ? 'two' : 'three')], next: 'more' });
  } });
  render(<Remote client={f.client} />);
  fireEvent.keyDown(window, { key: 'PageUp' });
  await advance(300);
  expect(channelOrder()).toEqual(['one', 'two', 'three']);
  expect(location.pathname).toBe('/play/two');
});

it('waits for a saved neighbor between two earlier results without adding unsaved channels', async () => {
  const numbered = (number: number) => ({ ...station(String(number)), number });
  setLineup([numbered(104), numbered(107)], { kind: 'saved', cursor: 'more' });
  let reply!: (r: Response) => void;
  const f = routedFetch({ 'GET /api/v1/favorites': () => new Promise(resolve => { reply = resolve; }) });
  render(<Remote client={f.client} channel="104" />);
  fireEvent.keyDown(window, { key: 'PageUp' });
  await advance(250);
  expect(location.pathname).toBe('/play/one');
  reply(json(200, { items: [numbered(105)] }));
  await advance(300);
  expect(channelOrder()).toEqual(['104', '105', '107']);
  expect(location.pathname).toBe('/play/105');
});
