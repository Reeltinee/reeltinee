// Exact solution of a critically damped spring. Retargeting keeps its velocity.
export const reduced = () => window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false;

export function spring(initial: number, response: number, draw: (value: number) => void) {
  let value = initial, speed = 0, frame = 0, last = 0;
  const stop = () => {
    cancelAnimationFrame(frame);
    frame = 0;
  };
  function to(target: number, done?: () => void, jump = reduced()) {
    stop();
    const finish = () => {
      frame = speed = 0;
      draw(value = target);
      done?.();
    };
    if (jump || (value === target && !speed)) return finish();
    last = performance.now();
    const tick = (now: number) => {
      const dt = Math.max(0, now - last) / 1000;
      last = now;
      const k = 6.6 / response, decay = Math.exp(-k * dt);
      const delta = value - target, change = (speed + k * delta) * dt;
      value = target + (delta + change) * decay;
      speed = (speed - k * change) * decay;
      if (Math.abs(value - target) < 0.0006 && Math.abs(speed) < 0.008) return finish();
      draw(value);
      frame = requestAnimationFrame(tick);
    };
    frame = requestAnimationFrame(tick);
  }
  return { to, stop, get value() { return value; } };
}

export type Rect = Pick<DOMRect, 'left' | 'top' | 'width' | 'height'>;

export function measured(el?: Element | null): Rect | undefined {
  const r = el?.getBoundingClientRect();
  if (r && r.width > 0 && r.height > 0) return { left: r.left, top: r.top, width: r.width, height: r.height };
}

// The content keeps its final layout throughout. Missing geometry means fade only.
export function grow(el: HTMLElement, from: Rect | undefined, p: number) {
  const q = 1 - Math.max(0, Math.min(1, p));
  el.style.clipPath = q && from && !reduced()
    ? 'inset(' + [from.top, innerWidth - from.left - from.width, innerHeight - from.top - from.height, from.left]
      .map((d) => d * q + 'px').join(' ') + ' round ' + 24 * q + 'px)'
    : '';
  el.style.opacity = q && (!from || reduced()) ? String(1 - q) : '';
}

export function fly(el: HTMLElement, from: Rect | undefined, to: Rect | undefined, p: number, uniform = false) {
  el.style.visibility = to ? '' : 'hidden';
  el.style.transformOrigin = 'top left';
  const q = 1 - p;
  const scaleY = from && to ? p + from.height / to.height * q : 1;
  el.style.transform = from && to && q && !reduced()
    ? `translate3d(${(from.left - to.left) * q}px,${(from.top - to.top) * q}px,0) scale(${uniform ? scaleY : p + from.width / to.width * q},${scaleY})`
    : '';
}
