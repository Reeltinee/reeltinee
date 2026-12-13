// Audio and subtitle tracks for the player's picker: how each reads, and
// the viewer's choice per item, kept for the browser session.

import type { AudioTrack, Preferences, SubtitleTrack } from '../api/types';
import { languageName, sameLanguage } from './languages';
import { audioLanguagesOf, ownLanguagesOf, subtitleLanguagesOf } from './prefs';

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

type TrackPrefs = Pick<Preferences, 'subtitles' | 'audio_language' | 'subtitle_language' | 'audio_languages' | 'subtitle_languages'>;

/**
 * Reeltinee Preferred's audio: the track the account's playback languages
 * (Settings, Playback) pick, as the server does for a new play: the first
 * track in the first of their languages the item has, else the item's
 * default, else the first.
 */
export function preferredAudio(audio: AudioTrack[], p: Pick<TrackPrefs, 'audio_language' | 'audio_languages'>): AudioTrack | undefined {
  for (const lang of audioLanguagesOf({ audio_language: p.audio_language, subtitle_language: '', audio_languages: p.audio_languages })) {
    const inLang = audio.filter((a) => sameLanguage(a.language, lang));
    const found = inLang.find((a) => a.default) ?? inLang[0];
    if (found) return found;
  }
  return audio.find((a) => a.default) ?? audio[0];
}

/**
 * Whether subtitles show with audio in language: always with subtitles
 * on, never off, and with "auto" only when it isn't one of the person's
 * languages (audio of unknown language counts as theirs, as the server
 * takes it).
 */
export function subtitlesWanted(p: TrackPrefs, language: string | undefined): boolean {
  if (p.subtitles === 'on') return true;
  if (p.subtitles !== 'auto') return false;
  const mine = ownLanguagesOf(p);
  if (!mine.length || !language || language === 'und') return false;
  return !mine.some((l) => sameLanguage(language, l));
}

/**
 * Reeltinee Preferred's subtitles, given the audio playing: when they show
 * (subtitlesWanted), the first full (not forced) track in the first of
 * their subtitle languages the item has (then their audio languages, else
 * English), else a forced one in it; off otherwise.
 */
export function preferredSubtitle(subtitles: SubtitleTrack[], p: TrackPrefs, audio?: AudioTrack): SubtitleTrack | undefined {
  if (!subtitlesWanted(p, audio?.language)) return undefined;
  for (const lang of subtitleLanguagesOf(p)) {
    const inLang = subtitles.filter((x) => sameLanguage(x.language, lang));
    const found = inLang.find((x) => !x.forced) ?? inLang[0];
    if (found) return found;
  }
  return undefined;
}

/**
 * A track's name for the menu: the server's label, with a language it
 * left as a bare code ("TGL", "fil") named by the browser instead.
 */
export function trackLabel(t: { label: string; language?: string }): string {
  const code = (t.language ?? '').trim();
  const name = code ? languageName(code) : '';
  if (!name) return t.label;
  if (!t.label) return name;
  const [head, ...rest] = t.label.split(' · ');
  if (head?.toLowerCase() !== code.toLowerCase()) return t.label;
  return [name, ...rest].join(' · ');
}
