import { fly, grow, measured, reduced, spring, type Rect } from './motion';

export interface Origin {
  parent: string;
  href: string;
  tile?: string;
  // Playback can change a resume URL or add a second copy in Recent channels.
  returnKey?: string;
  // Restore the filter or season that contains this card.
  scope?: string;
  playPath?: string;
  index: number;
  box?: Rect;
  name?: Rect;
  pictures: { src: string; box?: Rect }[];
  scroll: number;
}

let level = history.state?.level ?? 0;
let origin: Origin | undefined = history.state?.origin;
let backdrop: HTMLElement | undefined;
let cancel: (() => void) | undefined;
let progress = 1;
let cancelRestore: (() => void) | undefined;

// A wheel or a finger can move a page without moving keyboard focus.
export function onNavigationInput(stop: () => void, ignoreScroll?: (target: EventTarget | null) => boolean) {
  const events = ['wheel', 'touchstart', 'pointerdown', 'keydown', 'scroll'];
  function input(event: Event) {
    if (event.type === 'scroll' && ignoreScroll?.(event.target)) return;
    remove();
    stop();
  }
  function remove() {
    for (const name of events) window.removeEventListener(name, input, true);
  }
  for (const name of events) window.addEventListener(name, input, { capture: true, passive: true });
  return remove;
}

// Captions belong to the link, but only its picture grows into a poster.
function picture(el?: Element) {
  return el?.querySelector('.card-picture') ?? el;
}

function links(href: string) {
  if (!href) return [];
  if (typeof globalThis.CSS?.escape === 'function') return [...document.querySelectorAll<HTMLAnchorElement>(`#app a[href="${CSS.escape(href)}"]`)];
  return [...document.querySelectorAll<HTMLAnchorElement>('#app a[href]')].filter((a) => a.getAttribute('href') === href);
}

/** Freeze just the departing surface, never another live player or active controls. */
function snapshot() {
  const screen = document.querySelector<HTMLElement>('#app .screen');
  if (!screen) {
    // Let the controller release the ticket immediately. Only one still frame
    // travels back into the link, even if playback has already been paused.
    const player = document.querySelector<HTMLElement>('#app .player-screen');
    if (!player) return;
    const canvas = document.createElement('canvas');
    canvas.className = 'snapshot player-still';
    canvas.setAttribute('aria-hidden', 'true');
    const video = player.querySelector('video');
    if (video?.videoWidth && video.readyState >= 2) {
      canvas.width = Math.min(video.videoWidth, innerWidth);
      canvas.height = Math.round(canvas.width * video.videoHeight / video.videoWidth);
      try { canvas.getContext('2d')?.drawImage(video, 0, 0, canvas.width, canvas.height); }
      catch { /* An unavailable frame closes on ink. */ }
    }
    document.body.append(canvas);
    return canvas;
  }
  // Cap the work even after many pages of infinite scrolling. A large
  // departing wall leaves its solid field behind the moving title.
  const walker = document.createTreeWalker(screen, NodeFilter.SHOW_ELEMENT);
  let count = 0;
  while (count < 500 && walker.nextNode()) count++;
  const copy = screen.cloneNode(count < 500) as HTMLElement;
  copy.inert = true;
  copy.setAttribute('aria-hidden', 'true');
  copy.querySelectorAll('video,audio,iframe').forEach((el) => el.remove());
  copy.classList.add('snapshot');
  document.body.append(copy);
  if (!copy.childElementCount) return copy;
  const scrolls = [...screen.querySelectorAll('#main,ul,[data-scroll]')];
  copy.querySelectorAll('#main,ul,[data-scroll]').forEach((el, i) => {
    el.scrollTop = scrolls[i]?.scrollTop ?? 0;
    el.scrollLeft = scrolls[i]?.scrollLeft ?? 0;
  });
  copy.querySelectorAll('[id]').forEach((el) => el.removeAttribute('id'));
  return copy;
}

export function currentOrigin() { return origin; }

// Available during the first render after Back, before the transition frame.
let returning: Origin | undefined;
export function returnOrigin() {
  return returning?.parent === location.pathname + location.search ? returning : undefined;
}

export function pushPage(to: string, link?: HTMLElement, saved?: Origin) {
  const parent = location.pathname + location.search;
  const a = link ?? (document.activeElement instanceof HTMLAnchorElement ? document.activeElement : undefined);
  const href = a?.getAttribute('href') ?? '';
  const source = a?.matches('[data-tile],.card,.mini') ? a : undefined;
  origin = saved?.parent === parent ? saved : {
    parent, href, tile: a?.dataset.tile, returnKey: a?.dataset.returnKey,
    scope: a?.closest<HTMLElement>('[data-return-scope]')?.dataset.returnScope,
    playPath: to.startsWith('/play/') ? to.split('?')[0] : undefined,
    index: a ? links(href).indexOf(a as HTMLAnchorElement) : 0,
    box: measured(picture(source)), name: measured(source?.querySelector('.tile-name')),
    pictures: [...source?.querySelectorAll('img') ?? []].map((img) => ({ src: img.src, box: measured(img) })),
    scroll: document.getElementById('main')?.scrollTop ?? 0,
  };
  returning = undefined;
  history.pushState({ level: ++level, origin }, '', to);
  if (origin.box) transition(origin, false);
  else clearPassage();
}

export function popPage() {
  const closing = (history.state?.level ?? 0) < level;
  const previous = origin;
  level = history.state?.level ?? 0;
  origin = history.state?.origin;
  const from = closing ? previous : origin;
  returning = closing ? from : undefined;
  if (from) transition(from, closing);
}

export function canGoBack() { return level > 0; }

export function findReturnKey(key: string) {
  if (typeof globalThis.CSS?.escape === 'function') {
    return document.querySelector<HTMLElement>(`#app [data-return-key="${CSS.escape(key)}"]`) ?? undefined;
  }
  return [...document.querySelectorAll<HTMLElement>('#app [data-return-key]')].find(el => el.dataset.returnKey === key);
}

function transition(from: Origin, closing: boolean) {
  cancelRestore?.();
  let interrupted = false;
  let expected = from.scroll;
  let pending: MutationObserver | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const stop = () => {
    interrupted = true;
    pending?.disconnect();
    clearTimeout(timer);
    remove?.();
    cancelRestore = undefined;
  };
  const remove = closing ? onNavigationInput(stop, el =>
    el instanceof HTMLElement && el.id === 'main' && el.scrollTop === expected) : undefined;
  if (closing) cancelRestore = stop;
  const start = closing ? progress : 0;
  cancel?.();
  backdrop?.remove();
  backdrop = undefined;
  const leavingPlayer = closing && !!document.querySelector('#app .player-screen:not(.mini)');
  const copy = from.box ? snapshot() : undefined;
  if (copy && !closing) copy.classList.add('behind');
  const frame = requestAnimationFrame(() => {
    const findTarget = () => from.tile
      ? [...document.querySelectorAll<HTMLElement>('#app [data-tile]')].find((el) => el.dataset.tile === from.tile)
      : from.returnKey ? findReturnKey(from.returnKey) : links(from.href)[from.index];
    const target = findTarget();
    const main = document.querySelector<HTMLElement>('#app main');
    if (closing && main && !interrupted) {
      main.scrollTop = from.scroll;
      expected = main.scrollTop;
      const restore = (el: HTMLElement) => {
        main.scrollTop = from.scroll;
        el.focus({ preventScroll: true });
        // Scroll margins can move a card that's already exactly where we left it.
        const box = el.getBoundingClientRect();
        const view = main.getBoundingClientRect();
        if (box.top < view.top || box.bottom > view.bottom || box.left < view.left || box.right > view.right) {
          el.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
        }
      };
      const minimizing = leavingPlayer && document.querySelector('#app .mini');
      // Live playback refreshes recents above All channels. Restore after
      // those shelves settle so scroll anchoring can't move the list again.
      const waiting = () => from.returnKey && main.querySelector('.rows[aria-busy=true]');
      if (!minimizing && target && !waiting()) restore(target);
      else if (!minimizing && (from.href || from.returnKey)) {
        // A paged list or lazy route may arrive after the first paint.
        pending = new MutationObserver(() => {
          if (!main.isConnected || (document.activeElement !== document.body && document.activeElement !== main)) return stop();
          if (waiting()) return;
          const link = findTarget();
          if (link) { stop(); restore(link); }
        });
        timer = setTimeout(stop, 3000);
        pending.observe(main, { childList: true, subtree: true, attributeFilter: ['aria-busy'] });
      }
    }
    if (closing && !pending) stop();
    const page = closing ? copy : document.querySelector<HTMLElement>('#app .screen, #app .player-screen');
    if (!page || !from.box) { copy?.remove(); return; }
    const sheet = !closing && page.matches('.title-screen') && innerWidth < 768;
    const box = closing ? measured(picture(target)) ?? from.box : from.box;
    const heading = page.querySelector<HTMLElement>('.place-name');
    const name = measured(heading);
    const quiet = reduced();
    const moved = new Map<HTMLElement, { old: Rect; dest: Rect }>();
    function collect(node: Node) {
      if (!(node instanceof Element)) return;
      const images = node instanceof HTMLImageElement ? [node] : node.querySelectorAll('img');
      for (const img of images) {
        const old = from.pictures.find((p) => p.src === img.src)?.box;
        if (!old) continue;
        const card = img.closest<HTMLElement>('.card-picture,.card,.title-poster');
        if (!card || moved.has(card)) continue;
        const dest = measured(card);
        if (dest && dest.top < innerHeight && dest.top + dest.height > 0 && dest.left < innerWidth && dest.left + dest.width > 0) {
          moved.set(card, { old, dest });
          fly(card, old, dest, progress);
        }
      }
    }
    // Only inspect newly arriving images. A shelf rendering another page
    // should never remeasure the posters already on the wall.
    const arrivals = new MutationObserver((changes) => {
      for (const change of changes) change.addedNodes.forEach(collect);
    });
    if (!quiet && from.pictures.length) {
      arrivals.observe(page, { childList: true, subtree: true });
      collect(page);
    }
    function draw(p: number) {
      progress = p;
      grow(page!, box, p);
      if (heading && from.name) fly(heading, from.name, name, p, true);
      for (const [card, { old, dest }] of moved) fly(card, old, dest, p);
      if (!quiet) page!.style.setProperty('--reveal', String(Math.max(0, (p - .4) / .6)));
    }
    const motion = spring(start, .45, draw);
    function clear() {
      arrivals.disconnect();
      motion.stop();
      draw(1);
      page!.style.removeProperty('--reveal');
      cancel = undefined;
    }
    draw(start);
    cancel = () => { clear(); copy?.remove(); };
    const finish = () => {
      clear();
      if (sheet) backdrop = copy;
      else copy?.remove();
    };
    if (quiet && page.animate) {
      const fade = page.animate({ opacity: closing ? [1, 0] : [0, 1] }, 150);
      fade.onfinish = finish;
      cancel = () => { fade.cancel(); clear(); copy?.remove(); };
    } else motion.to(closing ? 0 : 1, finish);
  });
  cancel = () => { cancelAnimationFrame(frame); copy?.remove(); };
}

export function clearPassage() {
  cancelRestore?.();
  cancel?.();
  backdrop?.remove();
  backdrop = undefined;
}
