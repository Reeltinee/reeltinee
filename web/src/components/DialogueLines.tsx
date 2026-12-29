// Search's Lines section: lines spoken in films and episodes that hold the
// words searched for (GET /api/v1/search/dialogue, with the server's
// dialogue_search capability), each with when it is spoken and a link that
// plays from a few seconds before it, so the line isn't missed.

import { CardTitle } from './CardTitle';
import type { DialogueHit } from '../api/types';
import { clock } from '../lib/format';
import { Link } from '../lib/router';
import { Artwork, NAV, playHref } from './ui';

/** How long before a line "Play from here" starts. */
export const LEAD_MS = 3000;

/** Whether the server searches lines. */
export function dialogueOn(server: { capabilities?: string[] } | null | undefined): boolean {
  return !!server?.capabilities?.includes('dialogue_search');
}

/** Whether q is worth searching lines for, as the server decides: 3 characters, 2 of them letters. */
export function dialogueQuery(q: string): boolean {
  const t = q.trim();
  return [...t].length >= 3 && (t.match(/\p{L}/gu)?.length ?? 0) >= 2;
}

/** "Bluey · S1 · E3" for an episode, the title for a film. */
export function hitTitle(h: DialogueHit): string {
  const it = h.item;
  if (it.kind !== 'episode') return it.title;
  return [it.series_title || it.title, it.season !== undefined ? 'S' + it.season : '', it.number !== undefined ? 'E' + it.number : '']
    .filter(Boolean)
    .join(' · ');
}

/** The words of q as the server matches them: runs of letters and digits. */
function words(q: string): string[] {
  return q.match(/[\p{L}\p{N}]+/gu) ?? [];
}

/** line cut into pieces, those that are one of q's words (whole, any case) marked. */
export function highlight(line: string, q: string): { text: string; hit: boolean }[] {
  const ws = words(q).map((w) => w.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
  if (!ws.length) return [{ text: line, hit: false }];
  const re = new RegExp(`(?<![\\p{L}\\p{N}])(?:${ws.join('|')})(?![\\p{L}\\p{N}])`, 'giu');
  const out: { text: string; hit: boolean }[] = [];
  let at = 0;
  for (const m of line.matchAll(re)) {
    if (m.index > at) out.push({ text: line.slice(at, m.index), hit: false });
    out.push({ text: m[0], hit: true });
    at = m.index + m[0].length;
  }
  if (at < line.length) out.push({ text: line.slice(at), hit: false });
  return out;
}

export function DialogueLines({ hits, q }: { hits: DialogueHit[]; q: string }) {
  return (
    <section id="lines-results" class="mb-8" aria-label="Lines">
      <h2 class="text-[17px] sm:text-xl font-bold mb-3">Lines ({hits.length})</h2>
      <ul class="flex flex-col gap-2 max-w-3xl">
        {hits.map((h) => {
          const title = hitTitle(h);
          const at = clock(h.start_ms);
          return (
            <li key={h.item.ref + ':' + h.start_ms} class="card flex items-center gap-3 rounded-lg bg-white/5 p-2.5">
              <div class="relative w-10 h-14 shrink-0 overflow-hidden rounded bg-white/5" aria-hidden="true">
                <Artwork src={h.item.image} title={title} named={false} />
              </div>
              <div class="min-w-0 flex-1">
                <CardTitle>
                  {title}
                  {h.item.kind === 'episode' && h.item.title && h.item.title !== title && (
                    <span class="font-normal text-gray-400"> · {h.item.title}</span>
                  )}
                </CardTitle>
                <p class="text-sm text-gray-300 line-clamp-2">
                  {h.before && <span class="text-gray-500">{h.before} </span>}
                  <q class="text-gray-100">
                    {highlight(h.line, q).map((p, i) =>
                      p.hit ? (
                        <mark key={i} class="bg-transparent text-white font-semibold underline decoration-highlight underline-offset-2">
                          {p.text}
                        </mark>
                      ) : (
                        p.text
                      ),
                    )}
                  </q>
                  {h.after && <span class="text-gray-500"> {h.after}</span>}
                </p>
                <p class="text-xs text-gray-400 mt-0.5">at {at}</p>
              </div>
              <Link
                {...NAV}
                href={playHref(h.item.ref, Math.max(0, h.start_ms - LEAD_MS))}
                class="btn btn-sm btn-secondary shrink-0"
                aria-label={`Play ${title} from ${at}`}
              >
                Play from here
              </Link>
            </li>
          );
        })}
      </ul>
    </section>
  );
}
