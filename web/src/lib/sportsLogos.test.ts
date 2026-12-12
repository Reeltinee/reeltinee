import { afterEach, describe, expect, it, vi } from 'vitest';
import { Client } from '../api/client';
import { forgetLogos, loadLogo, logoHref } from './sportsLogos';

afterEach(() => forgetLogos());

describe('sportsLogos', () => {
  it('asks for the smallest size the server has that covers the badge on this screen', () => {
    expect(logoHref('/api/v1/sports/logos/nfl/kc.png', 24, 1)).toBe('/api/v1/sports/logos/nfl/kc.png?size=64');
    expect(logoHref('/api/v1/sports/logos/nfl/kc.png', 36, 2)).toBe('/api/v1/sports/logos/nfl/kc.png?size=128');
    expect(logoHref('/api/v1/sports/logos/nfl/kc.png', 64, 3)).toBe('/api/v1/sports/logos/nfl/kc.png?size=256');
  });

  it('treats the placeholder and a failed request as no logo, and asks again only after a failure on the way', async () => {
    const fetch = vi
      .fn()
      .mockResolvedValueOnce(new Response('x', { status: 404, headers: { 'X-Reeltinee-Placeholder': '1' } }))
      .mockRejectedValueOnce(new TypeError('offline'))
      .mockResolvedValueOnce(new Response('png', { status: 200 }));
    const client = new Client({ fetch: fetch as unknown as typeof globalThis.fetch });
    const was = URL.createObjectURL;
    URL.createObjectURL = (() => 'blob:b') as typeof URL.createObjectURL;
    try {
      expect(await loadLogo('/a.png?size=64', client)).toBeNull();
      expect(await loadLogo('/a.png?size=64', client)).toBeNull();
      expect(fetch).toHaveBeenCalledTimes(1);
      expect(await loadLogo('/b.png?size=64', client)).toBeNull();
      expect(await loadLogo('/b.png?size=64', client)).toBe('blob:b');
      expect(fetch).toHaveBeenCalledTimes(3);
    } finally {
      URL.createObjectURL = was;
    }
  });
});
