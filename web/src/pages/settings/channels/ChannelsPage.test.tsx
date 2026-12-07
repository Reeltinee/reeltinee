import { act, cleanup, render, screen } from '@testing-library/preact';
import { afterEach, describe, expect, it } from 'vitest';
import { SessionContext } from '../../../lib/session';
import { channelsHref, tabOf, TabBar } from './ChannelsPage';
import { offsetText, ruleSentence } from './shared';

afterEach(() => act(() => cleanup()));

describe('the Channels & guide page', () => {
  it('keeps its tab in the address', () => {
    expect(tabOf(new URLSearchParams(''))).toBe('channels');
    expect(tabOf(new URLSearchParams('tab=health'))).toBe('health');
    expect(tabOf(new URLSearchParams('tab=nope'))).toBe('channels');
    expect(channelsHref('channels')).toBe('/settings/channels');
    expect(channelsHref('guides', { guide: 'g1', match: '' })).toBe('/settings/channels?tab=guides&guide=g1');
  });

  it('marks the open tab', () => {
    const me = { id: 'root', username: 'root', display_name: '', email: '', is_admin: true };
    render(
      <SessionContext.Provider value={{ server: null, me, setMe: () => {}, signOut: async () => {} }}>
        <TabBar at="rules" />
      </SessionContext.Provider>,
    );
    expect(screen.getByRole('link', { name: 'Groups & rules' }).getAttribute('aria-current')).toBe('page');
    expect(screen.getByRole('link', { name: 'Health' }).getAttribute('href')).toBe('/settings/channels?tab=health');
  });

  it('writes offsets and rules in words', () => {
    expect(offsetText(0)).toBe('None');
    expect(offsetText(60)).toBe('+1 h');
    expect(offsetText(-30)).toBe('−30 min');
    expect(offsetText(90)).toBe('+1 h 30 min');
    const names = { sources: new Map([['s1', 'Provider']]), groups: new Map([['g1', 'Sports']]) };
    expect(
      ruleSentence(
        {
          match: {
            all: [
              { field: 'source', op: 'is', values: ['s1'] },
              { field: 'group', op: 'matches', values: ['^sports'] },
            ],
          },
          action: { do: 'group', group: 'g1' },
        },
        names,
      ),
    ).toBe('Channels whose source is “Provider” and group matches /^sports/: move them to Sports.');
  });
});
