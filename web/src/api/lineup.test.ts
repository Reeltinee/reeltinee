import { describe, expect, it } from 'vitest';
import { json, noContent, routedFetch } from '../test/fakes';
import { bulkChannels, listChannels, listRules, patchChannel, putDefaults, undoChannel } from './lineup';

describe('the lineup API client', () => {
  it('lists channels with the filter in the query, leaving out empty values', async () => {
    const { client, calls } = routedFetch({ 'GET /api/v1/admin/channels': () => json(200, { channels: [], counts: {}, total: 0 }) });
    await listChannels({ q: 'news', source: '', state: 'no_guide', sort: 'name', limit: 50 }, client);
    const u = new URL(calls[0]!.url, 'http://x');
    expect(u.searchParams.get('q')).toBe('news');
    expect(u.searchParams.get('state')).toBe('no_guide');
    expect(u.searchParams.get('sort')).toBe('name');
    expect(u.searchParams.has('source')).toBe(false);
  });

  it('encodes a channel ref in the path', async () => {
    const { client, calls } = routedFetch({
      'PATCH /api/v1/admin/channels/*': () => json(200, {}),
      'DELETE /api/v1/admin/channels/*': () => noContent(),
    });
    await patchChannel('a/b+c=', { hidden: true, version: 3 }, client);
    expect(calls[0]!.url).toBe('/api/v1/admin/channels/a%2Fb%2Bc%3D');
    expect(calls[0]!.body).toEqual({ hidden: true, version: 3 });
    await undoChannel('a/b', 4, client);
    expect(calls[1]!.url).toBe('/api/v1/admin/channels/a%2Fb/edit?version=4');
  });

  it('sends a bulk change with its refs or its filter', async () => {
    const { client, calls } = routedFetch({ 'POST /api/v1/admin/channels/bulk': () => json(200, { changed: 2 }) });
    expect(await bulkChannels({ refs: ['a', 'b'] }, { set: { hidden: true } }, client)).toEqual({ changed: 2 });
    await bulkChannels({ filter: { state: 'review' } }, { review: 'shown' }, client);
    expect(calls[0]!.body).toEqual({ refs: ['a', 'b'], set: { hidden: true } });
    expect(calls[1]!.body).toEqual({ filter: { state: 'review' }, review: 'shown' });
  });

  it("leaves out a source's read-only fields when saving its defaults", async () => {
    const { client, calls } = routedFetch({ 'PUT /api/v1/admin/channel-defaults/s1': (c) => json(200, c.body) });
    await putDefaults('s1', { unmatched: 'hidden', hold_new: true, logos: 'source', index_min: null, records_series_via: 'dispatcharr' }, client);
    expect(calls[0]!.body).toEqual({ unmatched: 'hidden', hold_new: true, logos: 'source', index_min: null });
  });

  it('reads a null list as empty', async () => {
    const { client } = routedFetch({ 'GET /api/v1/admin/channel-rules': () => json(200, { rules: null }) });
    expect(await listRules(client)).toEqual([]);
  });
});
