// Audio and subtitle tracks for the player's picker: how each reads, and
// the viewer's choice per item, kept for the browser session.

import type { AudioTrack, Preferences, SubtitleTrack } from '../api/types';

/**
 * A viewer's choice for one item: an audio stream index, and a subtitle
 * one or null for off; for an item with several versions, the version
 * those indexes are of (versionPicked when the viewer picked it in the
 * menu, rather than the server for the device), and the tracks'
 * languages, which carry the choice to another version.
 */
export interface TrackChoice {
  audio?: number;
  subtitle: number | null;
  version?: string;
  versionPicked?: boolean;
  audioLanguage?: string;
  subtitleLanguage?: string;
  /** The viewer picked a track in the menu, rather than Reeltinee Preferred. */
  audioPicked?: boolean;
  subtitlePicked?: boolean;
}

const KEY = 'reeltinee.tracks.';

/** The choice remembered for item, if any. */
export function loadTrackChoice(item: string): TrackChoice | null {
  try {
    const raw = sessionStorage.getItem(KEY + item);
    if (!raw) return null;
    const v = JSON.parse(raw) as Partial<TrackChoice>;
    const str = (x: unknown) => (typeof x === 'string' && x ? x : undefined);
    const c: TrackChoice = {
      audio: Number.isInteger(v.audio) ? v.audio : undefined,
      subtitle: Number.isInteger(v.subtitle) ? v.subtitle! : null,
    };
    if (str(v.version)) c.version = str(v.version);
    if (c.version && v.versionPicked === true) c.versionPicked = true;
    if (str(v.audioLanguage)) c.audioLanguage = str(v.audioLanguage);
    if (str(v.subtitleLanguage)) c.subtitleLanguage = str(v.subtitleLanguage);
    if (v.audioPicked === true) c.audioPicked = true;
    if (v.subtitlePicked === true) c.subtitlePicked = true;
    return c;
  } catch {
    return null;
  }
}

export function saveTrackChoice(item: string, c: TrackChoice) {
  try {
    sessionStorage.setItem(KEY + item, JSON.stringify(c));
  } catch {
    // Storage may be off; the choice lasts as long as the player then.
  }
}

/** "5.1", "Stereo"... for a channel count. */
export function channelName(n: number | undefined): string {
  switch (n) {
    case undefined:
    case 0:
      return '';
    case 1:
      return 'Mono';
    case 2:
      return 'Stereo';
    case 6:
      return '5.1';
    case 8:
      return '7.1';
  }
  return `${n} ch`;
}

const CODECS: Record<string, string> = {
  aac: 'AAC',
  ac3: 'Dolby Digital',
  eac3: 'Dolby Digital+',
  truehd: 'TrueHD',
  dts: 'DTS',
  mp3: 'MP3',
  opus: 'Opus',
  flac: 'FLAC',
  alac: 'ALAC',
  vorbis: 'Vorbis',
};

/** An audio track's details: codec and channels. */
export function audioDetail(a: AudioTrack): string {
  const codec = CODECS[a.codec] ?? a.codec.toUpperCase();
  return [codec, channelName(a.channels)].filter(Boolean).join(' ');
}

/** A subtitle track's notes: forced, and how it is shown. */
export function subtitleDetail(s: SubtitleTrack): string {
  const notes: string[] = [];
  if (s.forced) notes.push('Forced');
  if (s.delivery === 'burn-in') notes.push('Burned in');
  return notes.join(' · ');
}

/**
 * Reeltinee Preferred's audio: the track the account's playback languages
 * (Settings, Playback) pick, as the server does for a new play: the first
 * in the preferred language, else the item's default, else the first.
 */
export function preferredAudio(audio: AudioTrack[], p: Pick<Preferences, 'audio_language'>): AudioTrack | undefined {
  return (p.audio_language ? audio.find((a) => a.language === p.audio_language) : undefined) ?? audio.find((a) => a.default) ?? audio[0];
}

/**
 * Reeltinee Preferred's subtitles: with subtitles on in the account, the
 * first full (not forced) track in their language (the subtitle language,
 * else the audio's, else English), else a forced one in it; off otherwise.
 */
export function preferredSubtitle(subtitles: SubtitleTrack[], p: Pick<Preferences, 'subtitles' | 'audio_language' | 'subtitle_language'>): SubtitleTrack | undefined {
  if (p.subtitles !== 'on') return undefined;
  const lang = p.subtitle_language || p.audio_language || 'eng';
  const inLang = subtitles.filter((x) => x.language === lang);
  return inLang.find((x) => !x.forced) ?? inLang[0];
}
