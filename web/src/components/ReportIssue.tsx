import { useLayoutEffect, useRef, useState } from 'preact/hooks';
import { api, ApiError, type Client } from '../api/client';
import { BTN_PRIMARY, BTN_SMALL, NAV } from './ui';

const ISSUE_TYPES = ['Video', 'Audio', 'Subtitles', 'Other'] as const;
const MAX_MESSAGE_LENGTH = 500;

export function ReportIssue({ itemRef, client = api }: { itemRef: string; client?: Client }) {
  const [open, setOpen] = useState(false);
  const [kind, setKind] = useState('video');
  const [message, setMessage] = useState('');
  const [status, setStatus] = useState('');
  const [busy, setBusy] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const firstKind = useRef<HTMLButtonElement>(null);
  useLayoutEffect(() => {
    if (!open) return;
    const button = trigger.current;
    firstKind.current?.focus();
    return () => button?.focus();
  }, [open]);

  const send = async () => {
    setBusy(true);
    setStatus('');
    try {
      await client.post('/items/' + encodeURIComponent(itemRef) + '/issue', { type: kind, message: message.trim() });
      setStatus('Thanks — reported.');
      setMessage('');
      setOpen(false);
    } catch (e) {
      setStatus(e instanceof ApiError && e.status === 403 && e.code === 'no_seerr_user'
        ? "Your account can't report problems yet."
        : "Couldn't send the report. Try again later.");
    } finally {
      setBusy(false);
    }
  };

  return (
    <div class="self-start min-w-0 max-w-full space-y-2">
      <button {...NAV} ref={trigger} type="button" class={BTN_SMALL} aria-expanded={open} disabled={busy} onClick={() => {
        setStatus('');
        setOpen(!open);
      }}>
        Report a problem
      </button>
      {open && (
        <form aria-label="Report a problem" class="popover p-3 flex flex-col gap-2" onSubmit={(e) => {
          e.preventDefault();
          if (!busy) void send();
        }}>
          <div role="group" aria-label="Problem type" class="flex flex-wrap gap-2">
            {ISSUE_TYPES.map((type, i) => {
              const value = type.toLowerCase();
              return (
                <button
                  {...NAV}
                  key={type}
                  ref={i === 0 ? firstKind : undefined}
                  type="button"
                  class={kind === value ? BTN_PRIMARY : BTN_SMALL}
                  aria-pressed={kind === value}
                  disabled={busy}
                  onClick={() => setKind(value)}
                >
                  {type}
                </button>
              );
            })}
          </div>
          <label class="text-sm">
            Message (optional)
            <textarea {...NAV} onKeyDown={(e) => {
              if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') e.stopPropagation();
            }} class="field block w-full min-w-0 max-w-full mt-1" rows={3} maxLength={MAX_MESSAGE_LENGTH} value={message} disabled={busy} onInput={(e) => setMessage(e.currentTarget.value)} />
          </label>
          <div class="flex flex-wrap gap-2">
            <button {...NAV} type="submit" class={BTN_SMALL} disabled={busy}>Send report</button>
            <button {...NAV} type="button" class={BTN_SMALL} disabled={busy} onClick={() => {
              setStatus('');
              setOpen(false);
            }}>Cancel</button>
          </div>
        </form>
      )}
      {status && <p class="text-sm text-gray-300" role="status">{status}</p>}
    </div>
  );
}
