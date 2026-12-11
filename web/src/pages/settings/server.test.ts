import { describe, expect, it } from 'vitest';
import type { PlaybackSettings, PlaybackSettingsState } from '../../api/types';
import {
  encoderName,
  hostOf,
  limitsForm,
  limitsPatch,
  limitsProblem,
  limitWords,
  methodWords,
  parseCount,
  parseLanguages,
  toneMappingName,
} from './server';

const defaults: PlaybackSettings = { max_transcodes: 2, max_sessions: 16, max_sessions_per_user: 3, max_height: 0,
  max_height_applies_to: 'conversions',
  subtitle_languages: ['en', 'es'],
  prefer_streamed: true,
};
const state: PlaybackSettingsState = { settings: { ...defaults, max_transcodes: 4 }, defaults, overridden: ['max_transcodes'] };

describe('server page words', () => {
  it('names the encoder and where HDR is tone mapped', () => {
    expect(encoderName('nvenc')).toBe('NVIDIA GPU');
    expect(encoderName('')).toBe('Software (CPU)');
    expect(encoderName('other')).toBe('other');
    expect(toneMappingName('off')).toBe('On the CPU');
    expect(toneMappingName('host')).toBe('On the GPU');
    expect(toneMappingName('interop')).toBe('On the GPU');
  });
  it('shortens an address to its host', () => {
    expect(hostOf('https://id.example.com/app')).toBe('id.example.com');
    expect(hostOf('not a url')).toBe('not a url');
  });
  it('says how a play is served without jargon', () => {
    expect(methodWords({ method: 'direct' })).toBe('Original file');
    expect(methodWords({ method: 'transcode' })).toBe('Converting');
  });
  it('writes a limit', () => {
    expect(limitWords('max_height', defaults)).toBe('no limit');
    expect(limitWords('max_height', { ...defaults, max_height: 1080 })).toBe('1080p');
    expect(limitWords('max_sessions', defaults)).toBe('16');
    expect(limitWords('subtitle_languages', defaults)).toBe('en, es');
    expect(limitWords('subtitle_languages', { ...defaults, subtitle_languages: [] })).toBe('all');
    expect(limitWords('max_height_applies_to', defaults)).toBe('only videos being converted');
    expect(limitWords('max_height_applies_to', { ...defaults, max_height_applies_to: 'all' })).toBe('every video');
    expect(limitWords('prefer_streamed', defaults)).toBe('on');
    expect(limitWords('prefer_streamed', { ...defaults, prefer_streamed: false })).toBe('off');
    expect(limitWords('passthrough', defaults)).toBe('on');
    expect(limitWords('passthrough', { ...defaults, passthrough: false })).toBe('off');
  });
});

describe('playback limits form', () => {
  it('reads counts and language codes as typed', () => {
    expect(parseCount('')).toBe(0);
    expect(parseCount(' 12 ')).toBe(12);
    expect(parseCount('65')).toBeNull();
    expect(parseCount('-1')).toBeNull();
    expect(parseCount('1.5')).toBeNull();
    expect(parseLanguages('EN, es  fr,en')).toEqual(['en', 'es', 'fr']);
    expect(parseLanguages('')).toEqual([]);
    expect(parseLanguages('english')).toBeNull();
  });
  it('holds no limit as blank', () => {
    expect(limitsForm({ ...defaults, max_sessions: 0 })).toEqual({
      max_transcodes: '2',
      max_sessions: '',
      max_sessions_per_user: '3',
      max_height: 0,
      max_height_applies_to: 'conversions',
      subtitle_languages: 'en, es',
      prefer_streamed: true,
      auto_skip_intros: false,
      passthrough: true,
    });
  });
  it('says what is wrong with it', () => {
    const f = limitsForm(state.settings);
    expect(limitsProblem(f)).toBe('');
    expect(limitsProblem({ ...f, max_sessions: '100' })).toContain('whole number from 0 to 64');
    expect(limitsProblem({ ...f, subtitle_languages: 'english' })).toContain('two- or three-letter codes');
  });
  it('sends only what changed, and null for a reset', () => {
    const f = limitsForm(state.settings);
    expect(limitsPatch(f, state, new Set())).toEqual({});
    expect(limitsPatch({ ...f, max_sessions: '', max_height: 720 }, state, new Set())).toEqual({ max_sessions: 0, max_height: 720 });
    expect(limitsPatch({ ...f, subtitle_languages: 'en' }, state, new Set())).toEqual({ subtitle_languages: ['en'] });
    expect(limitsPatch({ ...f, max_height_applies_to: 'all' }, state, new Set())).toEqual({ max_height_applies_to: 'all' });
    expect(limitsPatch({ ...f, prefer_streamed: false }, state, new Set())).toEqual({ prefer_streamed: false });
    expect(limitsPatch({ ...f, passthrough: false }, state, new Set())).toEqual({ passthrough: false });
    expect(limitsPatch({ ...f, auto_skip_intros: true }, state, new Set())).toEqual({ auto_skip_intros: true });
    expect(limitsPatch({ ...f, max_transcodes: '2' }, state, new Set(['max_transcodes']))).toEqual({ max_transcodes: null });
    // Typing the default's value keeps it as a value of its own.
    expect(limitsPatch({ ...f, max_transcodes: '2' }, state, new Set())).toEqual({ max_transcodes: 2 });
    // Nothing to reset on a key that was never changed here.
    expect(limitsPatch(f, state, new Set(['max_sessions']))).toEqual({});
  });
});
