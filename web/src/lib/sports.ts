// The sports view's logic, apart from drawing it: reading followed teams,
// the filters, a team badge's color, the time a game starts or started,
// which games go under "Live now" and "Later today", and what the
// no-spoiler switch hides. GET /sports does the matching (games from the
// guide, scores from the admin's source, if any); this only arranges it.

import type { FollowedTeam, Sport, SportsGame, SportsTeam } from '../api/types';
import { timeOfDay } from './format';

export const SPORTS: readonly Sport[] = ['football', 'basketball', 'hockey', 'baseball', 'soccer', 'other'];

const SPORT_LABELS: Record<Sport, string> = {
  football: 'Football',
  basketball: 'Basketball',
  hockey: 'Hockey',
  baseball: 'Baseball',
  soccer: 'Soccer',
  other: 'Other sports',
};

export function sportLabel(s: Sport): string {
  return SPORT_LABELS[s] ?? s;
}

/** A filter chip: live games, followed teams' games, or one sport. */
export type SportsFilter = 'live' | 'mine' | Sport;

/** A preference's followed teams, or none: anything unreadable is left out. */
export function readFollowedTeams(v: unknown): FollowedTeam[] {
  if (!Array.isArray(v)) return [];
  const out: FollowedTeam[] = [];
  for (const t of v as unknown[]) {
    const o = (t && typeof t === 'object' ? t : {}) as Record<string, unknown>;
    if (typeof o.name !== 'string' || !o.name.trim()) continue;
    const team: FollowedTeam = { name: o.name };
    if (typeof o.abbr === 'string' && o.abbr) team.abbr = o.abbr;
    if (typeof o.color === 'string' && /^#[0-9a-f]{6}$/i.test(o.color)) team.color = o.color.toLowerCase();
    if (typeof o.sport === 'string' && (SPORTS as readonly string[]).includes(o.sport)) team.sport = o.sport as Sport;
    out.push(team);
  }
  return out;
}

/** s folded for comparing team names: lower case, no accents or punctuation. */
export function teamKey(s: string): string {
  return s
    .normalize('NFD')
    .replace(/\p{Mn}/gu, '')
    .toLowerCase()
    .split(/[^\p{L}\p{N}]+/u)
    .filter(Boolean)
    .join(' ');
}

/** Whether name is among teams (the same folded name). */
export function isFollowed(teams: readonly FollowedTeam[], name: string): boolean {
  const k = teamKey(name);
  return teams.some((t) => teamKey(t.name) === k);
}

/** teams with team added, or taken out if it is there. */
export function toggleFollow(teams: readonly FollowedTeam[], team: FollowedTeam): FollowedTeam[] {
  const k = teamKey(team.name);
  if (teams.some((t) => teamKey(t.name) === k)) return teams.filter((t) => teamKey(t.name) !== k);
  const add: FollowedTeam = { name: team.name };
  if (team.abbr) add.abbr = team.abbr;
  if (team.color && /^#[0-9a-f]{6}$/i.test(team.color)) add.color = team.color.toLowerCase();
  if (team.sport) add.sport = team.sport;
  return [...teams, add];
}

/** A team's badge color: its own, or one picked steadily from its name. */
export function badgeColor(t: { name: string; color?: string }): string {
  if (t.color && /^#[0-9a-f]{6}$/i.test(t.color)) return t.color;
  let h = 0;
  for (const c of teamKey(t.name)) h = (h * 31 + c.charCodeAt(0)) >>> 0;
  return `hsl(${h % 360} 45% 38%)`;
}

/** The games a filter keeps. */
export function filterGames(games: readonly SportsGame[], f: SportsFilter): SportsGame[] {
  switch (f) {
    case 'live':
      return games.filter((g) => g.state === 'live');
    case 'mine':
      return games.filter((g) => g.followed);
    default:
      return games.filter((g) => g.sport === f);
  }
}

/** Live games, and the rest still to start, each in the server's order. */
export function splitGames(games: readonly SportsGame[]): { live: SportsGame[]; later: SportsGame[] } {
  return { live: games.filter((g) => g.state === 'live'), later: games.filter((g) => g.state === 'pre') };
}

function sameDay(a: Date, b: Date): boolean {
  return a.getFullYear() === b.getFullYear() && a.getMonth() === b.getMonth() && a.getDate() === b.getDate();
}

/** When a game starts: "21:00" today, "Tomorrow 13:00", else "Sat 13:00". */
export function startLabel(iso: string, now = Date.now()): string {
  const t = new Date(iso);
  const today = new Date(now);
  const time = timeOfDay(t.getTime());
  if (sameDay(t, today)) return time;
  const tomorrow = new Date(now);
  tomorrow.setDate(tomorrow.getDate() + 1);
  if (sameDay(t, tomorrow)) return 'Tomorrow ' + time;
  return t.toLocaleDateString('en-US', { weekday: 'short' }) + ' ' + time;
}

/** When a game that's over started: "21:00" today, "Yesterday 21:00", else "Thu 21:00". */
export function endedLabel(iso: string, now = Date.now()): string {
  const t = new Date(iso);
  const time = timeOfDay(t.getTime());
  if (sameDay(t, new Date(now))) return time;
  const yesterday = new Date(now);
  yesterday.setDate(yesterday.getDate() - 1);
  if (sameDay(t, yesterday)) return 'Yesterday ' + time;
  return t.toLocaleDateString('en-US', { weekday: 'short' }) + ' ' + time;
}

/**
 * Finals: the games over (GET /sports?finals=1) that the filter keeps,
 * most recent first as the server sends them; every one under Live now,
 * none from an older server.
 */
export function finalsFor(finals: readonly SportsGame[] | undefined, f: SportsFilter): SportsGame[] {
  const all = finals ?? [];
  return f === 'live' ? [...all] : filterGames(all, f);
}

/** The channels a game that's over can be played on from its start: those whose archive holds it. */
export function replayable(g: SportsGame): SportsGame['channels'] {
  return g.channels.filter((c) => c.catchup);
}

/**
 * The game's status beside LIVE: the source's detail, with what gives the
 * result away left out when scores are hidden ("Final" becomes "Ended").
 */
export function statusLabel(g: SportsGame, hidden: boolean): string {
  if (g.state === 'post') return hidden ? 'Ended' : g.detail || 'Final';
  if (g.state === 'live') {
    if (g.scored && g.detail) return g.detail.replace(/\s+-\s+/, ' · ');
    return 'Started ' + timeOfDay(new Date(g.start).getTime()) + ' · from the guide';
  }
  return '';
}

/** Whether a game's score shows: scores on for the person, or this one revealed. */
export function showsScore(g: SportsGame, hidden: boolean, revealed: ReadonlySet<string>): boolean {
  return !!g.scored && (!hidden || revealed.has(g.id));
}

/** A team's name shortened for a small card: the source's short name, else its last word ("Gulls"). */
export function shortName(t: SportsTeam): string {
  if (t.short) return t.short;
  const words = t.name.trim().split(/\s+/);
  return words[words.length - 1]!;
}

/** "On 12 Sports One HD · 48 Metro East": the first few channels. */
export function channelsLine(g: SportsGame, most = 2): string {
  if (!g.channels.length) return 'Not on your channels';
  const names = g.channels.slice(0, most).map((c) => (c.channel.number ? `${c.channel.number} ${c.channel.title}` : c.channel.title));
  const more = g.channels.length - most;
  return 'On ' + names.join(' · ') + (more > 0 ? ` · ${more} more` : '');
}

/** How often to ask again: every 30 s while a game is on, else every 2 min. */
export function refreshMs(games: readonly SportsGame[]): number {
  return games.some((g) => g.state === 'live') ? 30_000 : 120_000;
}
