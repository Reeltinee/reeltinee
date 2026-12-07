import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { FakeHls, FakeVideo, FakeVTTCue, json, noContent, routedFetch, ticket } from '../test/fakes';
import { PlaybackController } from './player';

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal('VTTCue', FakeVTTCue);
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const FILE = 'WEBVTT\n\n00:10.000 --> 00:12.000\nOne\n\n00:20.000 --> 00:21.000\nTwo\n\n';

/** A remux ticket with an English WebVTT subtitle (and a burned-in one), asked for from the start. */
function setup(over: { subtitle?: number; subtitleOffset?: number } = {}) {
  const t = ticket({
    method: 'remux',
    url: '/api/v1/playback/t1/master.m3u8?exp=9&sig=s',
    tracks: {
      audio: [],
      subtitles: [
        { index: 3, label: 'English', language: 'eng', delivery: 'webvtt', url: '/api/v1/playback/t1/sub0.vtt?exp=9&sig=s', selected: true },
        { index: 4, label: 'French', language: 'fre', delivery: 'burn-in' },
      ],
    },
  });
  const f = routedFetch({
    'POST /api/v1/playback': () => json(201, t),
    'DELETE /api/v1/playback/*': () => noContent(),
    'GET /api/v1/playback/*': () => new Response(FILE, { status: 200 }),
  });
  const v = new FakeVideo();
  const c = new PlaybackController(v.asVideo(), {
    item: 'src:m1',
    startMs: 0,
    client: f.client,
    profile: 'chrome',
    loadHls: async () => FakeHls.asClass(),
    subtitle: 3,
    ...over,
  });
  return { c, v, f };
}

describe('PlaybackController, subtitle timing', () => {
  it('places a TextTrack subtitle again when the timing changes, from the cues it read once', async () => {
    const { c, v } = setup();
    await c.start();
    await vi.advanceTimersByTimeAsync(0);
    const tt = v.textTracks[0]!;
    expect(tt.cues.map((x) => [x.startTime, x.endTime])).toEqual([[10, 12], [20, 21]]);
    expect(c.canOffsetSubtitle()).toBe(true);

    c.setSubtitleOffset(1.5);
    expect(c.subtitleOffset()).toBe(1.5);
    expect(tt.cues.map((x) => [x.startTime, x.endTime])).toEqual([[11.5, 13.5], [21.5, 22.5]]);
    c.setSubtitleOffset(-10.5);
    // The first cue starts before the video does; it is shown from 0. The second moves by the whole offset.
    expect(tt.cues.map((x) => [x.startTime, x.endTime, x.text])).toEqual([[0, 1.5, 'One'], [9.5, 10.5, 'Two']]);
    c.setSubtitleOffset(-30);
    expect(tt.cues).toEqual([]);
    c.setSubtitleOffset(0);
    expect(tt.cues.map((x) => x.startTime)).toEqual([10, 20]);
    await c.stop();
  });

  it('starts with the timing it is given, and offers none for a burned-in subtitle', async () => {
    const { c, v } = setup({ subtitleOffset: 2 });
    await c.start();
    await vi.advanceTimersByTimeAsync(0);
    expect(v.textTracks[0]!.cues.map((x) => x.startTime)).toEqual([12, 22]);
    expect(c.canOffsetSubtitle()).toBe(true);
    c.setSubtitle(null);
    expect(c.canOffsetSubtitle()).toBe(false);
    await c.stop();
  });
});

describe('PlaybackController, restartWithSubtitles', () => {
  it('plays again with a new ticket, asking for the subtitles in the language', async () => {
    const { c, f } = setup();
    await c.start();
    await vi.advanceTimersByTimeAsync(0);
    c.restartWithSubtitles('spa');
    await vi.advanceTimersByTimeAsync(0);
    const posts = f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback');
    expect(posts).toHaveLength(2);
    expect(posts[1]!.body).toMatchObject({ item: 'src:m1', subtitle_language: 'spa' });
    expect(posts[1]!.body).not.toHaveProperty('subtitle');
    await c.stop();
  });
});

describe('PlaybackController, a subtitle just downloaded', () => {
  it("shows the newest external file in the language from the next ticket, and asks for no index", async () => {
    const track = (index: number, language: string, external: boolean, selected = false) => ({
      index, language, label: language, delivery: 'webvtt' as const, url: `/api/v1/playback/t1/${external ? 'ext' : 'text'}${index}.vtt?exp=9&sig=s`, external, selected,
    });
    const first = ticket({ tracks: { audio: [], subtitles: [track(2, 'eng', false)] } });
    const second = ticket({ tracks: { audio: [], subtitles: [track(2, 'eng', false, true), track(7, 'eng', true), track(9, 'eng', true), track(8, 'spa', true)] } });
    const tickets = [first, second];
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, tickets.shift()),
      'DELETE /api/v1/playback/*': () => noContent(),
      'GET /api/v1/playback/*': () => new Response(FILE, { status: 200 }),
    });
    const c = new PlaybackController(new FakeVideo().asVideo(), { item: 'src:m1', startMs: 0, client: f.client, profile: 'chrome', loadHls: async () => FakeHls.asClass() });
    await c.start();
    c.restartWithSubtitles('eng');
    await vi.advanceTimersByTimeAsync(0);
    expect(c.state.ticket!.tracks.subtitles).toHaveLength(4);
    expect(c.state.subtitle).toBe(9);
    expect(f.calls.filter((x) => x.method === 'POST' && x.url === '/api/v1/playback')[1]!.body).not.toHaveProperty('subtitle');
    await c.stop();
  });
});
