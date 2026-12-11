import { cleanup, render, screen, within } from '@testing-library/preact';
import { afterEach, describe, expect, it } from 'vitest';
import type { SportsSettingsBody } from '../../api/types';
import { json, routedFetch } from '../../test/fakes';
import { SportsScores } from './SportsScores';
import { AXE_TIMEOUT, expectAccessible } from '../../test/axe';

const minutesAgo = (n: number) =>
  new Date(Date.now() - n * 60_000).toISOString();

const BODY: SportsSettingsBody = {
  settings: { scores_source: 'espn', leagues: ['nfl', 'nhl', 'mlb'] },
  sources: [{ id: 'espn', name: 'ESPN scoreboards', note: 'Free.' }],
  leagues: [
    { key: 'nfl', name: 'NFL', sport: 'football' },
    { key: 'nhl', name: 'NHL', sport: 'hockey' },
    { key: 'mlb', name: 'MLB', sport: 'baseball' },
  ],
  error: 'MLB: the last read failed',
  status: [
    {
      league: 'nfl',
      source: 'espn',
      source_name: 'ESPN',
      read_at: minutesAgo(0),
    },
    {
      league: 'nhl',
      source: 'nhle',
      source_name: "NHL's own feed",
      read_at: minutesAgo(3),
      error: 'ESPN: 400 Bad Request',
    },
    { league: 'mlb', error: "ESPN: 400; MLB's own feed: 503" },
  ],
};

function setup(body: SportsSettingsBody) {
  const f = routedFetch({
    'GET /api/v1/admin/settings/sports': () => json(200, body),
  });
  return render(<SportsScores client={f.client} />);
}

afterEach(cleanup);

describe('SportsScores', () => {
  it(
    'says where each league’s scores last came from',
    async () => {
      const { container } = setup(BODY);
      const list = await screen.findByRole('list', { name: 'Last read' });
      const items = within(list)
        .getAllByRole('listitem')
        .map((li) => li.textContent);
      expect(items).toEqual([
        'NFL: from ESPN · just now',
        "NHL: from NHL's own feed (ESPN failed) · 3 minutes ago",
        "MLB: couldn't be read",
      ]);
      await expectAccessible(container);
    },
    AXE_TIMEOUT,
  );

  it('shows no last-read list when scores are off or the server is older', async () => {
    setup({
      ...BODY,
      settings: { scores_source: '', leagues: [] },
      error: undefined,
    });
    await screen.findByText('Sports scores');
    expect(screen.queryByRole('list', { name: 'Last read' })).toBeNull();
    cleanup();
    setup({ ...BODY, status: undefined });
    await screen.findByText('Sports scores');
    expect(screen.queryByRole('list', { name: 'Last read' })).toBeNull();
  });
});
