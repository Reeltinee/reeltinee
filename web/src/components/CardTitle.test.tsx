import { render } from '@testing-library/preact';
import { expect, it, vi } from 'vitest';
import { CardTitle, installCardTitles } from './CardTitle';

it('observes only the highlighted card and releases it on blur or unmount', () => {
  const observe = vi.fn();
  const disconnect = vi.fn();
  vi.stubGlobal('ResizeObserver', class {
    observe = observe;
    disconnect = disconnect;
  });
  vi.stubGlobal('matchMedia', () => new EventTarget());
  const uninstall = installCardTitles();
  try {
    const { getByText, unmount } = render(<>
      <button class="card"><CardTitle>Spring</CardTitle></button>
      <button class="card"><CardTitle>Saturday matinees</CardTitle></button>
    </>);
    expect(observe).not.toHaveBeenCalled();
    const first = getByText('Spring').closest('button')!;
    first.focus();
    expect(observe).toHaveBeenCalledTimes(2);
    expect(observe).toHaveBeenCalledWith(first.querySelector('.card-title'));
    first.blur();
    expect(disconnect).toHaveBeenCalledTimes(1);
    getByText('Saturday matinees').closest('button')!.focus();
    expect(observe).toHaveBeenCalledTimes(4);
    unmount();
    expect(disconnect).toHaveBeenCalledTimes(2);
  } finally {
    uninstall();
    vi.unstubAllGlobals();
  }
});

it('keeps the observer when moving within a row or removing just one title', () => {
  const disconnect = vi.fn();
  const unobserve = vi.fn();
  vi.stubGlobal('ResizeObserver', class {
    observe = vi.fn();
    unobserve = unobserve;
    disconnect = disconnect;
  });
  vi.stubGlobal('matchMedia', () => new EventTarget());
  const uninstall = installCardTitles();
  const row = (show: boolean) => <div class="card">
    {show && <CardTitle>Program</CardTitle>}
    <CardTitle>Channel</CardTitle>
    <button>Play</button><button>Delete</button>
  </div>;
  const { getByText, rerender, unmount } = render(row(true));
  try {
    getByText('Play').focus();
    getByText('Delete').focus();
    expect(disconnect).not.toHaveBeenCalled();
    rerender(row(false));
    expect(unobserve).toHaveBeenCalledTimes(2);
    expect(disconnect).not.toHaveBeenCalled();
    unmount();
    expect(disconnect).toHaveBeenCalledTimes(1);
  } finally {
    uninstall();
    vi.unstubAllGlobals();
  }
});
