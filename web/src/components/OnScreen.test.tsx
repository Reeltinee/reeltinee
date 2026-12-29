import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { OnScreen as Timeline } from '../api/types';
import type { PictureCue } from '../lib/vtt';
import { json, routedFetch, ticket } from '../test/fakes';
import { KEEP_CLEAR, OnScreen, peopleAt, subtitleAtTop } from './OnScreen';

afterEach(() => act(() => cleanup()));

const timeline: Timeline = {
  people: [
    { name: 'Cary Grant', role: 'Peter Joshua', kind: 'actor', image: '/api/v1/images/cary' },
    { name: 'Audrey Hepburn', role: 'Regina Lampert', kind: 'actor' },
    { name: 'James Coburn', kind: 'actor' },
  ],
  scenes: [
    { start_ms: 0, end_ms: 29_029, people: [2] },
    { start_ms: 29_029, end_ms: 40_040, people: [0, 1] },
    { start_ms: 60_000, end_ms: 70_000, people: [1, 7] },
  ],
};
const names = () => screen.queryAllByRole('listitem').map((li) => li.textContent);

describe('peopleAt', () => {
  it('gives the scene from its start up to its end, and nobody between scenes', () => {
    const at = (ms: number) => peopleAt(timeline, ms).map((p) => p.name);
    expect(at(0)).toEqual(['James Coburn']);
    expect(at(29_028)).toEqual(['James Coburn']);
    expect(at(29_029)).toEqual(['Cary Grant', 'Audrey Hepburn']);
    expect(at(40_040)).toEqual([]);
    expect(at(65_000)).toEqual(['Audrey Hepburn']);
  });
});

describe('subtitleAtTop', () => {
  const cue = (y: number) => ({ y, canvas_height: 1080 }) as PictureCue;
  const video = (line: number | 'auto', snapToLines = true, mode = 'showing') =>
    ({ textTracks: [{ mode, activeCues: [{ line, snapToLines }] }] }) as unknown as HTMLVideoElement;
  it('tells a subtitle in the upper half from one below', () => {
    expect(subtitleAtTop(null, null)).toBe(false);
    expect(subtitleAtTop(null, cue(80))).toBe(true);
    expect(subtitleAtTop(null, cue(900))).toBe(false);
    expect(subtitleAtTop(video('auto'), null)).toBe(false);
    expect(subtitleAtTop(video(0), null)).toBe(true);
    expect(subtitleAtTop(video(-2), null)).toBe(false);
    expect(subtitleAtTop(video(10, false), null)).toBe(true);
    expect(subtitleAtTop(video(90, false), null)).toBe(false);
    expect(subtitleAtTop(video(0, true, 'hidden'), null)).toBe(false);
  });
});

describe('OnScreen', () => {
  const route = 'GET /api/v1/playback/t1/on-screen';

  it('asks once per ticket and shows who is in the scene, with nothing to focus', async () => {
    const f = routedFetch({ [route]: () => json(200, timeline), 'GET /api/v1/playback/t2/on-screen': () => json(200, { people: [], scenes: [] }), 'GET /api/v1/playback/t3/on-screen': () => json(200, timeline) });
    const t1 = ticket({ on_screen: true });
    const r = render(<OnScreen ticket={t1} ms={30_000} show client={f.client} />);
    await waitFor(() => expect(names()).toEqual(['CCary GrantPeter Joshua', 'AAudrey HepburnRegina Lampert']));
    expect(r.container.querySelector('button, a, [tabindex]')).toBeNull();
    // A photo that can't be had leaves the initial, and isn't asked for at the next scene.
    fireEvent.error(r.container.querySelector('img')!);
    expect(r.container.querySelector('img')).toBeNull();
    r.rerender(<OnScreen ticket={t1} ms={0} show client={f.client} />);
    r.rerender(<OnScreen ticket={t1} ms={30_000} show client={f.client} />);
    expect(names()[0]).toBe('CCary GrantPeter Joshua');
    expect(r.container.querySelector('img')).toBeNull();

    r.rerender(<OnScreen ticket={t1} ms={30_000} show={false} client={f.client} />);
    expect(names()).toEqual([]);
    r.rerender(<OnScreen ticket={t1} ms={50_000} show client={f.client} />);
    expect(names()).toEqual([]);
    r.rerender(<OnScreen ticket={t1} ms={0} show client={f.client} />);
    expect(names()).toEqual(['JJames Coburn']);
    expect(f.calls).toHaveLength(1);

    // Another ticket: the old timeline goes at once.
    r.rerender(<OnScreen ticket={ticket({ id: 't2', on_screen: true })} ms={0} show client={f.client} />);
    expect(names()).toEqual([]);
    await waitFor(() => expect(f.calls).toHaveLength(2));
    expect(names()).toEqual([]);

    // The next play asks for the photo again: it may have been a passing fault.
    r.rerender(<OnScreen ticket={ticket({ id: 't3', on_screen: true })} ms={30_000} show client={f.client} />);
    await waitFor(() => expect(names()).toHaveLength(2));
    expect(r.container.querySelector('img')).not.toBeNull();
  });

  it('shows the cast under its heading when there are no scenes, whatever the time', async () => {
    const cast = Array.from({ length: 9 }, (_, i) => ({ name: `Actor ${i}`, kind: 'actor' as const }));
    const f = routedFetch({ [route]: () => json(200, { people: [], scenes: [], cast }) });
    const t1 = ticket({ on_screen: true });
    const r = render(<OnScreen ticket={t1} ms={0} show client={f.client} />);
    const row = await screen.findByRole('list', { name: 'Cast' });
    expect(row.textContent).toMatch(/^CastA/);
    expect(names()).toHaveLength(6);
    expect(row.className).toContain('max-h-11');
    r.rerender(<OnScreen ticket={t1} ms={9_000_000} show client={f.client} />);
    expect(names()).toHaveLength(6);
    r.rerender(<OnScreen ticket={t1} ms={0} show={false} client={f.client} />);
    expect(screen.queryByTestId('on-screen')).toBeNull();
  });

  it('never shows the cast between the scenes of a title that has them', async () => {
    const f = routedFetch({ [route]: () => json(200, { ...timeline, cast: [{ name: 'X', kind: 'actor' }] }) });
    const r = render(<OnScreen ticket={ticket({ on_screen: true })} ms={0} show client={f.client} />);
    await waitFor(() => expect(names()).toHaveLength(1));
    expect(screen.getByRole('list', { name: 'On screen now' }).textContent).not.toContain('Cast');
    r.rerender(<OnScreen ticket={ticket({ on_screen: true })} ms={50_000} show client={f.client} />);
    expect(screen.queryByTestId('on-screen')).toBeNull();
  });

  it('asks nothing when the ticket has no on_screen, and shows nothing when the answer fails', async () => {
    const f = routedFetch({ [route]: () => json(502, { error: { code: 'source_unavailable', message: 'x' } }) });
    const r = render(<OnScreen ticket={ticket()} ms={0} show client={f.client} />);
    expect(f.calls).toHaveLength(0);
    r.rerender(<OnScreen ticket={ticket({ on_screen: true })} ms={0} show client={f.client} />);
    await waitFor(() => expect(f.calls).toHaveLength(1));
    await act(async () => {});
    expect(screen.queryByTestId('on-screen')).toBeNull();
  });

  it('hides at once for a subtitle of the video that shows at the top, and for a burned-in one', async () => {
    const f = routedFetch({ [route]: () => json(200, timeline) });
    const track = Object.assign(new EventTarget(), { mode: 'showing', activeCues: [] as unknown[] });
    const video = { textTracks: Object.assign(new EventTarget(), { length: 1, 0: track }) } as unknown as HTMLVideoElement;
    const t1 = ticket({ on_screen: true });
    const r = render(<OnScreen ticket={t1} ms={0} show video={video} client={f.client} />);
    await waitFor(() => expect(names()).toHaveLength(1));
    track.activeCues = [{ line: 0, snapToLines: true }];
    act(() => void track.dispatchEvent(new Event('cuechange')));
    expect(names()).toEqual([]);
    track.activeCues = [];
    act(() => void track.dispatchEvent(new Event('cuechange')));
    expect(names()).toHaveLength(1);
    const burned = { ...t1, tracks: { audio: [], subtitles: [{ index: 2, language: 'en', label: 'English', delivery: 'burn-in', selected: true }] } };
    r.rerender(<OnScreen ticket={burned as never} ms={0} show video={video} client={f.client} />);
    expect(names()).toEqual([]);
  });

  it('is invisible while it would touch what must stay clear', async () => {
    const f = routedFetch({ [route]: () => json(200, timeline) });
    const t1 = ticket({ on_screen: true });
    let subtitleTop = 200;
    vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (this: Element) {
      const top = this.hasAttribute('data-keep-clear') ? subtitleTop : 70;
      return { left: 0, right: 300, top, bottom: top + 44 } as DOMRect;
    });
    const page = () => (
      <div role="region">
        <p {...KEEP_CLEAR} />
        <OnScreen ticket={t1} ms={0} show client={f.client} />
      </div>
    );
    const r = render(page());
    expect((await screen.findByTestId('on-screen')).style.visibility).toBe('');
    subtitleTop = 100;
    r.rerender(page());
    expect(screen.getByTestId('on-screen').style.visibility).toBe('hidden');
    subtitleTop = 200;
    r.rerender(page());
    expect(screen.getByTestId('on-screen').style.visibility).toBe('');
    vi.restoreAllMocks();
  });
});
