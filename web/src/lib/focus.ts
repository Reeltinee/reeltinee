import { measured, spring } from './motion';
import { remoteKeys } from './spatial';

/** A tap may also dispatch mouse events. Match the CSS hover rules. */
export const canHover = () => window.matchMedia?.('(hover: hover)').matches ?? false;

/** Touch browsers can delay :active until the tap is over. Give only
 * the pressed control feedback, and release it as soon as a pan begins. */
function installTouchPress() {
  let pressed: Element | null = null;
  const release = () => {
    pressed?.removeAttribute('data-touch-pressed');
    pressed = null;
  };
  document.addEventListener('pointerdown', e => {
    if (!e.isPrimary || e.pointerType !== 'touch') return;
    release();
    if (e.target instanceof Element) {
      pressed = e.target.closest('a[href],button:enabled,summary,label.chip,[role="gridcell"],.card:not(:disabled)');
      pressed?.setAttribute('data-touch-pressed', '');
    }
  }, true);
  const end = (e: PointerEvent) => {
    if (e.isPrimary && e.pointerType === 'touch') release();
  };
  document.addEventListener('pointerup', end, true);
  document.addEventListener('pointercancel', end, true);
  window.addEventListener('blur', release);
}

/** One ring follows the focused control, including while a shelf scrolls. */
export function installFocus() {
  document.addEventListener('keydown', remoteKeys);
  installTouchPress();
  // On touch screens (including tablets with keyboards) use the control's
  // own outline. The software keyboard can move the visual viewport alone.
  if (window.matchMedia?.('(any-pointer: coarse)').matches) return;
  const ring = document.createElement('div');
  ring.className = 'focus-line';
  ring.hidden = true;
  document.body.append(ring);
  const axes = ['left', 'top', 'width', 'height'] as const;
  let motion: ReturnType<typeof spring> | undefined;
  let shown: ReturnType<typeof measured>;
  let last: Element | null = null;
  let rect: ReturnType<typeof measured>;
  let frame = 0;
  function track() {
    const el = document.activeElement;
    const r = el && el !== document.body ? measured(el) : undefined;
    if (!el || !r || el.matches('[tabindex="-1"]') || !el.matches(':focus-visible') || el.closest('dialog,form,input,textarea,select,[contenteditable]') || el === document.body) {
      motion?.stop();
      shown = undefined;
      last = null;
      rect = undefined;
      document.documentElement.classList.remove('ring-on');
      ring.hidden = true;
      return;
    }
    const same = last === el;
    if (same && rect && axes.every((axis) => r[axis] === rect![axis])) return;
    if (!same) {
      document.documentElement.classList.add('ring-on');
      ring.classList.toggle('dark-line', !!el.closest('.screen.place-search main') && !el.closest('[role=dialog]'));
      ring.style.borderRadius = getComputedStyle(el).borderRadius || '12px';
    }
    motion?.stop();
    // Lay out at the destination once. Retarget from the current visual
    // rectangle even when another key interrupts the spring.
    if (r.width !== rect?.width) ring.style.width = r.width + 'px';
    if (r.height !== rect?.height) ring.style.height = r.height + 'px';
    const from = shown;
    const draw = (p: number) => {
      const box = { ...r };
      if (from) for (const key of axes) box[key] += (from[key] - box[key]) * (1 - p);
      shown = box;
      ring.style.transform = `translate3d(${box.left}px,${box.top}px,0) scale(${box.width / r.width},${box.height / r.height})`;
    };
    if (!from || same) draw(1);
    else {
      draw(0);
      motion = spring(0, .24, draw);
      motion.to(1);
    }
    last = el;
    rect = r;
    ring.hidden = false;
  }
  function schedule() {
    if (!frame) frame = requestAnimationFrame(() => { frame = 0; track(); });
  }
  document.addEventListener('focusin', track);
  document.addEventListener('focusout', () => queueMicrotask(track));
  document.addEventListener('scroll', schedule, true);
  window.addEventListener('resize', schedule);
  window.visualViewport?.addEventListener('resize', schedule);
  window.visualViewport?.addEventListener('scroll', schedule);
}
