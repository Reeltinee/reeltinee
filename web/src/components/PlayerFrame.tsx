import { createContext, type ComponentChildren } from 'preact';
import { backKey } from '../lib/liveTV';
import { spring, reduced } from '../lib/motion';
import { channelLabels, stepChannel } from '../lib/guide';
import { useLayoutEffect, useRef, useState } from 'preact/hooks';

export const SmallPlayer = createContext<{ small: boolean; minimize?: () => void; replacePlay?: (href: string) => void; fromGuide?: boolean }>({ small: false });

// Removing the handle on pointerup can retarget the release click to a
// control underneath. A longer drag might send no click, so a new press
// always ends the guard immediately, even at the same coordinates.
function guardDragRelease() {
  const guard = new AbortController();
  const options = { capture: true, signal: guard.signal };
  window.addEventListener('pointerdown', () => guard.abort(), options);
  window.addEventListener('click', e => {
    if (!e.detail) return; // Keyboard and assistive activation.
    guard.abort();
    e.preventDefault();
    e.stopImmediatePropagation();
  }, options);
}

/** The same mounted player owns the ticket at both sizes. */
export function PlayerFrame({ channel, small, minimize, expand, stop, replacePlay, children }: {
  channel?: string; small: boolean; minimize: () => void; expand: () => void; stop: () => void; replacePlay?: (href: string) => void; children: ComponentChildren;
}) {
  const [corner, setCorner] = useState('right bottom');
  const start = useRef({ x: 0, y: 0 });
  const isDrag = (point: { clientX: number; clientY: number }) =>
    Math.hypot(point.clientX - start.current.x, point.clientY - start.current.y) >= 8;
  const dragged = useRef(false);
  const frame = useRef<HTMLDivElement>(null);
  const stopRef = useRef(stop);
  stopRef.current = stop;
  // During the recording lookup (including rapid channel changes) the
  // player and its Back handler aren't mounted yet.
  useLayoutEffect(() => {
    if (small) return;
    const key = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey || !backKey(e)) return;
      if (!frame.current?.querySelector('[data-tuning]')) return;
      e.preventDefault();
      if (!e.repeat) stopRef.current();
    };
    window.addEventListener('keydown', key);
    return () => window.removeEventListener('keydown', key);
  }, [small]);
  useLayoutEffect(() => {
    const el = frame.current;
    if (!small || !el) return;
    // Only a new playback or a change of viewer takes the ticket away.
    // Ordinary menus and program sheets leave the video running.
    const root = el.closest('#app') ?? el.parentElement!;
    const selector = '[data-stop-mini]';
    if (root.querySelector(selector)) return stopRef.current();
    el.querySelector<HTMLElement>('.mini-handle')?.focus({ preventScroll: true });
    const observer = new MutationObserver((changes) => {
      for (const change of changes) {
        for (const node of change.addedNodes) {
          if (node instanceof Element && (node.matches(selector) || node.querySelector(selector))) {
            observer.disconnect();
            stopRef.current();
            return;
          }
        }
      }
    });
    observer.observe(root, { childList: true, subtree: true });
    return () => observer.disconnect();
  }, [small]);
  const previous = useRef(channel);
  const strip = useRef<HTMLDivElement>(null);
  const [labels, setLabels] = useState<string[]>([]);
  useLayoutEffect(() => {
    const from = previous.current;
    previous.current = channel;
    if (!from || !channel || channel === from || reduced()) return;
    const el = frame.current!;
    const dir = stepChannel(from, -1) === channel ? -1 : 1;
    setLabels(channelLabels(channel, dir));
    const move = spring(0, .5, (p) => {
      const amount = Math.sin(Math.PI * p);
      el.style.transform = p === 1 ? '' : `translateX(${amount * 12}%) scale(${1 - amount * .24})`;
      if (strip.current) {
        strip.current.style.opacity = String(Math.min(1, 2 * amount));
        const offset = innerWidth < 768 ? 0 : -78 * amount;
        strip.current.style.translate = `${offset}% ${(1 - p) * 44 * dir}%`;
      }
    });
    move.to(1, () => setLabels([]));
    return () => { move.stop(); el.style.transform = ''; };
  }, [channel]);
  return <SmallPlayer.Provider value={{ small, minimize, fromGuide: !!channel, replacePlay: small ? replacePlay : undefined }}>
    <div ref={frame} data-stop-mini={small ? undefined : ''} class={'player-screen' + (small ? ' mini ' + corner : '')}>
      {children}
      {labels.length === 3 && <div ref={strip} class="tuning" aria-hidden="true">
        {labels.map((label, i) => <div key={i} class="truncate">{label}</div>)}
      </div>}
      {small && <>
        <button aria-label="Expand player" class="mini-handle"
          onClick={(e) => {
            // Expanding on pointerup lets the later touch click hit a channel
            // underneath. Keep the button mounted through the click instead.
            if (!dragged.current || e.detail === 0) expand();
          }}
          onPointerDown={(e) => {
            // Prevent a mouse drag of an underlying link. Touch already
            // has touch-action:none, and WebKit needs the default click.
            if (e.pointerType !== 'touch') e.preventDefault();
            dragged.current = false;
            e.currentTarget.setPointerCapture(e.pointerId);
            start.current = { x: e.clientX, y: e.clientY };
          }}
          onTouchMove={(e) => {
            // A native fling can consume the next tap even with touch-action:none.
            const point = e.touches[0];
            if (point && isDrag(point) && e.cancelable) e.preventDefault();
          }}
          onPointerMove={(e) => {
            if (!e.currentTarget.hasPointerCapture(e.pointerId)) return;
            e.currentTarget.parentElement!.style.translate =
              (e.clientX - start.current.x) + 'px ' + (e.clientY - start.current.y) + 'px';
          }}
          onPointerCancel={(e) => { e.currentTarget.parentElement!.style.translate = ''; }}
          onPointerUp={(e) => {
            e.currentTarget.parentElement!.style.translate = '';
            if (!isDrag(e)) return;
            dragged.current = true;
            if (e.clientX <= 12 || e.clientX >= innerWidth - 12) {
              guardDragRelease();
              return stop();
            }
            setCorner((e.clientX < innerWidth / 2 ? 'left' : 'right') + (e.clientY < innerHeight / 2 ? ' top' : ' bottom'));
          }} />
        <button class="mini-stop" onClick={stop} aria-label="Stop small player">×</button>
      </>}
    </div>
  </SmallPlayer.Provider>;
}
