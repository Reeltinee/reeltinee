import { useLayoutEffect, useRef, useState } from 'preact/hooks';

// Match the preview panel and the second Continue watching picture.
export function useWide() {
  const [phone] = useState(() => window.matchMedia?.('(max-width: 767.98px)'));
  const [wide, setWide] = useState(() => !phone?.matches);
  useLayoutEffect(() => {
    const update = () => setWide(!phone?.matches);
    phone?.addEventListener?.('change', update);
    update();
    return () => phone?.removeEventListener?.('change', update);
  }, [phone]);
  return wide;
}

// Observe a one-rem marker so changing just the text size also updates
// virtual rows and the room left for artwork.
export function useTextScale() {
  const unit = useRef<HTMLSpanElement>(null);
  const [scale, setScale] = useState(() => Math.max(1, parseFloat(getComputedStyle(document.documentElement).fontSize) / 16 || 1));
  useLayoutEffect(() => {
    if (!unit.current || typeof ResizeObserver === 'undefined') return;
    const resize = new ResizeObserver(([size]) => {
      if (size) setScale(Math.max(1, size.contentRect.width / 16));
    });
    resize.observe(unit.current);
    return () => resize.disconnect();
  }, []);
  return { unit, scale };
}
