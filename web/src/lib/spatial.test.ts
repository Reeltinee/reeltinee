import { afterEach, describe, expect, it, vi } from 'vitest';
import { type Box, arrowNav, candidates, pick } from './spatial';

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
  // Home has no rotating hero (owner).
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
