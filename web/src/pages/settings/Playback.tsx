// A person's playback preferences: languages, what happens between
// episodes, picture quality and the new player. Each change is saved as
// it is made (lib/prefs.ts); only the quality limit "on this device" stays
// in this browser, and so does the subtitle size and background
// (lib/subtitleStyle.ts).

import { useState } from 'preact/hooks';
import type { AutoSkipPref, Preferences } from '../../api/types';
import { BTN_SMALL, Choice, SECTION, SECTION_TITLE, SELECT, SETTING_CONTROL, SETTING_ROWS, SettingRow, Toggle } from '../../components/ui';
import { LANGUAGES, languageName, languagesWith } from '../../lib/languages';
import { deviceMaxHeight, hasLanguageLists, HEIGHTS, MAX_LANGUAGES, savePrefs, setDeviceMaxHeight, subtitleLanguageOf, usePrefs } from '../../lib/prefs';
import {
  setSubtitleStyle,
  SUBTITLE_BACKGROUNDS,
  SUBTITLE_SIZES,
  subtitleAttrs,
  subtitleStyle,
  type SubtitleBackground,
  type SubtitleSize,
  type SubtitleStyle,
} from '../../lib/subtitleStyle';
import { PrefsIntro } from './common';

const value = (e: Event) => (e.target as HTMLSelectElement).value;

/**
 * An ordered list of up to MAX_LANGUAGES languages: each with Move up and
 * Remove, then a select that adds one at the end. Each change saves the
 * whole list.
 */
function LanguageList({ id, label, list, empty, onChange }: { id: string; label: string; list: string[]; empty: string; onChange: (l: string[]) => void }) {
  const move = (i: number) => onChange([...list.slice(0, i - 1), list[i]!, list[i - 1]!, ...list.slice(i + 1)]);
  const remove = (i: number) => onChange(list.filter((_, j) => j !== i));
  return (
    <div class={SETTING_CONTROL}>
      {list.length === 0 ? (
        <p class="mb-2 text-sm text-gray-400">{empty}</p>
      ) : (
        <ol aria-labelledby={id + '-label'} class="mb-2 space-y-1.5">
          {list.map((code, i) => {
            const name = languageName(code);
            return (
              <li key={code} class="flex items-center gap-2 rounded-lg bg-white/5 py-1 pl-3 pr-1">
                <span class="min-w-0 flex-1 truncate">
                  <span class="mr-2 text-xs tabular-nums text-gray-400">{i + 1}.</span>
                  {name}
                </span>
                {i > 0 && (
                  <button type="button" class={BTN_SMALL} aria-label={`Move ${name} up`} onClick={() => move(i)}>
                    Move up
                  </button>
                )}
                <button type="button" class={BTN_SMALL} aria-label={`Remove ${name}`} onClick={() => remove(i)}>
                  Remove
                </button>
              </li>
            );
          })}
        </ol>
      )}
      {list.length < MAX_LANGUAGES && (
        <select
          id={id}
          aria-label={`Add ${label.toLowerCase()}`}
          class={SELECT + ' w-full'}
          value=""
          onChange={(e) => {
            const v = value(e);
            if (v) onChange([...list, v]);
          }}
        >
          <option value="">{list.length ? 'Add another language…' : 'Add a language…'}</option>
          {LANGUAGES.filter((l) => !list.includes(l.code)).map((l) => (
            <option key={l.code} value={l.code}>
              {l.name}
            </option>
          ))}
        </select>
      )}
    </div>
  );
}

/** Sound and subtitles on a server that keeps ordered language lists. */
function LanguageLists({ p, save }: { p: Preferences; save: (patch: Partial<Preferences>) => void }) {
  return (
    <>
      <SettingRow
        id="audio-languages-label"
        htmlFor="audio-languages"
        label="Audio languages"
        hint={`Up to ${MAX_LANGUAGES}, in order: a title starts in the first one it has. You can still pick another while watching.`}
      >
        <LanguageList
          id="audio-languages"
          label="Audio language"
          list={p.audio_languages ?? []}
          empty="Original / source default"
          onChange={(l) => save({ audio_languages: l })}
        />
      </SettingRow>
      <SettingRow id="subtitles-label" label="Subtitles">
        <Choice
          labelledBy="subtitles-label"
          value={p.subtitles}
          options={[
            { value: 'off', label: 'Off' },
            { value: 'on', label: 'On' },
            { value: 'auto', label: "Only when the audio isn't one of my languages" },
          ]}
          onChange={(v) => save({ subtitles: v })}
        />
      </SettingRow>
      {p.subtitles !== 'off' && (
        <SettingRow
          id="subtitle-languages-label"
          htmlFor="subtitle-languages"
          label="Subtitle languages"
          hint="The first one a title has subtitles in shows. With none here, your audio languages are used."
        >
          <LanguageList
            id="subtitle-languages"
            label="Subtitle language"
            list={p.subtitle_languages ?? []}
            empty="Same as my audio languages"
            onChange={(l) => save({ subtitle_languages: l })}
          />
        </SettingRow>
      )}
    </>
  );
}

export function PlaybackSection() {
  const p = usePrefs();
  const save = (patch: Partial<Preferences>) => void savePrefs(patch);
  // "" follows the account; "0" is the best there is.
  const [device, setDevice] = useState(() => {
    const h = deviceMaxHeight();
    return h === null ? '' : String(h);
  });
  const [subStyle, setSubStyle] = useState(subtitleStyle);
  const changeSubStyle = (patch: Partial<SubtitleStyle>) => {
    const next = { ...subStyle, ...patch };
    setSubStyle(next);
    setSubtitleStyle(next);
  };

  return (
    <div id="playback">
      <PrefsIntro>How movies, shows and channels play for you, on every device you sign in on.</PrefsIntro>

      <section class={SECTION} aria-labelledby="sound-title">
        <h2 id="sound-title" class={SECTION_TITLE}>
          Sound and subtitles
        </h2>
        <div class={SETTING_ROWS}>
          {hasLanguageLists(p) ? (
            <LanguageLists p={p} save={save} />
          ) : (
            <>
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
            </>
          )}
        </div>
      </section>

      <section class={SECTION} aria-labelledby="subtitle-look-title">
        <h2 id="subtitle-look-title" class={SECTION_TITLE}>
          How subtitles look
        </h2>
        <p class="-mt-1 mb-2 text-[13px] leading-snug text-gray-400">
          For text subtitles and closed captions, on this browser only, so a TV and a phone can each have their own.
        </p>
        <div class={SETTING_ROWS}>
          <SettingRow id="subtitle-size-label" htmlFor="subtitle-size" label="Subtitle size">
            <select
              id="subtitle-size"
              class={SELECT + ' ' + SETTING_CONTROL}
              value={subStyle.size}
              onChange={(e) => changeSubStyle({ size: value(e) as SubtitleSize })}
            >
              {SUBTITLE_SIZES.map((o) => (
                <option key={o.value} value={o.value}>
                  {o.label}
                </option>
              ))}
            </select>
          </SettingRow>
          <SettingRow id="subtitle-background-label" htmlFor="subtitle-background" label="Subtitle background">
            <select
              id="subtitle-background"
              class={SELECT + ' ' + SETTING_CONTROL}
              value={subStyle.background}
              onChange={(e) => changeSubStyle({ background: value(e) as SubtitleBackground })}
            >
              {SUBTITLE_BACKGROUNDS.map((o) => (
                <option key={o.value} value={o.value}>
                  {o.label}
                </option>
              ))}
            </select>
          </SettingRow>
        </div>
        {/* A sample over a picture-like gradient, so the shadow is seen against light and dark. */}
        <div
          data-testid="subtitle-preview"
          aria-hidden="true"
          class="mt-3 flex min-h-28 items-end justify-center overflow-hidden rounded-xl bg-gradient-to-br from-sky-200 via-slate-500 to-slate-900 px-4 pb-4"
        >
          <p {...subtitleAttrs(subStyle)} class="subtitle px-3 py-1 rounded-lg leading-snug text-center">
            Sample subtitle: “Meet me at the drive-in.”
          </p>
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
          <SettingRow
            id="auto-skip-label"
            htmlFor="auto-skip"
            label="Skip intros automatically"
            hint="When an episode's intro starts, skip to its end, with Undo to go back. Off, a Skip intro button shows instead."
          >
            <select
              id="auto-skip"
              class={SELECT + ' ' + SETTING_CONTROL}
              value={p.auto_skip_intros}
              onChange={(e) => save({ auto_skip_intros: value(e) as AutoSkipPref })}
            >
              <option value="default">
                {p.auto_skip_intros_default === undefined ? 'Server default' : `Server default (${p.auto_skip_intros_default ? 'on' : 'off'})`}
              </option>
              <option value="on">On</option>
              <option value="off">Off</option>
            </select>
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
              <option value="0">Auto</option>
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
              <option value="0">Auto</option>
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
            hint="Try this if a video won't play or stutters. Some formats may be converted on the server. Reeltinee's own engine, the default, plays more channels and movies as they are."
          >
            {/* The account's new_player is Reeltinee's engine: this switch is its opposite. */}
            <Toggle labelledBy="new-player-label" checked={!p.new_player} onChange={(on) => save({ new_player: !on })} />
          </SettingRow>
        </div>
      </section>
    </div>
  );
}
