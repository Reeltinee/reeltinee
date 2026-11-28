// The languages a person can prefer for audio and subtitles, by the
// ISO 639-2 codes tracks carry (the server matches the two-letter and the
// other three-letter forms to them).

export const LANGUAGES: { code: string; name: string }[] = [
  { code: 'eng', name: 'English' },
  { code: 'spa', name: 'Spanish' },
  { code: 'fre', name: 'French' },
  { code: 'ger', name: 'German' },
  { code: 'ita', name: 'Italian' },
  { code: 'por', name: 'Portuguese' },
  { code: 'dut', name: 'Dutch' },
  { code: 'swe', name: 'Swedish' },
  { code: 'nor', name: 'Norwegian' },
  { code: 'dan', name: 'Danish' },
  { code: 'fin', name: 'Finnish' },
  { code: 'pol', name: 'Polish' },
  { code: 'cze', name: 'Czech' },
  { code: 'hun', name: 'Hungarian' },
  { code: 'gre', name: 'Greek' },
  { code: 'tur', name: 'Turkish' },
  { code: 'rus', name: 'Russian' },
  { code: 'ara', name: 'Arabic' },
  { code: 'heb', name: 'Hebrew' },
  { code: 'hin', name: 'Hindi' },
  { code: 'jpn', name: 'Japanese' },
  { code: 'kor', name: 'Korean' },
  { code: 'chi', name: 'Chinese' },
];

/** The list with code in it: a language set elsewhere (another app, an older list) still shows. */
export function languagesWith(code: string): { code: string; name: string }[] {
  return !code || LANGUAGES.some((l) => l.code === code) ? LANGUAGES : [...LANGUAGES, { code, name: code.toUpperCase() }];
}
