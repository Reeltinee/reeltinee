// Admin: the server. How it is deployed (read here, set where Reeltinee is
// deployed), who is watching now, each of which can be stopped, and the
// playback limits, which are changed here: an explicit save, as the other
// admin forms, sending only what changed.

import type { ComponentChildren } from 'preact';
import { useEffect, useMemo, useState } from 'preact/hooks';
import { putPlaybackSettings, stopAdminSession } from '../../api/admin';
import { api, type Client } from '../../api/client';
import type { AdminServer, AdminSession, AdminSessions, MaxHeightAppliesTo, PlaybackSettingsState } from '../../api/types';
import { Badge, BTN_PRIMARY, BTN_SMALL, ErrorBox, INPUT, LINK, Notice, SECTION, SECTION_TITLE, SELECT, SETTING_ROWS } from '../../components/ui';
import { ago, bytes, clock, when } from '../../lib/format';
import { useGet } from '../../lib/hooks';
import { usePrefs } from '../../lib/prefs';
import { AdminError } from './common';
import { SportsScores } from './SportsScores';
import {
  APPLIES_TO_WORDS,
  CONVERT_HEIGHTS,
  encoderName,
  hostOf,
  type LimitKey,
  limitsForm,
  type LimitsForm,
  limitsPatch,
  limitsProblem,
  limitWords,
  methodWords,
  toneMappingName,
} from './server';

/** How often the plays under way are asked for again. */
export const WATCHING_EVERY_MS = 10_000;

export function ServerSection({ client = api }: { client?: Client }) {
  const server = useGet<AdminServer>('/admin/server', undefined, client);
  // Times follow the clock preference.
  usePrefs();
  return (
    <div id="server">
      <AdminError err={server.failure} />
      {server.loading && !server.data && (
        <p class="text-sm text-gray-400 mb-3" role="status">
          Loading the server's details...
        </p>
      )}
      {server.data && <Overview s={server.data} />}
      <Watching client={client} />
      {server.data && <Limits initial={server.data} streamed={!!server.data.playback?.streamed_sources} client={client} />}
      <SportsScores client={client} />
    </div>
  );
}

function Overview({ s }: { s: AdminServer }) {
  const started = s.started_at * 1000;
  const signIn = s.sign_in;
  const rows: [string, string | null | undefined | false][] = [
    ['Version', s.version],
    ['Running since', `${ago(started)} (${when(new Date(started).toISOString())})`],
    ['Address', s.base_url],
    ['Video encoder', s.playback.available ? encoderName(s.playback.hwaccel) : 'Not available: videos play only as they are'],
    ['HDR tone mapping', s.playback.available && toneMappingName(s.playback.libplacebo)],
    [
      'Sign-in',
      signIn.oidc
        ? [
            (signIn.oidc_name || 'SSO') + (signIn.oidc_issuer ? ` at ${hostOf(signIn.oidc_issuer)}` : ''),
            signIn.oidc_create_users ? 'new people get an account automatically' : 'accounts are made by an admin',
            signIn.oidc_require_group ? 'a group is required' : 'no group is required',
          ].join('; ')
        : 'Passwords and pairing codes only',
    ],
    // With no hosts listed, passwords work at every address (the server's
    // REELTINEE_PASSWORD_LOGIN_HOSTS); say so when a provider is set up too.
    [
      'Password sign-in',
      signIn.password === false
        ? 'Off'
        : signIn.password_hosts?.length
          ? 'At ' + signIn.password_hosts.join(', ')
          : signIn.oidc
            ? 'At every address'
            : null,
    ],
    ['Data folder', s.storage.data_dir],
    ['Conversion folder', s.storage.transcode_dir],
    ['Image cache', s.storage.image_cache_dir],
    [
      'Image cache size',
      (s.storage.image_cache_bytes !== undefined ? bytes(s.storage.image_cache_bytes) + ' used of ' : 'Up to ') +
        bytes(s.storage.image_cache_limit_bytes),
    ],
    ['Describe it', s.assistant?.on && assistantWords(s.assistant)],
  ];
  return (
    <section class={SECTION} aria-labelledby="overview-title">
      <h2 id="overview-title" class={SECTION_TITLE + ' !mb-1'}>
        This server
      </h2>
      <p class="text-[13px] leading-snug text-gray-400 mb-3">Set where Reeltinee is deployed; they can't be changed here.</p>
      <dl class="grid grid-cols-1 sm:grid-cols-[11rem_1fr] gap-x-6 gap-y-0.5 sm:gap-y-2 text-sm">
        {rows
          .filter(([, v]) => v)
          .flatMap(([k, v]) => [
            <dt key={k + ' name'} class="text-gray-400 mt-2 sm:mt-0">
              {k}
            </dt>,
            <dd key={k} class="min-w-0 break-words">
              {v}
            </dd>,
          ])}
      </dl>
    </section>
  );
}

/** "$0.42 of $15.00 this month (310 calls)", and resting once at the cap. */
export function assistantWords(a: NonNullable<AdminServer['assistant']>): string {
  const usd = (n: number) => '$' + n.toFixed(2);
  const calls = a.calls === 1 ? '1 call' : `${a.calls} calls`;
  return `${usd(a.spent_usd)} of ${usd(a.cap_usd)} this month (${calls})` + (a.resting ? '; resting until next month' : '');
}

/** What a play is at: "paused at 12:04", "live", "at 1:02:03". */
function position(s: AdminSession): string {
  if (s.live) return s.paused ? 'paused' : 'live';
  return (s.paused ? 'paused at ' : 'at ') + clock(s.position_ms);
}

function Watching({ client }: { client: Client }) {
  const q = useGet<AdminSessions>('/admin/sessions', undefined, client);
  const { reload } = q;
  const [busy, setBusy] = useState('');
  const [failure, setFailure] = useState<unknown>(null);
  // Asked again every few seconds while the page shows.
  useEffect(() => {
    const t = setInterval(() => {
      if (document.visibilityState !== 'hidden') reload(true);
    }, WATCHING_EVERY_MS);
    return () => clearInterval(t);
  }, [reload]);

  async function stop(s: AdminSession) {
    setBusy(s.id);
    setFailure(null);
    try {
      await stopAdminSession(s.id, client);
    } catch (e) {
      setFailure(e);
    } finally {
      setBusy('');
      reload(true);
    }
  }

  const sessions = q.data?.sessions ?? [];
  return (
    <section class={SECTION} aria-labelledby="watching-now-title">
      <h2 id="watching-now-title" class={SECTION_TITLE}>
        Watching now
      </h2>
      <AdminError err={failure || q.failure} />
      {q.loading && !q.data && (
        <p class="text-sm text-gray-400" role="status">
          Loading...
        </p>
      )}
      {q.data && sessions.length === 0 && <p class="text-sm text-gray-400">Nobody is watching.</p>}
      {sessions.length > 0 && (
        <ul class="divide-y divide-white/8 -my-1" aria-label="Watching now">
          {sessions.map((s) => (
            <li key={s.id} class="flex items-center justify-between gap-3 py-2.5">
              <div class="min-w-0">
                <div class="flex items-center gap-2 min-w-0">
                  <span class="text-[15px] font-medium truncate">{s.item.title || s.item.ref}</span>
                  {s.live && (
                    <Badge tone="live" class="flex-shrink-0">
                      Live
                    </Badge>
                  )}
                </div>
                <div class="text-[13px] text-gray-400" title={s.reasons?.join('\n')}>
                  {[s.user.username || s.user.id, methodWords(s), position(s), s.source.name].filter(Boolean).join(' · ')}
                </div>
              </div>
              <button
                type="button"
                class={BTN_SMALL + ' flex-shrink-0'}
                disabled={busy === s.id}
                aria-label={`Stop ${s.user.username} watching ${s.item.title || s.item.ref}`}
                onClick={() => void stop(s)}
              >
                Stop
              </button>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

const COUNTS: { key: 'max_transcodes' | 'max_sessions' | 'max_sessions_per_user'; label: string; hint: string }[] = [
  { key: 'max_transcodes', label: 'Conversions at once', hint: 'Videos being converted for a device at the same time; the heaviest work the server does.' },
  { key: 'max_sessions', label: 'Plays at once (everyone)', hint: 'Everything playing at the same time, for all people together.' },
  { key: 'max_sessions_per_user', label: 'Plays per person', hint: 'What one person can play at the same time, on all their devices.' },
];

// streamed: a source of streamed copies exists. Prefer a streamed copy is
// shown only then, or while it is on.
function Limits({ initial, streamed, client }: { initial: PlaybackSettingsState; streamed: boolean; client: Client }) {
  const [state, setState] = useState<PlaybackSettingsState>(initial);
  const [form, setForm] = useState<LimitsForm>(() => limitsForm(initial.settings));
  /** The keys Reset was pressed for: saved as null, the deployment's value. */
  const [resets, setResets] = useState<ReadonlySet<LimitKey>>(new Set());
  const [failure, setFailure] = useState<unknown>(null);
  const [problem, setProblem] = useState('');
  const [saved, setSaved] = useState(false);
  const [busy, setBusy] = useState(false);

  const invalid = limitsProblem(form);
  const patch = useMemo(() => (invalid ? {} : limitsPatch(form, state, resets)), [form, state, resets, invalid]);
  const changed = Object.keys(patch).length > 0;

  /** A field edited: no longer a reset. */
  function edit<K extends keyof LimitsForm>(k: K, v: LimitsForm[K]) {
    setForm((f) => ({ ...f, [k]: v }));
    setResets((r) => new Set([...r].filter((x) => x !== k)));
    setSaved(false);
  }

  function reset(k: LimitKey) {
    setForm((f) => ({ ...f, [k]: limitsForm(state.defaults)[k] }));
    setResets((r) => new Set(r).add(k));
    setSaved(false);
  }

  async function submit(e: Event) {
    e.preventDefault();
    setSaved(false);
    setFailure(null);
    setProblem(invalid);
    if (invalid || !changed) return;
    setBusy(true);
    try {
      const next = await putPlaybackSettings(patch, client);
      setState(next);
      setForm(limitsForm(next.settings));
      setResets(new Set());
      setSaved(true);
    } catch (err) {
      setFailure(err);
    } finally {
      setBusy(false);
    }
  }

  /** Under a limit: the deployment's value, and Reset when this one differs from it. */
  const under = (k: LimitKey) => {
    const overridden = state.overridden.includes(k) && !resets.has(k);
    return (
      <p class="mt-1 text-xs text-gray-400">
        {resets.has(k) && state.overridden.includes(k) ? 'Back to the deployment default when saved: ' : 'Deployment default: '}
        {limitWords(k, state.defaults)}
        {overridden && (
          <>
            {' · '}
            <button type="button" class={LINK} aria-label={`Reset ${k.replace(/_/g, ' ')} to the deployment default`} onClick={() => reset(k)}>
              Reset
            </button>
          </>
        )}
      </p>
    );
  };

  const row = (id: string, label: string, hint: string, control: ComponentChildren, k: LimitKey) => (
    <div class="flex flex-col sm:flex-row sm:items-start justify-between gap-x-6 gap-y-2.5 py-3.5">
      <div class="min-w-0">
        <label for={id} class="block text-[15px] font-medium">
          {label}
          {state.overridden.includes(k) && !resets.has(k) && <Badge class="ml-2">changed here</Badge>}
        </label>
        <p class="mt-0.5 text-[13px] leading-snug text-gray-400">{hint}</p>
      </div>
      <div class="flex-shrink-0 w-full sm:w-56">
        {control}
        {under(k)}
      </div>
    </div>
  );

  return (
    <form class={SECTION} onSubmit={(e) => void submit(e)} aria-labelledby="limits-title">
      <h2 id="limits-title" class={SECTION_TITLE + ' !mb-1'}>
        Playback limits
      </h2>
      <p class="text-[13px] leading-snug text-gray-400 mb-2">
        Changes apply to plays started from now on. For a number, 0 or blank means no limit.
      </p>
      <AdminError err={failure} />
      <ErrorBox class="mb-3">{problem}</ErrorBox>
      <Notice class="mb-3">{saved && 'Saved. The new limits apply to plays started from now on.'}</Notice>
      <div class={SETTING_ROWS + ' !my-0'}>
        {COUNTS.map((c) =>
          row(
            'limit-' + c.key,
            c.label,
            c.hint,
            <input
              id={'limit-' + c.key}
              type="number"
              inputMode="numeric"
              min={0}
              max={64}
              step={1}
              placeholder="No limit"
              value={form[c.key]}
              onInput={(e) => edit(c.key, (e.target as HTMLInputElement).value)}
              class={INPUT}
            />,
            c.key,
          ),
        )}
        {row(
          'limit-max_height',
          'Highest quality converted',
          'A converted video is made no sharper than this. Whether it also holds videos the device plays as they are is set below.',
          <select
            id="limit-max_height"
            class={SELECT + ' w-full'}
            value={String(form.max_height)}
            onChange={(e) => edit('max_height', Number((e.target as HTMLSelectElement).value))}
          >
            <option value="0">No limit</option>
            {[...new Set([...CONVERT_HEIGHTS, form.max_height])]
              .filter((h) => h > 0)
              .sort((a, b) => b - a)
              .map((h) => (
                <option key={h} value={h}>
                  {h}p
                </option>
              ))}
          </select>,
          'max_height',
        )}
        {row(
          'limit-max_height_applies_to',
          'Highest quality applies to',
          'Only videos being converted: a device that plays a sharper video as it is gets the original. Every video: a sharper one is converted down even for such a device.',
          <select
            id="limit-max_height_applies_to"
            class={SELECT + ' w-full'}
            value={form.max_height_applies_to}
            onChange={(e) => edit('max_height_applies_to', (e.target as HTMLSelectElement).value as MaxHeightAppliesTo)}
          >
            {(Object.keys(APPLIES_TO_WORDS) as MaxHeightAppliesTo[]).map((v) => (
              <option key={v} value={v}>
                {APPLIES_TO_WORDS[v]}
              </option>
            ))}
          </select>,
          'max_height_applies_to',
        )}
        {(streamed || initial.settings.prefer_streamed) &&
          row(
            'limit-prefer_streamed',
            'Prefer a streamed copy to a conversion',
            'When a library video would need its picture converted, play a streamed copy that plays as it is and is at least as sharp. Streamed copies are relayed through the server: this saves its GPU, not its upload.',
            <select
              id="limit-prefer_streamed"
              class={SELECT + ' w-full'}
              value={form.prefer_streamed ? 'on' : 'off'}
              onChange={(e) => edit('prefer_streamed', (e.target as HTMLSelectElement).value === 'on')}
            >
              <option value="on">On</option>
              <option value="off">Off</option>
            </select>,
            'prefer_streamed',
          )}
        {row(
          'limit-auto_skip_intros',
          'Skip intros automatically',
          "When an episode's intro starts, players skip to its end and offer Undo, instead of showing a Skip intro button. Each person can choose otherwise in their own settings. It needs the intros marked in the library (Jellyfin's Intro Skipper).",
          <select
            id="limit-auto_skip_intros"
            class={SELECT + ' w-full'}
            value={form.auto_skip_intros ? 'on' : 'off'}
            onChange={(e) => edit('auto_skip_intros', (e.target as HTMLSelectElement).value === 'on')}
          >
            <option value="on">On</option>
            <option value="off">Off</option>
          </select>,
          'auto_skip_intros',
        )}
        {row(
          'limit-passthrough',
          'Pass channels through',
          "A channel the device plays as it is reaches it as the provider sends it, with no conversion on the server. Turn this off if such channels stall: every channel is then repackaged or converted, as before.",
          <select
            id="limit-passthrough"
            class={SELECT + ' w-full'}
            value={form.passthrough ? 'on' : 'off'}
            onChange={(e) => edit('passthrough', (e.target as HTMLSelectElement).value === 'on')}
          >
            <option value="on">On</option>
            <option value="off">Off</option>
          </select>,
          'passthrough',
        )}
        {row(
          'limit-subtitle_languages',
          'Subtitle languages',
          'Only subtitles in these languages are offered. Language codes with commas between them; blank for all.',
          <input
            id="limit-subtitle_languages"
            type="text"
            autocapitalize="none"
            spellcheck={false}
            placeholder="All languages"
            value={form.subtitle_languages}
            onInput={(e) => edit('subtitle_languages', (e.target as HTMLInputElement).value)}
            class={INPUT}
          />,
          'subtitle_languages',
        )}
      </div>
      <button type="submit" class={BTN_PRIMARY + ' mt-4'} disabled={busy || (!changed && !invalid)}>
        {busy ? 'Saving…' : 'Save limits'}
      </button>
    </form>
  );
}
