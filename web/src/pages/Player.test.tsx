import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { FakeEngine, FakeHls, json, noContent, routedFetch, ticket } from '../test/fakes';
import { channelOrder, setChannelOrder } from '../lib/guide';
import { useChannelStepper } from '../lib/channelStepper';
import { WatchIdle } from '../lib/watchIdle';
import { NEW_PLAYER_FALLBACK } from '../lib/player';
import { forgetPrefs } from '../lib/prefs';
import { SessionContext } from '../lib/session';
import { fixtures } from '../test/profiles';
import { givePrefs } from '../test/prefs';
import { AXE_TIMEOUT, expectAccessible } from '../test/axe';
import type { FileEngineOptions, LiveEngineOptions } from '../lib/webgpu';
import { SmallPlayer, PlayerFrame } from '../components/PlayerFrame';
import { detailLine, liveLine, Player, PlayerPage } from './Player';

// jsdom has no media playback: give <video> enough to run.
beforeEach(() => {
  FakeHls.instances = [];
  const proto = window.HTMLMediaElement.prototype;
  vi.spyOn(proto, 'play').mockImplementation(async function (this: HTMLMediaElement) {
    Object.defineProperty(this, 'paused', { value: false, configurable: true });
    this.dispatchEvent(new Event('play'));
  });
  vi.spyOn(proto, 'pause').mockImplementation(function (this: HTMLMediaElement) {
    if (this.paused) return;
    Object.defineProperty(this, 'paused', { value: true, configurable: true });
    this.dispatchEvent(new Event('pause'));
  });
  vi.spyOn(proto, 'load').mockImplementation(() => {});
});

afterEach(() => {
  act(() => cleanup());
  vi.restoreAllMocks();
});

it('drops stale personal recents when live playback opens', async () => {
  let calls = 0;
  const f = routedFetch({
    'GET /api/v1/home': () => json(200, ++calls),
    'POST /api/v1/playback': () => json(201, { ...ticket(), live: true }),
    'DELETE /api/v1/playback/t1': () => noContent(),
  });
  const { prefetchGet } = await import('../lib/hooks');
  expect(await prefetchGet('/home', f.client)).toBe(1);
  render(<Player item="new" title="New" startMs={0} onClose={vi.fn()} client={f.client} loadHls={async () => FakeHls.asClass()} />);
  await waitFor(async () => expect(await prefetchGet('/home', f.client)).toBe(2));
});

function setup(t = ticket(), poster?: string) {
  const f = routedFetch({
    'POST /api/v1/playback': () => json(201, t),
    'POST /api/v1/playback/t1/progress': () => noContent(),
    'POST /api/v1/playback/t1/seek': () => json(200, { offset_ms: 0, restarted: false }),
    'DELETE /api/v1/playback/t1': () => noContent(),
  });
  const onClose = vi.fn();
  const r = render(
    <Player
      item="src:m1"
      title="A Film"
      poster={poster}
      startMs={0}
      onClose={onClose}
      client={f.client}
      loadHls={async () => FakeHls.asClass()}
    />,
  );
  return { f, onClose, ...r };
}

const deletes = (f: ReturnType<typeof routedFetch>) => f.calls.filter((c) => c.method === 'DELETE');

it('keeps the inactivity question actionable outside the inert small player', async () => {
  const f = routedFetch({
    'POST /api/v1/playback': () => json(201, ticket()),
    'DELETE /api/v1/playback/t1': () => noContent(),
  });
  const timer = new WatchIdle(0);
  const stop = vi.fn();
  render(<PlayerFrame small expand={vi.fn()} minimize={vi.fn()} stop={stop}>
    <Player item="src:m1" startMs={0} watchIdle={timer} client={f.client} onClose={stop} />
  </PlayerFrame>);
  const question = await screen.findByRole('dialog', { name: 'Are you still watching?' });
  expect(question.closest('.mini,[inert]')).toBeNull();
  const keep = within(question).getByRole('button', { name: 'Keep watching' });
  expect(document.activeElement).toBe(keep);
  fireEvent.click(keep);
  expect(question.isConnected).toBe(false);
  expect(timer.countdown(Date.now(), false)).toBeNull();
  expect(stop).not.toHaveBeenCalled();
});

describe('PlayerPage, watching a live recording from the start', () => {
  const channel = 'src:c1';
  const recording = 'src:recording';
  const source = { id: 'src', name: 'TV', kind: 'hdhr' };
  const tune = (status: 201 | 409) => {
    const start = new Date(Date.now() - 180_000).toISOString();
    const f = routedFetch({
      'GET /api/v1/items/*': () => json(200, { kind: 'channel', ref: channel, title: 'TV', source }),
      'GET /api/v1/recordings': () => json(200, {
        recordings: [
          { item: 'src:recent', channel, state: 'recording', start: new Date().toISOString() },
          { item: recording, channel, state: 'recording', title: 'The News', start },
        ],
      }),
      'POST /api/v1/playback': (c) => (c.body as { item: string }).item === recording && status === 409
        ? json(409, { error: { code: 'recording_in_progress', message: 'Recording in progress' } })
        : json(201, ticket()),
      'POST /api/v1/playback/t1/progress': () => noContent(),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    render(<PlayerPage ref_={channel} start={0} onClose={vi.fn()} onChannelStep={vi.fn()} client={f.client} />);
    lookups = () => f.calls.filter((c) => c.url.startsWith('/api/v1/recordings')).map((c) => c.url);
    return () => f.calls.filter((c) => c.url === '/api/v1/playback').map((c) => (c.body as { item: string }).item);
  };
  let lookups: () => string[] = () => [];

  it('does not tune a hidden channel from a direct address or a stale order', async () => {
    await givePrefs({ hidden_channels: [channel] });
    setChannelOrder(['a', channel, 'b']);
    const f = routedFetch({});
    const close = vi.fn();
    try {
      render(<PlayerPage live ref_={channel} start={0} onClose={close} onChannelStep={vi.fn()} client={f.client} />);
      expect(close).toHaveBeenCalledOnce();
      expect(channelOrder()).toEqual(['a', 'b']);
      expect(f.calls.some(c => c.method === 'POST')).toBe(false);
    } finally {
      setChannelOrder([]);
      forgetPrefs();
    }
  });

  it('finds visible neighbors for a single result without opening the list', async () => {
    await givePrefs({ hidden_channels: ['hidden'] });
    setChannelOrder([channel]);
    const f = routedFetch({
      'GET /api/v1/channels': ({ url }) => json(200, url.includes('cursor=more')
        ? { items: [{ kind: 'channel', ref: 'other' }] }
        : { items: [{ kind: 'channel', ref: 'hidden' }, { kind: 'channel', ref: channel }, { kind: 'channel', ref: 'middle' }], next: 'more' }),
      'GET /api/v1/items/*': () => json(200, { kind: 'channel', ref: channel, title: 'TV', source }),
      'POST /api/v1/playback': () => json(201, ticket({ live: true })),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    try {
      function Live() {
        const { step } = useChannelStepper(channel, f.client);
        return <PlayerPage live ref_={channel} start={0} onClose={vi.fn()} onChannelStep={step} client={f.client} />;
      }
      render(<Live />);
      await waitFor(() => expect(channelOrder()).toEqual([channel, 'middle', 'other']));
      expect(screen.queryByRole('region', { name: 'Channels' })).toBeNull();
    } finally {
      setChannelOrder([]);
      forgetPrefs();
    }
  });

  it('opens the eligible recording at the beginning, then silently falls back to live on 409', async () => {
    const attempted = tune(409);
    const choice = await screen.findByRole('dialog', { name: 'Start over?' });
    // What the server has stored: its syncing with the recorder first would hold up the start.
    expect(lookups()).toEqual(['/api/v1/recordings?state=scheduled&stored=1']);
    expect(attempted()).toEqual([]);
    expect(document.activeElement).toBe(within(choice).getByRole('button', { name: 'Watch live' }));
    fireEvent.click(within(choice).getByRole('button', { name: 'Start over' }));
    await waitFor(() => expect(attempted()).toEqual([recording, channel]));
    expect(screen.queryByText('Recording in progress')).toBeNull();
  });

  it('starts the live channel when selected', async () => {
    const attempted = tune(201);
    fireEvent.click(await screen.findByRole('button', { name: 'Watch live' }));
    await waitFor(() => expect(attempted()).toEqual([channel]));
  });
});

describe('Player', () => {
  it.each([fixtures.meKids(), fixtures.meWithoutRecord()])('plays a completed recording for $profile.name without record permission', async (me) => {
    const f = routedFetch({
      'GET /api/v1/items/tv%3Adone': () => json(200, { ref: 'tv:done', kind: 'recording', title: 'Morning show' }),
      'POST /api/v1/playback': () => json(201, ticket()),
      'POST /api/v1/playback/t1/progress': () => noContent(),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const { container } = render(<SessionContext.Provider value={{ me, server: null, setMe: () => {}, signOut: async () => {} }}>
      <PlayerPage ref_="tv:done" start={42000} client={f.client} onClose={vi.fn()} />
    </SessionContext.Provider>);
    await waitFor(() => expect(container.querySelector('video')?.getAttribute('src')).toContain('/playback/t1/file'));
    expect(f.calls.find((call) => call.url === '/api/v1/playback')?.body).toMatchObject({ item: 'tv:done', start_ms: 42000 });
    expect(screen.queryByTestId('record-controls')).toBeNull();
  });

  it('opens a ticket on mount and ends it on unmount', async () => {
    const { f, unmount, container } = setup();
    await waitFor(() => expect(container.querySelector('video')!.getAttribute('src')).toContain('/playback/t1/file'));
    expect(f.calls[0]).toMatchObject({ method: 'POST', url: '/api/v1/playback', body: { item: 'src:m1', start_ms: 0 } });
    act(() => unmount());
    await waitFor(() => expect(deletes(f)).toHaveLength(1));
    expect(deletes(f)[0]!.keepalive).toBe(true);
  });

  it("gives the video this browser's subtitle style for its text tracks, Medium on a translucent box by default", async () => {
    const { container } = setup();
    const v = container.querySelector('video')!;
    expect(v.getAttribute('data-sub-size')).toBe('medium');
    expect(v.getAttribute('data-sub-bg')).toBe('translucent');
  });

  it('has no accessibility violations axe can find in its controls', async () => {
    setup();
    await waitFor(() => expect(screen.getByRole('button', { name: 'Pause' })).toBeTruthy());
    await expectAccessible();
  }, AXE_TIMEOUT);

  it('plays HLS tickets through hls.js', async () => {
    const { f, unmount } = setup(ticket({ method: 'remux', url: '/api/v1/playback/t1/master.m3u8?exp=1&sig=s' }));
    await waitFor(() => expect(FakeHls.instances).toHaveLength(1));
    expect(FakeHls.instances[0]!.loadSource).toHaveBeenCalledWith('/api/v1/playback/t1/master.m3u8?exp=1&sig=s');
    act(() => unmount());
    await waitFor(() => expect(deletes(f)).toHaveLength(1));
    expect(FakeHls.instances[0]!.destroy).toHaveBeenCalled();
  });

  it('answers the remote: play-pause, volume, back', async () => {
    const { f, onClose, container } = setup();
    const video = container.querySelector('video')!;
    await waitFor(() => expect(screen.getByRole('button', { name: 'Pause' })).toBeTruthy());

    fireEvent.keyDown(window, { key: 'MediaPlayPause' });
    expect(video.paused).toBe(true);
    await waitFor(() => expect(f.calls.some((c) => c.url.endsWith('/progress') && (c.body as { paused: boolean }).paused)).toBe(true));
    fireEvent.keyDown(document.body, { key: ' ' });
    expect(video.paused).toBe(false);

    video.volume = 0.5;
    fireEvent.keyDown(window, { key: 'ArrowUp' });
    expect(video.volume).toBeCloseTo(0.6);
    fireEvent.keyDown(window, { key: 'ArrowDown' });
    fireEvent.keyDown(window, { key: 'ArrowDown' });
    expect(video.volume).toBeCloseTo(0.4);

    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(deletes(f)).toHaveLength(1));
  });

  it('mutes, sets the volume, and keeps the volume (not mute) for the next play', async () => {
    localStorage.removeItem('reeltinee.volume');
    const { container, unmount } = setup();
    const video = container.querySelector('video')!;
    fireEvent.click(await screen.findByRole('button', { name: 'Mute' }));
    expect(video.muted).toBe(true);
    expect(screen.getByRole('button', { name: 'Unmute' }).getAttribute('aria-pressed')).toBe('true');
    fireEvent.keyDown(window, { key: 'm' });
    expect(video.muted).toBe(false);

    const slider = screen.getByRole('slider', { name: 'Volume' }) as HTMLInputElement;
    fireEvent.input(slider, { target: { value: '30' } });
    expect(video.volume).toBeCloseTo(0.3);
    expect(video.muted).toBe(false);
    // Arrows on the slider move it, not the position.
    const seeks = vi.spyOn(HTMLMediaElement.prototype, 'currentTime', 'set');
    fireEvent.keyDown(slider, { key: 'ArrowLeft' });
    expect(seeks).not.toHaveBeenCalled();
    seeks.mockRestore();
    fireEvent.input(slider, { target: { value: '0' } });
    expect(video.muted).toBe(true);
    // Unmuting at 0 gives something to hear.
    fireEvent.click(screen.getByRole('button', { name: 'Unmute' }));
    expect(video.muted).toBe(false);
    expect(video.volume).toBeCloseTo(0.5);
    // Left muted: the next play starts audible all the same.
    fireEvent.click(screen.getByRole('button', { name: 'Mute' }));
    expect(video.muted).toBe(true);
    act(() => unmount());

    const next = setup();
    const v2 = next.container.querySelector('video')!;
    await screen.findByRole('button', { name: 'Mute' });
    expect(v2.volume).toBeCloseTo(0.5);
    expect(v2.muted).toBe(false);
    expect((screen.getByRole('slider', { name: 'Volume' }) as HTMLInputElement).value).toBe('50');
    localStorage.removeItem('reeltinee.volume');
  });

  it('offers picture in picture, and registers it with the media session', async () => {
    const handlers = new Map<string, MediaSessionActionHandler | null>();
    const ms = { metadata: null as MediaMetadata | null, setActionHandler: (a: string, h: MediaSessionActionHandler | null) => handlers.set(a, h) };
    Object.defineProperty(navigator, 'mediaSession', { value: ms, configurable: true });
    Object.defineProperty(document, 'pictureInPictureEnabled', { value: true, configurable: true });
    const request = vi.fn(() => Promise.resolve({} as PictureInPictureWindow));
    HTMLVideoElement.prototype.requestPictureInPicture = request;
    try {
      const { unmount } = setup();
      fireEvent.click(await screen.findByRole('button', { name: 'Picture in picture' }));
      expect(request).toHaveBeenCalledTimes(1);
      fireEvent.keyDown(window, { key: 'p' });
      expect(request).toHaveBeenCalledTimes(2);
      handlers.get('enterpictureinpicture')!({ action: 'enterpictureinpicture' as MediaSessionAction });
      expect(request).toHaveBeenCalledTimes(3);
      expect(handlers.get('pause')).toBeTypeOf('function');
      act(() => unmount());
      expect(handlers.get('enterpictureinpicture')).toBeNull();
    } finally {
      delete (HTMLVideoElement.prototype as { requestPictureInPicture?: unknown }).requestPictureInPicture;
      delete (document as { pictureInPictureEnabled?: unknown }).pictureInPictureEnabled;
      delete (navigator as { mediaSession?: unknown }).mediaSession;
    }
  });

  it('closes on a TV remote Back key with no key name', async () => {
    const { onClose } = setup();
    await waitFor(() => expect(screen.getByRole('button', { name: 'Pause' })).toBeTruthy());
    fireEvent.keyDown(window, { key: 'Unidentified', keyCode: 461 });
    expect(onClose).toHaveBeenCalled();
  });

  it('leaves Enter to a focused button', async () => {
    const { container } = setup();
    const video = container.querySelector('video')!;
    await waitFor(() => expect(screen.getByRole('button', { name: 'Pause' })).toBeTruthy());
    const close = screen.getByRole('button', { name: 'Close player' });
    close.focus();
    fireEvent.keyDown(close, { key: 'Enter' });
    expect(video.paused).toBe(false);
  });
});

it('exposes a small player failure outside the inert region and offers recovery on expansion', async () => {
  const f = routedFetch({ 'POST /api/v1/playback': () => json(500, { error: { message: 'Offline' } }) });
  const expand = vi.fn();
  const frame = (small: boolean) => <PlayerFrame small={small} expand={expand} minimize={vi.fn()} stop={vi.fn()}>
    <Player item="src:m1" startMs={0} onClose={vi.fn()} client={f.client} />
  </PlayerFrame>;
  const { rerender } = render(frame(true));
  const status = await screen.findByText('Playback failed. Expand to retry.');
  expect(status.closest('[inert]')).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: 'Expand player' }));
  expect(expand).toHaveBeenCalledOnce();
  rerender(frame(false));
  expect(status.isConnected).toBe(false);
  expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy();
});

describe('Player, reconnecting', () => {
  it('keeps a frame up and says it is reconnecting while the server restarts, then plays', async () => {
    let up = false;
    const f = routedFetch({
      'POST /api/v1/playback': () => (up ? json(201, ticket()) : json(503, { error: { code: 'draining', message: 'restarting' } })),
      'POST /api/v1/playback/t1/progress': () => noContent(),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    vi.spyOn(window.HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    render(<Player item="src:m1" title="A Film" startMs={0} onClose={vi.fn()} client={f.client} loadHls={async () => FakeHls.asClass()} />);
    await screen.findByText('Reconnecting...');
    expect(screen.getByTestId('reconnect-frame').className).not.toContain('hidden');
    up = true;
    const video = document.querySelector('video')!;
    await waitFor(() => expect(video.getAttribute('src') ?? (video as HTMLVideoElement).src).toContain('/api/v1/playback/t1/file'), { timeout: 8000 });
    // Still up until the new ticket shows a frame.
    expect(screen.getByText('Reconnecting...')).toBeTruthy();
    act(() => {
      video.dispatchEvent(new Event('loadeddata'));
    });
    await waitFor(() => expect(screen.queryByText('Reconnecting...')).toBeNull());
    expect(screen.getByTestId('reconnect-frame').className).toContain('hidden');
  }, 15_000);
});

describe('Player full screen', () => {
  type WebkitVideo = typeof HTMLVideoElement.prototype & {
    webkitSupportsFullscreen?: boolean;
    webkitEnterFullscreen?: () => void;
  };

  afterEach(() => {
    const proto = HTMLVideoElement.prototype as WebkitVideo;
    delete proto.webkitSupportsFullscreen;
    delete proto.webkitEnterFullscreen;
  });

  it("uses the video's own full screen when the container has none", async () => {
    const enter = vi.fn();
    const proto = HTMLVideoElement.prototype as WebkitVideo;
    Object.defineProperty(proto, 'webkitSupportsFullscreen', { configurable: true, value: true });
    Object.defineProperty(proto, 'webkitEnterFullscreen', { configurable: true, value: enter });
    setup();
    await waitFor(() => expect(screen.getByRole('button', { name: 'Pause' })).toBeTruthy());
    fireEvent.click(screen.getByRole('button', { name: 'Full screen' }));
    expect(enter).toHaveBeenCalledTimes(1);
  });

  it('hides the button when neither the container nor the video can go full screen', async () => {
    setup();
    await waitFor(() => expect(screen.getByRole('button', { name: 'Pause' })).toBeTruthy());
    expect(screen.queryByRole('button', { name: 'Full screen' })).toBeNull();
  });
});

describe('Player, live', () => {
  const live = ticket({ method: 'remux', url: '/api/v1/playback/t1/master.m3u8?exp=1&sig=s', duration_ms: 0, live: true });
  const source = { id: 'src', name: 'Tuner', kind: 'hdhr' };
  const iso = (t: number) => new Date(t).toISOString();

  function setupLive(onChannelStep?: (dir: 1 | -1) => void, nowStopIn = 30 * 60_000, dvr = false, image?: string, subtitleSearch = false) {
    const t = Date.now();
    let n = 0;
    const channel = { ref: 'src:c1', kind: 'channel', title: 'BBC One', number: 1, source };
    const items = [{ ...channel, ref: 'src:c2', title: 'BBC Two', number: 2 }, channel];
    const f = routedFetch({
      'GET /api/v1/channels': () => json(200, { items }),
      'GET /api/v1/channels/now': () => json(200, { channels: {} }),
      'GET /api/v1/favorites': () => json(200, { items: [] }),
      'GET /api/v1/categories': () => json(200, { categories: [] }),
      'GET /api/v1/guide': () => json(200, { channels: [{ channel, programmes: [] }] }),
      'POST /api/v1/playback': () => json(201, live),
      'POST /api/v1/playback/t1/progress': () => noContent(),
      'POST /api/v1/playback/t1/seek': () => json(409, { error: { code: 'not_seekable', message: 'live' } }),
      'DELETE /api/v1/playback/t1': () => noContent(),
      'GET /api/v1/items/src%3Ac1/subtitles/search': () => json(200, { subtitles: [] }),
      'GET /api/v1/channels/src%3Ac1/now': () => {
        n++;
        return json(200, {
          channel,
          now: { start: iso(t - 60_000), stop: iso(t + nowStopIn), title: n === 1 ? 'The News' : 'Weather', image },
          next: { start: iso(t + nowStopIn), stop: iso(t + 2 * nowStopIn), title: 'Film' },
          recordable: dvr,
        });
      },
      'GET /api/v1/dvr': () =>
        dvr
          ? json(200, { enabled: true, can_record: true, series: false, visibility: 'shared', choose_visibility: false, padding_before_min: 0, padding_after_min: 0, retention_days: 14, quota_recordings: 0, scheduled: 0 })
          : json(200, { enabled: false, can_record: false }),
      'GET /api/v1/recordings': () => json(200, { recordings: [{ id: 'r1', state: 'recording', can_delete: true }] }),
      'POST /api/v1/recordings': () => json(201, { recording: { id: 'r1', state: 'recording' }, warnings: [] }),
    });
    const onClose = vi.fn();
    const minimize = vi.fn();
    const r = render(
      <SmallPlayer.Provider value={{ small: false, minimize }}>
        <Player
          item="src:c1"
          title="BBC One"
          startMs={0}
          onClose={onClose}
          onChannelStep={onChannelStep}
          subtitleSearch={subtitleSearch}
          client={f.client}
          loadHls={async () => FakeHls.asClass()}
        />
      </SmallPlayer.Provider>,
    );
    return { f, onClose, minimize, ...r };
  }

  it.each([true, false])('shows the channel and reason and retries a failed start on TV layout %s', async tv => {
    vi.stubGlobal('matchMedia', (q: string) => ({ matches: tv && q.includes('pointer: none') }));
    const channel = { ref: 'src:c1', kind: 'channel', title: 'Channel One', source };
    const onClose = vi.fn();
    let opens = 0;
    const f = routedFetch({
      'POST /api/v1/playback': () => ++opens === 1
        ? json(415, { error: { code: 'unplayable', message: 'no stream available' } })
        : json(201, live),
      'GET /api/v1/channels/src%3Ac1/now': () => json(200, { channel }),
      'GET /api/v1/channels': () => json(200, { items: [channel] }),
      'GET /api/v1/favorites': () => json(200, { items: [] }),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    try {
      render(<Player item={channel.ref} title={channel.title} channel startMs={0} client={f.client}
        loadHls={async () => FakeHls.asClass()} onClose={onClose} />);
      const retry = await screen.findByRole('button', { name: 'Retry' });
      expect(document.activeElement).toBe(retry);
      expect(screen.getByRole('heading', { name: "Channel One isn't playing" })).toBeTruthy();
      expect(screen.getByText('No stream available.')).toBeTruthy();
      fireEvent.keyDown(retry, { key: 'ArrowDown' });
      expect(screen.getByRole('dialog', { name: 'Mini guide' })).toBeTruthy();
      fireEvent.keyDown(window, { key: 'Escape' });
      expect(document.activeElement).toBe(retry);
      expect(opens).toBe(1);
      const other = screen.queryByRole('button', { name: 'Other channels' });
      if (tv) {
        fireEvent.keyDown(retry, { key: 'ArrowRight' });
        expect(document.activeElement).toBe(other);
        fireEvent.keyDown(other!, { key: 'OK' });
        await screen.findByRole('dialog', { name: 'Channels' });
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(document.activeElement).toBe(retry);
        fireEvent.keyDown(retry, { key: 'MediaPlayPause' });
      } else {
        expect(other).toBeNull();
        fireEvent.click(retry);
      }
      await waitFor(() => expect(opens).toBe(2));
      expect(retry.isConnected).toBe(false);
      expect(onClose).not.toHaveBeenCalled();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('keeps an ended channel open for Retry or Back', async () => {
    const { container, onClose } = setupLive(vi.fn());
    await waitFor(() => expect(FakeHls.instances).toHaveLength(1));
    fireEvent(container.querySelector('video')!, new Event('ended'));
    await screen.findByText('The live stream ended.');
    expect(onClose).not.toHaveBeenCalled();
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledOnce();
  });

  it('has no accessibility violations axe can find in its live controls', async () => {
    setupLive(undefined, 30 * 60_000, true);
    await waitFor(() => expect(screen.getByTestId('player-title').textContent).toContain('The News'));
    await expectAccessible();
  }, AXE_TIMEOUT);

  it('shows LIVE and what is on, and no film seek bar', async () => {
    const { f, unmount } = setupLive();
    await screen.findByTestId('live-pill');
    await waitFor(() => expect(screen.getByTestId('player-title').textContent).toContain('The News'));
    expect(screen.getByTestId('detail-line').textContent).toContain('next Film');
    expect(screen.queryByRole('slider', { name: 'Position' })).toBeNull();
    // No window to move in (the fake stream keeps none): the live scrubber is full and still.
    const live = screen.getByRole('slider', { name: 'Live position' }) as HTMLInputElement;
    expect(live.disabled).toBe(true);
    expect(live.getAttribute('aria-valuetext')).toBe('Live');
    expect((screen.getByRole('button', { name: 'Back 10 seconds' }) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.queryByRole('button', { name: 'Jump to live' })).toBeNull();

    fireEvent.keyDown(window, { key: 'ArrowLeft' });
    fireEvent.keyDown(window, { key: 'ArrowRight' });
    // Nor do the number keys, and holding Space doesn't speed live up.
    fireEvent.keyDown(window, { key: '5' });
    const video = document.querySelector('video')!;
    fireEvent.keyDown(document.body, { key: ' ' });
    await new Promise((r) => setTimeout(r, 450));
    expect(video.playbackRate).toBe(1);
    fireEvent.keyUp(document.body, { key: ' ' });
    expect(screen.queryByTestId('hold-speed')).toBeNull();
    expect(f.calls.some((c) => c.url.endsWith('/seek'))).toBe(false);

    act(() => unmount());
    await waitFor(() => expect(deletes(f)).toHaveLength(1));
    expect(deletes(f)[0]!.body).toBeUndefined();
  });

  it("shows no poster or mark over the picture, even when what's on has one", async () => {
    const { container } = setupLive(undefined, undefined, false, '/api/v1/image?u=news');
    await waitFor(() => expect(screen.getByTestId('player-title').textContent).toContain('The News'));
    expect(container.querySelector('img')).toBeNull();
  });

  it('records the program on now from the now/next', async () => {
    const { f } = setupLive(undefined, undefined, true);
    await waitFor(() => expect(screen.getByTestId('player-title').textContent).toContain('The News'));
    fireEvent.click(await screen.findByRole('button', { name: 'Record' }));
    await waitFor(() => expect(screen.getByRole('button', { name: 'Stop and delete' })).toBeTruthy());
    expect(f.calls.find((c) => c.method === 'POST' && c.url.endsWith('/recordings'))!.body).toMatchObject({ channel: 'src:c1' });
    expect(screen.queryByRole('button', { name: 'Record all episodes' })).toBeNull();
  });

  it('refreshes what is on when the program ends', async () => {
    setupLive(undefined, 2000);
    await waitFor(() => expect(screen.getByTestId('player-title').textContent).toContain('The News'));
    // The refresh waits at least 5 s.
    await waitFor(() => expect(screen.getByTestId('player-title').textContent).toContain('Weather'), { timeout: 8000 });
  }, 10_000);

  it('scrubs the window the stream keeps, says how far behind, and jumps back to live', async () => {
    const { container } = setupLive(vi.fn());
    const video = container.querySelector('video')!;
    // A 3-minute window: what the server keeps by default.
    Object.defineProperty(video, 'seekable', { configurable: true, value: { length: 1, start: () => 1000, end: () => 1180 } });
    video.currentTime = 1178;
    const slider = await waitFor(() => {
      fireEvent(video, new Event('timeupdate'));
      const el = screen.getByRole('slider', { name: 'Live position' }) as HTMLInputElement;
      expect(el.disabled).toBe(false);
      return el;
    });
    expect(slider.getAttribute('max')).toBe('180');
    expect(screen.getByTestId('live-pill').className).toContain('bg-live');
    expect(screen.queryByRole('button', { name: 'Jump to live' })).toBeNull();
    // Channel buttons beside the transport.
    expect(screen.getByRole('button', { name: 'Previous channel' })).toBeTruthy();

    // Left: 10 s back, kept clear of the edge; then a drag to a minute in.
    fireEvent.keyDown(window, { key: 'ArrowLeft' });
    expect(video.currentTime).toBe(1168);
    fireEvent.change(slider, { target: { value: '60' } });
    expect(video.currentTime).toBe(1060);
    fireEvent(video, new Event('timeupdate'));
    await waitFor(() => expect(screen.getByTestId('live-behind').textContent).toBe('−2:00'));
    expect(screen.getByTestId('live-pill').className).not.toContain('bg-live');
    expect(slider.getAttribute('aria-valuetext')).toBe('2:00 behind live');

    fireEvent.click(screen.getByRole('button', { name: 'Jump to live' }));
    expect(video.currentTime).toBe(1177);
  });

  it('keeps dedicated remote commands while the upright list owns the arrows', async () => {
    vi.stubGlobal('innerWidth', 820);
    vi.stubGlobal('innerHeight', 1180);
    try {
      const step = vi.fn();
      const { container } = setupLive(step);
      const video = container.querySelector('video')!;
      await screen.findByRole('region', { name: 'Channels' });
      await waitFor(() => expect(FakeHls.instances).toHaveLength(1));
      FakeHls.instances[0]!.emit(FakeHls.Events.MANIFEST_PARSED);
      await waitFor(() => expect(video.paused).toBe(false));
      Object.defineProperty(video, 'seekable', { configurable: true, value: { length: 1, start: () => 0, end: () => 180 } });
      video.currentTime = 60;
      const press = (key: string) => fireEvent.keyDown(window, { key });
      press('ArrowUp');
      press('ArrowDown');
      expect(step).not.toHaveBeenCalled();
      ['PageUp', 'ChannelDown', 'ChannelUp', 'PageDown'].forEach(press);
      expect(step.mock.calls.map(c => c[0])).toEqual([1, -1, 1, -1]);
      press('MediaPause');
      expect(video.paused).toBe(true);
      press('MediaPlay');
      expect(video.paused).toBe(false);
      press('MediaRewind');
      expect(video.currentTime).toBe(50);
      press('MediaFastForward');
      expect(video.currentTime).toBe(80);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('keeps the same live picture and ticket until the highlighted channel is selected', async () => {
    const step = vi.fn();
    setChannelOrder(['src:c2', 'src:c1', 'src:c3']);
    const { f, container } = setupLive(step);
    try {
      await waitFor(() => expect(FakeHls.instances).toHaveLength(1));
      FakeHls.instances[0]!.emit(FakeHls.Events.MANIFEST_PARSED);
      const video = container.querySelector('video')!;
      await waitFor(() => expect(video.paused).toBe(false));
      fireEvent.keyDown(window, { key: 'ArrowUp' });
      expect(document.querySelector('.watch-player.browsing')).toBeNull();
      expect(container.querySelector('video')).toBe(video);
      expect(video.paused).toBe(false);
      expect(deletes(f)).toHaveLength(0);
      expect(step).not.toHaveBeenCalled();
      fireEvent.keyDown(window, { key: 'Enter' });
      expect(location.pathname + location.search).toBe('/play/src%3Ac2?start=0&from=guide');
    } finally {
      setChannelOrder([]);
      history.replaceState(null, '', '/');
    }
  });

  it('keeps channel keys immediate over the mini guide', async () => {
    const step = vi.fn();
    setupLive(step);
    await screen.findByText('Live');
    fireEvent.keyDown(window, { key: 'ArrowDown' });
    expect(screen.getByRole('dialog', { name: 'Mini guide' })).toBeTruthy();
    fireEvent.keyDown(window, { key: 'PageUp' });
    expect(step.mock.calls).toEqual([[1]]);
    expect(screen.queryByRole('dialog', { name: 'Mini guide' })).toBeNull();
  });

  it('switches channel with channel up and down, opened from the guide', async () => {
    const step = vi.fn();
    setupLive(step);
    await screen.findByText('Live');
    fireEvent.keyDown(window, { key: 'PageUp' });
    fireEvent.keyDown(window, { key: 'ChannelDown' });
    fireEvent.keyDown(window, { key: 'ChannelUp' });
    fireEvent.keyDown(window, { key: 'PageDown' });
    expect(step.mock.calls.map((c) => c[0])).toEqual([1, -1, 1, -1]);
    fireEvent.click(screen.getByRole('button', { name: 'Next channel' }));
    expect(step).toHaveBeenLastCalledWith(1);
  });

  it.each([true, false])('keeps Leave last and stops at Home with DVR enabled %s', async dvr => {
    history.replaceState(null, '', '/play/src%3Ac1?from=guide');
    const { f, onClose } = setupLive(vi.fn(), 1800000, dvr);
    await screen.findByText('Live');
    fireEvent.keyDown(window, { key: 'Enter' });
    const nav = await screen.findByRole('navigation', { name: 'Live TV' });
    await waitFor(() => expect(Array.from(nav.children, c => c.textContent)).toEqual([
      'Guide', 'Sports', ...(dvr ? ['Recordings'] : []), 'Save', 'Controls', 'Leave live TV',
    ]));
    fireEvent.click(within(nav).getByRole('button', { name: 'Leave live TV' }));
    expect(location.pathname).toBe('/');
    expect(onClose).not.toHaveBeenCalled();
    await waitFor(() => expect(deletes(f)).toHaveLength(1));
  });

  it('browses with Up and Down and returns to the playing channel with Back', async () => {
    const step = vi.fn();
    setupLive(step);
    await screen.findByText('Live');
    fireEvent.keyDown(window, { key: 'ArrowUp' });
    fireEvent.keyDown(window, { key: 'ArrowDown' });
    expect(step).not.toHaveBeenCalled();
    expect(screen.getByRole('dialog', { name: 'Mini guide' })).toBeTruthy();
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByRole('dialog', { name: 'Mini guide' })).toBeNull();
    fireEvent.keyDown(window, { key: 'Enter' });
    const dialog = await screen.findByRole('dialog', { name: 'Channels' });
    const row = await within(dialog).findByRole('link', { name: /BBC One/ });
    expect(row.getAttribute('aria-current')).toBe('true');
    expect(document.activeElement).toBe(row);
    expect(within(dialog).getAllByRole('link', { name: /BBC/ })[0]).not.toBe(row);
    const controls = within(dialog).getByRole('button', { name: 'Controls' });
    expect(fireEvent.keyDown(controls, { key: ' ', cancelable: true })).toBe(true);
    expect(fireEvent.keyDown(controls, { key: 'MediaPlayPause', cancelable: true })).toBe(false);
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByRole('dialog', { name: 'Channels' })).toBeNull();
  });

  it('shows the upright lineup before the ticket and reflects native HLS playing without a play event', async () => {
    vi.stubGlobal('innerWidth', 393);
    vi.stubGlobal('innerHeight', 852);
    try {
      let resolve!: (response: Response) => void;
      const pending = new Promise<Response>((done) => { resolve = done; });
      const channel = { ref: 'src:c1', kind: 'channel', title: 'BBC One', source };
      const f = routedFetch({
        'POST /api/v1/playback': () => pending,
        'DELETE /api/v1/playback/t1': () => noContent(),
        'GET /api/v1/channels': () => json(200, { items: [channel] }),
        'GET /api/v1/channels/now': () => json(200, { channels: {} }),
        'GET /api/v1/channels/src%3Ac1/now': () => json(200, { channel }),
        'GET /api/v1/favorites': () => json(200, { items: [] }),
        'GET /api/v1/dvr': () => json(200, { enabled: false }),
      });
      vi.spyOn(HTMLMediaElement.prototype, 'canPlayType').mockReturnValue('probably');
      vi.mocked(HTMLMediaElement.prototype.play).mockImplementation(async function (this: HTMLMediaElement) {
        Object.defineProperty(this, 'paused', { value: false, configurable: true });
        this.dispatchEvent(new Event('playing'));
      });
      render(<Player item={channel.ref} channel startMs={0} onClose={vi.fn()} client={f.client} loadHls={async () => null} />);
      await screen.findByRole('link', { name: /BBC One/ });
      expect(screen.getByTestId('loading-spinner')).toBeTruthy();
      fireEvent.click(screen.getByRole('button', { name: 'Controls' }));
      resolve(json(201, live));
      const pause = await screen.findByRole('button', { name: 'Pause' });
      expect(pause.hasAttribute('disabled')).toBe(false);
      expect(document.querySelector('video')?.getAttribute('src')).toBe(live.url);
      expect(screen.queryByTestId('loading-spinner')).toBeNull();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it.each([false, true])('waits for a late live opening and release before Start over (timeout %s)', async expired => {
    history.replaceState(null, '', '/play/src%3Ac1?start=0&from=guide');
    let open!: (r: Response) => void;
    let release!: (r: Response) => void;
    const f = routedFetch({
      'POST /api/v1/playback': () => new Promise(resolve => { open = resolve; }),
      'DELETE /api/v1/playback/t1': () => new Promise(resolve => { release = resolve; }),
      'GET /api/v1/channels/src%3Ac1/now': () => json(200, {
        channel: { ref: 'src:c1', title: 'One', kind: 'channel', source },
        now: { title: 'Current', start: iso(Date.now() - 600000), stop: iso(Date.now() + 600000), start_over: true },
      }),
    });
    render(<Player channel item="src:c1" onClose={vi.fn()} startMs={0} client={f.client} loadHls={async () => FakeHls.asClass()} />);
    const button = await screen.findByTestId('start-over');
    await waitFor(() => expect(open).toBeDefined());
    const liveURL = location.href;
    vi.useFakeTimers();
    try {
      fireEvent.click(button);
      await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
      expect(screen.getByRole('dialog', { name: /Switching programs/ })).toBeTruthy();
      expect(location.href).toBe(liveURL);
      if (expired) await act(async () => { await vi.advanceTimersByTimeAsync(6500); });
      await act(async () => { open(json(201, live)); });
      await vi.waitFor(() => expect(release).toBeDefined());
      expect(location.href).toBe(liveURL);
      await act(async () => { release(noContent()); });
      if (expired) {
        expect(location.href).toBe(liveURL);
        await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Try again' })); });
      }
      await vi.waitFor(() => expect(location.href).not.toBe(liveURL));
    } finally {
      vi.useRealTimers();
    }
  });

  it('does not reopen Start over after leaving during tuner release', async () => {
    const url = '/play/src%3Ac1?start=0&from=guide';
    history.replaceState(null, '', url);
    let release!: (r: Response) => void;
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, live),
      'DELETE /api/v1/playback/t1': () => new Promise(resolve => { release = resolve; }),
      'GET /api/v1/channels/src%3Ac1/now': () => json(200, {
        channel: { ref: 'src:c1', title: 'One', kind: 'channel', source },
        now: { title: 'Current', start: iso(Date.now() - 600000), stop: iso(Date.now() + 600000), start_over: true },
      }),
    });
    const { unmount } = render(<Player channel item="src:c1" onClose={vi.fn()} startMs={0} client={f.client} loadHls={async () => FakeHls.asClass()} />);
    fireEvent.click(await screen.findByTestId('start-over'));
    await waitFor(() => expect(release).toBeDefined());
    unmount();
    history.replaceState(null, '', '/channels');
    await act(async () => { release(noContent()); });
    expect(location.pathname).toBe('/channels');
  });

  it.each(['Start over', 'Play from the start'])('replaces live history after ticket release for inline Guide %s', async action => {
    vi.stubGlobal('innerWidth', 390);
    vi.stubGlobal('innerHeight', 844);
    const url = '/play/src%3Ac1?start=0&from=guide';
    history.replaceState(null, '', url);
    const length = history.length;
    const t = Date.now();
    let release!: (r: Response) => void;
    const channel = { ref: 'src:c2', title: 'Two', kind: 'channel', number: 2, source };
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, live),
      'DELETE /api/v1/playback/t1': () => new Promise(resolve => { release = resolve; }),
      'GET /api/v1/guide': () => json(200, { channels: [{ channel, programmes: [
        { title: 'Earlier', start: iso(t - 15 * 60000), stop: iso(t - 5 * 60000), catchup: true },
        { title: 'Current', start: iso(t - 5 * 60000), stop: iso(t + 25 * 60000), start_over: true },
      ] }] }),
      'GET /api/v1/channels': () => json(200, { items: [channel] }),
      'GET /api/v1/favorites': () => json(200, { items: [] }),
      'GET /api/v1/categories': () => json(200, { categories: [] }),
    });
    try {
      render(<Player channel item="src:c1" onClose={vi.fn()} startMs={0} client={f.client} loadHls={async () => FakeHls.asClass()} />);
      fireEvent.click(await screen.findByRole('button', { name: 'Guide' }));
      fireEvent.click(await screen.findByRole('button', { name: 'Grid' }));
      const current = action === 'Start over';
      fireEvent.click(await screen.findByRole('gridcell', { name: current ? /Current,/ : /Earlier,/ }));
      fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: action }));
      await waitFor(() => expect(release).toBeDefined());
      expect(location.pathname + location.search).toBe(url);
      release(noContent());
      await waitFor(() => expect(location.pathname).toBe('/play/src%3Ac2'));
      expect(new URLSearchParams(location.search).has('start_over')).toBe(current);
      expect(history.length).toBe(length);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('opens upright on the program and channels and keeps the same playback across Guide, Controls and rotation', async () => {
    vi.stubGlobal('innerWidth', 390);
    vi.stubGlobal('innerHeight', 844);
    try {
      const { f, minimize, onClose } = setupLive(undefined, 30 * 60_000, false, '/news.jpg');
      const video = document.querySelector('video');
      const list = await screen.findByRole('region', { name: 'Channels' });
      await within(list).findByRole('heading', { name: 'The News' });
      expect(within(list).getByText(/min left.*Next at.*Film/)).toBeTruthy();
      expect(within(list).getByRole('button', { name: 'Save' })).toBeTruthy();
      expect(within(list).queryByRole('link', { name: 'Recordings' })).toBeNull();
      const row = await within(list).findByRole('link', { name: /BBC One/ });
      expect(row.querySelector('.channel-photo img')?.getAttribute('src')).toBe('/news.jpg');
      fireEvent.click(within(list).getByRole('button', { name: 'Guide' }));
      await within(list).findByRole('list', { name: 'Channels on now' });
      fireEvent.click(within(list).getByRole('button', { name: 'Grid' }));
      await within(list).findByRole('grid');
      fireEvent.click(screen.getByRole('button', { name: 'Controls' }));
      expect(within(list).queryByRole('button', { name: 'Guide' })).toBeNull();
      expect(await within(list).findByRole('link', { name: /BBC One/ })).toBeTruthy();
      fireEvent.keyDown(window, { key: 'Escape' });
      expect(screen.getByRole('button', { name: 'Leave live TV' })).toBeTruthy();
      expect(onClose).not.toHaveBeenCalled();
      fireEvent.click(screen.getByRole('button', { name: 'Small player' }));
      expect(minimize).toHaveBeenCalledOnce();
      vi.stubGlobal('innerWidth', 844);
      vi.stubGlobal('innerHeight', 390);
      fireEvent(window, new Event('resize'));
      expect(screen.queryByRole('region', { name: 'Channels' })).toBeNull();
      expect(document.querySelector('video')).toBe(video);
      expect(f.calls.filter((c) => c.url === '/api/v1/playback')).toHaveLength(1);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('closes only the inline guide with each player Back key', async () => {
    vi.stubGlobal('innerWidth', 390);
    vi.stubGlobal('innerHeight', 844);
    try {
      const { onClose } = setupLive();
      const guide = await screen.findByRole('button', { name: 'Guide' });
      for (const key of ['Escape', 'Backspace', 'BrowserBack', 'GoBack', 'XF86Back', 461, 10009]) {
        fireEvent.click(guide);
        await screen.findByTestId('phone-list');
        fireEvent.keyDown(window, typeof key === 'number' ? { keyCode: key } : { key });
        expect(screen.queryByTestId('phone-list')).toBeNull();
        expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Channels' }));
        expect(onClose).not.toHaveBeenCalled();
      }
      fireEvent.keyDown(window, { key: 'Escape' });
      expect(onClose).toHaveBeenCalledOnce();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('keeps subtitle search and its backdrop outside the upright gesture area', async () => {
    vi.stubGlobal('innerWidth', 390);
    vi.stubGlobal('innerHeight', 844);
    try {
      const step = vi.fn();
      const { minimize } = setupLive(step, 60000, false, undefined, true);
      fireEvent.click(await screen.findByRole('button', { name: 'Controls' }));
      fireEvent.click(screen.getByRole('button', { name: 'Subtitles' }));
      fireEvent.click(await screen.findByText('Search for subtitles…'));
      const backdrop = (await screen.findByRole('dialog', { name: 'Search for subtitles' })).parentElement!;
      expect(backdrop.parentElement?.classList.contains('watch-player')).toBe(true);
      for (const [clientX, clientY] of [[180, 0], [0, 180]]) {
        fireEvent.touchStart(backdrop, { touches: [{ clientX: 0, clientY: 0 }] });
        fireEvent.touchEnd(backdrop, { changedTouches: [{ clientX, clientY }] });
      }
      expect(step).not.toHaveBeenCalled();
      expect(minimize).not.toHaveBeenCalled();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('accepts channel swipes and a downward pull only on the upright picture', async () => {
    vi.stubGlobal('innerWidth', 375);
    vi.stubGlobal('innerHeight', 667);
    try {
      const step = vi.fn();
      const { minimize } = setupLive(step);
      const list = await screen.findByRole('region', { name: 'Channels' });
      const video = document.querySelector('video')!;
      const swipe = (el: Element, x: number, y: number) => {
        fireEvent.touchStart(el, { touches: [{ clientX: 170, clientY: 90 }] });
        fireEvent.touchEnd(el, { changedTouches: [{ clientX: x, clientY: y }] });
      };
      swipe(list, 30, 90);
      swipe(list, 170, 220);
      swipe(video, 30, 90);
      swipe(video, 300, 90);
      swipe(video, 170, 220);
      expect(step.mock.calls).toEqual([[1], [-1]]);
      expect(minimize).toHaveBeenCalledOnce();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('has no channel buttons when not opened from the guide', async () => {
    setupLive();
    await screen.findByText('Live');
    expect(screen.queryByRole('button', { name: 'Next channel' })).toBeNull();
    fireEvent.keyDown(window, { key: 'PageUp' });
  });
});

describe('Player, catch-up', () => {
  const programme = {
    start: '2026-11-06T09:00:00Z',
    stop: '2026-11-06T10:00:00Z',
    title: 'The Quiz',
    subtitle: 'Final',
    catchup: true,
  };
  const t = ticket({ method: 'remux', url: '/api/v1/playback/t1/master.m3u8?exp=1&sig=s', duration_ms: 3_600_000, programme });

  it('asks for the program and plays it like a film, with a seek bar and no LIVE', async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, t),
      'POST /api/v1/playback/t1/progress': () => noContent(),
      'POST /api/v1/playback/t1/seek': () => json(200, { offset_ms: 600_000, restarted: true }),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const { unmount } = render(
      <Player
        item="src:c1"
        title="BBC One"
        startMs={0}
        catchup={{ start: programme.start, stop: programme.stop }}
        onClose={vi.fn()}
        client={f.client}
        loadHls={async () => FakeHls.asClass()}
      />,
    );
    await waitFor(() => expect(screen.getByTestId('player-title').textContent).toBe('The Quiz'));
    expect(screen.getByTestId('detail-line').textContent).toContain('Catch-up');
    expect(screen.getByTestId('detail-line').textContent).toContain('Final');
    expect(f.calls[0]).toMatchObject({
      method: 'POST',
      url: '/api/v1/playback',
      body: { item: 'src:c1', start_ms: 0, catchup: { start: programme.start, stop: programme.stop } },
    });
    expect(screen.queryByText('Live')).toBeNull();
    const slider = await screen.findByRole('slider', { name: 'Position' });
    expect(slider.getAttribute('max')).toBe('3600');
    act(() => unmount());
    await waitFor(() => expect(deletes(f)).toHaveLength(1));
  });
});

describe('Player, start over', () => {
  const start = new Date(Date.now() - 30 * 60_000).toISOString();
  const stop = new Date(Date.now() + 30 * 60_000).toISOString();
  const programme = { start, stop, title: 'The Quiz', catchup: true, start_over: true };
  const t = ticket({
    method: 'remux',
    url: '/api/v1/playback/t1/master.m3u8?exp=1&sig=s',
    duration_ms: 3_600_000,
    programme,
    start_over: true,
    aired_ms: 28 * 60_000,
  });
  const catchup = { start, stop, start_over: true };

  function render_(f: ReturnType<typeof routedFetch>) {
    return render(
      <Player item="src:c1" title="BBC One" startMs={0} catchup={catchup} onClose={vi.fn()} client={f.client}
        loadHls={async () => FakeHls.asClass()} />,
    );
  }

  it('asks for the program on now with start_over, and Jump to live plays the channel', async () => {
    window.history.replaceState(null, '', '/play/src%3Ac1?start=0&live=1');
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, t),
      'POST /api/v1/playback/t1/progress': () => noContent(),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const { unmount } = render_(f);
    await waitFor(() => expect(screen.getByTestId('player-title').textContent).toBe('The Quiz'));
    expect(f.calls[0]).toMatchObject({ body: { item: 'src:c1', catchup } });
    fireEvent.click(await screen.findByTestId('go-live'));
    await waitFor(() => expect(location.pathname + location.search).toBe('/play/src%3Ac1?start=0&live=1'));
    await waitFor(() => expect(deletes(f)).toHaveLength(1));
    act(() => unmount());
  });

  it('opened from the guide, goes back to the channel with channel up and down', async () => {
    window.history.replaceState(null, '', '/play/src%3Ac1?start=0&from=guide&start_over=1');
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, t),
      'POST /api/v1/playback/t1/progress': () => noContent(),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const { unmount } = render_(f);
    fireEvent.click(await screen.findByTestId('go-live'));
    await waitFor(() => expect(location.pathname + location.search).toBe('/play/src%3Ac1?start=0&from=guide&live=1'));
    act(() => unmount());
  });

  it('keeps the live edge in the small player with the guide lineup', async () => {
    const replacePlay = vi.fn();
    const url = location.href;
    const f = routedFetch({
      'POST /api/v1/playback': () => json(409, { error: { code: 'not_aired', message: 'play the channel' } }),
    });
    render(<SmallPlayer.Provider value={{ small: true, replacePlay, fromGuide: true }}>
      <Player item="src:c1" title="BBC One" startMs={0} catchup={catchup} onClose={vi.fn()} client={f.client} />
    </SmallPlayer.Provider>);
    await waitFor(() => expect(replacePlay).toHaveBeenCalledWith('/play/src%3Ac1?start=0&from=guide&live=1'));
    expect(location.href).toBe(url);
  });

  it('goes live when the server says the program has nothing aired to play', async () => {
    window.history.replaceState(null, '', '/somewhere');
    const f = routedFetch({
      'POST /api/v1/playback': () => json(409, { error: { code: 'not_aired', message: 'play the channel' } }),
    });
    const { unmount } = render_(f);
    await waitFor(() => expect(location.pathname + location.search).toBe('/play/src%3Ac1?start=0&live=1'));
    act(() => unmount());
  });

  it('a seek past what has aired goes live instead of asking the server', async () => {
    window.history.replaceState(null, '', '/somewhere');
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, t),
      'POST /api/v1/playback/t1/progress': () => noContent(),
      'POST /api/v1/playback/t1/seek': () => json(200, { offset_ms: 0, restarted: false }),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const { unmount } = render_(f);
    const slider = await screen.findByRole('slider', { name: 'Position' });
    await waitFor(() => expect((slider as HTMLInputElement).disabled).toBe(false));
    fireEvent.change(slider, { target: { value: '3000' } });
    await waitFor(() => expect(location.pathname + location.search).toBe('/play/src%3Ac1?start=0&live=1'));
    expect(f.calls.some((c) => c.url.endsWith('/seek'))).toBe(false);
    act(() => unmount());
  });
});

describe('Player track picker', () => {
  const tracks = {
    audio: [
      { index: 1, label: 'English', codec: 'aac', channels: 2, default: true, selected: true },
      { index: 2, label: 'French', codec: 'ac3', channels: 6 },
    ],
    subtitles: [{ index: 3, label: 'English', delivery: 'none' as const }],
  };
  afterEach(() => sessionStorage.clear());

  it('lists tracks, moves with the arrows, closes on Escape without closing the player', async () => {
    const { onClose } = setup(ticket({ tracks }));
    const button = await screen.findByRole('button', { name: 'Settings' });
    await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false));
    fireEvent.keyDown(window, { key: 'c' });
    // The key opens the menu on the subtitles, focus on the one shown.
    const menu = await screen.findByRole('menu', { name: 'Subtitles' });
    let items = screen.getAllByRole('menuitemradio');
    // Reeltinee Preferred first: subtitles are off in the account's preferences.
    expect(items.map((i) => i.textContent)).toEqual(['✓Reeltinee PreferredOff', 'Off', 'English']);
    expect(document.activeElement).toBe(items[0]);
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowDown' });
    expect(document.activeElement).toBe(items[1]);
    // Left (or Back) goes to the settings, on the row it came from.
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowLeft' });
    const rows = await screen.findAllByRole('menuitem');
    expect(rows.map((i) => i.textContent)).toEqual(['AudioReeltinee Preferred›', 'SubtitlesReeltinee Preferred›', 'Save dataAuto›']);
    await waitFor(() => expect(document.activeElement).toBe(rows[1]));
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowUp' });
    expect(document.activeElement).toBe(rows[0]);
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowRight' });
    await screen.findByRole('menu', { name: 'Audio' });
    items = screen.getAllByRole('menuitemradio');
    expect(items.map((i) => i.textContent)).toEqual(['✓Reeltinee PreferredEnglish', 'EnglishAAC Stereo', 'FrenchDolby Digital 5.1']);
    await waitFor(() => expect(document.activeElement).toBe(items[0]));
    fireEvent.keyDown(document.activeElement!, { key: 'Escape' });
    await waitFor(() => expect(document.activeElement).toBe(screen.getAllByRole('menuitem')[0]));
    fireEvent.keyDown(document.activeElement!, { key: 'Escape' });
    expect(screen.queryByRole('menu')).toBeNull();
    expect(menu.isConnected).toBe(false);
    // The key opened the subtitles: focus lands on the Subtitles button.
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Subtitles' }));
    expect(onClose).not.toHaveBeenCalled();
  });

  it('switches audio and remembers it for the item', async () => {
    const { f } = setup(ticket({ tracks }));
    const button = await screen.findByRole('button', { name: 'Settings' });
    await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(button);
    fireEvent.click(screen.getByRole('menuitem', { name: /Audio/ }));
    fireEvent.click(await screen.findByRole('menuitemradio', { name: /French/ }));
    await waitFor(() => expect(f.calls.filter((c) => c.method === 'POST' && c.url === '/api/v1/playback')).toHaveLength(2));
    expect(f.calls.filter((c) => c.url === '/api/v1/playback').at(-1)!.body).toMatchObject({ audio: 2 });
    expect(JSON.parse(sessionStorage.getItem('reeltinee.tracks.src:m1')!)).toEqual({ audio: 2, subtitle: null, audioPicked: true });
  });

  it('starts with the remembered choice', async () => {
    sessionStorage.setItem('reeltinee.tracks.src:m1', JSON.stringify({ audio: 2, subtitle: 3 }));
    const { f } = setup(ticket({ tracks }));
    await waitFor(() => expect(f.calls.length).toBeGreaterThan(0));
    expect(f.calls[0]!.body).toMatchObject({ audio: 2, subtitle: 3 });
  });

  it('lists versions, and switches version at the current position', async () => {
    const versions = [
      { id: 'v0', label: '2160p HEVC · TrueHD 7.1 · 31 Mbps' },
      { id: 'v8', label: '1080p H.264 · DD+ 5.1 · 10 Mbps', selected: true },
    ];
    const { f } = setup(ticket({ tracks: { audio: [tracks.audio[0]!], subtitles: [] }, versions }));
    const button = await screen.findByRole('button', { name: 'Settings' });
    await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false));
    // The version playing is remembered with the tracks.
    expect(JSON.parse(sessionStorage.getItem('reeltinee.tracks.src:m1')!)).toMatchObject({ version: 'v8', audio: 1 });
    fireEvent.click(button);
    fireEvent.click(screen.getByRole('menuitem', { name: /Source video/ }));
    const group = screen.getByRole('group', { name: 'Source video' });
    const items = Array.from(group.querySelectorAll('[role=menuitemradio]'));
    expect(items.map((i) => i.textContent)).toEqual(['2160p HEVC · TrueHD 7.1 · 31 Mbps', '✓1080p H.264 · DD+ 5.1 · 10 Mbps']);
    expect(document.activeElement).toBe(items[1]);
    fireEvent.click(items[0]!);
    await waitFor(() => expect(f.calls.filter((c) => c.method === 'POST' && c.url === '/api/v1/playback')).toHaveLength(2));
    const body = f.calls.filter((c) => c.url === '/api/v1/playback').at(-1)!.body as Record<string, unknown>;
    expect(body).toMatchObject({ version: 'v0', start_ms: 0 });
    expect(body).not.toHaveProperty('audio');
  });

  it('lists streamed copies after the owned versions, under their own heading, and labels a streamed ticket', async () => {
    const versions = [
      { id: 'streamed:aio:imdb-tt1:1.aa', label: 'Streamed · 1080p H.264', streamed: true },
      { id: 'v0', label: '2160p HEVC · TrueHD 7.1 · 31 Mbps', selected: true },
    ];
    const { f } = setup(ticket({ tracks: { audio: [tracks.audio[0]!], subtitles: [] }, versions }));
    const button = await screen.findByRole('button', { name: 'Settings' });
    await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false));
    expect(screen.queryByTestId('streamed-badge')).toBeNull();
    fireEvent.click(button);
    fireEvent.click(screen.getByRole('menuitem', { name: /Source video/ }));
    const group = screen.getByRole('group', { name: 'Source video' });
    const items = Array.from(group.querySelectorAll('[role=menuitemradio]'));
    expect(items.map((i) => i.textContent)).toEqual(['✓2160p HEVC · TrueHD 7.1 · 31 Mbps', 'Streamed · 1080p H.264']);
    expect(items[1]!.getAttribute('data-streamed')).toBe('true');
    // The heading comes between the two.
    const heading = screen.getByTestId('streamed-heading');
    expect(heading.textContent).toBe('Streamed copies');
    expect(items[0]!.compareDocumentPosition(heading) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(heading.compareDocumentPosition(items[1]!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    fireEvent.click(items[1]!);
    await waitFor(() => expect(f.calls.filter((c) => c.method === 'POST' && c.url === '/api/v1/playback')).toHaveLength(2));
    expect(f.calls.filter((c) => c.url === '/api/v1/playback').at(-1)!.body).toMatchObject({ version: 'streamed:aio:imdb-tt1:1.aa' });
  });

  it('shows "Streamed" under the title while a streamed copy plays', async () => {
    setup(ticket({ streamed: true, versions: [{ id: 'v0', label: 'owned' }, { id: 'streamed:aio:imdb-tt1:1.aa', label: 'Streamed · 1080p H.264', streamed: true, selected: true }] }));
    expect((await screen.findByTestId('streamed-badge')).textContent).toBe('Streamed');
  });

  it('has no Source video row for an item with one version', async () => {
    setup(ticket({ tracks, versions: [{ id: 'only', label: 'x', selected: true }] }));
    const button = await screen.findByRole('button', { name: 'Settings' });
    await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(button);
    expect(screen.getAllByRole('menuitem').map((i) => i.textContent)).toEqual(['AudioReeltinee Preferred›', 'SubtitlesReeltinee Preferred›', 'Save dataAuto›']);
  });

  it("offers a channel's audio, burned-in subtitle and captions", async () => {
    const { f } = setup(
      ticket({
        method: 'remux',
        url: '/api/v1/playback/t1/master.m3u8?exp=1&sig=s',
        duration_ms: 0,
        live: true,
        tracks: {
          audio: tracks.audio,
          subtitles: [
            { index: 5, label: 'German', delivery: 'burn-in' as const },
            { index: 0, label: 'Captions (CC1)', delivery: 'captions' as const },
          ],
        },
      }),
    );
    await screen.findByText('Live');
    const button = await screen.findByRole('button', { name: 'Settings' });
    await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(button);
    fireEvent.click(screen.getByRole('menuitem', { name: /Subtitles/ }));
    expect((await screen.findAllByRole('menuitemradio')).map((i) => i.textContent)).toEqual([
      '✓Reeltinee PreferredOff',
      'Off',
      'GermanBurned in',
      'Captions (CC1)',
    ]);
    // Captions are shown in place: no new ticket.
    fireEvent.click(screen.getByRole('menuitemradio', { name: /Captions/ }));
    expect(f.calls.filter((c) => c.method === 'POST' && c.url === '/api/v1/playback')).toHaveLength(1);
    expect(JSON.parse(sessionStorage.getItem('reeltinee.tracks.src:m1')!)).toEqual({ subtitle: 0, subtitlePicked: true });
  });

  it('offers only Save data for an item with one audio track, no subtitles and no smaller size', async () => {
    setup(ticket({ tracks: { audio: [tracks.audio[0]!], subtitles: [] } }));
    await screen.findByRole('button', { name: 'Pause' });
    expect(screen.queryByRole('button', { name: 'Subtitles' })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Settings' }));
    expect(screen.getAllByRole('menuitem').map((i) => i.textContent)).toEqual(['Save dataAuto›']);
  });
});

describe('Player, quality', () => {
  afterEach(() => localStorage.clear());

  it('offers Auto and the sizes the ticket offers, and a size takes a new ticket asking for it, kept for this device', async () => {
    const { f } = setup(ticket({ qualities: [{ height: 720, label: '720p' }, { height: 480, label: '480p' }] }));
    const button = await screen.findByRole('button', { name: 'Settings' });
    await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(button);
    expect(screen.getByRole('menuitem', { name: /Quality/ }).textContent).toBe('QualityAuto›');
    fireEvent.click(screen.getByRole('menuitem', { name: /Quality/ }));
    const quality = within(await screen.findByRole('group', { name: 'Quality' }));
    const items = quality.getAllByRole('menuitemradio');
    expect(items.map((i) => i.firstChild?.nextSibling?.textContent)).toEqual(['Auto', 'Up to 720p', 'Up to 480p']);
    // A size is a maximum: the server plays a version within it, converting only when none fits.
    expect(items[1]!.lastChild?.textContent).toBe('Converted on the server if needed');
    expect(items[0]!.getAttribute('aria-checked')).toBe('true');
    expect(items[0]!.getAttribute('title')).toMatch(/Reeltinee picks/);
    fireEvent.click(items[1]!);
    await waitFor(() => expect(f.calls.filter((c) => c.method === 'POST' && c.url === '/api/v1/playback')).toHaveLength(2));
    const posts = f.calls.filter((c) => c.method === 'POST' && c.url === '/api/v1/playback');
    expect(posts[0]!.body).not.toHaveProperty('max_height');
    expect(posts[1]!.body).toMatchObject({ max_height: 720 });
    expect(localStorage.getItem('reeltinee.maxHeight')).toBe('720');
  });

  it('shows only Save data when the ticket offers no smaller size', async () => {
    setup();
    const button = await screen.findByRole('button', { name: 'Settings' });
    await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(button);
    expect(screen.queryByRole('menuitem', { name: /Quality/ })).toBeNull();
    fireEvent.click(screen.getByRole('menuitem', { name: /Save data/ }));
    expect(screen.getByRole('group', { name: 'Save data' })).toBeTruthy();
  });
});

describe('Player, low data mode', () => {
  afterEach(() => {
    localStorage.clear();
    Object.defineProperty(navigator, 'connection', { value: undefined, configurable: true });
  });

  it('asks on mobile data for at most 720p, and labels the play "Save data"', async () => {
    Object.defineProperty(navigator, 'connection', { value: Object.assign(new EventTarget(), { type: 'cellular' }), configurable: true });
    const { f } = setup();
    expect((await screen.findByTestId('low-data-badge')).textContent).toBe('Save data');
    expect(f.calls[0]!.body).toMatchObject({ low_data: true, max_height: 720 });
  });

  it('is off on Auto where the browser says nothing of its connection', async () => {
    const { f } = setup();
    await screen.findByRole('button', { name: 'Pause' });
    expect(screen.queryByTestId('low-data-badge')).toBeNull();
    expect(f.calls[0]!.body).not.toHaveProperty('low_data');
  });

  it('is set per device in the settings menu, for the next ticket', async () => {
    setup();
    const button = await screen.findByRole('button', { name: 'Settings' });
    await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(button);
    fireEvent.click(screen.getByRole('menuitem', { name: /Save data/ }));
    const items = await screen.findAllByRole('menuitemradio');
    expect(items.map((i) => i.firstChild?.nextSibling?.textContent)).toEqual(['Off', 'Auto', 'On']);
    expect(items[1]!.getAttribute('aria-checked')).toBe('true');
    fireEvent.click(items[2]!);
    expect(localStorage.getItem('reeltinee.lowData')).toBe('on');
    // The ticket playing isn't changed; the next one is held to the cap.
    expect(screen.queryByTestId('low-data-badge')).toBeNull();
    fireEvent.click(button);
    expect(screen.getByRole('menuitem', { name: /Save data/ }).textContent).toContain('On');
  });

  it('starts on with On kept on this device, whatever the connection', async () => {
    localStorage.setItem('reeltinee.lowData', 'on');
    const { f } = setup();
    await screen.findByTestId('low-data-badge');
    expect(f.calls[0]!.body).toMatchObject({ low_data: true, max_height: 720 });
  });
});

describe('Player, skip intro', () => {
  const segments = [
    { type: 'intro' as const, start_ms: 0, end_ms: 60_000 },
    { type: 'credits' as const, start_ms: 550_000, end_ms: 600_000 },
  ];
  const hls = { method: 'remux' as const, url: '/api/v1/playback/t1/master.m3u8?exp=1&sig=s', segments };

  it('offers to skip the intro, and seeks to its end through the server', async () => {
    const { f } = setup(ticket(hls));
    const button = await screen.findByRole('button', { name: 'Skip intro' });
    fireEvent.click(button);
    // Gone at once: the position is the seek's target.
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Skip intro' })).toBeNull());
    await waitFor(() => expect(f.calls.some((c) => c.url.endsWith('/seek'))).toBe(true));
    expect(f.calls.find((c) => c.url.endsWith('/seek'))!.body).toEqual({ position_ms: 60000 });
  });

  it('credits a community database beside its marker, and not the library', async () => {
    setup(ticket({ ...hls, segments: [{ ...segments[0]!, credit: 'SkipDB', credit_text: 'Contains data from SkipDB (skipdb.tv), available under the ODbL.' }] }));
    await screen.findByRole('button', { name: 'Skip intro' });
    const credit = screen.getByTestId('skip-credit');
    expect(credit.textContent).toBe('Skip times from SkipDB');
    expect(credit.getAttribute('title')).toContain('ODbL');
  });

  it('shows no credit for the library\'s own marker', async () => {
    setup(ticket(hls));
    await screen.findByRole('button', { name: 'Skip intro' });
    expect(screen.queryByTestId('skip-credit')).toBeNull();
  });

  it('skips with OK on a remote, and leaves Space to play and pause', async () => {
    const { f, container } = setup(ticket(hls));
    const video = container.querySelector('video')!;
    await screen.findByRole('button', { name: 'Skip intro' });
    FakeHls.instances[0]!.emit(FakeHls.Events.MANIFEST_PARSED);
    await waitFor(() => expect(video.paused).toBe(false));
    fireEvent.keyDown(document.body, { key: ' ' });
    fireEvent.keyUp(document.body, { key: ' ' });
    expect(video.paused).toBe(true);
    expect(f.calls.some((c) => c.url.endsWith('/seek'))).toBe(false);
    fireEvent.keyDown(document.body, { key: 'Enter' });
    await waitFor(() => expect(f.calls.some((c) => c.url.endsWith('/seek'))).toBe(true));
  });

  it('has no button outside a skippable segment', async () => {
    setup(ticket({ segments: [{ type: 'recap', start_ms: 30_000, end_ms: 60_000 }] }));
    await screen.findByRole('button', { name: 'Pause' });
    expect(screen.queryByRole('button', { name: /Skip/ })).toBeNull();
  });
});

describe('Player, auto-skip', () => {
  const segments = [{ type: 'intro' as const, start_ms: 0, end_ms: 60_000 }];
  const hls = { method: 'remux' as const, url: '/api/v1/playback/t1/master.m3u8?exp=1&sig=s', segments };
  const seeks = (f: ReturnType<typeof routedFetch>) => f.calls.filter((c) => c.url.endsWith('/seek')).map((c) => c.body);

  it('skips an intro playback starts in, and Undo goes back to it for good', async () => {
    const { f } = setup(ticket({ ...hls, auto_skip: ['intro'] }));
    await waitFor(() => expect(FakeHls.instances).toHaveLength(1));
    FakeHls.instances[0]!.emit(FakeHls.Events.MANIFEST_PARSED);
    await waitFor(() => expect(seeks(f)).toEqual([{ position_ms: 60000 }]));
    // Once the jump has landed (the video's time is there).
    await screen.findByText('Skipped intro', undefined, { timeout: 3000 });
    expect(screen.queryByRole('button', { name: 'Skip intro' })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }));
    await waitFor(() => expect(seeks(f)).toEqual([{ position_ms: 60000 }, { position_ms: 0 }]));
    expect(screen.queryByText('Skipped intro')).toBeNull();
    // Back in the intro it plays, with the button, and isn't skipped again.
    await screen.findByRole('button', { name: 'Skip intro' });
    expect(seeks(f)).toHaveLength(2);
  });

  // On a conversion the skip fired 0.5 s in, when the playlist held
  // ~8 s; the notice showed while the jump fell short at 0:08.
  it('on a conversion, shows the notice only once the jump lands past the intro', async () => {
    const { f, container } = setup(ticket({ ...hls, method: 'transcode', auto_skip: ['intro'] }));
    const video = container.querySelector('video')!;
    const playlist = { edge: 8 };
    let time = 0;
    Object.defineProperty(video, 'currentTime', { configurable: true, get: () => time, set: (s: number) => (time = Math.min(s, playlist.edge)) });
    // A video that plays, as a browser's does.
    let playing = false;
    Object.defineProperty(video, 'paused', { configurable: true, get: () => !playing });
    video.play = () => {
      if (!playing) {
        playing = true;
        video.dispatchEvent(new Event('play'));
      }
      return Promise.resolve();
    };
    video.pause = () => {
      if (playing) {
        playing = false;
        video.dispatchEvent(new Event('pause'));
      }
    };
    await waitFor(() => expect(FakeHls.instances).toHaveLength(1));
    const h = FakeHls.instances[0]!;
    Object.assign(h, { currentLevel: 0, levels: [{ details: playlist }] });
    void video.play();
    h.emit(FakeHls.Events.MANIFEST_PARSED);
    await waitFor(() => expect(seeks(f)).toEqual([{ position_ms: 60000 }]));
    // Waiting for the run to write 1:00: no jump yet, no notice.
    await new Promise((r) => setTimeout(r, 1000));
    expect(time).toBe(0);
    expect(screen.queryByText('Skipped intro')).toBeNull();
    // The picture holds behind the spinner; the controls stay as playing.
    expect(screen.getByTestId('loading-spinner')).toBeTruthy();
    expect(screen.getByText('Seeking...')).toBeTruthy();
    expect(video.paused).toBe(true);
    expect(screen.queryByRole('button', { name: 'Play' })).toBeNull();
    playlist.edge = 64;
    await screen.findByText('Skipped intro', undefined, { timeout: 3000 });
    expect(time).toBe(60);
    expect(video.paused).toBe(false);
  });

  it('leaves the intro to the button without auto_skip', async () => {
    const { f } = setup(ticket(hls));
    await screen.findByRole('button', { name: 'Skip intro' });
    expect(seeks(f)).toEqual([]);
    expect(screen.queryByText('Skipped intro')).toBeNull();
  });
});

describe('Player, next episode', () => {
  const nextItem = { ref: 'src:e6', kind: 'episode' as const, title: 'The Next One', number: 6, source: { id: 'src', name: 'S', kind: 'jellyfin' } };
  const credits = { segments: [{ type: 'credits' as const, start_ms: 550_000, end_ms: 600_000 }] };

  function setupEpisode(t = ticket(credits), startMs = 560_000, next: unknown = { item: nextItem, season: 2 }, episode = true) {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, t),
      'POST /api/v1/playback/t1/progress': () => noContent(),
      'DELETE /api/v1/playback/t1': () => noContent(),
      'GET /api/v1/items/*': () => json(200, next),
    });
    const onClose = vi.fn();
    const onNext = vi.fn();
    const r = render(
      <Player
        item="src:e5"
        title="Episode 5"
        startMs={startMs}
        onClose={onClose}
        client={f.client}
        loadHls={async () => FakeHls.asClass()}
        episode={episode}
        onNext={onNext}
      />,
    );
    return { f, onClose, onNext, ...r };
  }

  it('keeps auto-next inside a minimized player and restores video focus on expansion', async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket(credits)),
      'POST /api/v1/playback/t1/progress': () => noContent(),
      'DELETE /api/v1/playback/t1': () => noContent(),
      'GET /api/v1/items/*': ({ url }) => json(200, url.endsWith('/next') ? { item: nextItem } :
        { ...nextItem, ref: 'src:e5', title: 'Episode 5' }),
    });
    const url = location.href;
    const replacePlay = vi.fn();
    const frame = (small: boolean) => <PlayerFrame small={small} expand={vi.fn()} minimize={vi.fn()} stop={vi.fn()} replacePlay={replacePlay}>
      <PlayerPage ref_="src:e5" start={560000} client={f.client} onClose={vi.fn()} />
    </PlayerFrame>;
    const { container, rerender } = render(frame(false));
    await screen.findByRole('region', { name: 'Next episode' });
    rerender(frame(true));
    expect(document.activeElement).toBe(screen.getByLabelText('Expand player'));
    rerender(frame(false));
    await waitFor(() => expect(document.activeElement).toBe(container.querySelector('.watch-player')));
    rerender(frame(true));
    fireEvent(container.querySelector('video')!, new Event('ended'));
    await waitFor(() => expect(replacePlay).toHaveBeenCalledWith('/play/src%3Ae6'));
    expect(location.href).toBe(url);
  });

  it('offers the next episode in the credits, and plays it, this one ending as watched', async () => {
    const { f, onNext } = setupEpisode();
    const card = await screen.findByRole('region', { name: 'Next episode' });
    expect(card.textContent).toContain('S2 · E6 The Next One');
    expect(f.calls.find((c) => c.url.includes('/items/'))!.url).toBe('/api/v1/items/src%3Ae5/next');
    fireEvent.click(screen.getByRole('button', { name: '▶ Play' }));
    expect(onNext).toHaveBeenCalledWith('src:e6');
    await waitFor(() => expect(deletes(f)).toHaveLength(1));
    expect(deletes(f)[0]!.body).toEqual({ position_ms: 600000 });
  });

  it('plays the next when the countdown runs out', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    try {
      const { onNext } = setupEpisode();
      const card = await screen.findByRole('region', { name: 'Next episode' });
      await waitFor(() => expect(card.textContent).toContain('in 10 s'));
      // Preact runs the countdown's effect after a frame (real timers).
      await new Promise((r) => setTimeout(r, 100));
      act(() => {
        vi.advanceTimersByTime(4000);
      });
      expect(card.textContent).toContain('in 6 s');
      expect(onNext).not.toHaveBeenCalled();
      act(() => {
        vi.advanceTimersByTime(6000);
      });
      await waitFor(() => expect(onNext).toHaveBeenCalledWith('src:e6', true));
    } finally {
      vi.useRealTimers();
    }
  });

  it('is 30 seconds before the end without a credits segment', async () => {
    setupEpisode(ticket(), 560_000);
    await screen.findByRole('button', { name: 'Pause' });
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Next episode' })).toBeNull());
    act(() => cleanup());
    setupEpisode(ticket(), 575_000);
    await screen.findByRole('region', { name: 'Next episode' });
  });

  it('goes to the next episode when the video ends', async () => {
    const { container, onNext, onClose } = setupEpisode();
    await screen.findByRole('region', { name: 'Next episode' });
    fireEvent(container.querySelector('video')!, new Event('ended'));
    await waitFor(() => expect(onNext).toHaveBeenCalledWith('src:e6', true));
    expect(onClose).not.toHaveBeenCalled();
  });

  it('dismisses with Cancel or Back, and then closes at the end', async () => {
    const { container, onNext, onClose } = setupEpisode();
    await screen.findByRole('region', { name: 'Next episode' });
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByRole('region', { name: 'Next episode' })).toBeNull();
    expect(onClose).not.toHaveBeenCalled();
    fireEvent(container.querySelector('video')!, new Event('ended'));
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(onNext).not.toHaveBeenCalled();
  });

  it('plays the next with OK', async () => {
    const { onNext } = setupEpisode();
    await screen.findByRole('region', { name: 'Next episode' });
    fireEvent.keyDown(document.body, { key: 'Enter' });
    expect(onNext).toHaveBeenCalledWith('src:e6');
  });

  it('offers nothing after the last episode, or for a film', async () => {
    const { f } = setupEpisode(ticket(credits), 560_000, {});
    await screen.findByRole('button', { name: 'Pause' });
    await waitFor(() => expect(f.calls.some((c) => c.url.includes('/next'))).toBe(true));
    expect(screen.queryByRole('region', { name: 'Next episode' })).toBeNull();
    act(() => cleanup());
    const film = setupEpisode(ticket(credits), 560_000, { item: nextItem }, false);
    await screen.findByRole('button', { name: 'Pause' });
    expect(film.f.calls.some((c) => c.url.includes('/next'))).toBe(false);
    expect(screen.queryByRole('region', { name: 'Next episode' })).toBeNull();
  });
});

describe('Player, stalls', () => {
  const versions = [
    { id: 'v0', label: '2160p HEVC · TrueHD 7.1 · 31 Mbps', selected: true },
    { id: 'v8', label: '1080p H.264 · DD+ 5.1 · 10 Mbps' },
  ];

  /** Plays past the start, then stops to load three times for 1.5 s. */
  async function stutter(video: HTMLVideoElement) {
    await waitFor(() => expect(video.paused).toBe(false));
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] });
    try {
      act(() => {
        video.dispatchEvent(new Event('playing'));
        vi.advanceTimersByTime(11_000);
        for (let i = 0; i < 3; i++) {
          video.dispatchEvent(new Event('waiting'));
          vi.advanceTimersByTime(1500);
          video.dispatchEvent(new Event('playing'));
          vi.advanceTimersByTime(10_000);
        }
      });
    } finally {
      vi.useRealTimers();
    }
  }

  it('offers the other versions, and switches on a choice', async () => {
    const { f, container } = setup(ticket({ versions }));
    await stutter(container.querySelector('video')!);
    const notice = await screen.findByRole('region', { name: 'Playback keeps stopping' });
    expect(notice.textContent).toContain('This keeps stopping to load.');
    // Only the versions not playing.
    expect(screen.queryByRole('button', { name: versions[0]!.label })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: versions[1]!.label }));
    await waitFor(() => expect(f.calls.filter((c) => c.method === 'POST' && c.url === '/api/v1/playback')).toHaveLength(2));
    expect(f.calls.filter((c) => c.method === 'POST' && c.url === '/api/v1/playback')[1]!.body).toMatchObject({ version: 'v8' });
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Playback keeps stopping' })).toBeNull());
  });

  it('keeps watching, and goes into the notice with OK and out with Back', async () => {
    const { container, onClose } = setup(ticket({ versions }));
    await stutter(container.querySelector('video')!);
    await screen.findByRole('region', { name: 'Playback keeps stopping' });
    fireEvent.keyDown(document.body, { key: 'Enter' });
    const first = screen.getByRole('button', { name: versions[1]!.label });
    expect(document.activeElement).toBe(first);
    fireEvent.keyDown(first, { key: 'ArrowRight' });
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Keep watching' }));
    fireEvent.keyDown(document.activeElement!, { key: 'Escape' });
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Playback keeps stopping' })).toBeNull());
    expect(onClose).not.toHaveBeenCalled();
  });

  it('says the server may be busy when there is no other version', async () => {
    const { container } = setup();
    await stutter(container.querySelector('video')!);
    const notice = await screen.findByRole('region', { name: 'Playback keeps stopping' });
    expect(notice.textContent).toContain('Playback keeps stopping. The server or connection may be busy.');
    expect(notice.querySelectorAll('button')).toHaveLength(1);
    fireEvent.click(screen.getByRole('button', { name: 'Keep watching' }));
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Playback keeps stopping' })).toBeNull());
  });
});

describe('Player, new player', () => {
  const RAW = { raw_url: '/api/v1/playback/t1/raw.m3u8?exp=1&sig=r', probe_url: '/api/v1/playback/t1/probe?exp=1&sig=p' };
  const FILM = { raw_url: '/api/v1/playback/t1/file?exp=1&sig=f', probe_url: '/api/v1/playback/t1/probe?exp=1&sig=p' };
  afterEach(() => localStorage.clear());

  function setupNew(o: { live?: boolean; possible?: boolean; engine?: FakeEngine | null; captions?: boolean } = {}) {
    const live = o.live ?? true;
    const f = routedFetch({
      'POST /api/v1/playback': (c) => {
        const raw = !!(c.body as { raw?: boolean }).raw;
        if (!live && raw) {
          // A film the server plays from its file.
          return json(
            201,
            ticket({
              url: FILM.raw_url,
              ...FILM,
              tracks: { audio: [], subtitles: [{ index: 3, label: 'English', delivery: 'webvtt', url: '/api/v1/playback/t1/text3.vtt?exp=1&sig=v' }] },
            }),
          );
        }
        return json(
          201,
          ticket({
            method: 'remux',
            url: '/api/v1/playback/t1/master.m3u8?exp=1&sig=s',
            duration_ms: live ? 0 : 600_000,
            live,
            ...(live && raw ? RAW : {}),
            ...(o.captions ? { tracks: { audio: [], subtitles: [{ index: 0, label: 'Captions (CC1)', delivery: 'captions' as const }] } } : {}),
          }),
        );
      },
      'POST /api/v1/playback/t1/progress': () => noContent(),
      'DELETE /api/v1/playback/t1': () => noContent(),
      'GET /api/v1/playback/t1/text3.vtt': () => new Response('WEBVTT\n\n00:00:01.000 --> 00:00:09.000\n<i>Hello</i> &amp; welcome\n\n'),
      'GET /api/v1/channels/*': () => json(200, { channel: { ref: 'src:c1', kind: 'channel', title: 'BBC One' }, now: null, next: null }),
    });
    const engine = o.engine === undefined ? new FakeEngine() : o.engine;
    const r = render(
      <Player
        item="src:c1"
        title="BBC One"
        startMs={0}
        onClose={vi.fn()}
        client={f.client}
        loadHls={async () => FakeHls.asClass()}
        newPlayer={{ possible: () => o.possible ?? true, load: async () => engine }}
      />,
    );
    return { f, engine: engine!, ...r };
  }

  const openMenu = async () => {
    fireEvent.click(await screen.findByRole('button', { name: 'Settings' }));
    return screen.findByRole('menu');
  };

  it('offers the new player in the menu on a live channel, kept per browser, and switches to it', async () => {
    localStorage.setItem('reeltinee.newPlayer', 'off');
    const { f, engine } = setupNew();
    await openMenu();
    const item = await screen.findByRole('menuitemcheckbox', { name: /^Playback:/ });
    expect(item.getAttribute('aria-checked')).toBe('false');
    // A channel with no tracks to choose has only the player and low data mode in its menu.
    expect(screen.getAllByRole('menuitem').map((i) => i.textContent)).toEqual(['Save dataAuto›']);
    expect(f.calls[0]!.body).not.toHaveProperty('raw');
    fireEvent.click(item);
    expect(localStorage.getItem('reeltinee.newPlayer')).toBe('on');
    await waitFor(() => expect(engine.starts).toHaveLength(1));
    const posts = f.calls.filter((c) => c.method === 'POST' && c.url === '/api/v1/playback');
    expect(posts[1]!.body).toMatchObject({ raw: true });
    expect((engine.starts[0] as LiveEngineOptions).playlistURL).toBe(RAW.raw_url);
    // It draws in its own box in its stage, inside the surface.
    expect(engine.starts[0]!.container.parentElement!.parentElement).toBe(screen.getByTestId('new-player'));
    await waitFor(() => expect(screen.getByTestId('new-player').className).not.toContain('invisible'));
    expect(document.querySelector('video')!.className).toContain('invisible');
    expect(screen.queryByRole('button', { name: 'Picture in picture' })).toBeNull();
    await openMenu();
    expect(screen.getByRole('menuitemcheckbox', { name: /^Playback:/ }).getAttribute('aria-checked')).toBe('true');
  });

  it("pops the new player's picture out into a Document Picture-in-Picture window, and back", async () => {
    const doc = document.implementation.createHTMLDocument('pip');
    const t = new EventTarget();
    const pw = {
      document: doc,
      closed: false,
      requestAnimationFrame: (cb: FrameRequestCallback) => setTimeout(() => cb(0), 16) as unknown as number,
      cancelAnimationFrame: (id: number) => clearTimeout(id),
      addEventListener: t.addEventListener.bind(t),
      close: vi.fn(() => t.dispatchEvent(new Event('pagehide'))),
    };
    const requestWindow = vi.fn(async () => pw as unknown as Window);
    const win = window as Window & { documentPictureInPicture?: unknown };
    win.documentPictureInPicture = { requestWindow };
    try {
      const { engine } = setupNew();
      await waitFor(() => expect(engine.starts).toHaveLength(1));
      const canvas = document.createElement('canvas');
      canvas.className = 'webgpuPlayerCanvas';
      engine.starts[0]!.container.appendChild(canvas);
      await waitFor(() => expect(screen.getByTestId('new-player').className).not.toContain('invisible'));
      const stage = engine.starts[0]!.container.parentElement!;
      fireEvent.click(await screen.findByRole('button', { name: 'Picture in picture' }));
      await screen.findByText('Playing in picture in picture');
      expect(requestWindow).toHaveBeenCalledTimes(1);
      expect(stage.parentNode).toBe(doc.body);
      // The window has its own play and pause.
      expect(doc.body.querySelector('button[aria-label="Play"], button[aria-label="Pause"]')).not.toBeNull();
      // Pressed again, it closes, and the picture is back on the page.
      fireEvent.click(screen.getByRole('button', { name: 'Picture in picture' }));
      expect(pw.close).toHaveBeenCalled();
      expect(stage.parentNode).toBe(screen.getByTestId('new-player'));
      await waitFor(() => expect(screen.queryByText('Playing in picture in picture')).toBeNull());
    } finally {
      delete win.documentPictureInPicture;
    }
  });

  it('starts in the new player for a viewer who never chose', async () => {
    const { f, engine } = setupNew();
    await waitFor(() => expect(engine.starts).toHaveLength(1));
    expect(f.calls[0]!.body).toMatchObject({ raw: true });
    await openMenu();
    expect(screen.getByRole('menuitemcheckbox', { name: /^Playback:/ }).getAttribute('aria-checked')).toBe('true');
  });

  it('starts in the new player when it was turned on, and falls back with a plain note, the reason behind Details', async () => {
    localStorage.setItem('reeltinee.newPlayer', 'on');
    const { f, engine } = setupNew();
    await waitFor(() => expect(engine.starts).toHaveLength(1));
    expect(f.calls[0]!.body).toMatchObject({ raw: true });
    act(() => engine.status('failed', 'rejoined too often'));
    const note = await screen.findByRole('status');
    expect(note.querySelector('p')!.textContent).toBe(NEW_PLAYER_FALLBACK);
    // The diagnostic is folded away: a member sees the sentence, and Details opens it.
    const details = screen.getByTestId('notice-details') as HTMLDetailsElement;
    expect(details.open).toBe(false);
    expect(details.querySelector('summary')!.textContent).toBe('Details');
    expect(details.textContent).toContain('rejoined too often');
    await waitFor(() => expect(FakeHls.instances).toHaveLength(1));
    expect(screen.getByTestId('new-player').className).toContain('invisible');
    expect(document.querySelector('video')!.className).not.toContain('invisible');
  });

  it('offers it on a film too, which plays from its file with its subtitle drawn over the picture', async () => {
    localStorage.setItem('reeltinee.newPlayer', 'on');
    const { f, engine } = setupNew({ live: false });
    await waitFor(() => expect(engine.starts).toHaveLength(1));
    expect(f.calls[0]!.body).toMatchObject({ raw: true });
    expect(engine.starts[0] as FileEngineOptions).toMatchObject({ fileURL: FILM.raw_url, probeURL: FILM.probe_url, startAt: 0 });
    await waitFor(() => expect(screen.getByTestId('new-player').className).not.toContain('invisible'));
    await openMenu();
    expect(screen.getByRole('menuitemcheckbox', { name: /^Playback:/ }).getAttribute('aria-checked')).toBe('true');
    // The subtitles are a row of the same menu.
    fireEvent.click(screen.getByRole('menuitem', { name: /Subtitles/ }));
    expect(screen.queryByRole('menuitemcheckbox', { name: /^Playback:/ })).toBeNull();
    fireEvent.click(await screen.findByRole('menuitemradio', { name: 'English' }));
    engine.time(2);
    expect((await screen.findByTestId('new-player-subtitle', {}, { timeout: 3000 })).textContent).toBe('Hello & welcome');
  });

  it("draws a channel's closed captions as the decoder gave them, brackets and all", async () => {
    localStorage.setItem('reeltinee.newPlayer', 'on');
    const { engine } = setupNew({ captions: true });
    await waitFor(() => expect(engine.starts).toHaveLength(1));
    act(() => engine.status('playing'));
    await openMenu();
    fireEvent.click(screen.getByRole('menuitem', { name: /Subtitles/ }));
    fireEvent.click(await screen.findByRole('menuitemradio', { name: 'Captions (CC1)' }));
    act(() => engine.captions('<APPLAUSE> &amp; more'));
    expect((await screen.findByTestId('new-player-subtitle')).textContent).toBe('<APPLAUSE> &amp; more');
  });

  it("draws text subtitles in this browser's subtitle size and background", async () => {
    localStorage.setItem('reeltinee.newPlayer', 'on');
    localStorage.setItem('reeltinee.subtitleStyle', JSON.stringify({ size: 'xlarge', background: 'solid' }));
    const { engine } = setupNew({ captions: true });
    await waitFor(() => expect(engine.starts).toHaveLength(1));
    act(() => engine.status('playing'));
    await openMenu();
    fireEvent.click(screen.getByRole('menuitem', { name: /Subtitles/ }));
    fireEvent.click(await screen.findByRole('menuitemradio', { name: 'Captions (CC1)' }));
    act(() => engine.captions('Hello'));
    const sub = await screen.findByTestId('new-player-subtitle');
    expect(sub.classList).toContain('subtitle');
    expect(sub.getAttribute('data-sub-size')).toBe('xlarge');
    expect(sub.getAttribute('data-sub-bg')).toBe('solid');
    // The browser's own player's text tracks (::cue) follow it too.
    expect(document.querySelector('video')!.getAttribute('data-sub-size')).toBe('xlarge');
  });

  it("isn't offered without WebGPU or when its files don't load", async () => {
    for (const o of [{ possible: false }, { engine: null }]) {
      localStorage.setItem('reeltinee.newPlayer', 'on');
      const { f, engine, unmount } = setupNew(o);
      await waitFor(() => expect(FakeHls.instances.length).toBeGreaterThan(0));
      await act(async () => {});
      fireEvent.click(screen.getByRole('button', { name: 'Settings' }));
      expect(screen.queryByRole('menuitemcheckbox', { name: /^Playback:/ })).toBeNull();
      if (o.possible === false) expect(f.calls[0]!.body).not.toHaveProperty('raw');
      if (engine) expect(engine.starts).toHaveLength(0);
      act(() => unmount());
      FakeHls.instances = [];
    }
  });
});

describe('Player, Cast', () => {
  const UA = navigator.userAgent;
  type CastListener = (e: { castState?: string; sessionState?: string }) => void;

  function chromium() {
    Object.defineProperty(navigator, 'userAgent', {
      value: 'Mozilla/5.0 (X11; Linux x86_64) Chrome/120.0.0.0 Safari/537.36',
      configurable: true,
    });
  }

  /** Enough of the sender SDK: the globals cast.ts reads, and a session that records its media. */
  function mockCast(initialState = 'NOT_CONNECTED') {
    const listeners = new Map<string, CastListener[]>();
    const emit = (type: string, event: { castState?: string; sessionState?: string }) => {
      for (const fn of listeners.get(type) ?? []) fn(event);
    };
    const clock = { time: 0 };
    const receiver: CastMediaSession = { getEstimatedTime: () => clock.time };
    let request: CastLoadRequest | null = null;
    const session: CastSession = {
      getCastDevice: () => ({ friendlyName: 'Living Room TV' }),
      getMediaSession: () => receiver,
      loadMedia: vi.fn(async (r: CastLoadRequest) => {
        request = r;
        return receiver;
      }),
    };
    let current: CastSession | null = null;
    const state = { cast: initialState };
    const requestSession = vi.fn(async () => {
      current = session;
      state.cast = 'CONNECTED';
      emit('sessionstatechanged', { sessionState: 'SESSION_STARTED' });
    });
    const ctx: CastContext = {
      setOptions: vi.fn(),
      getCastState: () => state.cast,
      getCurrentSession: () => current,
      requestSession,
      addEventListener: (type, fn) => {
        listeners.set(type, [...(listeners.get(type) ?? []), fn]);
      },
      removeEventListener: (type, fn) => {
        listeners.set(type, (listeners.get(type) ?? []).filter((x) => x !== fn));
      },
    };
    const events = { CAST_STATE_CHANGED: 'caststatechanged', SESSION_STATE_CHANGED: 'sessionstatechanged' };
    const framework: CastFramework = {
      CastContext: { getInstance: () => ctx },
      CastContextEventType: events,
      CastState: { NO_DEVICES_AVAILABLE: 'NO_DEVICES_AVAILABLE', NOT_CONNECTED: 'NOT_CONNECTED', CONNECTING: 'CONNECTING', CONNECTED: 'CONNECTED' },
      SessionState: { SESSION_STARTED: 'SESSION_STARTED', SESSION_RESUMED: 'SESSION_RESUMED', SESSION_ENDED: 'SESSION_ENDED' },
    };
    class MediaInfo implements CastMediaInfo {
      streamType = '';
      metadata?: CastMediaMetadata;
      currentTime?: number;
      constructor(
        readonly contentId: string,
        readonly contentType: string,
      ) {}
    }
    class GenericMediaMetadata implements CastMediaMetadata {
      title?: string;
      images?: { url: string }[];
    }
    class LoadRequest implements CastLoadRequest {
      constructor(readonly mediaInfo: CastMediaInfo) {}
    }
    const media: CastMediaNamespace = {
      DEFAULT_MEDIA_RECEIVER_APP_ID: 'CC1AD845',
      StreamType: { LIVE: 'LIVE', BUFFERED: 'BUFFERED' },
      MediaInfo,
      GenericMediaMetadata,
      LoadRequest,
    };
    const api: CastNamespace = { framework, media, AutoJoinPolicy: { ORIGIN_SCOPED: 'origin_scoped' } };
    window.cast = api;
    window.chrome = { cast: api };
    return { api, ctx, session, clock, request: () => request, emit, events, requestSession };
  }

  afterEach(() => {
    Object.defineProperty(navigator, 'userAgent', { value: UA, configurable: true });
    for (const s of document.head.querySelectorAll('script[src^="https://www.gstatic.com"]')) s.remove();
    delete window.cast;
    delete window.chrome;
    delete window.__onGCastApiAvailable;
  });

  it('has no Cast button without the SDK', async () => {
    chromium();
    setup();
    await waitFor(() => expect(document.head.querySelector('script[src^="https://www.gstatic.com"]')).not.toBeNull());
    act(() => {
      document.head.querySelector('script[src^="https://www.gstatic.com"]')!.dispatchEvent(new Event('error'));
    });
    await screen.findByRole('button', { name: 'Pause' });
    expect(screen.queryByRole('button', { name: 'Cast' })).toBeNull();
  });

  it('offers Cast before a device is found, saying none is yet', async () => {
    chromium();
    mockCast('NO_DEVICES_AVAILABLE');
    setup();
    const button = await screen.findByRole('button', { name: 'Cast' });
    expect(button.title).toBe('Cast (no device found yet)');
  });

  it('says when a receiver is available, and when one goes', async () => {
    chromium();
    const cast = mockCast();
    setup();
    const button = await screen.findByRole('button', { name: 'Cast' });
    expect(button.getAttribute('aria-pressed')).toBe('false');
    expect(button.title).toBe('Cast');
    act(() => cast.emit(cast.events.CAST_STATE_CHANGED, { castState: 'NO_DEVICES_AVAILABLE' }));
    await waitFor(() => expect(screen.getByRole('button', { name: 'Cast' }).title).toBe('Cast (no device found yet)'));
  });

  it('requests a session and loads the ticket at the current position and poster', async () => {
    chromium();
    const cast = mockCast();
    const { container } = setup(ticket(), '/api/v1/images/m1');
    const video = container.querySelector('video')!;
    await screen.findByRole('button', { name: 'Cast' });
    await waitFor(() => expect(video.paused).toBe(false));
    video.currentTime = 42;
    cast.clock.time = 55;
    fireEvent.click(screen.getByRole('button', { name: 'Cast' }));
    await waitFor(() => expect(cast.request()).not.toBeNull());
    expect(cast.requestSession).toHaveBeenCalledTimes(1);
    const info = cast.request()!.mediaInfo;
    expect(info.contentId).toBe(new URL('/api/v1/playback/t1/file?exp=9&sig=s', location.href).href);
    expect(info.contentType).toBe('video/mp4');
    expect(info.streamType).toBe('BUFFERED');
    expect(info.currentTime).toBe(42);
    expect(info.metadata?.title).toBe('A Film');
    expect(info.metadata?.images).toEqual([{ url: new URL('/api/v1/images/m1', location.href).href }]);
    // The local video pauses while the receiver plays.
    expect(video.paused).toBe(true);
    expect(await screen.findByText('Playing on Living Room TV')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Cast' }).getAttribute('aria-pressed')).toBe('true');
    expect(screen.getByRole('button', { name: 'Play' }).hasAttribute('disabled')).toBe(true);
    for (const key of [' ', 'MediaPlay', 'MediaPlayPause']) {
      fireEvent.keyDown(window, { key });
      expect(video.paused).toBe(true);
    }
    await act(async () => { await video.play(); });
    expect(video.paused).toBe(true);
    // The session's end resumes here where the receiver was.
    act(() => cast.emit(cast.events.SESSION_STATE_CHANGED, { sessionState: 'SESSION_ENDED' }));
    await waitFor(() => expect(video.currentTime).toBeCloseTo(55));
    expect(video.paused).toBe(false);
  });

  it.each([true, false])('restores local playback and retries a failed Cast load (paused %s)', async paused => {
    chromium();
    const cast = mockCast();
    vi.mocked(cast.session.loadMedia).mockImplementationOnce(() => {
      if (paused) throw new Error('Load failed');
      return Promise.reject(new Error('Load failed'));
    });
    const { container } = setup(ticket());
    const video = container.querySelector('video')!;
    const button = await screen.findByRole('button', { name: 'Cast' });
    await waitFor(() => expect(video.paused).toBe(false));
    video.currentTime = 42;
    if (paused) act(() => video.pause());
    fireEvent.click(button);
    await screen.findByText('The TV couldn’t load this video.');
    expect(screen.queryByText('Playing on Living Room TV')).toBeNull();
    expect(video.paused).toBe(paused);
    expect(video.currentTime).toBe(42);
    expect(cast.session.loadMedia).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    await screen.findByText('Playing on Living Room TV');
    expect(cast.request()?.mediaInfo.currentTime).toBe(42);
    expect(video.paused).toBe(true);
  });

  it('loads a live ticket as HLS with no start time', async () => {
    chromium();
    const cast = mockCast();
    setup(ticket({ method: 'remux', url: '/api/v1/playback/t1/master.m3u8?exp=1&sig=s', duration_ms: 0, live: true }));
    await screen.findByText('Live');
    fireEvent.click(screen.getByRole('button', { name: 'Cast' }));
    await waitFor(() => expect(cast.request()).not.toBeNull());
    const info = cast.request()!.mediaInfo;
    expect(info.contentId).toBe(new URL('/api/v1/playback/t1/master.m3u8?exp=1&sig=s', location.href).href);
    expect(info.contentType).toBe('application/x-mpegURL');
    expect(info.streamType).toBe('LIVE');
    expect(info.currentTime).toBeUndefined();
  });
});

describe('Player, AirPlay', () => {
  afterEach(() => {
    delete window.WebKitPlaybackTargetAvailabilityEvent;
  });

  it('shows the button in Safari, says whether a target is found, and opens its picker', async () => {
    Object.defineProperty(window, 'WebKitPlaybackTargetAvailabilityEvent', { configurable: true, value: Event });
    const { container } = setup();
    const video = container.querySelector('video')!;
    await screen.findByRole('button', { name: 'Pause' });
    expect(video.getAttribute('x-webkit-airplay')).toBe('allow');
    expect(video.disableRemotePlayback).toBe(false);
    expect(screen.getByRole('button', { name: 'AirPlay' }).title).toBe('AirPlay (no device found yet)');

    const availability = (value: string) => {
      const e = new Event('webkitplaybacktargetavailabilitychanged');
      Object.defineProperty(e, 'availability', { value });
      act(() => {
        video.dispatchEvent(e);
      });
    };
    availability('available');
    const button = screen.getByRole('button', { name: 'AirPlay' });
    expect(button.title).toBe('AirPlay');
    const picker = vi.fn();
    video.webkitShowPlaybackTargetPicker = picker;
    fireEvent.click(button);
    expect(picker).toHaveBeenCalledTimes(1);

    availability('not-available');
    expect(button.title).toBe('AirPlay (no device found yet)');
  });

});

describe('Player, preferences', () => {
  beforeEach(() => {
    localStorage.clear();
    sessionStorage.clear();
    forgetPrefs();
  });
  afterEach(() => {
    forgetPrefs();
    localStorage.clear();
    sessionStorage.clear();
  });

  it('skips back 10 and forward 30 seconds, on its buttons and the arrow keys, whatever the old skip preference', async () => {
    // An old client's skip_seconds on the account changes nothing.
    await givePrefs({ skip_seconds: 15 } as never);
    const { container } = setup();
    const forward = await screen.findByRole('button', { name: 'Forward 30 seconds' });
    expect(screen.getByRole('button', { name: 'Back 10 seconds' }).textContent).toContain('10');
    expect(forward.textContent).toContain('30');
    const video = container.querySelector('video')!;
    await waitFor(() => expect(video.getAttribute('src')).toContain('/playback/t1/file'));
    video.currentTime = 100;
    fireEvent.click(forward);
    await waitFor(() => expect(video.currentTime).toBe(130));
    fireEvent.keyDown(window, { key: 'ArrowLeft' });
    await waitFor(() => expect(video.currentTime).toBe(120));
    fireEvent.keyDown(window, { key: 'ArrowRight' });
    await waitFor(() => expect(video.currentTime).toBe(150));
  });

  it('shows elapsed and remaining time under the scrubber', async () => {
    setup();
    await screen.findByRole('button', { name: 'Pause' });
    expect(screen.getByTestId('elapsed').textContent).toMatch(/^\d/);
    expect(screen.getByTestId('remaining').textContent).toMatch(/^−/);
  });

  it('switches the time under the scrubber between time left and the total length, and keeps the choice', async () => {
    localStorage.removeItem('reeltinee.timeLabel');
    const { unmount } = setup();
    await screen.findByRole('button', { name: 'Pause' });
    fireEvent.click(screen.getByRole('button', { name: /Show the total length/ }));
    expect(screen.getByTestId('remaining').textContent).toMatch(/^10:00 in all/);
    act(() => unmount());
    setup();
    await screen.findByRole('button', { name: 'Pause' });
    expect(screen.getByTestId('remaining').textContent).toMatch(/^10:00 in all/);
    fireEvent.click(screen.getByRole('button', { name: /Show the time left/ }));
    expect(screen.getByTestId('remaining').textContent).toMatch(/^−/);
    localStorage.removeItem('reeltinee.timeLabel');
  });

  it('skips 10 seconds with J and L, and jumps to a tenth of the item with the number keys', async () => {
    const { container } = setup();
    const video = container.querySelector('video')!;
    await screen.findByRole('button', { name: 'Pause' });
    await waitFor(() => expect(video.getAttribute('src')).toContain('/playback/t1/file'));
    video.currentTime = 100;
    fireEvent.keyDown(window, { key: 'l' });
    await waitFor(() => expect(video.currentTime).toBe(110));
    fireEvent.keyDown(window, { key: 'J' });
    await waitFor(() => expect(video.currentTime).toBe(100));
    // The fake ticket is 10 minutes long.
    fireEvent.keyDown(window, { key: '5' });
    await waitFor(() => expect(video.currentTime).toBe(300));
    fireEvent.keyDown(window, { key: '0' });
    await waitFor(() => expect(video.currentTime).toBe(0));
  });

  it('leaves its letter and number keys alone while the viewer types in a field', async () => {
    const { container } = setup();
    const video = container.querySelector('video')!;
    await screen.findByRole('button', { name: 'Pause' });
    await waitFor(() => expect(video.getAttribute('src')).toContain('/playback/t1/file'));
    video.currentTime = 100;
    const field = document.createElement('input');
    document.body.appendChild(field);
    fireEvent.keyDown(field, { key: '5' });
    fireEvent.keyDown(field, { key: 'l' });
    fireEvent.keyDown(field, { key: ' ' });
    await new Promise((r) => setTimeout(r, 50));
    expect(video.currentTime).toBe(100);
    expect(video.paused).toBe(false);
    field.remove();
  });

  it('plays at double speed while Space is held, and plays or pauses on a tap', async () => {
    const { container } = setup();
    const video = container.querySelector('video')!;
    await screen.findByRole('button', { name: 'Pause' });
    await waitFor(() => expect(video.paused).toBe(false));
    vi.useFakeTimers();
    try {
      video.playbackRate = 1;
      fireEvent.keyDown(document.body, { key: ' ' });
      fireEvent.keyDown(document.body, { key: ' ', repeat: true });
      act(() => {
        vi.advanceTimersByTime(350);
      });
      expect(video.playbackRate).toBe(2);
      expect(video.paused).toBe(false);
      expect(screen.getByTestId('hold-speed').textContent).toBe('2× speed');
      fireEvent.keyUp(document.body, { key: ' ' });
      expect(video.playbackRate).toBe(1);
      expect(video.paused).toBe(false);
      expect(screen.queryByTestId('hold-speed')).toBeNull();

      // A tap: paused at the release, at the same speed.
      fireEvent.keyDown(document.body, { key: ' ' });
      act(() => {
        vi.advanceTimersByTime(100);
      });
      fireEvent.keyUp(document.body, { key: ' ' });
      expect(video.paused).toBe(true);
      expect(video.playbackRate).toBe(1);
      // Paused, Space plays at once.
      fireEvent.keyDown(document.body, { key: ' ' });
      expect(video.paused).toBe(false);
      fireEvent.keyUp(document.body, { key: ' ' });
      expect(video.paused).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });

  it('asks for the preferred languages and quality', async () => {
    await givePrefs({ audio_language: 'fre', subtitles: 'on', subtitle_language: 'spa', max_height: 720 });
    const { f } = setup();
    await waitFor(() => expect(f.calls[0]).toBeTruthy());
    expect(f.calls[0]!.body).toMatchObject({ item: 'src:m1', audio_language: 'fre', subtitle_language: 'spa', max_height: 720 });
  });

  it('asks for no subtitles when they are off, and no limit at the best quality', async () => {
    await givePrefs({ audio_language: 'fre', subtitle_language: 'spa' });
    const { f } = setup();
    await waitFor(() => expect(f.calls[0]).toBeTruthy());
    const body = f.calls[0]!.body as Record<string, unknown>;
    expect(body.audio_language).toBe('fre');
    expect(body).not.toHaveProperty('subtitle_language');
    expect(body).not.toHaveProperty('max_height');
  });

  it("takes this device's limit over the account's", async () => {
    await givePrefs({ max_height: 720 });
    localStorage.setItem('reeltinee.maxHeight', '480');
    const { f } = setup();
    await waitFor(() => expect(f.calls[0]).toBeTruthy());
    expect(f.calls[0]!.body).toMatchObject({ max_height: 480 });
  });

  it("keeps a title's own track choice over the preferred languages", async () => {
    await givePrefs({ audio_language: 'fre', subtitles: 'on', subtitle_language: 'spa' });
    sessionStorage.setItem('reeltinee.tracks.src:m1', JSON.stringify({ audio: 2, subtitle: null }));
    const { f } = setup();
    await waitFor(() => expect(f.calls[0]).toBeTruthy());
    const body = f.calls[0]!.body as Record<string, unknown>;
    expect(body.audio).toBe(2);
    expect(body).not.toHaveProperty('audio_language');
    expect(body).not.toHaveProperty('subtitle_language');
  });

  it('offers the next episode without a countdown when autoplay is off, and stays at the end', async () => {
    await givePrefs({ autoplay_next: false });
    const nextItem = { ref: 'src:e6', kind: 'episode' as const, title: 'The Next One', number: 6, source: { id: 'src', name: 'S', kind: 'jellyfin' } };
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket({ segments: [{ type: 'credits' as const, start_ms: 550_000, end_ms: 600_000 }] })),
      'POST /api/v1/playback/t1/progress': () => noContent(),
      'DELETE /api/v1/playback/t1': () => noContent(),
      'GET /api/v1/items/*': () => json(200, { item: nextItem, season: 2 }),
    });
    const onClose = vi.fn();
    const onNext = vi.fn();
    const { container } = render(
      <Player item="src:e5" title="Episode 5" startMs={560_000} onClose={onClose} client={f.client} loadHls={async () => FakeHls.asClass()} episode onNext={onNext} />,
    );
    const card = await screen.findByRole('region', { name: 'Next episode' });
    expect(card.textContent).toContain('The Next One');
    expect(card.textContent).not.toMatch(/in \d+ s/);
    fireEvent(container.querySelector('video')!, new Event('ended'));
    await new Promise((r) => setTimeout(r, 50));
    expect(onNext).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    // Still theirs to start.
    fireEvent.click(screen.getByRole('button', { name: '▶ Play' }));
    expect(onNext).toHaveBeenCalledWith('src:e6');
  });
});

describe('Player, the line under the title', () => {
  const source = { id: 'src', name: 'Tuner', kind: 'hdhr' };
  it("gives a film's year, first genre and length", () => {
    expect(detailLine({ ref: 'src:m1', kind: 'movie', title: 'Film', year: 2024, genres: ['Drama', 'War'], runtime_seconds: 7_920, source })).toBe('2024 · Drama · 2h 12m');
    expect(detailLine({ ref: 'src:m1', kind: 'movie', title: 'Film', source })).toBe('');
  });

  it("gives an episode's series, season and episode, and title", () => {
    expect(detailLine({ ref: 'src:e6', kind: 'episode', title: 'The Long Night', number: 6, source }, { series: 'Harbor Lights', season: 2 })).toBe('Harbor Lights · S2·E6 · The Long Night');
    expect(detailLine({ ref: 'src:e6', kind: 'episode', title: 'The Long Night', number: 6, source })).toBe('E6 · The Long Night');
  });

  it("gives a live channel's number and name, the slot and what's next", () => {
    const nn = {
      channel: { ref: 'src:c1', kind: 'channel' as const, title: 'News One', number: 11, source },
      now: { start: '2026-11-06T19:00:00Z', stop: '2026-11-06T20:00:00Z', title: 'Evening News' },
      next: { start: '2026-11-06T20:00:00Z', stop: '2026-11-06T21:00:00Z', title: 'Weather' },
    };
    expect(liveLine(nn as never)).toMatch(/^11 News One · .+ · next Weather$/);
    expect(liveLine(null)).toBe('');
  });
});

describe('Player, seek bar preview', () => {
  // 60 thumbnails of 160x90, one every 10 s, 10 across and 2 down: 20 to a sheet, 3 sheets.
  const trickplay = { width: 160, height: 90, tile_width: 10, tile_height: 2, count: 60, interval_ms: 10_000, sheets: 3 };
  beforeEach(() => {
    vi.stubGlobal(
      'Image',
      class {
        set src(_: string) {}
      },
    );
  });
  afterEach(() => vi.unstubAllGlobals());

  async function sliderOf(t = ticket({ trickplay })) {
    setup(t);
    const slider = await screen.findByRole('slider', { name: 'Position' });
    await waitFor(() => expect((slider as HTMLInputElement).disabled).toBe(false));
    // 1000 px across from x = 0.
    slider.getBoundingClientRect = () => ({ left: 0, width: 1000, right: 1000, top: 0, bottom: 20, height: 20, x: 0, y: 0, toJSON: () => ({}) });
    return slider;
  }

  it('shows the thumbnail and the time where the pointer is, and not once it leaves', async () => {
    const slider = await sliderOf();
    expect(screen.queryByTestId('seek-preview')).toBeNull();
    // Halfway through 600 s: 300 s, thumbnail 30, the second sheet's cell 10 (column 0, row 1).
    fireEvent.pointerMove(slider, { clientX: 500 });
    const thumb = await screen.findByTestId('seek-thumb');
    expect(thumb.style.backgroundImage).toContain('/api/v1/playback/t1/trickplay/1.jpg');
    expect(thumb.style.backgroundPosition).toBe('0px -90px');
    expect(screen.getByTestId('seek-preview').textContent).toBe('5:00');
    fireEvent.pointerLeave(slider);
    expect(screen.queryByTestId('seek-preview')).toBeNull();
  });

  it('shows it for a key that moves the slider', async () => {
    const slider = await sliderOf();
    fireEvent.input(slider, { target: { value: '125' } });
    await screen.findByTestId('seek-preview');
    // 125 s: thumbnail 12, the first sheet's cell at column 2, row 1.
    expect(screen.getByTestId('seek-preview').textContent).toBe('2:05');
    expect(screen.getByTestId('seek-thumb').style.backgroundPosition).toBe('-320px -90px');
  });

  it('shows nothing when the ticket has no preview', async () => {
    const slider = await sliderOf(ticket());
    fireEvent.pointerMove(slider, { clientX: 500 });
    fireEvent.input(slider, { target: { value: '125' } });
    expect(screen.queryByTestId('seek-preview')).toBeNull();
  });
});

describe('Player, who is on screen', () => {
  it('shows the scene at the position under the title, through a seek, without asking again', async () => {
    const f = routedFetch({
      'POST /api/v1/playback': () => json(201, ticket({ on_screen: true })),
      'GET /api/v1/playback/t1/on-screen': () =>
        json(200, {
          people: [{ name: 'Cary Grant', role: 'Peter Joshua', kind: 'actor' }, { name: 'Audrey Hepburn', kind: 'actor' }],
          scenes: [{ start_ms: 0, end_ms: 20_000, people: [0] }, { start_ms: 120_000, end_ms: 180_000, people: [1] }],
        }),
      'POST /api/v1/playback/t1/progress': () => noContent(),
      'DELETE /api/v1/playback/t1': () => noContent(),
    });
    const { container } = render(
      <Player item="src:m1" title="A Film" startMs={0} onClose={vi.fn()} client={f.client} loadHls={async () => FakeHls.asClass()} />,
    );
    const row = await screen.findByTestId('on-screen');
    expect(row.textContent).toContain('Cary Grant');
    expect(row.parentElement!.contains(screen.getByTestId('player-title'))).toBe(true);
    // It leaves with the controls, so a click there reaches the picture, and comes back with them.
    await waitFor(() => expect(screen.queryByTestId('on-screen')).toBeNull(), { timeout: 4500 });
    fireEvent.mouseMove(container.querySelector('[role=region]')!);
    await screen.findByTestId('on-screen');
    // Enter still plays and pauses: the row takes no key.
    const video = container.querySelector('video')!;
    fireEvent.keyDown(window, { key: 'Enter' });
    expect(video.paused).toBe(true);

    video.currentTime = 150;
    fireEvent(video, new Event('timeupdate'));
    await waitFor(() => expect(screen.getByTestId('on-screen').textContent).toContain('Audrey Hepburn'));
    video.currentTime = 60;
    fireEvent(video, new Event('timeupdate'));
    await waitFor(() => expect(screen.queryByTestId('on-screen')).toBeNull());
    expect(f.calls.filter((c) => c.url.endsWith('/on-screen'))).toHaveLength(1);
  });
});
