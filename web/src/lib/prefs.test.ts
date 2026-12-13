import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import type { Preferences } from '../api/types';
import { json, routedFetch } from '../test/fakes';
import {
  dataSaverApplies,
  DEFAULTS,
  type DeviceEnv,
  deviceMaxHeight,
  effectiveMaxHeight,
  forgetPrefs,
  loadPrefs,
  prefs,
  prefsStatus,
  readPrefs,
  savePrefs,
  setDeviceMaxHeight,
  shownChannels,
  subtitleLanguageOf,
  audioLanguagesOf,
  hasLanguageLists,
  ownLanguagesOf,
  subtitleLanguagesOf,
} from './prefs';
import { languageName, sameLanguage } from './languages';
import { newPlayerWanted, setNewPlayerWanted } from './webgpu';

const PATH = '/api/v1/me/preferences';

/** A server that keeps preferences, as PATCH answers: the whole object. */
function server(start: Partial<Preferences> = {}) {
  let kept: Preferences = { ...DEFAULTS, ...start };
  return routedFetch({
    ['GET ' + PATH]: () => json(200, kept),
    ['PATCH ' + PATH]: (c) => {
      kept = { ...kept, ...(c.body as Partial<Preferences>) };
      return json(200, kept);
    },
  });
}

beforeEach(() => {
  localStorage.clear();
  forgetPrefs();
});
afterEach(() => {
  forgetPrefs();
  localStorage.clear();
});

describe('preferences store', () => {
  it('starts from the defaults, and takes the server\'s', async () => {
    expect(prefs()).toEqual(DEFAULTS);
    expect(prefsStatus().ready).toBe(false);
    await loadPrefs('u1', server({ autoplay_next: false, clock: '24' }).client);
    expect(prefs().autoplay_next).toBe(false);
    expect(prefs().clock).toBe('24');
    expect(prefsStatus()).toMatchObject({ ready: true, loaded: true, error: '' });
  });

  it('reads anything missing or unreadable as the default', () => {
    expect(readPrefs(null)).toEqual(DEFAULTS);
    expect(readPrefs({ skip_seconds: 15, clock: 'x', hidden_channels: ['a', 3], autoplay_next: false })).toEqual({
      ...DEFAULTS,
      hidden_channels: ['a'],
      autoplay_next: false,
    });
  });

  it('keeps the defaults with a server that has no preferences (404)', async () => {
    const f = routedFetch({ ['GET ' + PATH]: () => json(404, { error: { code: 'not_found', message: 'no such route' } }) });
    await loadPrefs('u1', f.client);
    expect(prefs()).toEqual(DEFAULTS);
    expect(prefsStatus()).toMatchObject({ ready: true, loaded: true, error: '' });
  });

  it('keeps this browser\'s new player switch with such a server', async () => {
    const f = routedFetch({ ['GET ' + PATH]: () => json(404, {}) });
    await loadPrefs('u1', f.client);
    expect(prefs().new_player).toBe(true);
    // One kept by an earlier version counts as on.
    localStorage.setItem('reeltinee.newPlayer', 'on');
    await loadPrefs('u1', f.client);
    expect(prefs().new_player).toBe(true);
    setNewPlayerWanted(false);
    await loadPrefs('u1', f.client);
    expect(prefs().new_player).toBe(false);
  });

  it('shows the copy kept in this browser first, for the same person only', async () => {
    await loadPrefs('u1', server({ start_page: 'guide' }).client);
    const down = routedFetch({ ['GET ' + PATH]: () => json(503, {}) });
    forgetPrefs();
    const again = loadPrefs('u1', down.client);
    expect(prefs().start_page).toBe('guide');
    expect(prefsStatus().ready).toBe(true);
    await again;
    expect(prefs().start_page).toBe('guide');
    forgetPrefs();
    await loadPrefs('u2', down.client);
    expect(prefs().start_page).toBe('home');
  });

  it('shows a change at once and saves only its keys', async () => {
    const f = server();
    await loadPrefs('u1', f.client);
    const saving = savePrefs({ clock: '24' }, f.client);
    expect(prefs().clock).toBe('24');
    expect(prefsStatus().saving).toBe(1);
    expect(await saving).toBe(true);
    expect(f.calls.at(-1)).toMatchObject({ method: 'PATCH', body: { clock: '24' } });
    expect(prefsStatus()).toMatchObject({ saving: 0, saved: 1, error: '' });
    expect(prefs().clock).toBe('24');
  });

  it('sends a change only once the one before it has been answered', async () => {
    let answerFirst: () => void = () => {};
    const first = new Promise<void>((ok) => (answerFirst = ok));
    const sent: unknown[] = [];
    const f = routedFetch({
      ['GET ' + PATH]: () => json(200, DEFAULTS),
      ['PATCH ' + PATH]: async (c) => {
        sent.push(c.body);
        if (sent.length === 1) await first;
        return json(200, { ...DEFAULTS, ...(c.body as Partial<Preferences>) });
      },
    });
    await loadPrefs('u1', f.client);
    const a = savePrefs({ clock: '24' }, f.client);
    const b = savePrefs({ clock: '12' }, f.client);
    await new Promise((r) => setTimeout(r, 20));
    expect(sent).toEqual([{ clock: '24' }]);
    answerFirst();
    expect(await a).toBe(true);
    expect(await b).toBe(true);
    expect(sent).toEqual([{ clock: '24' }, { clock: '12' }]);
    expect(prefs().clock).toBe('12');
  });

  it('puts a refused change back, and says so', async () => {
    const f = routedFetch({
      ['GET ' + PATH]: () => json(200, { ...DEFAULTS, hidden_channels: ['a'] }),
      ['PATCH ' + PATH]: () => json(400, { error: { code: 'bad_request', message: 'no such channel' } }),
    });
    await loadPrefs('u1', f.client);
    const saving = savePrefs({ hidden_channels: ['a', 'b'], clock: '12' }, f.client);
    expect(prefs().hidden_channels).toEqual(['a', 'b']);
    expect(await saving).toBe(false);
    expect(prefs().hidden_channels).toEqual(['a']);
    expect(prefs().clock).toBe('');
    expect(prefsStatus().saving).toBe(0);
    expect(prefsStatus().error).toContain("Couldn't save that change.");
  });

  it('has the new player on for an account that never chose, and off where it was switched off', async () => {
    await loadPrefs('u1', server().client);
    expect(prefs().new_player).toBe(true);
    expect(newPlayerWanted()).toBe(true);
    // Switched off on the account: this browser follows, whatever it had.
    forgetPrefs();
    setNewPlayerWanted(true);
    const off = server({ new_player: false });
    await loadPrefs('u1', off.client);
    expect(off.calls.some((c) => c.method === 'PATCH')).toBe(false);
    expect(prefs().new_player).toBe(false);
    expect(newPlayerWanted()).toBe(false);
    expect(localStorage.getItem('reeltinee.newPlayer')).toBe('off');
  });

  it('mirrors the new player switch to this browser', async () => {
    const f = server();
    await loadPrefs('u1', f.client);
    await savePrefs({ new_player: false }, f.client);
    expect(newPlayerWanted()).toBe(false);
    await savePrefs({ new_player: true }, f.client);
    expect(newPlayerWanted()).toBe(true);
  });

  it('subtitles are in the chosen language, else the audio\'s, else English', () => {
    expect(subtitleLanguageOf({ audio_language: 'fre', subtitle_language: 'spa' })).toBe('spa');
    expect(subtitleLanguageOf({ audio_language: 'fre', subtitle_language: '' })).toBe('fre');
    expect(subtitleLanguageOf({ audio_language: '', subtitle_language: '' })).toBe('eng');
  });

  it('reads the language lists of a server that has them, and none from an older one', () => {
    const p = readPrefs({ audio_language: 'fre', audio_languages: ['fre', 'eng', 3], subtitle_languages: [], subtitles: 'auto' });
    expect(p.audio_languages).toEqual(['fre', 'eng']);
    expect(p.subtitle_languages).toEqual([]);
    expect(p.subtitles).toBe('auto');
    expect(hasLanguageLists(p)).toBe(true);
    const old = readPrefs({ audio_language: 'fre', subtitle_language: 'spa', subtitles: 'on' });
    expect(hasLanguageLists(old)).toBe(false);
    expect('audio_languages' in old).toBe(false);
    expect(audioLanguagesOf(old)).toEqual(['fre']);
    expect(subtitleLanguagesOf(old)).toEqual(['spa']);
  });

  it('looks for subtitles in the subtitle languages, then the audio ones, else English', () => {
    const p = { audio_language: 'fre', subtitle_language: 'spa', audio_languages: ['fre', 'eng'], subtitle_languages: ['spa', 'eng'] };
    expect(subtitleLanguagesOf(p)).toEqual(['spa', 'eng', 'fre']);
    expect(subtitleLanguagesOf({ ...p, audio_languages: [], subtitle_languages: [] })).toEqual(['eng']);
    expect(ownLanguagesOf(p)).toEqual(['fre', 'eng']);
    expect(ownLanguagesOf({ ...p, audio_languages: [] })).toEqual(['spa', 'eng']);
  });
});

describe('language names', () => {
  it('names any form of a code, and matches the forms', () => {
    expect(languageName('fre')).toBe('French');
    expect(languageName('fra')).toBe('French');
    expect(languageName('de')).toBe('German');
    expect(languageName('ukr')).toBe('Ukrainian');
    expect(languageName('und')).toBe('');
    expect(sameLanguage('fre', 'fr')).toBe(true);
    expect(sameLanguage('ger', 'deu')).toBe(true);
    expect(sameLanguage('eng', 'fre')).toBe(false);
    expect(sameLanguage('und', 'und')).toBe(false);
  });
});

describe('quality on this device', () => {
  const laptop: DeviceEnv = { coarse: false, width: 900, uaMobile: false };
  const phone: DeviceEnv = { coarse: true, width: 390, uaMobile: true };
  const tablet: DeviceEnv = { coarse: true, width: 820, uaMobile: false };

  it('data saver applies to a phone, on mobile data where the browser tells', () => {
    expect(dataSaverApplies(laptop)).toBe(false);
    expect(dataSaverApplies(tablet)).toBe(false);
    expect(dataSaverApplies(phone)).toBe(true);
    expect(dataSaverApplies({ ...phone, connection: {} })).toBe(true);
    expect(dataSaverApplies({ ...phone, connection: { type: 'wifi' } })).toBe(false);
    expect(dataSaverApplies({ ...phone, connection: { type: 'cellular' } })).toBe(true);
    expect(dataSaverApplies({ ...phone, connection: { type: 'wifi', saveData: true } })).toBe(true);
    expect(dataSaverApplies({ ...laptop, connection: { type: 'cellular' } })).toBe(false);
    // A narrow touch screen whose browser doesn't call itself mobile.
    expect(dataSaverApplies({ coarse: true, width: 390, uaMobile: false })).toBe(true);
  });

  it("takes the device's limit over the account's, then data saver's", () => {
    const p = (max_height: number, data_saver = false) => ({ max_height, data_saver });
    expect(effectiveMaxHeight(p(0), null, laptop)).toBe(0);
    expect(effectiveMaxHeight(p(720), null, laptop)).toBe(720);
    expect(effectiveMaxHeight(p(720), 1080, laptop)).toBe(1080);
    expect(effectiveMaxHeight(p(720), 0, laptop)).toBe(0);
    expect(effectiveMaxHeight(p(0, true), null, laptop)).toBe(0);
    expect(effectiveMaxHeight(p(0, true), null, phone)).toBe(480);
    expect(effectiveMaxHeight(p(1080, true), null, phone)).toBe(480);
    expect(effectiveMaxHeight(p(1080, true), 720, phone)).toBe(480);
    expect(effectiveMaxHeight(p(1080, true), null, { ...phone, connection: { type: 'wifi' } })).toBe(1080);
    expect(effectiveMaxHeight(p(1080, false), null, phone)).toBe(1080);
  });

  it('keeps the limit in this browser', () => {
    expect(deviceMaxHeight()).toBeNull();
    setDeviceMaxHeight(0);
    expect(deviceMaxHeight()).toBe(0);
    setDeviceMaxHeight(720);
    expect(localStorage.getItem('reeltinee.maxHeight')).toBe('720');
    expect(deviceMaxHeight()).toBe(720);
    localStorage.setItem('reeltinee.maxHeight', '333');
    expect(deviceMaxHeight()).toBeNull();
    setDeviceMaxHeight(null);
    expect(localStorage.getItem('reeltinee.maxHeight')).toBeNull();
  });
});

describe('hidden channels', () => {
  it('leaves out the hidden ones', () => {
    const list = [{ ref: 'a' }, { ref: 'b' }, { ref: 'c' }];
    expect(shownChannels(list, (x) => x.ref, [])).toBe(list);
    expect(shownChannels(list, (x) => x.ref, ['b', 'zz'])).toEqual([{ ref: 'a' }, { ref: 'c' }]);
  });
});
