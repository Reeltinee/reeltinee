import { canHover } from '../lib/focus';
import { watchVisibility } from '../lib/visibility';
import type { ComponentChildren } from 'preact';
import { useCallback } from 'preact/hooks';

let active: Element | null = null;
let stop: (() => void) | undefined;
let updateLine: ((line: Element, mounted: boolean) => void) | undefined;

/** Only the highlighted card owns a resize observer. A live card can have
 * both a channel and a program that overflow, so take turns reading them. */
function highlight(card: Element | null) {
  if (card === active) return;
  stop?.();
  if (!card || typeof ResizeObserver === 'undefined') return;
  const lines = new Set(card.querySelectorAll('.card-title'));
  if (!lines.size) return;
  active = card;
  const motion = matchMedia('(prefers-reduced-motion: reduce)');
  const sizes = new Map<Element, DOMRectReadOnly>();
  let animation: Animation | undefined;
  let moving: Element | undefined;
  let resume: number | undefined;
  let visible = false;

  function play(index = 0) {
    animation?.cancel();
    animation = undefined;
    moving = undefined;
    if (!visible || motion.matches || active !== card) return;
    const runs = Array.from(lines).flatMap(line => {
      const track = line.firstElementChild!;
      const box = sizes.get(line);
      const width = sizes.get(track)?.width;
      if (!box || box.width <= 1 || !width || width <= box.width) return [];
      // Move the last letter clear of the stationary fade.
      return [{ line, text: track.firstElementChild!, distance: width - box.width + .75 * box.height }];
    });
    if (!runs.length) return;
    const { line, text, distance } = runs[index % runs.length]!;
    moving = line;
    const speed = Math.max(30, window.innerWidth / 32);
    const travel = 1000 * distance / speed;
    const shift = getComputedStyle(line).direction === 'rtl' ? distance : -distance;
    const end = { transform: `translateX(${shift}px)` };
    animation = text.animate([
      { transform: 'translateX(0)' },
      { ...end, offset: travel / (travel + 1000) },
      end,
    ], { delay: 1000, duration: travel + 1000, easing: 'linear' });
    if (resume !== undefined) animation.pause();
    animation.onfinish = () => play(index + 1);
  }
  const observer = new ResizeObserver(entries => {
    let restart = !moving;
    for (const entry of entries) {
      sizes.set(entry.target, entry.contentRect);
      if (moving?.contains(entry.target)) restart = true;
    }
    if (restart) play();
  });
  function observe(line: Element) {
    observer.observe(line);
    observer.observe(line.firstElementChild!);
  }
  updateLine = (line, mounted) => {
    if (mounted) {
      lines.add(line);
      if (visible) observe(line);
    } else if (lines.delete(line)) {
      if (!lines.size) return stop?.();
      for (const el of [line, line.firstElementChild!]) {
        observer.unobserve(el);
        sizes.delete(el);
      }
      if (moving === line) play();
    }
  };
  const reset = () => play();
  const scroll = () => {
    if (!animation) return;
    animation.pause();
    clearTimeout(resume);
    resume = window.setTimeout(() => {
      resume = undefined;
      animation?.play();
    }, 150);
  };
  const hide = () => {
    visible = false;
    animation?.cancel();
    animation = undefined;
    moving = undefined;
    observer.disconnect();
    sizes.clear();
    clearTimeout(resume);
    resume = undefined;
    document.removeEventListener('scroll', scroll, true);
  };
  const unwatch = watchVisibility(card, shown => {
    if (!shown) return hide();
    visible = true;
    lines.forEach(observe);
    document.addEventListener('scroll', scroll, true);
  });
  motion.addEventListener('change', reset);
  stop = () => {
    active = null;
    stop = undefined;
    updateLine = undefined;
    unwatch();
    hide();
    motion.removeEventListener('change', reset);
  };
}

function cardAt(target: EventTarget | null) {
  return target instanceof Element ? target.closest('.card') : null;
}

// Rows such as recordings have their Play and Delete controls inside the card.
function focusedCard() {
  const focused = document.activeElement;
  return focused?.matches(':focus-visible') ? cardAt(focused) : null;
}

/** Delegate across the wall. Never prevent a pointer event: native panning
 * and Safari's link preview still work. Suppress only the click from a hold. */
export function installCardTitles() {
  const controller = new AbortController();
  const options = { signal: controller.signal, capture: true };
  let touch = matchMedia('(pointer: coarse)').matches;
  let held: { card: Element; id: number; start: number } | undefined;
  let suppress: Element | null = null;
  document.addEventListener('keydown', () => {
    touch = false;
    suppress = null;
  }, options);
  document.addEventListener('focusin', e => {
    if (!touch) highlight(cardAt(e.target));
  }, options);
  document.addEventListener('focusout', e => {
    if (cardAt(e.target) === active && cardAt(e.relatedTarget) !== active && !held) highlight(null);
  }, options);
  document.addEventListener('pointerover', e => {
    if (e.pointerType !== 'mouse' || held || !canHover()) return;
    touch = false;
    if (!focusedCard()) highlight(cardAt(e.target));
  }, options);
  document.addEventListener('pointerout', e => {
    if (e.pointerType === 'mouse' && active && active !== focusedCard() &&
        cardAt(e.target) === active && cardAt(e.relatedTarget) !== active) highlight(null);
  }, options);
  document.addEventListener('pointerdown', e => {
    suppress = null;
    touch = e.pointerType === 'touch';
    if (!touch || !e.isPrimary) return;
    const card = cardAt(e.target);
    highlight(card);
    if (card) held = { card, id: e.pointerId, start: e.timeStamp };
  }, options);
  function release(e: PointerEvent) {
    if (!held || e.pointerId !== held.id) return;
    if (e.type === 'pointerup' && e.timeStamp - held.start >= 500) suppress = held.card;
    held = undefined;
    highlight(null);
  }
  document.addEventListener('pointerup', release, options);
  document.addEventListener('pointercancel', release, options);
  document.addEventListener('click', e => {
    if (suppress && e.detail && suppress === cardAt(e.target)) {
      e.preventDefault();
      e.stopPropagation();
    }
    suppress = null;
  }, options);
  return () => { controller.abort(); highlight(null); };
}

export function CardTitle({ children, class: cls = '' }: { children: ComponentChildren; class?: string }) {
  const ref = useCallback((line: HTMLSpanElement | null) => {
    if (!line) return;
    if (active?.contains(line)) updateLine?.(line, true);
    return () => updateLine?.(line, false);
  }, []);
  return <span class={'card-title ' + cls} ref={ref} dir="auto"><span><span>{children}</span></span></span>;
}
