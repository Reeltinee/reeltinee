// Search's "Describe it" mode (with the server's assistant capability): the
// person describes a film, series or episode in their own words, or quotes
// a line, and POST /api/v1/assistant answers with a short reply and actions
// shown as buttons: Play (from just before a found line, as Lines does) or
// Open the title's page. Nothing plays until the person picks a button. A
// follow-up continues the same conversation until the server ends it or the
// person starts over.

import { CardTitle } from './CardTitle';
import { useRef, useState } from 'preact/hooks';
import { api, ApiError, type Client } from '../api/client';
import type { AssistantAction, AssistantResponse } from '../api/types';
import { clock } from '../lib/format';
import { Link } from '../lib/router';
import { LEAD_MS } from './DialogueLines';
import { BTN_PRIMARY, BTN_SECONDARY, INPUT, NAV, playHref } from './ui';

/** The most characters the server takes. */
export const DESCRIBE_MAX = 500;

/** Whether the server has the assistant. */
export function assistantOn(server: { capabilities?: string[] } | null | undefined): boolean {
  return !!server?.capabilities?.includes('assistant');
}

/** Where an action's button goes. */
export function actionHref(a: AssistantAction): string {
  const it = a.item;
  if (a.type === 'play') return playHref(it.ref, a.start_ms === undefined ? undefined : Math.max(0, a.start_ms - LEAD_MS));
  if (it.kind === 'series') return '/series/' + it.ref;
  if (it.kind === 'episode') return it.series ? '/series/' + it.series : playHref(it.ref);
  return '/movies/' + it.ref;
}

/** "Harbor Lights · S1 · E2 · The Beach Day" for an episode, "WALL-E (2008)" for a film. */
export function actionTitle(a: AssistantAction): string {
  const it = a.item;
  if (it.kind === 'episode') {
    return [it.series_title, it.season ? 'S' + it.season : '', it.episode ? 'E' + it.episode : '', it.title].filter(Boolean).join(' · ');
  }
  return it.year ? `${it.title} (${it.year})` : it.title;
}

/** A button's words: "Play", "Play from 1:10:10", "Open". */
export function actionLabel(a: AssistantAction): string {
  if (a.type === 'open') return 'Open';
  return a.start_ms === undefined ? 'Play' : 'Play from ' + clock(a.start_ms);
}

export function DescribeIt({ client = api }: { client?: Client }) {
  const [text, setText] = useState('');
  const [busy, setBusy] = useState(false);
  const [asked, setAsked] = useState('');
  const [answer, setAnswer] = useState<AssistantResponse | null>(null);
  const [error, setError] = useState('');
  const conversation = useRef('');

  async function ask(e: Event) {
    e.preventDefault();
    const t = text.trim();
    if (!t || busy) return;
    setBusy(true);
    setError('');
    try {
      const res = await client.post<AssistantResponse>('/assistant', conversation.current ? { text: t, conversation: conversation.current } : { text: t });
      conversation.current = res.conversation;
      setAsked(t);
      setAnswer(res);
      setText('');
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "The assistant couldn't answer just now. Try again shortly.");
    } finally {
      setBusy(false);
    }
  }

  function startOver() {
    conversation.current = '';
    setAnswer(null);
    setAsked('');
    setError('');
    setText('');
  }

  return (
    <section aria-labelledby="describe-title" class="max-w-xl">
      <h2 id="describe-title" class="sr-only">
        Describe it
      </h2>
      <form onSubmit={ask} class="mb-4">
        <label for="describe-q" class="block text-sm text-gray-300 mb-2">
          {answer && conversation.current ? 'Anything to add?' : 'Describe what you want to watch, or quote a line from it.'}
        </label>
        <div class="flex items-center gap-2">
          <input
            id="describe-q"
            type="text"
            value={text}
            onInput={(e) => setText((e.target as HTMLInputElement).value)}
            placeholder="The episode where they go to the beach..."
            maxLength={DESCRIBE_MAX}
            autofocus
            class={INPUT + ' flex-1 h-11'}
          />
          <button type="submit" class={BTN_PRIMARY + ' h-11'} disabled={busy || !text.trim()}>
            Ask
          </button>
        </div>
      </form>
      <div aria-live="polite">
        {busy && (
          <p class="text-gray-400" role="status">
            Looking…
          </p>
        )}
        {error && (
          <p class="text-red-300" role="alert">
            {error}
          </p>
        )}
        {answer && !busy && (
          <div class="rounded-lg bg-white/5 p-3">
            <p class="text-sm text-gray-400 mb-1">
              <span class="sr-only">You asked: </span>“{asked}”
            </p>
            <p class="mb-3">{answer.reply}</p>
            {answer.actions.length > 0 && (
              <ul class="flex flex-col gap-2">
                {answer.actions.map((a) => {
                  const title = actionTitle(a);
                  const label = actionLabel(a);
                  return (
                    <li key={a.type + a.item.ref} class="card flex items-center gap-3 rounded-lg p-2">
                      <span class="min-w-0 flex-1"><CardTitle>{title}</CardTitle></span>
                      <Link
                        {...NAV}
                        href={actionHref(a)}
                        class={'btn btn-sm shrink-0 ' + (a.type === 'play' ? 'btn-primary' : 'btn-secondary')}
                        aria-label={`${label} ${title}`}
                      >
                        {label}
                      </Link>
                    </li>
                  );
                })}
              </ul>
            )}
          </div>
        )}
      </div>
      {answer && !busy && (
        <button type="button" class={BTN_SECONDARY + ' mt-3'} onClick={startOver}>
          Start over
        </button>
      )}
    </section>
  );
}
