import { canHover } from '../lib/focus';
import { useLayoutEffect, useRef, useState } from 'preact/hooks';
import type { Detail } from '../api/types';
import { span } from '../lib/format';
import { useWide } from '../lib/useWide';
import { useGet } from '../lib/hooks';
import { Artwork, WIDE_SIZES } from './ui';

const details = 'a.card[href^="/movies/"],a.card[href^="/series/"]';
// Some posters play directly (e.g. a ready episode) and have no detail page.
const cards = details + ',a.card:has(> .card-picture)';

export function Preview() {
  return useWide() ? <WidePreview /> : null;
}

function WidePreview() {
  const [selected, setSelected] = useState<{ title: string; item: string | null }>();
  const panel = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    const root = panel.current!.parentElement!;
    let last: HTMLAnchorElement | null = null;
    function pick(card: HTMLAnchorElement | null) {
      if (card === last) return;
      last = card;
      setSelected(card ? {
        title: card.querySelector('.card-title')?.textContent ?? '',
        item: card.matches(details) ? decodeURIComponent(card.pathname.split('/')[2]!) : null,
      } : undefined);
    }
    function first() {
      if (last && root.contains(last)) return;
      pick(root.querySelector('a.card:focus')?.closest<HTMLAnchorElement>(cards) ?? root.querySelector(cards));
    }
    function active(e: Event) {
      if (e.type === 'mouseover' && (!canHover() || root.querySelector('.card:focus-visible'))) return;
      const card = (e.target as Element).closest<HTMLAnchorElement>(cards);
      if (card) pick(card);
    }
    const observer = new MutationObserver(first);
    observer.observe(root, { childList: true, subtree: true });
    root.addEventListener('focusin', active);
    root.addEventListener('mouseover', active);
    first();
    return () => {
      observer.disconnect();
      root.removeEventListener('focusin', active);
      root.removeEventListener('mouseover', active);
    };
  }, []);
  return <aside ref={panel} class="preview" aria-hidden="true">
    {selected && <PreviewDetail key={selected.item} {...selected} />}
  </aside>;
}

// Show the local name immediately. Only ask for details after focus rests.
// Keying this component by item discards the previous request and its result.
function PreviewDetail({ item, title }: { item: string | null; title: string }) {
  const [path, setPath] = useState<string | null>(null);
  useLayoutEffect(() => {
    if (!item) return;
    const timer = setTimeout(() => setPath('/items/' + encodeURIComponent(item)), 120);
    return () => clearTimeout(timer);
  }, [item]);
  const detail = useGet<Detail>(path);
  const d = detail.data;
  return <div>
    <div class="relative aspect-video overflow-hidden">
      {d && <Artwork src={d.backdrop || d.image} title={title || d.title} sizes={WIDE_SIZES} named={false} />}
    </div>
    <p class="display" dir="auto">{title || d?.title}</p>
    {d ? <>
      <p class="art-fade">{[d.year, d.runtime_seconds && span(d.runtime_seconds * 1000), d.genres?.join(', ')].filter(Boolean).join(' · ')}</p>
      <p class="art-fade line-clamp-6">{d.overview}</p>
    </> : detail.error && <p>Couldn't load details</p>}
  </div>;
}
