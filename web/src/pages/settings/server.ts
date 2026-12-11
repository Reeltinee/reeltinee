// The Server page's words and arithmetic, apart from its UI: how the
// deployment's facts read, and what a change to the playback limits sends.

import type { AdminSession, MaxHeightAppliesTo, PlaybackSettings, PlaybackSettingsPatch, PlaybackSettingsState } from '../../api/types';

/** The video encoder in plain words. */
export function encoderName(hwaccel: string): string {
  switch (hwaccel) {
    case '':
    case 'none':
      return 'Software (CPU)';
    case 'nvenc':
      return 'NVIDIA GPU';
    case 'vaapi':
      return 'Intel/AMD GPU (VA-API)';
    case 'qsv':
      return 'Intel Quick Sync';
    case 'videotoolbox':
      return 'Apple GPU';
  }
  return hwaccel;
}

/** Where HDR is tone mapped: libplacebo's detected state. */
export function toneMappingName(libplacebo: string): string {
  switch (libplacebo) {
    case 'off':
      return 'On the CPU';
    case 'host':
    case 'interop':
      return 'On the GPU';
  }
  return libplacebo;
}

/** A URL's host, or the text itself if it isn't one. */
export function hostOf(u: string): string {
  try {
    return new URL(u).host || u;
  } catch {
    return u;
  }
}

/** How a play is being served, for an admin. */
export function methodWords(s: Pick<AdminSession, 'method'>): string {
  return s.method === 'direct' ? 'Original file' : s.method === 'remux' ? 'Original quality, repackaged' : 'Converting';
}

/** The heights the highest converted quality can be limited to. */
export const CONVERT_HEIGHTS = [2160, 1440, 1080, 720, 480];
export const MOST = 64;

/** The limits as the form holds them: a count as text, blank for no limit. */
export interface LimitsForm {
  max_transcodes: string;
  max_sessions: string;
  max_sessions_per_user: string;
  max_height: number;
  max_height_applies_to: MaxHeightAppliesTo;
  prefer_streamed: boolean;
  auto_skip_intros: boolean;
  passthrough: boolean;
  /** Comma-separated codes; blank for all. */
  subtitle_languages: string;
}

export const COUNT_KEYS = ['max_transcodes', 'max_sessions', 'max_sessions_per_user'] as const;
export type LimitKey = keyof PlaybackSettings;

const countText = (n: number) => (n > 0 ? String(n) : '');

export function limitsForm(s: PlaybackSettings): LimitsForm {
  return {
    max_transcodes: countText(s.max_transcodes),
    max_sessions: countText(s.max_sessions),
    max_sessions_per_user: countText(s.max_sessions_per_user),
    max_height: s.max_height,
    max_height_applies_to: s.max_height_applies_to,
    // A server that doesn't say: off, the default.
    prefer_streamed: s.prefer_streamed ?? false,
    auto_skip_intros: s.auto_skip_intros ?? false,
    passthrough: s.passthrough ?? true,
    subtitle_languages: s.subtitle_languages.join(', '),
  };
}

/** A count as typed: blank or 0 is no limit (0); null if it isn't a whole number from 0 to 64. */
export function parseCount(text: string): number | null {
  const t = text.trim();
  if (t === '') return 0;
  if (!/^\d+$/.test(t)) return null;
  const n = Number(t);
  return n <= MOST ? n : null;
}

/** Language codes as typed, apart by commas or spaces; null if one isn't two or three letters. */
export function parseLanguages(text: string): string[] | null {
  const codes = text.toLowerCase().split(/[\s,]+/).filter(Boolean);
  return codes.every((c) => /^[a-z]{2,3}$/.test(c)) ? [...new Set(codes)] : null;
}

/** Why the form can't be saved, or "" if it can. */
export function limitsProblem(f: LimitsForm): string {
  for (const k of COUNT_KEYS) {
    if (parseCount(f[k]) === null) return 'A limit is a whole number from 0 to 64; leave it blank for no limit.';
  }
  if (parseLanguages(f.subtitle_languages) === null) return 'Subtitle languages are two- or three-letter codes, such as "en, es, fr".';
  return '';
}

const same = (a: string[], b: string[]) => a.length === b.length && a.every((x, i) => x === b[i]);

/**
 * What saving the form sends: only the keys that changed, and null for
 * each key being put back to the deployment's value (resets). Call it on
 * a form limitsProblem passes.
 */
export function limitsPatch(f: LimitsForm, state: PlaybackSettingsState, resets: ReadonlySet<LimitKey>): PlaybackSettingsPatch {
  const patch: PlaybackSettingsPatch = {};
  for (const k of resets) if (state.overridden.includes(k)) patch[k] = null;
  for (const k of COUNT_KEYS) {
    const n = parseCount(f[k]) ?? 0;
    if (!resets.has(k) && n !== state.settings[k]) patch[k] = n;
  }
  if (!resets.has('max_height') && f.max_height !== state.settings.max_height) patch.max_height = f.max_height;
  if (!resets.has('max_height_applies_to') && f.max_height_applies_to !== state.settings.max_height_applies_to)
    patch.max_height_applies_to = f.max_height_applies_to;
  if (!resets.has('prefer_streamed') && f.prefer_streamed !== (state.settings.prefer_streamed ?? false))
    patch.prefer_streamed = f.prefer_streamed;
  if (!resets.has('auto_skip_intros') && f.auto_skip_intros !== (state.settings.auto_skip_intros ?? false))
    patch.auto_skip_intros = f.auto_skip_intros;
  if (!resets.has('passthrough') && f.passthrough !== (state.settings.passthrough ?? true)) patch.passthrough = f.passthrough;
  const langs = parseLanguages(f.subtitle_languages) ?? [];
  if (!resets.has('subtitle_languages') && !same(langs, state.settings.subtitle_languages)) patch.subtitle_languages = langs;
  return patch;
}

/** What the highest converted quality applies to, in plain words. */
export const APPLIES_TO_WORDS: Record<MaxHeightAppliesTo, string> = {
  conversions: 'Only videos being converted',
  all: 'Every video',
};

/** A limit's value as a line of text: "No limit", "1080p", "en, es". */
export function limitWords(k: LimitKey, s: PlaybackSettings): string {
  if (k === 'subtitle_languages') return s.subtitle_languages.length ? s.subtitle_languages.join(', ') : 'all';
  if (k === 'prefer_streamed') return s.prefer_streamed ? 'on' : 'off';
  if (k === 'auto_skip_intros') return s.auto_skip_intros ? 'on' : 'off';
  if (k === 'passthrough') return s.passthrough === false ? 'off' : 'on';
  if (k === 'max_height_applies_to') return APPLIES_TO_WORDS[s.max_height_applies_to]?.toLowerCase() ?? s.max_height_applies_to;
  const n = s[k];
  if (n === 0) return 'no limit';
  return k === 'max_height' ? n + 'p' : String(n);
}
