import type { ComponentType, JSX } from 'preact';
import { useEffect, useState } from 'preact/hooks';

/** A page whose code is a separate chunk, fetched the first time it shows. */
export interface LazyPage<P> {
  (props: P): JSX.Element | null;
  /** Fetches the chunk now (on idle, say), so the page opens without a wait later. */
  preload: () => Promise<ComponentType<P>>;
}

/**
 * A page loaded on first use, so the app's first load carries only what
 * every member needs. While the chunk loads nothing shows (it is small and
 * same-origin). If it fails, most likely because Reeltinee was updated and
 * this page's build is gone (the server answers 404 for an old build's
 * assets), the page says so and offers a reload.
 */
export function lazyPage<P extends object>(load: () => Promise<ComponentType<P>>): LazyPage<P> {
  let loaded: ComponentType<P> | undefined;
  let loading: Promise<ComponentType<P>> | undefined;
  const preload = () => {
    loading ??= load().then(
      (c) => (loaded = c),
      (e: unknown) => {
        // Asked again next time: a dropped connection may come back.
        loading = undefined;
        throw e;
      },
    );
    return loading;
  };
  function Lazy(props: P) {
    const [Page, setPage] = useState<ComponentType<P> | undefined>(() => loaded);
    const [failed, setFailed] = useState(false);
    useEffect(() => {
      if (Page) return;
      let gone = false;
      preload().then(
        (c) => !gone && setPage(() => c),
        () => !gone && setFailed(true),
      );
      return () => {
        gone = true;
      };
    }, []);
    if (Page) return <Page {...props} />;
    if (failed) return <ChunkFailed />;
    return null;
  }
  return Object.assign(Lazy, { preload });
}

function ChunkFailed() {
  return (
    <div role="alert" class="flex flex-col h-full items-center justify-center gap-4 p-6 text-center">
      <p class="text-gray-200">This page couldn't be loaded. Reeltinee may have been updated since this tab opened.</p>
      <button type="button" class="btn btn-primary" onClick={() => window.location.reload()}>
        Reload
      </button>
    </div>
  );
}

/** Runs fn when the browser is idle (or soon, where it can't say). */
export function whenIdle(fn: () => void): void {
  if (typeof requestIdleCallback === 'function') requestIdleCallback(() => fn(), { timeout: 5000 });
  else setTimeout(fn, 2000);
}
