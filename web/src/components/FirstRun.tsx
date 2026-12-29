// The first run for a new member: pick favorite channels,
// then a subtitle language, then done. Offered on Home once per person:
// to a new member (GET /me's new_member: nothing watched yet) while
// first_run_done is false and they have no favorite channels; any device
// that finishes or skips it marks it done for all. Back on a later step
// goes back a step; only Skip setup (or Back on the first) skips.

import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'preact/hooks';
import { api, type Client } from '../api/client';
import { getGuide } from '../api/guide';
import { setFavorite } from '../api/playback';
import type { Item, Items, Me, Preferences } from '../api/types';
import { languagesWith } from '../lib/languages';
import { savePrefs } from '../lib/prefs';
import { BTN_PRIMARY, BTN_SECONDARY, CHECKBOX, INPUT } from './ui';

/** How many channels the first step lists before the filter narrows them. */
const SHOWN = 60;

/** Whether Home offers the first run. */
export function wantsFirstRun(p: Pick<Preferences, 'first_run_done'>, prefsReady: boolean, me: Pick<Me, 'kids' | 'new_member'> | null,
  favoriteChannels: number): boolean {
  return prefsReady && !!me?.new_member && !me.kids && !p.first_run_done && favoriteChannels === 0;
}

export function FirstRun({ prefs, onDone, client = api }: {
  prefs: Pick<Preferences, 'subtitles' | 'subtitle_language' | 'hidden_channels'>;
  onDone: () => void;
  client?: Client;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [step, setStep] = useState<'channels' | 'subtitles' | 'done'>('channels');
  const [channels, setChannels] = useState<Item[] | null>(null);
  const [failed, setFailed] = useState(false);
  const [picked, setPicked] = useState<ReadonlySet<string>>(new Set());
  const [filter, setFilter] = useState('');
  const [partial, setPartial] = useState(false);
  const [matches, setMatches] = useState<{ q: string; data?: Items }>();
  const [retry, setRetry] = useState(0);
  const [subs, setSubs] = useState(prefs.subtitles === 'on' ? prefs.subtitle_language || 'eng' : '');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const heading = useRef<HTMLHeadingElement>(null);

  useLayoutEffect(() => {
    const el = dialog.current;
    const previous = document.activeElement as HTMLElement | null;
    if (el?.showModal) el.showModal();
    else el?.setAttribute('open', '');
    return () => {
      el?.close?.();
      previous?.focus({ preventScroll: true });
    };
  }, []);

  // Each step starts at its heading: no on-screen keyboard pops up over
  // the list, and a screen reader hears the new step.
  useLayoutEffect(() => {
    heading.current?.focus({ preventScroll: true });
  }, [step]);

  useEffect(() => {
    const ac = new AbortController();
    getGuide({ limit: 500, to: new Date(Date.now() + 60_000) }, client, ac.signal)
      .then((g) => {
        if (ac.signal.aborted) return;
        setPartial(!!g.next || !!g.incomplete);
        setChannels(g.channels.map((c) => c.channel).filter(c => !prefs.hidden_channels.includes(c.ref)));
      })
      .catch(() => {
        if (!ac.signal.aborted) setFailed(true);
      });
    return () => ac.abort();
  }, []);

  // A guide page may cover only part of the lineup. Search the whole
  // lineup in that case, keeping the picks independent of the results.
  const remote = step === 'channels' && (partial || failed) ? filter.trim() : '';
  useEffect(() => {
    if (!remote) return;
    const ac = new AbortController();
    const timer = setTimeout(() => {
      client.get<Items>('/search', { query: { q: remote, kinds: 'channel', limit: SHOWN }, signal: ac.signal })
        .then(data => { if (!ac.signal.aborted) setMatches({ q: remote, data }); })
        .catch(() => { if (!ac.signal.aborted) setMatches({ q: remote }); });
    }, 250);
    return () => { clearTimeout(timer); ac.abort(); };
  }, [remote, client, retry]);
  const result = remote && matches?.q === remote ? matches : undefined;
  const shown = useMemo(() => {
    if (remote) return result?.data?.items.filter(c => c.kind === 'channel' && !prefs.hidden_channels.includes(c.ref)) ?? [];
    const q = filter.trim().toLowerCase();
    const list = channels ?? [];
    return q ? list.filter((c) => c.title.toLowerCase().includes(q)) : list;
  }, [channels, filter, remote, result, prefs.hidden_channels]);
  const more = remote ? result?.data?.more?.includes('channel') : partial || shown.length > SHOWN;
  const hasChannels = partial || !!channels?.length || picked.size > 0;

  /** Saves (or only marks it skipped) and closes; on a failure it stays open saying so, for another try. */
  const finish = async (save: boolean) => {
    setBusy(true);
    setError('');
    let ok: boolean;
    if (save) {
      const favs = await Promise.allSettled([...picked].map((ref) => setFavorite(ref, true, client)));
      const failed = new Set([...picked].filter((_, i) => favs[i]!.status === 'rejected'));
      if (failed.size) {
        ok = false;
        // What was saved stays saved; another try sends the rest.
        setPicked(failed);
      } else {
        ok = await savePrefs({ subtitles: subs ? 'on' : 'off', subtitle_language: subs, first_run_done: true }, client);
      }
    } else {
      ok = await savePrefs({ first_run_done: true }, client);
    }
    setBusy(false);
    if (ok) onDone();
    else setError("That didn't save. Check your connection and try again.");
  };

  const back = () => {
    if (step === 'done') setStep('subtitles');
    else if (step === 'subtitles' && hasChannels) setStep('channels');
    else void finish(false);
  };

  const toggle = (ref: string) => {
    const next = new Set(picked);
    if (next.has(ref)) next.delete(ref);
    else next.add(ref);
    setPicked(next);
  };

  // No channels at all (a library-only server): go straight to subtitles.
  useEffect(() => {
    if (step === 'channels' && channels && !hasChannels) setStep('subtitles');
  }, [channels, hasChannels, step]);

  return (
    <dialog
      ref={dialog}
      aria-labelledby="first-run-title"
      class="popover m-auto w-[min(92vw,30rem)] max-h-[85vh] p-5 text-white backdrop:bg-black/60 flex-col gap-3 [&[open]]:flex"
      onCancel={(e) => {
        e.preventDefault();
        if (!busy) back();
      }}
    >
      {step === 'channels' && (
        <>
          <h2 ref={heading} tabIndex={-1} id="first-run-title" class="text-lg font-semibold outline-none">Welcome to Reeltinee</h2>
          <p class="text-sm text-gray-300">Pick the channels you watch most. Find them in Saved and under Your channels in Live TV.</p>
          <input
            type="search"
            class={INPUT}
            placeholder="Find a channel"
            aria-label="Find a channel"
            maxLength={200}
            value={filter}
            onInput={(e) => setFilter((e.target as HTMLInputElement).value)}
          />
          <div class="min-h-[8rem] overflow-y-auto flex flex-col gap-1" role="group" aria-label="Channels">
            {!remote && failed && <p class="text-sm text-gray-400">The channels could not be loaded. You can save channels later in Live TV.</p>}
            {(remote ? !result : !failed && !channels) && <p role="status">Loading channels…</p>}
            {result && (!result.data || result.data.incomplete) ? <p role="alert">
              {result.data ? 'Some channels may be missing.' : 'Could not search channels.'}{' '}
              <button type="button" class="underline" onClick={() => { setMatches(undefined); setRetry(n => n + 1); }}>Try again</button>
            </p> : filter.trim() && !shown.length && (result || (!remote && channels)) && <p role="status">No matching channels.</p>}
            {shown.slice(0, SHOWN).map((c) => (
              <label key={c.ref} class="flex items-center gap-3 rounded px-2 py-1.5 hover:bg-white/5 cursor-pointer">
                <input type="checkbox" class={CHECKBOX} checked={picked.has(c.ref)} onChange={() => toggle(c.ref)} />
                <span class="truncate">{c.title}</span>
              </label>
            ))}
          </div>
          {more && (
            <p class="text-xs text-gray-400">
              {filter.trim() ? 'Type more of the name to narrow the results.' : 'Type a name to find more channels.'}
            </p>
          )}
          <p class="text-xs text-gray-400" aria-live="polite">
            {picked.size === 0 ? 'None picked yet' : picked.size === 1 ? '1 channel picked' : `${picked.size} channels picked`}
          </p>
          <div class="flex flex-wrap gap-2">
            <button type="button" class={BTN_PRIMARY} onClick={() => setStep('subtitles')}>Next</button>
            <button type="button" class={BTN_SECONDARY} disabled={busy} onClick={() => void finish(false)}>Skip setup</button>
          </div>
        </>
      )}
      {step === 'subtitles' && (
        <>
          <h2 ref={heading} tabIndex={-1} id="first-run-title" class="text-lg font-semibold outline-none">Subtitles</h2>
          <p class="text-sm text-gray-300">Turn subtitles on in a language, or leave them off. You can change this any time in Settings.</p>
          <select class={INPUT} aria-label="Subtitle language" value={subs} onChange={(e) => setSubs((e.target as HTMLSelectElement).value)}>
            <option value="">Off</option>
            {languagesWith(subs).map((l) => (
              <option key={l.code} value={l.code}>{l.name}</option>
            ))}
          </select>
          <div class="flex flex-wrap gap-2">
            <button type="button" class={BTN_PRIMARY} onClick={() => setStep('done')}>Next</button>
            {hasChannels && (
              <button type="button" class={BTN_SECONDARY} onClick={() => setStep('channels')}>Back</button>
            )}
          </div>
        </>
      )}
      {error && (
        <p role="alert" class="text-sm text-red-300 order-last">
          {error}
        </p>
      )}
      {step === 'done' && (
        <>
          <h2 ref={heading} tabIndex={-1} id="first-run-title" class="text-lg font-semibold outline-none">You're all set</h2>
          <p class="text-sm text-gray-300">
            {picked.size > 0 ? `${picked.size === 1 ? 'Your channel is' : `Your ${picked.size} channels are`} in Saved. ` : ''}
            Open Live TV for the full guide, or choose Movies or Shows on Home.
          </p>
          <div class="flex flex-wrap gap-2">
            <button type="button" class={BTN_PRIMARY} disabled={busy} onClick={() => void finish(true)}>
              {busy ? 'Saving…' : 'Start watching'}
            </button>
            <button type="button" class={BTN_SECONDARY} disabled={busy} onClick={() => setStep('subtitles')}>Back</button>
          </div>
        </>
      )}
    </dialog>
  );
}
