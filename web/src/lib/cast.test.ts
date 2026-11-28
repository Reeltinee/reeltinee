import { afterEach, describe, expect, it, vi } from 'vitest';
import { ticket } from '../test/fakes';
import { castContentType, castSupported, castTarget } from './cast';

describe('castSupported', () => {
  it('is for Chromium browsers, not Safari, Firefox or Chrome on iOS', () => {
    expect(castSupported('Mozilla/5.0 (X11; Linux x86_64) Chrome/120.0.0.0 Safari/537.36')).toBe(true);
    expect(castSupported('Mozilla/5.0 (Windows NT 10.0) Chrome/120.0.0.0 Safari/537.36 Edg/120.0.0.0')).toBe(true);
    expect(castSupported('Mozilla/5.0 (iPhone) CriOS/120.0.0.0 Mobile/15E148 Safari/604.1')).toBe(false);
    expect(castSupported('Mozilla/5.0 (Macintosh) Version/18.0 Safari/605.1.15')).toBe(false);
    expect(castSupported('Mozilla/5.0 (X11; Linux x86_64; rv:130.0) Gecko/20100101 Firefox/130.0')).toBe(false);
  });
});

describe('castContentType', () => {
  it('is HLS for a session and the file type for a direct play', () => {
    expect(castContentType({ method: 'remux', url: '/api/v1/playback/t1/master.m3u8?exp=1&sig=s' })).toBe('application/x-mpegURL');
    expect(castContentType({ method: 'transcode', url: '/api/v1/playback/t1/master.m3u8' })).toBe('application/x-mpegURL');
    expect(castContentType({ method: 'direct', url: '/api/v1/playback/t1/movie.mp4?exp=1&sig=s' })).toBe('video/mp4');
    expect(castContentType({ method: 'direct', url: '/api/v1/playback/t1/movie.webm' })).toBe('video/webm');
    expect(castContentType({ method: 'direct', url: '/api/v1/playback/t1/file?exp=1&sig=s' })).toBe('video/mp4');
  });
});

describe('castTarget', () => {
  it('makes the signed URL absolute and gives the receiver its own time', () => {
    const t = ticket({ method: 'remux', url: '/api/v1/playback/t1/master.m3u8?exp=1&sig=s', start_offset_ms: 60_000 });
    expect(castTarget(t, 90_000)).toEqual({
      contentId: new URL('/api/v1/playback/t1/master.m3u8?exp=1&sig=s', location.href).href,
      contentType: 'application/x-mpegURL',
      currentTime: 30,
    });
  });

  it('starts a live stream at the live edge and keeps a direct time from going negative', () => {
    const live = ticket({ method: 'remux', url: '/live/m.m3u8', live: true, duration_ms: 0 });
    expect(castTarget(live, 0)).toMatchObject({ currentTime: 0 });
    const direct = ticket({ method: 'direct', url: '/api/v1/playback/t1/file?exp=1', start_offset_ms: 0 });
    expect(castTarget(direct, 12_000)).toMatchObject({ currentTime: 12 });
    expect(castTarget(direct, -1000)).toMatchObject({ currentTime: 0 });
  });

  it('refuses a URL a receiver cannot fetch', () => {
    expect(castTarget(ticket({ url: 'blob:https://example.test/x' }), 0)).toBeNull();
    expect(castTarget(ticket({ url: '' }), 0)).toBeNull();
  });
});

describe('loadCastSdk', () => {
  const UA = navigator.userAgent;

  afterEach(() => {
    Object.defineProperty(navigator, 'userAgent', { value: UA, configurable: true });
    for (const s of document.head.querySelectorAll('script[src^="https://www.gstatic.com"]')) s.remove();
    delete window.cast;
    delete window.chrome;
    delete window.__onGCastApiAvailable;
  });

  function setCastApi() {
    const framework = {
      CastContext: { getInstance: () => ({}) },
    } as unknown as CastFramework;
    const media = { DEFAULT_MEDIA_RECEIVER_APP_ID: 'CC1AD845' } as unknown as CastMediaNamespace;
    const api: CastNamespace = { framework, media, AutoJoinPolicy: { ORIGIN_SCOPED: 'origin_scoped' } };
    window.cast = api;
    window.chrome = { cast: api };
  }

  it('loads the SDK once and resolves with the framework', async () => {
    vi.resetModules();
    Object.defineProperty(navigator, 'userAgent', {
      value: 'Mozilla/5.0 (X11; Linux x86_64) Chrome/120.0.0.0 Safari/537.36',
      configurable: true,
    });
    const mod = await import('./cast');
    const first = mod.loadCastSdk();
    const scripts = document.head.querySelectorAll('script[src^="https://www.gstatic.com"]');
    expect(scripts).toHaveLength(1);
    expect((scripts[0] as HTMLScriptElement).src).toContain('cast_sender.js?loadCastFramework=1');

    setCastApi();
    // What the loader calls once the framework and its extras are ready.
    window.__onGCastApiAvailable?.(true);
    const api = await first;
    expect(api?.media.DEFAULT_MEDIA_RECEIVER_APP_ID).toBe('CC1AD845');

    const second = mod.loadCastSdk();
    expect(second).toBe(first);
    expect(document.head.querySelectorAll('script[src^="https://www.gstatic.com"]')).toHaveLength(1);
    expect(await second).toBe(api);
  });

  it('loads nothing outside Chromium', async () => {
    vi.resetModules();
    Object.defineProperty(navigator, 'userAgent', {
      value: 'Mozilla/5.0 (Macintosh) Version/18.0 Safari/605.1.15',
      configurable: true,
    });
    const mod = await import('./cast');
    await expect(mod.loadCastSdk()).resolves.toBeNull();
    expect(document.head.querySelectorAll('script[src^="https://www.gstatic.com"]')).toHaveLength(0);
  });
});
