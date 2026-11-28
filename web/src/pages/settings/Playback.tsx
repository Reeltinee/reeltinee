// A person's playback preferences: languages, what happens between
// episodes, picture quality and the new player. Each change is saved as
// it is made (lib/prefs.ts); only the quality limit "on this device" stays
// in this browser.

import { useState } from 'preact/hooks';
import type { Preferences } from '../../api/types';
import { Choice, SECTION, SECTION_TITLE, SELECT, SETTING_CONTROL, SETTING_ROWS, SettingRow, Toggle } from '../../components/ui';
import { languagesWith } from '../../lib/languages';
import { deviceMaxHeight, HEIGHTS, savePrefs, setDeviceMaxHeight, SKIP_SECONDS, subtitleLanguageOf, usePrefs } from '../../lib/prefs';
import { PrefsIntro } from './common';

const value = (e: Event) => (e.target as HTMLSelectElement).value;

export function PlaybackSection() {
  const p = usePrefs();
  const save = (patch: Partial<Preferences>) => void savePrefs(patch);
  // "" follows the account; "0" is the best there is.
  const [device, setDevice] = useState(() => {
    const h = deviceMaxHeight();
    return h === null ? '' : String(h);
  });

  return (
    <div id="playback">
      <PrefsIntro>How films, shows and channels play for you, on every device you sign in on.</PrefsIntro>

      <section class={SECTION} aria-labelledby="sound-title">
        <h2 id="sound-title" class={SECTION_TITLE}>
          Sound and subtitles
        </h2>
        <div class={SETTING_ROWS}>
          <SettingRow
            id="audio-language-label"
            htmlFor="audio-language"
            label="Preferred audio language"
            hint="Used when a title has it. You can still pick another while watching."
          >
            <select
              id="audio-language"
              class={SELECT + ' ' + SETTING_CONTROL}
              value={p.audio_language}
              onChange={(e) => save({ audio_language: value(e) })}
            >
              <option value="">Original / source default</option>
              {languagesWith(p.audio_language).map((l) => (
                <option key={l.code} value={l.code}>
                  {l.name}
                </option>
              ))}
            </select>
          </SettingRow>
          <SettingRow id="subtitles-label" label="Subtitles" hint="On shows them from the start, when a title has them in your language.">
            <Choice
              labelledBy="subtitles-label"
              value={p.subtitles}
              options={[
                { value: 'off', label: 'Off' },
                { value: 'on', label: 'On' },
              ]}
              onChange={(v) => save(v === 'on' ? { subtitles: 'on', subtitle_language: subtitleLanguageOf(p) } : { subtitles: 'off' })}
            />
          </SettingRow>
          {p.subtitles === 'on' && (
            <SettingRow id="subtitle-language-label" htmlFor="subtitle-language" label="Subtitle language">
              <select
                id="subtitle-language"
                class={SELECT + ' ' + SETTING_CONTROL}
                value={subtitleLanguageOf(p)}
                onChange={(e) => save({ subtitle_language: value(e) })}
              >
                {languagesWith(subtitleLanguageOf(p)).map((l) => (
                  <option key={l.code} value={l.code}>
                    {l.name}
                  </option>
                ))}
              </select>
            </SettingRow>
          )}
        </div>
      </section>

      <section class={SECTION} aria-labelledby="watching-title">
        <h2 id="watching-title" class={SECTION_TITLE}>
          While watching
        </h2>
        <div class={SETTING_ROWS}>
          <SettingRow
            id="autoplay-label"
            inline
            label="Play the next episode automatically"
            hint="When an episode ends, the next one starts after a short countdown."
          >
            <Toggle labelledBy="autoplay-label" checked={p.autoplay_next} onChange={(on) => save({ autoplay_next: on })} />
          </SettingRow>
          <SettingRow id="skip-label" label="Skip buttons jump" hint="How far the back and forward buttons, and the arrow keys, move.">
            <Choice
              labelledBy="skip-label"
              value={p.skip_seconds}
              options={SKIP_SECONDS.map((n) => ({ value: n, label: `${n} seconds` }))}
              onChange={(n) => save({ skip_seconds: n })}
            />
          </SettingRow>
        </div>
      </section>

      <section class={SECTION} aria-labelledby="quality-title">
        <h2 id="quality-title" class={SECTION_TITLE}>
          Picture quality
        </h2>
        <div class={SETTING_ROWS}>
          <SettingRow id="quality-label" htmlFor="quality" label="Quality" hint="The sharpest picture Reeltinee plays for you.">
            <select
              id="quality"
              class={SELECT + ' ' + SETTING_CONTROL}
              value={String(p.max_height)}
              onChange={(e) => save({ max_height: Number(value(e)) })}
            >
              <option value="0">Best available (auto)</option>
              {HEIGHTS.map((h) => (
                <option key={h} value={h}>
                  Up to {h}p
                </option>
              ))}
            </select>
          </SettingRow>
          <SettingRow
            id="device-quality-label"
            htmlFor="device-quality"
            label="On this device"
            hint="A different limit for this device only, for a small screen or a slow connection."
          >
            <select
              id="device-quality"
              class={SELECT + ' ' + SETTING_CONTROL}
              value={device}
              onChange={(e) => {
                const v = value(e);
                setDevice(v);
                setDeviceMaxHeight(v === '' ? null : Number(v));
              }}
            >
              <option value="">Same as my account</option>
              <option value="0">Best available</option>
              {HEIGHTS.map((h) => (
                <option key={h} value={h}>
                  Up to {h}p
                </option>
              ))}
            </select>
          </SettingRow>
          <SettingRow
            id="data-saver-label"
            inline
            label="Data saver"
            hint="On phones, play at up to 480p. Where the phone can tell, only on mobile data."
          >
            <Toggle labelledBy="data-saver-label" checked={p.data_saver} onChange={(on) => save({ data_saver: on })} />
          </SettingRow>
        </div>
      </section>

      <section class={SECTION} aria-labelledby="new-player-title">
        <h2 id="new-player-title" class={SECTION_TITLE}>
          Player
        </h2>
        <div class={SETTING_ROWS}>
          <SettingRow
            id="new-player-label"
            inline
            label="Use the browser's built-in player"
            hint="Try this if a video won't play or stutters. Some formats may be converted on the server. Reeltinee's own engine, the default, plays more channels and films as they are."
          >
            {/* The account's new_player is Reeltinee's engine: this switch is its opposite. */}
            <Toggle labelledBy="new-player-label" checked={!p.new_player} onChange={(on) => save({ new_player: !on })} />
          </SettingRow>
        </div>
      </section>
    </div>
  );
}
