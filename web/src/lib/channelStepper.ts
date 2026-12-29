import { useLayoutEffect, useRef, useState } from 'preact/hooks';
import { api, type Client } from '../api/client';
import { channelKey, completeLineup, guidePlayHref, lineupOrigin, setLastChannel, stepChannel } from './guide';
import { usePrefs } from './prefs';
import { navigate } from './router';

// Above the keyed player so both paging and the remote survive a tune.
// A burst of presses gets one destination and one tuner.
export function useChannelStepper(ref: string | undefined, client: Client = api) {
  const { hidden_channels } = usePrefs();
  const active = !!ref && !hidden_channels.includes(ref);
  const origin = lineupOrigin();
  const [skipping, setSkipping] = useState(false);
  const [failed, setFailed] = useState(false);
  const [attempt, retry] = useState(0);
  const remote = useRef<{
    step: (dir: 1 | -1) => void;
    changed: () => void;
    cancel: () => void;
  } | undefined>(undefined);

  useLayoutEffect(() => {
    setSkipping(false);
    if (!active || !ref) return;
    let pending = ref;
    let distance = 0;
    let expires = 0;
    let timer: ReturnType<typeof setTimeout> | undefined;
    function cancel() {
      clearTimeout(timer);
      distance = expires = 0;
      pending = ref!;
      setSkipping(false);
    }
    function resolve() {
      if (expires && Date.now() >= expires) return cancel();
      while (distance) {
        const dir = distance > 0 ? 1 : -1;
        const next = stepChannel(pending, dir);
        if (!next) {
          if (!expires) expires = Date.now() + 2000;
          timer = setTimeout(cancel, expires - Date.now());
          return;
        }
        pending = next;
        distance -= dir;
      }
      expires = 0;
      timer = setTimeout(() => {
        const to = pending;
        cancel();
        if (to === ref) return;
        setLastChannel(to);
        navigate(guidePlayHref(to), { replace: true });
      }, 160);
    }
    const step = (dir: 1 | -1) => {
      if (expires && Date.now() >= expires) cancel();
      clearTimeout(timer);
      distance += dir;
      // An outstanding recording lookup must never open a skipped ticket.
      if (document.querySelector('[data-tuning]')) setSkipping(true);
      resolve();
    };
    remote.current = {
      step, cancel,
      changed() {
        if (!distance) return;
        clearTimeout(timer);
        resolve();
      },
    };
    const duringLookup = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey || !document.querySelector('[data-tuning]')) return;
      const dir = channelKey(e);
      if (dir) {
        e.preventDefault();
        step(dir);
      }
    };
    window.addEventListener('keydown', duringLookup);
    return () => {
      window.removeEventListener('keydown', duringLookup);
      clearTimeout(timer);
      remote.current = undefined;
    };
  }, [active, ref, origin]);

  useLayoutEffect(() => {
    setFailed(false);
    if (!active || !ref) return;
    const ac = new AbortController();
    void completeLineup(ref, client, ac.signal, () => remote.current?.changed()).catch(() => {
      if (ac.signal.aborted || origin !== lineupOrigin()) return;
      remote.current?.cancel();
      setFailed(true);
    });
    return () => ac.abort();
    // A channel key changes ref within the same order. Keep its request.
  }, [active, origin, client, attempt]);

  return {
    step: (dir: 1 | -1) => remote.current?.step(dir),
    skipping, failed,
    retry: () => retry(n => n + 1),
    dismiss: () => setFailed(false),
  };
}
