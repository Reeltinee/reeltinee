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
  return !code || LANGUAGES.some((l) => l.code === code) ? LANGUAGES : [...LANGUAGES, { code, name: languageName(code) }];
}

// Three-letter codes (ISO 639-2/B, which tracks often carry, and /T) as
// the two-letter ones Intl and the server's matching agree on.
const TWO_LETTER: Record<string, string> = {
  eng: 'en', spa: 'es', fre: 'fr', fra: 'fr', ger: 'de', deu: 'de', ita: 'it', por: 'pt', dut: 'nl', nld: 'nl',
  swe: 'sv', nor: 'no', nob: 'no', nb: 'no', dan: 'da', fin: 'fi', pol: 'pl', cze: 'cs', ces: 'cs', hun: 'hu',
  gre: 'el', ell: 'el', tur: 'tr', rus: 'ru', ara: 'ar', heb: 'he', hin: 'hi', jpn: 'ja', kor: 'ko', chi: 'zh',
  zho: 'zh', tha: 'th', ukr: 'uk', rum: 'ro', ron: 'ro', per: 'fa', fas: 'fa', ind: 'id', vie: 'vi', bul: 'bg',
  ice: 'is', isl: 'is', slo: 'sk', slk: 'sk', slv: 'sl', hrv: 'hr', srp: 'sr', cat: 'ca', tam: 'ta', tel: 'te',
  ben: 'bn', may: 'ms', msa: 'ms', est: 'et', lav: 'lv', lit: 'lt', geo: 'ka', kat: 'ka', arm: 'hy', hye: 'hy',
  baq: 'eu', eus: 'eu', gle: 'ga', wel: 'cy', cym: 'cy', alb: 'sq', sqi: 'sq', mac: 'mk', mkd: 'mk', tgl: 'tl',
  fil: 'tl', urd: 'ur', mal: 'ml',
};

function canonical(code: string | undefined): string {
  const c = (code ?? '').trim().toLowerCase();
  if (!c || c === 'und') return '';
  return TWO_LETTER[c] ?? c;
}

let names: Intl.DisplayNames | null | undefined;

/**
 * A language code's name in English ("fre", "fra" and "fr" are "French"),
 * from the list above or the browser's Intl.DisplayNames; the code in
 * capitals when neither knows it, and "" for no code or "und".
 */
export function languageName(code: string): string {
  const c = canonical(code);
  if (!c) return '';
  const listed = LANGUAGES.find((l) => canonical(l.code) === c);
  if (listed) return listed.name;
  if (names === undefined) {
    try {
      names = new Intl.DisplayNames(['en'], { type: 'language', fallback: 'none' });
    } catch {
      names = null;
    }
  }
  try {
    const n = names?.of(c);
    if (n && n.toLowerCase() !== c) return n;
  } catch {
    // Not a code Intl takes.
  }
  return code.trim().toUpperCase();
}

/** Whether two codes name the same language ("fre", "fra", "fr"), as the server matches them; untagged matches nothing. */
export function sameLanguage(a: string | undefined, b: string | undefined): boolean {
  const x = canonical(a);
  return x !== '' && x === canonical(b);
}
