// Admin: the sports view's scores source. Off by default: the sports view
// then finds games in the guide alone and shows no scores. An admin may
// turn on a free source that needs no key (ESPN's public scoreboards) and
// pick its leagues; nothing here costs money. When ESPN fails, NHL and MLB
// scores come from the leagues' own public feeds, and the last-read list says
// which source each league's scores came from.

import { useEffect, useState } from 'preact/hooks';
import { api, type Client, errorMessage } from '../../api/client';
import type { SportsLeagueStatus, SportsSettingsBody } from '../../api/types';
import { BTN_PRIMARY, CHECKBOX, ErrorBox, Notice, SECTION, SECTION_TITLE, SETTING_ROWS, SettingRow, Toggle } from '../../components/ui';
import { ago } from '../../lib/format';
import { useGet } from '../../lib/hooks';
import { sportLabel } from '../../lib/sports';

export function SportsScores({ client = api }: { client?: Client }) {
  const got = useGet<SportsSettingsBody>('/admin/settings/sports', undefined, client);
  const [on, setOn] = useState(false);
  const [leagues, setLeagues] = useState<string[]>([]);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [saved, setSaved] = useState(false);
  useEffect(() => {
    if (!got.data) return;
    setOn(got.data.settings.scores_source !== '');
    setLeagues(got.data.settings.leagues);
  }, [got.data]);
  // A server that can't answer (an older one has no such setting) shows nothing here.
  if (!got.data) return null;
  const b = got.data;
  const source = b.sources[0];
  const dirty = on !== (b.settings.scores_source !== '') || (on && leagues.join() !== b.settings.leagues.join());
  const save = async () => {
    setSaving(true);
    setError('');
    setSaved(false);
    try {
      await client.put<SportsSettingsBody>('/admin/settings/sports', { scores_source: on ? (source?.id ?? 'espn') : '', leagues: on ? leagues : [] });
      got.reload(true);
      setSaved(true);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };
  const toggle = (k: string) => setLeagues((ls) => (ls.includes(k) ? ls.filter((x) => x !== k) : [...ls, k]));
  return (
    <section class={SECTION} aria-labelledby="sports-scores-title">
      <h2 id="sports-scores-title" class={SECTION_TITLE + ' !mb-1'}>
        Sports scores
      </h2>
      <p class="text-sm text-gray-400 mb-3">
        The Sports page finds games on everyone's channels from the guide. With a scores source on, it also shows each game's score, clock and quick
        stats. People can hide scores for themselves.
      </p>
      <div class={SETTING_ROWS}>
        <SettingRow id="sports-source" label={source ? `Scores from ${source.name}` : 'Scores'} hint={source?.note} inline>
          <Toggle labelledBy="sports-source" checked={on} onChange={setOn} />
        </SettingRow>
      </div>
      {on && (
        <fieldset class="mt-3">
          <legend class="text-[15px] font-medium mb-2">Leagues</legend>
          <div class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-x-6 gap-y-1.5">
            {b.leagues.map((l) => (
              <label key={l.key} class="flex items-center gap-2 text-sm">
                <input type="checkbox" class={CHECKBOX} checked={leagues.includes(l.key)} onChange={() => toggle(l.key)} />
                {l.name} <span class="text-gray-500">{sportLabel(l.sport)}</span>
              </label>
            ))}
          </div>
          {!leagues.length && <p class="text-[13px] text-gray-400 mt-2">None picked: saving picks the usual leagues.</p>}
        </fieldset>
      )}
      {b.error && b.settings.scores_source && <Notice class="mt-3">The last read failed: {b.error}</Notice>}
      {b.settings.scores_source && <LastRead status={b.status} names={b.leagues} />}
      {error && <ErrorBox class="mt-3">{error}</ErrorBox>}
      <div class="flex items-center gap-3 mt-4">
        <button type="button" class={BTN_PRIMARY} disabled={!dirty || saving} onClick={() => void save()}>
          {saving ? 'Saving…' : 'Save'}
        </button>
        {saved && !dirty && <span class="text-sm text-gray-400" role="status">Saved</span>}
      </div>
    </section>
  );
}

// LastRead lists, for each picked league, where its scores last came from and
// when: ESPN, or the league's own feed when ESPN failed.
function LastRead({ status, names }: { status?: SportsLeagueStatus[]; names: SportsSettingsBody['leagues'] }) {
  const read = (status ?? []).filter((s) => s.source || s.error);
  if (!read.length) return null;
  const name = (k: string) => names.find((l) => l.key === k)?.name ?? k;
  return (
    <div class="mt-3">
      <h3 class="text-[15px] font-medium mb-1">Last read</h3>
      <ul class="text-sm text-gray-300 space-y-0.5" aria-label="Last read">
        {read.map((s) => (
          <li key={s.league}>
            <span class="font-medium">{name(s.league)}</span>
            {': '}
            {s.source ? (
              <>
                from {s.source_name ?? s.source}
                {s.source !== 'espn' && ' (ESPN failed)'}
                {s.read_at && <span class="text-gray-500"> · {ago(Date.parse(s.read_at))}</span>}
              </>
            ) : (
              <span class="text-amber-300">couldn't be read</span>
            )}
          </li>
        ))}
      </ul>
    </div>
  );
}
