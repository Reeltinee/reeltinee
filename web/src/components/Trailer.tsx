// A title's trailer on YouTube, in a dialog over the page: YouTube's
// privacy-enhanced player (youtube-nocookie.com, the one frame the CSP
// allows), which plays only when pressed. Pages send no referrer, and
// YouTube's embed refuses to play without one, so the frame sends this
// site's origin.

import { useEffect, useRef } from 'preact/hooks';
import { CloseIcon } from './Icons';
import { NAV } from './ui';

const BACK_KEYS = new Set(['Escape', 'Backspace', 'BrowserBack', 'GoBack', 'XF86Back']);

export function TrailerDialog({ id, title, onClose }: { id: string; title: string; onClose: () => void }) {
  const close = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    const back = document.activeElement as HTMLElement | null;
    close.current?.focus();
    const key = (e: KeyboardEvent) => {
      if (BACK_KEYS.has(e.key)) {
        e.preventDefault();
        e.stopPropagation();
        onClose();
      }
    };
    window.addEventListener('keydown', key, true);
    return () => {
      window.removeEventListener('keydown', key, true);
      back?.focus();
    };
  }, [onClose]);
  return (
    <div
      data-stop-mini=""
      role="dialog"
      aria-modal="true"
      aria-label={`${title} trailer`}
      class="fixed inset-0 z-50 flex items-center justify-center bg-black/85 p-4 sm:p-12"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div class="w-full max-w-5xl">
        <div class="flex justify-end mb-2">
          <button {...NAV} ref={close} type="button" aria-label="Close trailer" onClick={onClose} class="icon-btn">
            <CloseIcon class="w-6 h-6" />
          </button>
        </div>
        <div class="relative w-full aspect-video rounded-lg overflow-hidden bg-black">
          <iframe
            src={`https://www.youtube-nocookie.com/embed/${encodeURIComponent(id)}?rel=0`}
            title={`${title} trailer`}
            class="absolute inset-0 w-full h-full"
            allow="encrypted-media; picture-in-picture; fullscreen"
            allowFullScreen
            referrerpolicy="strict-origin-when-cross-origin"
          />
        </div>
      </div>
    </div>
  );
}
