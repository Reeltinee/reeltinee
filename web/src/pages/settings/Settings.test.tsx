import { act, cleanup, render, screen } from '@testing-library/preact';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api/client';
import { forgetPrefs } from '../../lib/prefs';
import { SessionContext } from '../../lib/session';
import { Settings, settingsTab, type Tab } from './Settings';

function renderSettings(tab: Tab, admin: boolean) {
  // The pages ask for their own data; none of it matters here.
  vi.spyOn(api, 'get').mockRejectedValue(new Error('not asked for in this test'));
  const me = { id: 'u1', username: 'ann', display_name: '', email: '', is_admin: admin, has_password: false };
  render(
    <SessionContext.Provider value={{ server: null, me, setMe: () => {}, signOut: async () => {} }}>
      <Settings tab={tab} />
    </SessionContext.Provider>,
  );
}

const tabs = () => [...screen.getByRole('navigation', { name: 'Settings' }).querySelectorAll('a')].map((a) => a.textContent);

beforeEach(() => forgetPrefs());
afterEach(() => {
  act(() => cleanup());
  vi.restoreAllMocks();
  forgetPrefs();
});

describe('Settings', () => {
  it('finds the tab of an address', () => {
    expect(settingsTab('/settings')).toBe('playback');
    expect(settingsTab('/settings/playback')).toBe('playback');
    expect(settingsTab('/settings/live')).toBe('live');
    expect(settingsTab('/settings/account')).toBe('account');
    expect(settingsTab('/settings/server')).toBe('server');
    expect(settingsTab('/settings/users')).toBe('users');
    expect(settingsTab('/settings/agents')).toBe('agents');
    expect(settingsTab('/settings/nothing')).toBeNull();
  });

  it('gives everyone their preferences and account', () => {
    renderSettings('playback', false);
    expect(tabs()).toEqual(['Playback', 'Live TV & Home', 'Appearance', 'Account']);
    expect(screen.getByRole('link', { name: 'Playback' }).getAttribute('aria-current')).toBe('page');
    expect(screen.getByRole('heading', { name: 'Sound and subtitles' })).toBeTruthy();
  });

  it('gives admins the server, sources, channels, groups, users and agents too', () => {
    renderSettings('account', true);
    expect(tabs()).toEqual(['Playback', 'Live TV & Home', 'Appearance', 'Account', 'Server', 'DVR', 'Sources', 'Channels & guide', 'Groups', 'Users', 'Agents']);
    expect(screen.getByRole('link', { name: 'Channels & guide' }).getAttribute('href')).toBe('/settings/channels');
    expect(screen.getByRole('link', { name: 'Account' }).getAttribute('aria-current')).toBe('page');
    expect(screen.getByRole('link', { name: 'Server' }).getAttribute('href')).toBe('/settings/server');
  });

  it("shows a member their own first page in place of an admin's", () => {
    renderSettings('server', false);
    expect(screen.getByRole('link', { name: 'Playback' }).getAttribute('aria-current')).toBe('page');
    expect(screen.getByRole('heading', { name: 'Sound and subtitles' })).toBeTruthy();
  });
});
