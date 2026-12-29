import { useLayoutEffect, useState } from 'preact/hooks';

// Same remote-only layout as the poster wall in tiles.css.
export function useTVLayout() {
  const [media] = useState(() => window.matchMedia?.('(min-width: 1100px) and (pointer: none)'));
  const [tv, setTV] = useState(() => !!media?.matches);
  useLayoutEffect(() => {
    const update = () => setTV(!!media?.matches);
    media?.addEventListener?.('change', update);
    update();
    return () => media?.removeEventListener?.('change', update);
  }, [media]);
  return tv;
}

export type LiveStart = 'guide' | 'channels' | 'last';
const key = 'reeltinee.liveStart';

export function liveStart(): LiveStart {
  try {
    const saved = localStorage.getItem(key);
    if (saved === 'channels' || saved === 'last') return saved;
  } catch {
    // Storage unavailable. Open the guide.
  }
  return 'guide';
}

export function saveLiveStart(value: LiveStart) {
  try {
    localStorage.setItem(key, value);
  } catch {
    // This device does not keep local settings.
  }
}

export function selectKey(e: KeyboardEvent) {
  return e.key === 'Enter' || e.key === 'Select' || e.key === 'OK' || e.keyCode === 13;
}

export function playKey(e: KeyboardEvent) {
  return ['MediaPlayPause', 'MediaPlay', 'MediaPause'].includes(e.key) || [415, 19, 10252].includes(e.keyCode);
}

const backKeys = new Set(['Escape', 'Backspace', 'BrowserBack', 'GoBack', 'XF86Back']);

export function backKey(e: KeyboardEvent) {
  return backKeys.has(e.key) || e.keyCode === 461 || e.keyCode === 10009;
}
