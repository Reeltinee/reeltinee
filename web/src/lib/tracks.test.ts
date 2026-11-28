import { afterEach, describe, expect, it } from 'vitest';
import { audioDetail, channelName, loadTrackChoice, saveTrackChoice, subtitleDetail } from './tracks';

afterEach(() => sessionStorage.clear());

describe('track choice', () => {
  it('is kept per item for the session', () => {
    expect(loadTrackChoice('src:m1')).toBeNull();
    saveTrackChoice('src:m1', { audio: 2, subtitle: 4 });
    saveTrackChoice('src:m2', { subtitle: null });
    expect(loadTrackChoice('src:m1')).toEqual({ audio: 2, subtitle: 4 });
    expect(loadTrackChoice('src:m2')).toEqual({ audio: undefined, subtitle: null });
  });

  it('keeps the version and languages for an item with versions', () => {
    saveTrackChoice('src:m1', { audio: 2, subtitle: null, version: 'v8', audioLanguage: 'fre', subtitleLanguage: 'spa' });
    expect(loadTrackChoice('src:m1')).toEqual({ audio: 2, subtitle: null, version: 'v8', audioLanguage: 'fre', subtitleLanguage: 'spa' });
    sessionStorage.setItem('reeltinee.tracks.src:m1', '{"subtitle":null,"version":7,"audioLanguage":""}');
    expect(loadTrackChoice('src:m1')).toEqual({ audio: undefined, subtitle: null });
  });

  it('keeps whether the viewer picked the version', () => {
    saveTrackChoice('src:m1', { subtitle: null, version: 'v8', versionPicked: true });
    expect(loadTrackChoice('src:m1')).toEqual({ audio: undefined, subtitle: null, version: 'v8', versionPicked: true });
    // One kept before it was told apart counts as the server's choice.
    sessionStorage.setItem('reeltinee.tracks.src:m1', '{"subtitle":null,"version":"v8","versionPicked":"yes"}');
    expect(loadTrackChoice('src:m1')).toEqual({ audio: undefined, subtitle: null, version: 'v8' });
    sessionStorage.setItem('reeltinee.tracks.src:m1', '{"subtitle":null,"versionPicked":true}');
    expect(loadTrackChoice('src:m1')).toEqual({ audio: undefined, subtitle: null });
  });

  it('ignores what it did not write', () => {
    sessionStorage.setItem('reeltinee.tracks.src:m1', '{"audio":"x","subtitle":1.5}');
    expect(loadTrackChoice('src:m1')).toEqual({ audio: undefined, subtitle: null });
    sessionStorage.setItem('reeltinee.tracks.src:m1', 'not json');
    expect(loadTrackChoice('src:m1')).toBeNull();
  });
});

describe('track details', () => {
  it('names codecs and channels', () => {
    expect(audioDetail({ index: 1, label: 'English', codec: 'eac3', channels: 6 })).toBe('Dolby Digital+ 5.1');
    expect(audioDetail({ index: 1, label: 'English', codec: 'pcm_s16le' })).toBe('PCM_S16LE');
    expect(channelName(2)).toBe('Stereo');
    expect(channelName(3)).toBe('3 ch');
    expect(subtitleDetail({ index: 3, label: 'English', delivery: 'burn-in', forced: true })).toBe('Forced · Burned in');
    expect(subtitleDetail({ index: 3, label: 'English', delivery: 'webvtt' })).toBe('');
  });
});
