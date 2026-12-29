// Share one viewport observer between highlighted cards and episode captions
// waiting for their first appearance. No scroll handlers or geometry reads.
const listeners = new Map<Element, (visible: boolean) => void>();
let observer: IntersectionObserver | undefined;

export function watchVisibility(element: Element, change: (visible: boolean) => void) {
  if (typeof IntersectionObserver === 'undefined') {
    change(true);
    return () => {};
  }
  observer ??= new IntersectionObserver(entries => {
    for (const entry of entries) listeners.get(entry.target)?.(entry.isIntersecting);
  });
  listeners.set(element, change);
  observer.observe(element);
  return () => {
    observer?.unobserve(element);
    listeners.delete(element);
    if (!listeners.size) {
      observer?.disconnect();
      observer = undefined;
    }
  };
}
