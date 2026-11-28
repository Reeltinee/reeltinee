import { describe, expect, it } from 'vitest';
import type { Source } from '../../api/types';
import { buildConfig, FormError, initialForm, parseHosts, REDACTED } from './sourceForm';

const stored: Source = {
  id: 's1',
  kind: 'xtream',
  name: 'IPTV',
  enabled: true,
  position: 0,
  config: { url: 'http://tv.example', username: 'me', password: REDACTED, live_extension: 'ts', future_setting: 3 },
  secrets_set: ['password'],
  allow_hosts: ['127.0.0.1'],
  created_at: '',
  updated_at: '',
};

describe('initialForm', () => {
  it('has a Plex form whose token is a secret', () => {
    const src = { ...stored, kind: 'plex', config: { url: 'http://plex.local:32400', token: REDACTED }, secrets_set: ['token'] };
    const f = initialForm('plex', src);
    expect(f.values.__json).toBeUndefined();
    expect(f.values.token).toBe('');
    expect(f.values.url).toBe('http://plex.local:32400');
    expect(buildConfig('plex', f.values, src)).toEqual({ url: 'http://plex.local:32400' });
    expect(() => buildConfig('plex', { url: 'http://plex.local:32400', token: '' })).toThrow(FormError);
  });
  it('never shows a secret', () => {
    const f = initialForm('xtream', stored);
    expect(f.values.password).toBe('');
    expect(f.values.username).toBe('me');
    expect(f.allowHosts).toBe('127.0.0.1');
  });
  it('has Emby and HDHomeRun forms, keeping settings they do not show', () => {
    expect(buildConfig('emby', { url: 'http://emby:8096', api_key: 'k' })).toEqual({ url: 'http://emby:8096', api_key: 'k' });
    expect(() => buildConfig('emby', { url: 'http://emby:8096', api_key: '' })).toThrow(FormError);
    const tuner = { ...stored, kind: 'hdhr', config: { url: 'http://10.0.0.5', name_match: true }, secrets_set: [] };
    const f = initialForm('hdhr', tuner);
    expect(f.values.__json).toBeUndefined();
    expect(buildConfig('hdhr', { ...f.values, guide_url: 'http://epg.example/g.xml' }, tuner)).toEqual({
      url: 'http://10.0.0.5',
      name_match: true,
      guide_url: 'http://epg.example/g.xml',
    });
  });
  it('edits an unknown kind as JSON', () => {
    const f = initialForm('futurekind', { ...stored, kind: 'futurekind', config: { url: 'x' } });
    expect(JSON.parse(f.values.__json!)).toEqual({ url: 'x' });
  });
});

describe('buildConfig', () => {
  it('leaves out a stored secret left blank, so the server keeps it', () => {
    const f = initialForm('xtream', stored);
    const c = buildConfig('xtream', f.values, stored);
    expect(c).not.toHaveProperty('password');
    expect(c.username).toBe('me');
    // Settings the form doesn't show are kept.
    expect(c.future_setting).toBe(3);
  });
  it('sends a secret that was typed', () => {
    const f = initialForm('xtream', stored);
    const c = buildConfig('xtream', { ...f.values, password: 'new' }, stored);
    expect(c.password).toBe('new');
  });
  it('sends a redacted URL back unchanged', () => {
    const src = { ...stored, kind: 'm3u', config: { url: `http://tv.example/get.php?token=${REDACTED}` }, secrets_set: ['url'] };
    const c = buildConfig('m3u', initialForm('m3u', src).values, src);
    expect(c.url).toBe(`http://tv.example/get.php?token=${REDACTED}`);
    expect(c).not.toHaveProperty('epg_url');
  });
  it('sends null for a stored setting that was cleared', () => {
    const src = {
      ...stored,
      kind: 'm3u',
      config: { url: 'http://tv.example/get.php', epg_url: `http://tv.example/xmltv?token=${REDACTED}`, user_agent: 'VLC' },
      secrets_set: ['epg_url'],
    };
    const c = buildConfig('m3u', { ...initialForm('m3u', src).values, epg_url: '', user_agent: ' ' }, src);
    expect(c).toEqual({ url: 'http://tv.example/get.php', epg_url: null, user_agent: null });
  });
  it('requires required fields on add', () => {
    expect(() => buildConfig('xtream', { url: 'http://x', username: 'u', password: '' })).toThrow(FormError);
    expect(() => buildConfig('m3u', { url: ' ' })).toThrow(FormError);
    expect(buildConfig('m3u', { url: ' http://x/p.m3u ', user_agent: '' })).toEqual({ url: 'http://x/p.m3u' });
  });
  it('checks raw JSON', () => {
    expect(() => buildConfig('futurekind', { __json: '[1]' })).toThrow(FormError);
    expect(buildConfig('futurekind', { __json: '{"a":1}' })).toEqual({ a: 1 });
  });
});

describe('parseHosts', () => {
  it('splits on commas and spaces', () => {
    expect(parseHosts(' 127.0.0.1, tuner.lan  ::1,')).toEqual(['127.0.0.1', 'tuner.lan', '::1']);
  });
});
