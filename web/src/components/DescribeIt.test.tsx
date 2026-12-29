import { act, cleanup, fireEvent, render, screen } from '@testing-library/preact';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AssistantAction, AssistantResponse, ServerInfo } from '../api/types';
import { SessionContext } from '../lib/session';
import { Search } from '../pages/Search';
import { assistantWords } from '../pages/settings/Server';
import { json } from '../test/fakes';
import { actionHref, actionLabel, actionTitle } from './DescribeIt';

function server(caps: string[]): ServerInfo {
  return { name: 'Reeltinee', version: 'test', api_version: '1', sign_in: ['password'], capabilities: caps };
}

function renderSearch(caps: string[]) {
  return render(
    <SessionContext.Provider value={{ server: server(caps), me: null, setMe: () => {}, signOut: async () => {} }}>
      <Search query={new URLSearchParams()} />
    </SessionContext.Provider>,
  );
}

const film: AssistantAction = { type: 'play', item: { ref: 'jf:walle', kind: 'movie', title: 'WALL-E', year: 2008 } };
const episode: AssistantAction = {
  type: 'play',
  item: { ref: 'jf:hl-s1e2', kind: 'episode', title: 'The Beach Day', series: 'jf:hl', series_title: 'Harbor Lights', season: 1, episode: 2 },
  start_ms: 612000,
};
const series: AssistantAction = { type: 'open', item: { ref: 'jf:hl', kind: 'series', title: 'Harbor Lights' } };

/** A fetch that answers POST /assistant with each answer in turn and records the bodies. */
function stubAssistant(...answers: (AssistantResponse | { status: number; body: unknown })[]) {
  const bodies: unknown[] = [];
  let i = 0;
  const fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    if (String(input).includes('/assistant')) {
      bodies.push(JSON.parse(String(init?.body)));
      const a = answers[Math.min(i++, answers.length - 1)]!;
      return 'status' in a ? json(a.status, a.body) : json(200, a);
    }
    return json(200, { items: [] });
  });
  vi.stubGlobal('fetch', fetch);
  return bodies;
}

async function ask(text: string) {
  fireEvent.input(screen.getByLabelText(/Describe what you want|Anything to add/), { target: { value: text } });
  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: 'Ask' }));
  });
}

beforeEach(() => {
  window.history.replaceState(null, '', '/search');
  sessionStorage.clear();
});
afterEach(() => {
  act(() => cleanup());
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('DescribeIt', () => {
  it('is offered only when the server has the assistant', () => {
    stubAssistant();
    renderSearch(['dialogue_search']);
    expect(screen.queryByRole('button', { name: 'Describe it' })).toBeNull();
    cleanup();
    renderSearch(['assistant']);
    expect(screen.getByRole('button', { name: 'Describe it', pressed: false })).toBeTruthy();
  });

  it('asks, shows the reply with Play and Open buttons, and follows up in the same conversation', async () => {
    const bodies = stubAssistant(
      { reply: 'Harbor Lights, season 1 episode 2: The Beach Day.', actions: [episode, series], conversation: 'c1' },
      { reply: "That's WALL-E.", actions: [film], conversation: 'c1' },
    );
    renderSearch(['assistant']);
    fireEvent.click(screen.getByRole('button', { name: 'Describe it' }));
    expect(screen.getByRole('button', { name: 'Describe it', pressed: true })).toBeTruthy();
    await ask('the episode where they go to the beach');
    await screen.findByText('Harbor Lights, season 1 episode 2: The Beach Day.');
    expect(bodies[0]).toEqual({ text: 'the episode where they go to the beach' });
    // Play from 3 s before the line; Open the series' page.
    const play = screen.getByRole('link', { name: 'Play from 10:12 Harbor Lights · S1 · E2 · The Beach Day' });
    expect(play.getAttribute('href')).toBe('/play/' + encodeURIComponent('jf:hl-s1e2') + '?start=609000');
    expect(screen.getByRole('link', { name: 'Open Harbor Lights' }).getAttribute('href')).toBe('/series/jf:hl');

    await ask('no, the robot film');
    await screen.findByText("That's WALL-E.");
    expect(bodies[1]).toEqual({ text: 'no, the robot film', conversation: 'c1' });
    expect(screen.getByRole('link', { name: 'Play WALL-E (2008)' }).getAttribute('href')).toBe('/play/' + encodeURIComponent('jf:walle'));

    // Start over drops the conversation.
    fireEvent.click(screen.getByRole('button', { name: 'Start over' }));
    await ask('something else');
    expect(bodies[2]).toEqual({ text: 'something else' });
  });

  it('shows the resting reply and the server’s words for an error', async () => {
    stubAssistant(
      { reply: 'The assistant is resting until next month.', actions: [], conversation: '', resting: true },
      { status: 429, body: { error: { code: 'rate_limited', message: "you've asked the assistant a lot lately; try again later" } } },
    );
    renderSearch(['assistant']);
    fireEvent.click(screen.getByRole('button', { name: 'Describe it' }));
    await ask('anything');
    await screen.findByText('The assistant is resting until next month.');
    expect(screen.queryByRole('link')).toBeNull();
    await ask('again');
    expect((await screen.findByRole('alert')).textContent).toContain('try again later');
  });

  it('names and links each kind of action', () => {
    expect(actionTitle(film)).toBe('WALL-E (2008)');
    expect(actionLabel(film)).toBe('Play');
    expect(actionHref({ type: 'open', item: film.item })).toBe('/movies/jf:walle');
    expect(actionHref({ type: 'open', item: episode.item })).toBe('/series/jf:hl');
    expect(actionLabel(series)).toBe('Open');
  });
});

describe('assistantWords', () => {
  it('says the month’s spending against the cap, and when it rests', () => {
    expect(assistantWords({ on: true, month: '2026-12', spent_usd: 0.4249, cap_usd: 15, calls: 310, resting: false })).toBe(
      '$0.42 of $15.00 this month (310 calls)',
    );
    expect(assistantWords({ on: true, month: '2026-12', spent_usd: 15, cap_usd: 15, calls: 1, resting: true })).toBe(
      '$15.00 of $15.00 this month (1 call); resting until next month',
    );
  });
});
