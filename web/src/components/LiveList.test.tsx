import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { json, routedFetch } from '../test/fakes';
import { LiveList } from './LiveList';

const channel = (ref: string) => ({
  kind: 'channel' as const, ref, title: 'Channel ' + ref, number: 1,
  source: { id: 'src', name: 'Tuner', kind: 'hdhr' as const },
});

function setup(routes: Parameters<typeof routedFetch>[0], upright = false) {
  const f = routedFetch({
    'GET /api/v1/favorites': () => json(200, { items: [] }),
    'GET /api/v1/channels/now': () => json(200, { channels: {} }),
    ...routes,
  });
  const view = render(<LiveList client={f.client} item="A" title="Channel A"
    info={upright ? { channel: channel('A'), now: null, next: null } : null}
    upright={upright} guide={false} setGuide={vi.fn()} recordings={false}
    close={vi.fn()} leave={vi.fn()} controls={vi.fn()} />);
  return { ...view, calls: f.calls };
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe('Live channel list', () => {
  it('keeps a usable toolbar on an empty lineup', async () => {
    const { calls } = setup({ 'GET /api/v1/channels': () => json(200, { items: [] }) });
    await screen.findByText('No channels available.');
    expect(calls.find(c => c.url.startsWith('/api/v1/channels?'))?.url).toContain('sort=number');
    expect(document.activeElement).toBe(screen.getByRole('link', { name: 'Guide' }));
  });

  it.each(['wait', 'focus', 'scroll'])('handles a late playing row after %s', async (action) => {
    let answer!: (r: Response) => void;
    const loading = new Promise<Response>((resolve) => { answer = resolve; });
    const { container } = setup({ 'GET /api/v1/channels': () => loading });
    const guide = screen.getByRole('link', { name: 'Guide' });
    expect(document.activeElement).toBe(guide);
    const stop = screen.getByRole('button', { name: 'Leave live TV' });
    if (action === 'focus') stop.focus();
    if (action === 'scroll') fireEvent.scroll(container.querySelector('.watch-rows')!);
    answer(json(200, { items: [channel('B'), channel('A')] }));
    const row = await screen.findByRole('link', { name: /Channel A/ });
    expect(document.activeElement).toBe(action === 'wait' ? row : action === 'focus' ? stop : guide);
  });

  it('keeps the scroll position and in-flight programs on a page append', async () => {
    let more!: () => void;
    vi.stubGlobal('IntersectionObserver', class {
      constructor(callback: (entries: { isIntersecting: boolean }[]) => void) {
        more = () => callback([{ isIntersecting: true }]);
      }
      observe() {}
      disconnect() {}
    });
    let answer!: (r: Response) => void;
    const loading = new Promise<Response>((resolve) => { answer = resolve; });
    const { calls } = setup({
      'GET /api/v1/channels': ({ url }) => json(200, url.includes('cursor=')
        ? { items: [channel('B')] } : { items: [channel('A')], next: 'second' }),
      'GET /api/v1/channels/now': ({ url }) => url.endsWith('=A') ? loading : json(200, { channels: {} }),
    });
    const playing = await screen.findByRole('link', { name: /Channel A/ });
    const scroll = vi.fn();
    playing.scrollIntoView = scroll;
    act(more);
    await screen.findByRole('link', { name: /Channel B/ });
    answer(json(200, { channels: { A: { channel: channel('A'), now: { title: 'News', start: '2026-01-01', stop: '2026-01-02' } } } }));
    await screen.findByText('News');
    await waitFor(() => expect(calls.filter((c) => c.url.includes('/channels/now')).map((c) => c.url.split('refs=')[1])).toEqual(['A', 'B']));
    expect(scroll).not.toHaveBeenCalled();
    expect(document.activeElement).toBe(playing);
  });

  it('labels missing program data in the summary and row', async () => {
    setup({ 'GET /api/v1/channels': () => json(200, { items: [channel('A')] }) }, true);
    await screen.findByRole('link', { name: /Channel A/ });
    expect(screen.getAllByText('No program info')).toHaveLength(2);
  });
});
