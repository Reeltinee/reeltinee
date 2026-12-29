import type { ComponentChildren } from 'preact';
import { useId, useLayoutEffect, useRef } from 'preact/hooks';
import { BTN_PRIMARY, BTN_SECONDARY } from './ui';

export function ChoiceDialog({ title, description, children, primary, secondary, onPrimary, onSecondary }: {
  title: string;
  description?: string;
  children?: ComponentChildren;
  primary: string;
  secondary: string;
  onPrimary: () => void;
  onSecondary: () => void;
}) {
  const descriptionId = useId();
  const dialog = useRef<HTMLDialogElement>(null);
  const first = useRef<HTMLButtonElement>(null);
  const second = useRef<HTMLButtonElement>(null);

  useLayoutEffect(() => {
    const el = dialog.current;
    const previous = document.activeElement as HTMLElement | null;
    if (el?.showModal) el.showModal();
    else el?.setAttribute('open', '');
    first.current?.focus();
    return () => {
      el?.close?.();
      previous?.focus({ preventScroll: true });
    };
  }, []);

  return (
    <dialog
      ref={dialog}
      aria-label={title}
      aria-describedby={description ? descriptionId : undefined}
      aria-modal="true"
      class="popover m-auto max-w-[min(90vw,24rem)] p-4 text-white backdrop:bg-black/60"
      onCancel={(e) => {
        e.preventDefault();
        onPrimary();
      }}
      onKeyDown={(e) => {
        e.stopPropagation();
        if (['Escape', 'Backspace', 'BrowserBack', 'GoBack', 'XF86Back'].includes(e.key) || e.keyCode === 461 || e.keyCode === 10009) {
          e.preventDefault();
          onPrimary();
        } else if (e.key.startsWith('Arrow')) {
          e.preventDefault();
          (document.activeElement === first.current ? second : first).current?.focus();
        }
      }}
    >
      <h2 class="font-semibold">{title}</h2>
      {description && <p id={descriptionId} class="mt-2 text-sm text-gray-300 [overflow-wrap:anywhere]">{description}</p>}
      {children}
      <div class="flex flex-wrap gap-2 mt-3">
        <button ref={first} type="button" class={BTN_PRIMARY} onClick={onPrimary}>{primary}</button>
        <button ref={second} type="button" class={BTN_SECONDARY} onClick={onSecondary}>{secondary}</button>
      </div>
    </dialog>
  );
}
