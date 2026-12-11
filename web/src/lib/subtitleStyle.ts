// Subtitle style: this browser's own size and background for text
// subtitles and closed captions, kept in localStorage
// (reeltinee.subtitleStyle, a JSON object; Medium on a translucent box when
// unset or unreadable, which is how they have always looked). Each browser
// keeps its own, like Low data (lowData.ts), because a TV across the room
// and a phone in the hand want different sizes.
//
// It applies to the text the page draws over Reeltinee's engine
// (Player.tsx, state.subtitleText) and to the browser's own player's text
// tracks, through ::cue (index.css). Both read the data-sub-size and
// data-sub-bg attributes subtitleAttrs gives. Picture subtitles (PGS, DVD)
// keep the size they were drawn at.

export type SubtitleSize = 'small' | 'medium' | 'large' | 'xlarge';
export type SubtitleBackground = 'shadow' | 'translucent' | 'solid';

export interface SubtitleStyle {
  size: SubtitleSize;
  background: SubtitleBackground;
}

export const SUBTITLE_SIZES: { value: SubtitleSize; label: string }[] = [
  { value: 'small', label: 'Small' },
  { value: 'medium', label: 'Medium' },
  { value: 'large', label: 'Large' },
  { value: 'xlarge', label: 'Extra large' },
];

export const SUBTITLE_BACKGROUNDS: { value: SubtitleBackground; label: string }[] = [
  { value: 'shadow', label: 'None, with a shadow' },
  { value: 'translucent', label: 'Translucent box' },
  { value: 'solid', label: 'Solid box' },
];

/** How subtitles have always looked: Medium, on a translucent black box. */
export const DEFAULT_SUBTITLE_STYLE: SubtitleStyle = { size: 'medium', background: 'translucent' };

/** Each size's multiple of Medium's responsive size (index.css). */
export const SUBTITLE_SCALE: Record<SubtitleSize, number> = { small: 0.75, medium: 1, large: 1.35, xlarge: 1.75 };

const KEY = 'reeltinee.subtitleStyle';

const isSize = (v: unknown): v is SubtitleSize => SUBTITLE_SIZES.some((s) => s.value === v);
const isBackground = (v: unknown): v is SubtitleBackground => SUBTITLE_BACKGROUNDS.some((b) => b.value === v);

/** A stored value read: each part it doesn't have, or can't be read, is the default's. */
export function parseSubtitleStyle(raw: string | null): SubtitleStyle {
  if (!raw) return DEFAULT_SUBTITLE_STYLE;
  let v: unknown;
  try {
    v = JSON.parse(raw);
  } catch {
    return DEFAULT_SUBTITLE_STYLE;
  }
  if (!v || typeof v !== 'object') return DEFAULT_SUBTITLE_STYLE;
  const o = v as Record<string, unknown>;
  return {
    size: isSize(o.size) ? o.size : DEFAULT_SUBTITLE_STYLE.size,
    background: isBackground(o.background) ? o.background : DEFAULT_SUBTITLE_STYLE.background,
  };
}

/** This browser's subtitle style: the default when it was never set or can't be read. */
export function subtitleStyle(): SubtitleStyle {
  try {
    return parseSubtitleStyle(localStorage.getItem(KEY));
  } catch {
    return DEFAULT_SUBTITLE_STYLE;
  }
}

export function setSubtitleStyle(s: SubtitleStyle) {
  try {
    if (s.size === DEFAULT_SUBTITLE_STYLE.size && s.background === DEFAULT_SUBTITLE_STYLE.background) localStorage.removeItem(KEY);
    else localStorage.setItem(KEY, JSON.stringify({ size: s.size, background: s.background }));
  } catch {
    // Not kept: this page goes on with it.
  }
}

/** The attributes index.css styles subtitles by, on the drawn text and on the <video>. */
export function subtitleAttrs(s: SubtitleStyle): { 'data-sub-size': SubtitleSize; 'data-sub-bg': SubtitleBackground } {
  return { 'data-sub-size': s.size, 'data-sub-bg': s.background };
}
