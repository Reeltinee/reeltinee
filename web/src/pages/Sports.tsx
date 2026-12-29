// Sports (/sports): the games on the person's own channels, found in the
// guide by the server (GET /sports), as the roadmap's sports view and its
// mockups (docs/design/sports-view) have it.
//
// On a computer or TV: filter chips (Live now, My teams, a chip per sport,
// All teams…) and the Hide scores switch, then "Live now · N games on
// your channels" as a grid of game cards, "Later today" under it, and a
// panel beside them for the game chosen (the first live one until another
// is): its score and quick stats, and "Watch on your channels", each
// channel playing as from the guide. On a phone, Sports is a third tab of
// Live TV: the followed teams across the top with + Follow, the chips, the
// Hide scores card, and the cards; a tap on a card opens the game as a
// sheet, a tap on a channel name plays it.
//
// Scores come only from a source the server's admin turns on; without one
// the games still show, from the guide, with no score. Hide scores (the
// person's sports_hide_scores, on every device) hides scores, stats and
// "Final"; holding a card (or pressing its "Score hidden" pill) reveals
// that one game until the page is left. Followed teams are the person's
// sports_teams, chosen in All teams….

import { CardTitle } from '../components/CardTitle';
import { pageTitle } from '../brand/theme';
import { createContext, type ComponentChildren } from 'preact';
import { useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'preact/hooks';
import { api, type Client } from '../api/client';
import type { SportsGame, SportsStat, SportsTeam, SportsTeamEntry, SportsView } from '../api/types';
import { CloseIcon, PlayIcon, PlusIcon, StarIcon } from '../components/Icons';
import { useDVR } from '../components/Record';
import { Badge, chip, ErrorBox, Loading, LiveTVTabs, NAV, PageTitle, Toggle } from '../components/ui';
import { findReturnKey, returnOrigin } from '../lib/passage';
import { catchupPlayHref, guidePlayHref, setChannelOrder, setLastChannel } from '../lib/guide';
import { timeOfDay } from '../lib/format';
import { useGet } from '../lib/hooks';
import { homeRowOrder } from '../lib/homeRows';
import { savePrefs, usePrefs } from '../lib/prefs';
import { navigate } from '../lib/router';
import { arrowNav } from '../lib/spatial';
import { useLogo } from '../lib/sportsLogos';
import { Shelf } from '../components/Shelf';
import {
  badgeColor,
  channelsLine,
  endedLabel,
  finalsFor,
  replayable,
  showsScore,
  filterGames,
  isFollowed,
  refreshMs,
  shortName,
  splitGames,
  sportLabel,
  type SportsFilter,
  startLabel,
  statusLabel,
  toggleFollow,
} from '../lib/sports';

/** How long a press must be held to reveal one game's score. */
export const HOLD_MS = 500;

function visibleGames(games: SportsGame[] = [], hidden: string[]) {
  if (!hidden.length) return games;
  const excluded = new Set(hidden);
  return games.map(game => ({ ...game, channels: game.channels.filter(c => !excluded.has(c.channel.ref)) }));
}

function play(ref: string, link: HTMLElement | undefined) {
  // A game has no lineup of its own. Ignore a previous search or category.
  setChannelOrder([ref]);
  setLastChannel(ref);
  navigate(guidePlayHref(ref), { link });
}

/** Plays a game that's over from its start, from the channel's archive. */
function replay(c: SportsGame['channels'][number], link: HTMLElement | undefined) {
  navigate(catchupPlayHref(c.channel.ref, { start: c.start, stop: c.stop, title: c.title }), { link });
}

/** The client team logos are fetched with; none (as in a test without one) keeps every badge to its letters. */
const LogoClient = createContext<Client | null>(null);

const BADGE_PX = { xs: 24, sm: 36, lg: 64 } as const;

/**
 * A team's round badge: its logo on a light disc when the server has one
 * (lib/sportsLogos.ts), else its letters on its color.
 */
function TeamBadge({ team, size = 'sm' }: { team: { name: string; abbr: string; color?: string; logo?: string }; size?: 'xs' | 'sm' | 'lg' }) {
  const logo = useLogo(team.logo, BADGE_PX[size], useContext(LogoClient));
  const cls = {
    xs: 'team-initials w-9 h-9 text-[12px]',
    sm: 'team-initials w-10 h-10 text-[12px]',
    lg: 'w-16 max-w-full aspect-square text-base',
  }[size];
  if (logo) {
    return (
      <span aria-hidden="true" data-logo="" class={'flex-shrink-0 inline-flex items-center justify-center rounded-full bg-white/95 ring-2 ring-white/20 ' + cls}>
        <img src={logo} alt="" class="w-[68%] h-[68%] object-contain" decoding="async" />
      </span>
    );
  }
  return (
    <span
      aria-hidden="true"
      class={'flex-shrink-0 inline-flex items-center justify-center rounded-full font-bold text-white ring-2 ring-white/15 ' + cls}
      // Even white team colors land at 40% gray behind the initials.
      style={{ background: `linear-gradient(rgb(0 0 0 / 60%),rgb(0 0 0 / 60%)), ${badgeColor(team)}` }}
    >
      {team.abbr.slice(0, 3)}
    </span>
  );
}

function TeamRow({ team, score }: { team: SportsTeam; score: boolean }) {
  return (
    <div class="game-team flex items-center gap-3 min-w-0">
      <TeamBadge team={team} />
      <span class="flex-1 min-w-0 text-gray-100">
        <CardTitle class="team-title">
          {team.name}
          {team.followed && <span class="text-amber-300 ml-1.5" aria-label="followed">★</span>}
        </CardTitle>
      </span>
      {score && team.score !== undefined && <span class="text-2xl sm:text-3xl font-bold tabular-nums">{team.score}</span>}
    </div>
  );
}

/** Calls onHold when a press lasts HOLD_MS; the click after it is swallowed. */
function useHold(onHold: () => void) {
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const held = useRef(false);
  const stop = () => {
    if (timer.current !== undefined) clearTimeout(timer.current);
    timer.current = undefined;
  };
  useEffect(() => stop, []);
  return {
    onPointerDown: () => {
      held.current = false;
      stop();
      timer.current = setTimeout(() => {
        held.current = true;
        onHold();
      }, HOLD_MS);
    },
    onPointerUp: stop,
    onPointerLeave: stop,
    onPointerCancel: stop,
    onContextMenu: (e: Event) => {
      if (held.current) e.preventDefault();
    },
    /** Whether the click that ends a press should be ignored. */
    swallow: () => {
      const h = held.current;
      held.current = false;
      return h;
    },
  };
}

const isPhone = () => window.matchMedia?.('(max-width: 639px)').matches;

function GameCard({
  game,
  hidden,
  revealed,
  onReveal,
  selected,
  onSelect,
  scoresOn,
}: {
  game: SportsGame;
  hidden: boolean;
  revealed: boolean;
  onReveal: () => void;
  selected: boolean;
  onSelect: () => void;
  scoresOn: boolean;
}) {
  const score = !!game.scored && (!hidden || revealed);
  const masked = !!game.scored && hidden && !revealed;
  const hold = useHold(onReveal);
  const status = statusLabel(game, masked);
  const { swallow, ...press } = hold;
  return (
    <li class="min-w-0">
      <div
        {...press}
        class={
          'h-full rounded-2xl bg-white/6 p-4 sm:p-5 flex flex-col gap-2.5 select-none ' +
          (selected ? 'ring-4 ring-white/90 sm:ring-offset-2 sm:ring-offset-ink' : '')
        }
      >
        <button
          {...NAV}
          type="button"
          data-return-key={'game/' + game.id}
          class="card w-full text-left rounded-lg flex flex-col gap-2.5 focus-visible:outline-none"
          aria-pressed={selected}
          aria-label={`${game.teams[0].name} ${game.home_known ? 'at' : 'versus'} ${game.teams[1].name}${status ? ', ' + status : ''}`}
          onFocus={() => { if (!isPhone()) onSelect(); }}
          onClick={() => {
            if (!swallow()) onSelect();
          }}
        >
          <div class="flex flex-wrap items-center gap-x-2 text-xs sm:text-[13px]">
            <span class="font-semibold text-white break-words min-w-0">{game.league}</span>
            <span class="flex flex-wrap items-center gap-x-2 text-gray-300 wrap-anywhere">
              {game.state === 'live' && game.scored && <Badge tone="live">Live</Badge>}
              {status}
            </span>
          </div>
          <TeamRow team={game.teams[0]} score={score} />
          <TeamRow team={game.teams[1]} score={score} />
        </button>
        {masked && (
          <button
            type="button"
            class="self-start rounded-md border border-dashed border-white/40 px-2.5 py-1 text-[13px] text-gray-300 hover:text-white"
            onClick={onReveal}
          >
            Score hidden · hold to reveal
          </button>
        )}
        <div class="mt-auto pt-2.5 border-t border-white/10 text-[13px] sm:text-sm text-gray-300">
          {scoresOn && !game.scored && game.state === 'live' && <span>No score: no data source covers this league · </span>}
          {game.channels.length ? (
            <>
              On{' '}
              {game.channels.slice(0, 2).map((c, i) => (
                <>
                  {i > 0 && ' · '}
                  <button
                    {...NAV}
                    type="button"
                    class={'rounded hover:underline ' + (i === 0 ? 'font-semibold text-gray-100' : '')}
                    data-return-key={'watch/' + game.id + '/' + c.channel.ref}
                    onClick={e => play(c.channel.ref, e.currentTarget)}
                    aria-label={`Watch on ${c.channel.number ?? ''} ${c.channel.title}`.replace('  ', ' ')}
                  >
                    {c.channel.number ? `${c.channel.number} ` : ''}
                    {c.channel.title}
                  </button>
                </>
              ))}
              {game.channels.length > 2 && ` · ${game.channels.length - 2} more`}
            </>
          ) : (
            'Not on your channels'
          )}
        </div>
      </div>
    </li>
  );
}

function LaterCard({ game, now, onSelect }: { game: SportsGame; now: number; onSelect: () => void }) {
  const first = game.channels[0];
  return (
    <li class="w-64 sm:w-72 flex-shrink-0">
      <button {...NAV} type="button" data-return-key={'game/' + game.id} onClick={onSelect} class="card w-full h-full text-left rounded-xl bg-white/6 p-3.5 flex flex-col gap-1.5">
        <span class="text-amber-300 font-semibold">{startLabel(game.start, now)}</span>
        {game.teams.map((team, index) => (
          <span key={team.name} class="flex items-center gap-2 min-w-0">
            <TeamBadge team={team} size="xs" />
            {index === 1 && <span class="text-gray-400">{game.home_known ? 'at' : 'vs'}</span>}
            <span class="min-w-0 flex-1"><CardTitle>{team.name}</CardTitle></span>
          </span>
        ))}
        <CardTitle>{first ? 'On ' + first.channel.title : 'Not on your channels'}</CardTitle>
      </button>
    </li>
  );
}

/** A game that's over, in Finals: when it started, the teams with their score unless hidden, and where it can be replayed. */
function FinalCard({ game, now, hidden, revealed, selected, onSelect }: { game: SportsGame; now: number; hidden: boolean; revealed: boolean; selected: boolean; onSelect: () => void }) {
  const score = showsScore(game, hidden, revealed ? new Set([game.id]) : new Set());
  const status = statusLabel(game, !score);
  const again = replayable(game);
  return (
    <li class="w-64 sm:w-72 flex-shrink-0">
      <button
        {...NAV}
        type="button"
        data-return-key={'game/' + game.id}
        onClick={onSelect}
        aria-pressed={selected}
        aria-label={`${game.teams[0].name} ${game.home_known ? 'at' : 'versus'} ${game.teams[1].name}, ${status}, ${endedLabel(game.start, now)}`}
        class={'card w-full h-full text-left rounded-xl bg-white/6 p-3.5 flex flex-col gap-1.5 ' + (selected ? 'ring-4 ring-white/90' : '')}
      >
        <span class="flex flex-wrap items-center gap-x-2 text-xs">
          <span class="font-semibold text-white break-words min-w-0">{game.league}</span>
          <span class="text-gray-300 wrap-anywhere">
            {status} · {endedLabel(game.start, now)}
          </span>
        </span>
        {game.teams.map((t) => (
          <span key={t.name} class="flex items-center gap-2 min-w-0 text-[15px] text-gray-100">
            <TeamBadge team={t} size="xs" />
            <span class="flex-1 min-w-0">
              <CardTitle>
                {score && t.winner ? <strong>{t.name}</strong> : t.name}
                {t.followed && <span class="text-amber-300"> ★</span>}
              </CardTitle>
            </span>
            {score && t.score !== undefined && <span class={'tabular-nums ' + (t.winner ? 'font-bold' : 'text-gray-300')}>{t.score}</span>}
          </span>
        ))}
        <CardTitle>
          {again.length ? 'Watch from the start on ' + again[0]!.channel.title : game.channels.length ? 'On ' + game.channels[0]!.channel.title : 'Not on your channels'}
        </CardTitle>
      </button>
    </li>
  );
}

function StatBars({ stats }: { stats: SportsStat[] }) {
  return (
    <ul class="flex flex-col gap-3" aria-label="Quick stats">
      {stats.map((s) => (
        <li key={s.label} class="text-[15px]">
          <div class="flex justify-between gap-2">
            <span class="tabular-nums">{s.away}</span>
            <span class="text-gray-300">{s.label}</span>
            <span class="tabular-nums">{s.home}</span>
          </div>
          <div class="mt-1 flex h-1.5 rounded-full overflow-hidden bg-white/10" aria-hidden="true">
            <span class="bg-sky-600" style={{ width: `${Math.round(s.away_share * 100)}%` }} />
            <span class="flex-1 bg-accent" />
          </div>
        </li>
      ))}
    </ul>
  );
}

/** The chosen game: its score and stats, then the channels showing it. */
function GamePanel({
  game,
  hidden,
  revealed,
  scoresOn,
  client,
}: {
  game: SportsGame;
  hidden: boolean;
  revealed: boolean;
  scoresOn: boolean;
  client: Client;
}) {
  const score = !!game.scored && (!hidden || revealed);
  const stats = useGet<{ stats: SportsStat[] }>(score && game.event && game.state !== 'pre' ? '/sports/stats' : null, { event: game.event ?? '' }, client);
  const status = statusLabel(game, !score);
  const over = game.state === 'post';
  return (
    <div class="game-panel clear-both flex flex-col gap-4 wrap-anywhere">
      <div class="text-xs sm:text-[13px] font-semibold text-white">
        {game.league}
        {status && game.state !== 'pre' ? ' · ' + status : game.state === 'pre' ? ' · ' + startLabel(game.start) : ''}
      </div>
      <div class="matchup flex items-center justify-between gap-3">
        <div class="flex flex-col items-center gap-1 flex-1 min-w-0 text-center">
          <TeamBadge team={game.teams[0]} size="lg" />
          <span class="text-sm text-gray-300 wrap-anywhere max-w-full">
            {shortName(game.teams[0])}
            {game.teams[0].followed && ' ★'}
          </span>
        </div>
        <div class="game-score text-5xl font-bold tabular-nums whitespace-nowrap" aria-label={score ? `${game.teams[0].score} to ${game.teams[1].score}` : 'No score shown'}>
          {score ? `${game.teams[0].score ?? '–'} – ${game.teams[1].score ?? '–'}` : game.home_known ? 'at' : 'vs'}
        </div>
        <div class="flex flex-col items-center gap-1 flex-1 min-w-0 text-center">
          <TeamBadge team={game.teams[1]} size="lg" />
          <span class="text-sm text-gray-300 wrap-anywhere max-w-full">
            {shortName(game.teams[1])}
            {game.teams[1].followed && ' ★'}
          </span>
        </div>
      </div>
      {score && stats.data && stats.data.stats.length > 0 && <StatBars stats={stats.data.stats} />}
      <h3 class="text-xl font-bold mt-1">{over ? 'Watch from the start' : 'Watch on your channels'}</h3>
      {game.channels.length ? (
        <ul class="flex flex-col gap-2">
          {game.channels.map((c, i) => (
            <li key={c.channel.ref}>
              <button
                {...NAV}
                type="button"
                onClick={() => {
                  const card = findReturnKey('game/' + game.id);
                  if (over) replay(c, card);
                  else play(c.channel.ref, card);
                }}
                disabled={over ? !c.catchup : !c.live && game.state !== 'live'}
                class={
                  'card w-full flex items-center gap-4 rounded-xl px-4 py-3 text-left disabled:opacity-60 ' +
                  (i === 0 && (over ? c.catchup : c.live) ? 'bg-accent text-ink' : 'bg-white/6 hover:bg-white/10')
                }
              >
                <span class="text-lg font-bold tabular-nums">{c.channel.number}</span>
                <span class="flex-1 min-w-0">
                  <CardTitle>{c.channel.title}</CardTitle>
                  <CardTitle>
                    {c.title}
                    {c.subtitle ? ': ' + c.subtitle : ''}
                    {!c.live ? ' · ' + timeOfDay(new Date(c.start).getTime()) : ''}
                    {over && !c.catchup ? " · not in the channel's archive" : ''}
                  </CardTitle>
                </span>
                {(over ? c.catchup : c.live) && <PlayIcon class="w-4 h-4" />}
              </button>
            </li>
          ))}
        </ul>
      ) : (
        <p class="text-gray-300">None of your channels shows this game.</p>
      )}
      <p class="text-xs text-gray-400">
        Channels matched from your guide{scoresOn ? " · stats from the server's sports data source" : ''}
      </p>
    </div>
  );
}

/** A field the person types in, where Backspace and Left/Right edit the text. */
function isTextField(t: EventTarget | null): boolean {
  if (!(t instanceof HTMLElement)) return false;
  if (t instanceof HTMLTextAreaElement || t.isContentEditable) return true;
  return t instanceof HTMLInputElement && !['checkbox', 'radio', 'button', 'submit', 'range', 'color', 'file'].includes(t.type);
}

/** A modal over the page: the game on a phone, the teams list anywhere. */
function Sheet({ label, onClose, children }: { label: string; onClose: () => void; children: ComponentChildren }) {
  const dialog = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    const el = dialog.current;
    const previous = document.activeElement as HTMLElement | null;
    if (el?.showModal) el.showModal();
    else el?.setAttribute('open', '');
    return () => {
      el?.close?.();
      previous?.focus({ preventScroll: true });
    };
  }, []);
  return (
    <dialog
      ref={dialog}
      aria-label={label}
      aria-modal="true"
      class="popover m-auto w-[min(94vw,36rem)] max-h-[88vh] overflow-y-auto p-5 text-white backdrop:bg-black/60"
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
      onKeyDown={(e) => {
        e.stopPropagation();
        // In the team search, Backspace deletes and Left and Right move the caret.
        const typing = isTextField(e.target);
        if (typing && (e.key === 'Backspace' || e.key === 'ArrowLeft' || e.key === 'ArrowRight')) return;
        if (['Escape', 'Backspace', 'BrowserBack', 'GoBack', 'XF86Back'].includes(e.key) || e.keyCode === 461 || e.keyCode === 10009) {
          e.preventDefault();
          onClose();
        } else arrowNav(e);
      }}
    >
      <button {...NAV} type="button" class="float-right -mt-1 -mr-1 mb-3 ml-3 min-h-[44px] min-w-[44px] grid place-items-center p-2 rounded-full hover:bg-white/10" aria-label="Close" onClick={onClose}>
        <CloseIcon class="w-5 h-5" />
      </button>
      {children}
    </dialog>
  );
}

/** All teams…: every team in the coming week's games, ★ to follow. */
function TeamsSheet({ client, onClose }: { client: Client; onClose: () => void }) {
  const prefs = usePrefs();
  const teams = useGet<{ teams: SportsTeamEntry[] }>('/sports/teams', undefined, client);
  const [q, setQ] = useState('');
  const list = (teams.data?.teams ?? []).filter((t) => !q || t.name.toLowerCase().includes(q.toLowerCase()));
  const bySport = new Map<string, SportsTeamEntry[]>();
  for (const t of list) bySport.set(t.sport, [...(bySport.get(t.sport) ?? []), t]);
  return (
    <Sheet label="Follow teams" onClose={onClose}>
      <h2 class="text-xl font-bold mb-1">Follow teams</h2>
      <p class="text-sm text-gray-300 mb-3">Teams in the games on your channels this week. Your teams are the same on every device.</p>
      <input
        {...NAV}
        type="search"
        class="field w-full mb-3"
        placeholder="Find a team"
        aria-label="Find a team"
        value={q}
        onInput={(e) => setQ((e.target as HTMLInputElement).value)}
      />
      {teams.loading && <Loading what="teams" />}
      {teams.error && <ErrorBox retry={teams.reload}>{teams.error}</ErrorBox>}
      {!teams.loading && !list.length && !teams.error && <p class="text-gray-400 py-4">No teams found in your guide this week.</p>}
      {[...bySport].map(([sport, ts]) => (
        <section key={sport} class="mb-3">
          <h3 class="text-sm font-semibold text-gray-400 mb-1.5">{sportLabel(sport as SportsTeamEntry['sport'])}</h3>
          <ul class="flex flex-col gap-1">
            {ts.map((t) => {
              const on = isFollowed(prefs.sports_teams, t.name);
              return (
                <li key={t.name}>
                  <button
                    {...NAV}
                    type="button"
                    aria-pressed={on}
                    class="team-choice w-full flex flex-wrap items-center gap-2 rounded-lg px-2 py-1.5 hover:bg-white/8 text-left"
                    onClick={() =>
                      void savePrefs({ sports_teams: toggleFollow(prefs.sports_teams, { name: t.name, abbr: t.abbr, color: t.color, sport: t.sport }) }, client)
                    }
                  >
                    <TeamBadge team={t} size="xs" />
                    <span class="flex flex-1 flex-wrap gap-x-2 items-baseline wrap-anywhere">
                      <span>{t.name}</span>
                      {t.league && <span class="text-xs text-gray-400">{t.league}</span>}
                    </span>
                    <StarIcon class={'w-5 h-5 ' + (on ? 'text-amber-300' : 'text-gray-500')} on={on} />
                  </button>
                </li>
              );
            })}
          </ul>
        </section>
      ))}
    </Sheet>
  );
}

function HideScores({ on, card, client }: { on: boolean; card?: boolean; client: Client }) {
  const set = (v: boolean) => void savePrefs({ sports_hide_scores: v }, client);
  if (card) {
    return (
      <div class="flex items-center justify-between gap-3 rounded-2xl bg-white/6 px-4 py-3">
        <div>
          <div id="hide-scores-phone" class="font-semibold">
            Hide scores
          </div>
          <div class="text-[13px] text-gray-300">For you, on every device</div>
        </div>
        <Toggle labelledBy="hide-scores-phone" checked={on} onChange={set} />
      </div>
    );
  }
  return (
    <div class="ml-auto flex items-center gap-3 flex-shrink-0">
      <span id="hide-scores" class="text-gray-200">
        Hide scores
      </span>
      <Toggle labelledBy="hide-scores" checked={on} onChange={set} />
    </div>
  );
}

export function SportsPage({ client = api }: { client?: Client }) {
  useEffect(() => {
    document.title = pageTitle('Sports');
  }, []);
  const prefs = usePrefs();
  const view = useGet<SportsView>('/sports', { finals: '1' }, client);
  const dvr = useDVR(client);
  const [filter, setFilter] = useState<SportsFilter>(() => (returnOrigin()?.scope as SportsFilter) ?? 'live');
  const [chosen, setChosen] = useState(() => {
    const key = returnOrigin()?.returnKey;
    return key?.startsWith('game/') ? key.slice('game/'.length) : '';
  });
  const [sheet, setSheet] = useState<'' | 'game' | 'teams'>('');
  const [revealed, setRevealed] = useState<ReadonlySet<string>>(new Set());
  const [now, setNow] = useState(Date.now());
  const games = useMemo(() => visibleGames(view.data?.games, prefs.hidden_channels), [view.data, prefs.hidden_channels]);
  const completed = useMemo(() => visibleGames(view.data?.finals, prefs.hidden_channels), [view.data, prefs.hidden_channels]);
  const hidden = prefs.sports_hide_scores;
  const scoresOn = !!view.data?.scores_source;

  // Ask again while the page shows: often while a game is on.
  const every = refreshMs(games);
  useEffect(() => {
    const t = setInterval(() => {
      if (document.visibilityState === 'hidden') return;
      setNow(Date.now());
      view.reload(true);
    }, every);
    return () => clearInterval(t);
  }, [every, view.reload]);
  // A guide still loading on the server: ask again soon.
  useEffect(() => {
    if (!view.data?.incomplete) return;
    const t = setTimeout(() => view.reload(true), 5000);
    return () => clearTimeout(t);
  }, [view.data]);

  const shown = useMemo(() => filterGames(games, filter), [games, filter]);
  const { live, later } = useMemo(() => splitGames(filter === 'live' ? games : shown), [games, shown, filter]);
  const main = filter === 'live' ? live : shown.filter((g) => g.state !== 'pre');
  const laterList = filter === 'live' ? later : shown.filter((g) => g.state === 'pre');
  const finals = useMemo(() => finalsFor(completed, filter), [completed, filter]);
  const game = games.find((g) => g.id === chosen) ?? completed.find((g) => g.id === chosen) ?? main[0] ?? laterList[0] ?? finals[0];
  const reveal = (id: string) => setRevealed((r) => new Set([...r, id]));
  const followed = prefs.sports_teams;
  const chips: { f: SportsFilter | 'teams'; label: string }[] = [
    { f: 'live', label: '● Live now' },
    { f: 'mine', label: '★ My teams' },
    ...(view.data?.sports ?? []).map((s) => ({ f: s as SportsFilter, label: sportLabel(s) })),
    { f: 'teams', label: 'All teams…' },
  ];
  const select = (g: SportsGame) => {
    setChosen(g.id);
    if (isPhone()) setSheet('game');
  };
  const heading =
    filter === 'live'
      ? `Live now · ${live.length} ${live.length === 1 ? 'game' : 'games'} on your channels`
      : filter === 'mine'
        ? 'Your teams'
        : sportLabel(filter);

  return (
    <LogoClient.Provider value={client}>
    <div class="min-w-0 pb-10 sports-page" data-return-scope={filter} onKeyDown={arrowNav}>
      <div class="live-head">
        <PageTitle>Live TV</PageTitle>
        <LiveTVTabs at="sports" recordings={!!dvr?.enabled} />
      </div>
      <h1 class="sr-only">Sports</h1>
      {homeRowOrder(prefs.home_rows).includes('sports_now') && filter === 'live' && <SportsNowShelf client={client} />}

      {/* A phone: the followed teams across the top. */}
      <ul class="sm:hidden flex gap-4 overflow-x-auto pb-3 -mx-1 px-1" aria-label="Your teams">
        {followed.map((t) => (
          <li key={t.name} class="card flex flex-col items-center gap-1 w-16 flex-shrink-0">
            <button type="button" class="rounded-full" aria-label={`${t.name}: show their games`} onClick={() => setFilter('mine')}>
              <TeamBadge team={{ name: t.name, abbr: t.abbr || t.name.slice(0, 3).toUpperCase(), color: t.color }} size="lg" />
            </button>
            <span class="w-full" aria-hidden="true"><CardTitle>{t.name}</CardTitle></span>
          </li>
        ))}
        <li class="card flex flex-col items-center gap-1 w-16 flex-shrink-0">
          <button
            type="button"
            onClick={() => setSheet('teams')}
            class="w-16 h-16 rounded-full border-2 border-dashed border-white/50 flex items-center justify-center"
            aria-label="Follow a team"
          >
            <PlusIcon class="w-6 h-6" />
          </button>
          <span class="text-[11px] text-gray-300">Follow</span>
        </li>
      </ul>
      <div class="sm:hidden mb-3">
        <HideScores on={hidden} card client={client} />
      </div>

      <div class="flex flex-wrap items-center gap-3 mb-6">
        <div role="toolbar" aria-label="Filters" class="flex gap-2.5 overflow-x-auto min-w-0 -mx-1 px-1 py-1">
          {chips.map((c) => (
            <button
              {...NAV}
              key={c.f}
              type="button"
              class={chip(c.f === filter)}
              aria-pressed={c.f === 'teams' ? undefined : c.f === filter}
              onClick={() => (c.f === 'teams' ? setSheet('teams') : setFilter(c.f))}
            >
              {c.label}
            </button>
          ))}
        </div>
        <span class="hidden sm:flex ml-auto">
          <HideScores on={hidden} client={client} />
        </span>
      </div>

      {view.error && <ErrorBox retry={view.reload}>{view.error}</ErrorBox>}
      {view.loading && !view.data && <Loading what="games" />}
      {view.data?.scores_error && <p class="text-sm text-yellow-200 mb-3">Scores can't be read just now; the games still show from your guide.</p>}

      {view.data && (
        <div class="flex gap-8 items-start">
          <div class="flex-1 min-w-0">
            <h2 class="text-2xl font-bold mb-4">{heading}</h2>
            {main.length ? (
              <ul class="grid grid-cols-1 lg:grid-cols-2 gap-4 sm:gap-5 mb-8">
                {main.map((g) => (
                  <GameCard
                    key={g.id}
                    game={g}
                    hidden={hidden}
                    revealed={revealed.has(g.id)}
                    onReveal={() => reveal(g.id)}
                    selected={game?.id === g.id}
                    onSelect={() => select(g)}
                    scoresOn={scoresOn}
                  />
                ))}
              </ul>
            ) : (
              <p class="text-gray-400 mb-8">
                {filter === 'mine' && !followed.length
                  ? 'Follow teams in All teams… to see their games here.'
                  : filter === 'live'
                    ? 'No games on your channels right now.'
                    : 'No games on your channels.'}
              </p>
            )}
            {laterList.length > 0 && (
              <>
                <h2 class="text-2xl font-bold mb-3">{filter === 'live' ? 'Later today' : 'Coming up'}</h2>
                <ul class="flex gap-4 overflow-x-auto pb-2">
                  {laterList.map((g) => (
                    <LaterCard key={g.id} game={g} now={now} onSelect={() => select(g)} />
                  ))}
                </ul>
              </>
            )}
            {finals.length > 0 && (
              <>
                <h2 class={'text-2xl font-bold mb-3 ' + (laterList.length ? 'mt-8' : '')}>Finals</h2>
                <ul class="flex gap-4 overflow-x-auto pb-2" aria-label="Finals">
                  {finals.map((g) => (
                    <FinalCard
                      key={g.id}
                      game={g}
                      now={now}
                      hidden={hidden}
                      revealed={revealed.has(g.id)}
                      selected={game?.id === g.id}
                      onSelect={() => select(g)}
                    />
                  ))}
                </ul>
              </>
            )}
          </div>
          {game && (
            <aside class="hidden sm:block w-[min(36%,30rem)] flex-shrink-0 sticky top-20 rounded-3xl bg-white/6 p-[min(1.5rem,2vw)]" aria-label="The game">
              <GamePanel game={game} hidden={hidden} revealed={revealed.has(game.id)} scoresOn={scoresOn} client={client} />
            </aside>
          )}
        </div>
      )}

      {sheet === 'game' && game && (
        <Sheet label="The game" onClose={() => setSheet('')}>
          <GamePanel game={game} hidden={hidden} revealed={revealed.has(game.id)} scoresOn={scoresOn} client={client} />
        </Sheet>
      )}
      {sheet === 'teams' && <TeamsSheet client={client} onClose={() => setSheet('')} />}
    </div>
    </LogoClient.Provider>
  );
}

/**
 * Home's "Games on now" row (sports_now): the live games on the person's
 * channels, nothing when there are none. A card plays the game's best
 * channel; scores show unless the person hides them.
 */
export function SportsNowShelf({ client = api }: { client?: Client }) {
  const prefs = usePrefs();
  const view = useGet<SportsView>('/sports', { live: '1' }, client);
  const games = visibleGames(view.data?.games, prefs.hidden_channels).filter((g) => g.state === 'live' && g.channels.length > 0);
  useEffect(() => {
    const t = setInterval(() => {
      if (document.visibilityState !== 'hidden') view.reload(true);
    }, 60_000);
    return () => clearInterval(t);
  }, [view.reload]);
  if (!games.length) return null;
  return (
    <LogoClient.Provider value={client}>
    <Shelf id="sports_now" title="Games on now" more="/sports" moreLabel="Sports">
      {games.map((g) => {
        const score = showsScore(g, prefs.sports_hide_scores, new Set());
        return (
          <li key={g.id} class="w-64 sm:w-80 max-w-full flex-shrink-0">
            <button {...NAV} type="button" class="card w-full text-left rounded-xl bg-white/6 p-3.5 flex flex-col gap-2" data-return-key={'live-game/' + g.id} onClick={e => play(g.channels[0]!.channel.ref, e.currentTarget)}>
              <span class="flex flex-wrap items-center gap-x-2 text-[11px] sm:text-xs">
                <span class="font-semibold text-white break-words min-w-0">{g.league}</span>
                <span class="text-gray-300 wrap-anywhere">{statusLabel(g, !score)}</span>
              </span>
              {g.teams.map((t) => (
                <span key={t.name} class="flex items-center gap-2 min-w-0">
                  <TeamBadge team={t} size="xs" />
                  <span class="flex-1 min-w-0">
                    <CardTitle>{t.name}{t.followed && <span class="text-amber-300"> ★</span>}</CardTitle>
                  </span>
                  {score && <span class="font-bold tabular-nums">{t.score}</span>}
                </span>
              ))}
              <CardTitle>{channelsLine(g)}</CardTitle>
            </button>
          </li>
        );
      })}
    </Shelf>
    </LogoClient.Provider>
  );
}
