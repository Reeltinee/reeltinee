import { afterEach, describe, expect, it, vi } from 'vitest';
import { type Box, arrowNav, candidates, pick, remoteKeys } from './spatial';

const box = (left: number, top: number, w = 100, h = 150): Box => ({ left, top, right: left + w, bottom: top + h });

// Two rows of posters, the lower one scrolled so its cards sit between the upper ones.
const upper = [box(0, 0), box(110, 0), box(220, 0), box(330, 0)];
const lower = [box(-50, 200), box(60, 200), box(170, 200), box(280, 200)];
const far = [box(0, 400)];
const all = [...upper, ...lower, ...far];

describe('pick', () => {
  it('moves along a row to the next card', () => {
    expect(pick(upper[1]!, all, 'right')).toBe(2);
    expect(pick(upper[1]!, all, 'left')).toBe(0);
    expect(pick(upper[3]!, all, 'right')).toBe(-1);
  });

  it('moves down to the nearest row, to the card nearest below', () => {
    expect(pick(upper[2]!, all, 'down')).toBe(6);
    expect(pick(lower[1]!, all, 'down')).toBe(8);
    expect(pick(lower[1]!, all, 'up')).toBe(1);
    expect(pick(upper[0]!, all, 'up')).toBe(-1);
  });

  it('skips past nothing to a row further off', () => {
    expect(pick(upper[0]!, [...upper, ...far], 'down')).toBe(4);
  });
});

describe('candidates', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    document.body.innerHTML = '';
  });

  // jsdom lays nothing out: give every element one rect, placed by data-x/data-y.
  const layOut = () => {
    vi.spyOn(HTMLElement.prototype, 'getClientRects').mockImplementation(function (this: HTMLElement) {
      return (this.hidden ? [] : [{}]) as unknown as DOMRectList;
    });
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      const x = Number(this.dataset.x ?? 0);
      const y = Number(this.dataset.y ?? 0);
      return { left: x, top: y, right: x + 100, bottom: y + 40, x, y, width: 100, height: 40 } as DOMRect;
    });
  };

  // Panels stacked in one place, all but the current one inert. Not Home:
  // Home has no rotating hero.
  const stackedPanels = () => {
    document.body.innerHTML = `
      <div id="root">
        <div><button data-nav id="current" data-x="0" data-y="0">Watch live</button></div>
        <div inert><div><button data-nav id="hidden" data-x="0" data-y="0">Play</button></div></div>
        <button data-nav id="gone" hidden data-x="0" data-y="300">Gone</button>
        <button data-nav id="card" data-x="0" data-y="300">On now</button>
      </div>`;
    return document.getElementById('root')!;
  };

  it.each(['poster-grid', 'channel-list'])('bounds layout reads entering, moving through and leaving a long %s', (cls) => {
    layOut();
    const root = document.createElement('main');
    const poster = cls === 'poster-grid';
    const cells = Array.from({ length: 1001 }, (_, i) => {
      const xy = `data-x="${i % 3 * 110}" data-y="${Math.floor(i / 3) * 60 + 60}"`;
      const card = `<a class="card" href="/" data-nav ${xy}>${i}</a>`;
      return poster ? `<li ${xy}>${card}</li>` : card;
    });
    root.innerHTML = `<button data-nav>Top</button><div class="${cls}" style="grid-template-columns:100px 100px 100px">${cells.join('')}</div>`;
    document.body.append(root);
    root.addEventListener('keydown', (poster ? arrowNav : remoteKeys) as EventListener);
    const key = (key: string) => document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
    const top = root.querySelector('button')!;
    top.focus();
    key('ArrowDown');
    expect(document.activeElement?.textContent).toBe('0');
    key('ArrowUp');
    expect(document.activeElement).toBe(top);
    root.querySelectorAll('a')[998]!.focus();
    key('ArrowDown');
    expect(document.activeElement?.textContent).toBe('1000');
    key('ArrowLeft');
    expect(document.activeElement?.textContent).toBe('999');
    expect(vi.mocked(HTMLElement.prototype.getBoundingClientRect).mock.calls.length).toBeLessThan(40);
    expect(vi.mocked(HTMLElement.prototype.getClientRects).mock.calls.length).toBeLessThan(20);
  });

  it('moves directly between tiles past shortcuts nested inside a tile', () => {
    layOut();
    document.body.innerHTML = `
      <a href="/" data-tile="live" data-x="0" data-y="0">Live TV</a>
      <nav class="live-places"><a href="/channels" data-x="50" data-y="0">Guide</a></nav>
      <a href="/continue" data-tile="continue" data-x="120" data-y="0">Continue watching</a>`;
    document.querySelector<HTMLElement>('[data-tile]')!.focus();
    remoteKeys(new KeyboardEvent('keydown', { key: 'ArrowRight', cancelable: true }));
    expect(document.activeElement?.getAttribute('data-tile')).toBe('continue');
  });

  it('leaves out elements in an inert subtree and elements not laid out', () => {
    layOut();
    const root = stackedPanels();
    const ids = candidates(root, document.getElementById('card')!).map((el) => el.id);
    expect(ids).toEqual(['current']);
  });

  it('moves up from a card into the visible panel, not a hidden one', () => {
    layOut();
    const root = stackedPanels();
    root.addEventListener('keydown', arrowNav as EventListener);
    const card = document.getElementById('card')!;
    card.focus();
    card.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true, cancelable: true }));
    expect(document.activeElement?.id).toBe('current');
  });
});
