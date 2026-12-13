import { afterEach, describe, expect, it } from 'vitest';
import { audioDetail, channelName, loadTrackChoice, preferredAudio, preferredSubtitle, saveTrackChoice, subtitleDetail, subtitlesWanted, trackLabel } from './tracks';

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

describe('Reeltinee Preferred', () => {
  const audio = [
    { index: 1, label: 'English', codec: 'aac', language: 'eng', default: true },
    { index: 2, label: 'French', codec: 'ac3', language: 'fre' },
  ];
  const subtitles = [
    { index: 3, label: 'French (forced)', language: 'fre', forced: true, delivery: 'none' as const },
    { index: 4, label: 'French', language: 'fre', delivery: 'none' as const },
    { index: 5, label: 'English', language: 'eng', delivery: 'none' as const },
  ];

  it("picks the audio in the account's language, else the default, else the first", () => {
    expect(preferredAudio(audio, { audio_language: 'fre' })?.index).toBe(2);
    expect(preferredAudio(audio, { audio_language: 'spa' })?.index).toBe(1);
    expect(preferredAudio([audio[1]!], { audio_language: '' })?.index).toBe(2);
    expect(preferredAudio([], { audio_language: 'fre' })).toBeUndefined();
  });

  it('picks full subtitles in the subtitle language, else the audio language, only with subtitles on', () => {
    expect(preferredSubtitle(subtitles, { subtitles: 'off', audio_language: 'fre', subtitle_language: 'fre' })).toBeUndefined();
    expect(preferredSubtitle(subtitles, { subtitles: 'on', audio_language: 'eng', subtitle_language: 'fre' })?.index).toBe(4);
    expect(preferredSubtitle(subtitles, { subtitles: 'on', audio_language: 'eng', subtitle_language: '' })?.index).toBe(5);
    expect(preferredSubtitle([subtitles[0]!], { subtitles: 'on', audio_language: 'fre', subtitle_language: '' })?.index).toBe(3);
  });

  it('follows the language lists in order, matching any form of a code', () => {
    expect(preferredAudio(audio, { audio_language: 'jpn', audio_languages: ['jpn', 'fra', 'eng'] })?.index).toBe(2);
    expect(preferredAudio(audio, { audio_language: 'fre', audio_languages: ['fr'] })?.index).toBe(2);
    // The list wins over the single language it mirrors.
    expect(preferredAudio(audio, { audio_language: 'fre', audio_languages: ['eng'] })?.index).toBe(1);
    expect(preferredAudio(audio, { audio_language: '', audio_languages: [] })?.index).toBe(1);
    const p = { subtitles: 'on' as const, audio_language: 'eng', subtitle_language: 'ger', audio_languages: ['eng'], subtitle_languages: ['ger', 'fre'] };
    expect(preferredSubtitle(subtitles, p)?.index).toBe(4);
    // No subtitle language the item has: the audio languages.
    expect(preferredSubtitle(subtitles, { ...p, subtitle_languages: ['ger'] })?.index).toBe(5);
  });

  it('shows subtitles with "auto" only for audio in none of the languages', () => {
    const p = { subtitles: 'auto' as const, audio_language: 'eng', subtitle_language: 'fre', audio_languages: ['eng', 'spa'], subtitle_languages: ['fre'] };
    expect(preferredSubtitle(subtitles, p, audio[0])).toBeUndefined();
    expect(preferredSubtitle(subtitles, p, audio[1])?.index).toBe(4);
    expect(subtitlesWanted(p, 'es')).toBe(false);
    expect(subtitlesWanted(p, 'jpn')).toBe(true);
    // Untagged audio counts as one of theirs.
    expect(subtitlesWanted(p, 'und')).toBe(false);
    expect(subtitlesWanted(p, undefined)).toBe(false);
    // No audio languages: the subtitle ones are theirs.
    expect(subtitlesWanted({ ...p, audio_language: '', audio_languages: [] }, 'fre')).toBe(false);
    expect(subtitlesWanted({ ...p, audio_language: '', audio_languages: [] }, 'eng')).toBe(true);
    expect(subtitlesWanted({ ...p, subtitles: 'off' }, 'jpn')).toBe(false);
  });
});

describe('track names', () => {
  it('names a language the server left as a code', () => {
    expect(trackLabel({ label: 'French', language: 'fre' })).toBe('French');
    expect(trackLabel({ label: 'SWA', language: 'swa' })).toBe('Swahili');
    expect(trackLabel({ label: 'FIL · Commentary', language: 'fil' })).toBe('Filipino · Commentary');
    expect(trackLabel({ label: '', language: 'ukr' })).toBe('Ukrainian');
    expect(trackLabel({ label: 'Director commentary', language: 'und' })).toBe('Director commentary');
    expect(trackLabel({ label: 'XQZ', language: 'xqz' })).toBe('XQZ');
  });
});
