export const places = {
  live: ['Live TV', '/channels'],
  continue: ['Continue watching', '/continue'],
  suggestions: ['Suggestions', '/suggestions'],
  movies: ['Movies', '/movies'],
  shows: ['Shows', '/series'],
  saved: ['Saved', '/favorites'],
  search: ['Search', '/search'],
} as const;
export type Place = keyof typeof places;

interface Available {
  live: boolean;
  movies: boolean;
  shows: boolean;
  resume: boolean;
  recordings: boolean;
  suggestions: boolean;
}

export function tileRows(a: Available): Place[][] {
  const first: Place[] = [], last: Place[] = [];
  if (a.live) first.push('live');
  if (a.resume) first.push('continue');
  if (a.movies || a.shows) {
    if (a.suggestions) first.push('suggestions');
    if (a.movies) last.push('movies');
    if (a.shows) last.push('shows');
  }
  if (a.live || a.resume || a.recordings || a.movies || a.shows) last.push('saved');
  last.push('search');
  return [first, last].filter((row) => row.length);
}
