import { expect, it, vi } from 'vitest';
import { clearPassage, currentOrigin, popPage, pushPage } from './passage';

it('preserves the card and its rectangle across minimize and expand on the same page', () => {
  const link = document.createElement('a');
  link.dataset.tile = 'live';
  link.href = '/play/channel';
  const box = new DOMRect(20, 30, 200, 100);
  vi.spyOn(link, 'getBoundingClientRect').mockReturnValue(box);
  history.replaceState({ level: 0 }, '', '/');
  pushPage('/play/channel', link);
  const original = currentOrigin();
  history.replaceState({ level: 0 }, '', '/');
  popPage();
  pushPage('/play/next', undefined, original);
  expect(currentOrigin()).toMatchObject({ tile: 'live', box: { left: 20, top: 30, width: 200, height: 100 } });
  history.replaceState({ level: 0 }, '', '/movies');
  popPage();
  pushPage('/play/next', undefined, original);
  expect(currentOrigin()?.tile).toBeUndefined();
  clearPassage();
});

it('keeps only the field behind a title from a long wall', () => {
  const app = document.createElement('div');
  app.id = 'app';
  const screen = document.createElement('div');
  screen.className = 'screen place-movies';
  const link = document.createElement('a');
  link.href = '/movies/1';
  link.className = 'card';
  vi.spyOn(link, 'getBoundingClientRect').mockReturnValue(new DOMRect(10, 20, 50, 80));
  app.append(screen);
  screen.append(link);
  for (let i = 0; i < 600; i++) screen.append(link.cloneNode());
  document.body.append(app);
  try {
    pushPage(link.href, link);
    expect(document.querySelector('.snapshot.place-movies')?.childElementCount).toBe(0);
  } finally { clearPassage(); app.remove(); }
});

it('still returns to the card when the mouse only moves after Back', async () => {
  const app = document.createElement('div');
  app.id = 'app';
  const main = document.createElement('main');
  main.id = 'main';
  app.append(main);
  document.body.append(app);
  try {
    const link = document.createElement('a');
    link.href = '/play/item';
    link.dataset.returnKey = 'item';
    main.scrollTop = 450;
    pushPage('/play/item', link);
    history.replaceState({ level: 0 }, '', '/');
    popPage();
    await new Promise(requestAnimationFrame);
    main.dispatchEvent(new Event('pointermove', { bubbles: true }));
    main.append(link);
    await Promise.resolve();
    expect(main.scrollTop).toBe(450);
    expect(document.activeElement).toBe(link);
  } finally { clearPassage(); app.remove(); }
});

it.each(['wheel', 'scroll', 'pointerdown', 'touchstart', 'keydown'])('abandons a pending Back restoration on %s', async event => {
  const app = document.createElement('div');
  app.id = 'app';
  const main = document.createElement('main');
  main.id = 'main';
  app.append(main);
  document.body.append(app);
  try {
    const link = document.createElement('a');
    link.href = '/play/item';
    link.dataset.returnKey = 'item';
    main.scrollTop = 450;
    pushPage('/play/item', link);
    history.replaceState({ level: 0 }, '', '/');
    popPage();
    await new Promise(requestAnimationFrame);
    main.scrollTop = 12;
    main.dispatchEvent(new Event(event));
    main.append(link);
    await Promise.resolve();
    expect(main.scrollTop).toBe(12);
    expect(document.activeElement).not.toBe(link);
  } finally { clearPassage(); app.remove(); }
});
