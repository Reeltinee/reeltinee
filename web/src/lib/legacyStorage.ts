// The app was called Klieg before Reeltinee, and kept this device's choices
// (theme, volume, quality limit, player) under "klieg." and "klieg:" keys.
// adoptLegacyStorage moves each to its "reeltinee" name, once, before
// anything reads them. A key already under the new name wins. Remove after 0.30.

const OLD = 'klieg';
const NEW = 'reeltinee';

function adopt(store: Storage): void {
  const old: string[] = [];
  for (let i = 0; i < store.length; i++) {
    const k = store.key(i);
    if (k && (k.startsWith(OLD + '.') || k.startsWith(OLD + ':'))) old.push(k);
  }
  for (const k of old) {
    const renamed = NEW + k.slice(OLD.length);
    const v = store.getItem(k);
    if (v !== null && store.getItem(renamed) === null) store.setItem(renamed, v);
    store.removeItem(k);
  }
}

export function adoptLegacyStorage(): void {
  for (const get of [() => localStorage, () => sessionStorage]) {
    try {
      adopt(get());
    } catch {
      // Storage may be off (private mode, a policy); nothing to move then.
    }
  }
}
