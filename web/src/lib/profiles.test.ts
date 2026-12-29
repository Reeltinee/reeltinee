import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';
import { fixtures, MIA, SAM, ALEX } from '../test/profiles';
import {
  allowed,
  announceSwitch,
  AVATARS,
  avatarSrc,
  canManageProfiles,
  COLOR_IDS,
  colorValue,
  firstName,
  IDLE_ASK_MS,
  initial,
  notePicked,
  noteActive,
  onSwitchElsewhere,
  personKey,
  pinFor,
  profilesOn,
  setAskAfterIdle,
  wantsPicker,
} from './profiles';

afterEach(() => {
  sessionStorage.clear();
  localStorage.clear();
});

const byId = (id: string) => fixtures.profiles().profiles.find((p) => p.id === id)!;

describe('profilesOn', () => {
  it('is on only when the server lists the profiles capability', () => {
    expect(profilesOn(fixtures.server())).toBe(true);
    expect(profilesOn(fixtures.serverOff())).toBe(false);
    expect(profilesOn({ capabilities: undefined })).toBe(false);
    expect(profilesOn({ capabilities: ['something_new'] })).toBe(false);
    expect(profilesOn(null)).toBe(false);
  });
});

describe('personKey', () => {
  it('keys caches by the active profile with profiles on, by the login without', () => {
    expect(personKey(fixtures.meGrownUp())).toBe('profile:' + SAM);
    expect(personKey(fixtures.meKids())).toBe('profile:' + MIA);
    // Same login, two profiles: two keys.
    expect(fixtures.meGrownUp().id).toBe(fixtures.meKids().id);
    expect(personKey({ id: 'u1' })).toBe('u1');
    expect(personKey(null)).toBe('');
  });
});

describe('permissions', () => {
  it('follows /me: a kids profile may not record, keep or report, nor manage profiles', () => {
    const kids = fixtures.meKids();
    const sam = fixtures.meGrownUp();
    for (const w of ['record', 'keep', 'report_problems'] as const) {
      expect(allowed(kids, w)).toBe(false);
      expect(allowed(sam, w)).toBe(true);
      // A server without profiles doesn't say: its own answers decide.
      expect(allowed({}, w)).toBe(true);
    }
    expect(canManageProfiles(sam)).toBe(true);
    expect(canManageProfiles(kids)).toBe(false);
    expect(canManageProfiles({})).toBe(false);
  });
});

describe('pinFor (the contract switch rules)', () => {
  it('asks for the target grown-up’s PIN first', () => {
    expect(pinFor(byId(ALEX), byId(SAM))).toBe('profile');
    // It also covers leaving a kids profile.
    expect(pinFor(byId(MIA), byId(SAM))).toBe('profile');
  });
  it('asks for any grown-up’s PIN to leave a kids profile', () => {
    expect(pinFor(byId(MIA), byId(ALEX))).toBe('grown_up');
    const other = { ...byId(MIA), id: 'pr_kid2', name: 'Leo' };
    expect(pinFor(byId(MIA), other)).toBe('grown_up');
    // Except between kids profiles on a kids-grant TV.
    expect(pinFor(byId(MIA), other, true)).toBeNull();
  });
  it('asks nothing otherwise', () => {
    expect(pinFor(byId(SAM), byId(ALEX))).toBeNull();
    expect(pinFor(byId(SAM), byId(MIA))).toBeNull();
    expect(pinFor(byId(MIA), byId(MIA))).toBeNull();
  });
});

describe('wantsPicker', () => {
  const list = fixtures.profiles().profiles;
  it('asks once per browser session when there is a choice', () => {
    expect(wantsPicker(list.slice(0, 1))).toBe(false);
    expect(wantsPicker(list)).toBe(true);
    notePicked(SAM);
    expect(wantsPicker(list)).toBe(false);
  });
  it('asks again after 4 hours away only when this device wants it', () => {
    const t0 = 1_000_000_000_000;
    notePicked(SAM);
    noteActive(t0);
    expect(wantsPicker(list, t0 + IDLE_ASK_MS)).toBe(false);
    setAskAfterIdle(true);
    expect(wantsPicker(list, t0 + IDLE_ASK_MS - 1)).toBe(false);
    expect(wantsPicker(list, t0 + IDLE_ASK_MS)).toBe(true);
  });
});

describe('avatars', () => {
  it('has the contract’s preset ids and colors, with art for each', () => {
    // The contract lies outside web/, which can be checked out alone.
    const contract = resolve(__dirname, '../../../server/docs/profiles.md');
    if (existsSync(contract)) {
      const doc = readFileSync(contract, 'utf8').replace(/\s+/g, ' ');
      const ids = /Preset ids: (.*?)\. Colors: (.*?)\./.exec(doc);
      if (ids) {
        expect(ids[1]!.match(/`([a-z]+)`/g)!.map((s) => s.slice(1, -1))).toEqual([...AVATARS]);
        expect(ids[2]!.match(/`([a-z]+)`/g)!.map((s) => s.slice(1, -1))).toEqual(COLOR_IDS);
      }
      expect(ids).not.toBeNull();
    }
    for (const a of AVATARS) {
      const svg = readFileSync(resolve(__dirname, `../../public/avatars/${a}.svg`), 'utf8');
      expect(svg).toMatch(/^<svg [^>]*viewBox="0 0 96 96"/);
      expect(svg).not.toMatch(/<script|href=|<text/);
    }
  });
  it('draws initials for no avatar or one this app doesn’t know, on gray for an unknown color', () => {
    expect(avatarSrc('fox')).toBe('/avatars/fox.svg');
    expect(avatarSrc(null)).toBeNull();
    expect(avatarSrc('unicorn')).toBeNull();
    expect(colorValue('mauve')).toBe(colorValue('gray'));
    expect(initial(' émile')).toBe('É');
    expect(initial('')).toBe('?');
    expect(firstName('Mia R.')).toBe('Mia');
  });
});

describe('the contract fixtures', () => {
  // web/ can be checked out alone; beside the server, the copy must match its.
  const server = resolve(__dirname, '../../../server/docs/profiles-fixtures');
  it.runIf(existsSync(server))('are a byte-for-byte copy of server/docs/profiles-fixtures', () => {
    const here = resolve(__dirname, '../test/profiles-fixtures');
    const json = (dir: string) => readdirSync(dir).filter((f) => f.endsWith('.json')).sort();
    expect(json(here)).toEqual(json(server));
    for (const f of json(server)) expect(readFileSync(resolve(here, f), 'utf8'), f).toBe(readFileSync(resolve(server, f), 'utf8'));
  });
});

describe('telling the other tabs', () => {
  it('hands another tab the profile the session moved to, but not the tab that switched', async () => {
    const got: string[] = [];
    const off = onSwitchElsewhere((id) => got.push(id));
    // This tab's own news is ignored.
    announceSwitch(ALEX);
    // Another tab's (a channel of its own, a different sender) arrives.
    const other = new BroadcastChannel('reeltinee.profile');
    other.postMessage({ profileId: MIA, from: 'another-tab' });
    await new Promise((r) => setTimeout(r, 50));
    other.close();
    off();
    expect(got).toEqual([MIA]);
  });
});
