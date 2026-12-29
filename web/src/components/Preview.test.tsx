import { act, cleanup, render, screen } from '@testing-library/preact';
import { afterEach, expect, it, vi } from 'vitest';
import { json, routedFetch } from '../test/fakes';
import { Preview } from './Preview';

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

it('mounts the preview only while its panel fits', async () => {
  const media = Object.assign(new EventTarget(), { matches: true });
  vi.stubGlobal('matchMedia', () => media);
  const f = routedFetch({ 'GET /api/v1/items/w': () => json(200, { ref: 'w', title: 'Film', overview: 'Wide' }) });
  vi.stubGlobal('fetch', f.fetch);
  const { container } = render(<div><a class="card" href="/movies/w">Film</a><Preview /></div>);
  expect(container.querySelector('.preview')).toBeNull();
  expect(f.calls).toHaveLength(0);
  media.matches = false;
  act(() => { media.dispatchEvent(new Event('change')); });
  await screen.findByText('Wide');
  media.matches = true;
  act(() => { media.dispatchEvent(new Event('change')); });
  expect(container.querySelector('.preview')).toBeNull();
});

it('names the focused poster immediately, while loading and after failure', async () => {
  let finish!: (response: Response) => void;
  const f = routedFetch({
    'GET /api/v1/items/a': () => json(200, { ref: 'a', title: 'Previous', overview: 'Old story' }),
    'GET /api/v1/items/b': () => new Promise((resolve) => { finish = resolve; }),
  });
  vi.stubGlobal('fetch', f.fetch);
  const { container } = render(<div>
    <a class="card" href="/movies/a"><span class="card-picture" /><span class="card-title">Previous</span></a>
    <a class="card" href="/series/b"><span class="card-picture" /><span class="card-title">Second</span></a>
    <Preview />
  </div>);
  const panel = container.querySelector('.preview')!;
  expect(panel.textContent).toBe('Previous');
  await screen.findByText('Old story');
  act(() => container.querySelectorAll('a')[1]!.focus());
  expect(panel.textContent).toBe('Second');
  expect(finish).toBeUndefined();
  await vi.waitFor(() => expect(finish).toBeDefined());
  expect(panel.textContent).toBe('Second');
  finish(json(503, { error: 'busy' }));
  await screen.findByText("Couldn't load details");
  expect(panel.querySelector('.display')?.textContent).toBe('Second');
  expect(screen.queryByText('Old story')).toBeNull();
});

it('names direct-play posters and wide cards without fetching skipped titles', async () => {
  const f = routedFetch({
    'GET /api/v1/items/show': () => json(200, { ref: 'show', title: 'Matinees', overview: 'New story' }),
  });
  vi.stubGlobal('fetch', f.fetch);
  const { container } = render(<div>
    <a class="card" href="/movies/a"><span class="card-picture" /><span class="card-title">Previous</span></a>
    <a class="card" href="/play/ep"><span class="card-picture" /><span class="card-title">S2 E3 · Spring</span></a>
    <a class="card" href="/series/show"><span class="aspect-video" /><span class="card-title">Matinees</span></a>
    <Preview />
  </div>);
  const panel = container.querySelector('.preview')!;
  const [, episode, wide] = container.querySelectorAll('a');
  act(() => episode!.focus());
  expect(panel.textContent).toBe('S2 E3 · Spring');
  act(() => wide!.focus());
  expect(panel.textContent).toBe('Matinees');
  await screen.findByText('New story');
  expect(f.calls).toHaveLength(1);
  expect(wide!.textContent).toBe('Matinees');
});
