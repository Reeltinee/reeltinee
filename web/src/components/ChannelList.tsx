import { CardTitle } from './CardTitle';
import { useLayoutEffect, useMemo, useRef } from 'preact/hooks';
import type { NowNext } from '../api/types';
import { api, type Client } from '../api/client';
import { guidePlayHref, setNumberedLineup, setLastChannel } from '../lib/guide';
import { useClock, useCursorList } from '../lib/hooks';
import { usePrefs } from '../lib/prefs';
import { Link, navigate } from '../lib/router';
import { timeLeft } from '../lib/format';
import { progressOf } from '../lib/home';
import { useNowNexts } from '../pages/Home';
import { ChannelMark, ErrorBox, Poster, Progress } from './ui';

export function ChannelList({ client = api, watching, current, upright, close, saved = false }: {
  client?: Client; watching?: string; current?: NowNext | null; upright?: boolean; close?: () => void; saved?: boolean;
}) {
  const list = useCursorList(saved ? '/favorites' : '/channels', saved ? { kind: 'channel' } : { sort: 'number' }, 50, client);
  const prefs = usePrefs();
  const visible = useMemo(() => list.items.filter(it => it.kind === 'channel' && !prefs.hidden_channels.includes(it.ref)),
    [list.items, prefs.hidden_channels]);
  const channels = useMemo(() => {
    // A channel from a later page can still be selected before scrolling
    // that far. Once loaded it takes its normal place in the lineup.
    if (current && current.channel.ref === watching && !visible.some((c) => c.ref === watching) &&
      !prefs.hidden_channels.includes(watching) && (visible.length || !list.loading)) {
      return [current.channel, ...visible];
    }
    return visible;
  }, [visible, list.loading, prefs.hidden_channels, current, watching]);
  const refs = channels.map((c) => c.ref);
  const { nn, settled } = useNowNexts(refs, client);
  const [now] = useClock(30000);
  const root = useRef<HTMLDivElement>(null);
  const waiting = useRef(true);
  useLayoutEffect(() => {
    if (!watching || upright || !waiting.current) return;
    const row = root.current?.querySelector<HTMLAnchorElement>('[aria-current]');
    if (row) {
      waiting.current = false;
      row.focus({ preventScroll: true });
      row.scrollIntoView?.({ block: 'center', inline: 'nearest' });
      return;
    }
    // Keep the toolbar usable even if the lineup is slow, hidden or empty.
    // A wheel or touch scroll can leave keyboard focus on the same button.
    const dialog = root.current?.closest<HTMLElement>('.watch-list');
    if (!dialog) return;
    dialog.querySelector<HTMLElement>('nav a')?.focus({ preventScroll: true });
    const moved = () => { waiting.current = false; };
    const events = ['focusin', 'scroll', 'wheel', 'pointerdown'];
    for (const event of events) dialog.addEventListener(event, moved, true);
    return () => {
      for (const event of events) dialog.removeEventListener(event, moved, true);
    };
  }, [channels, watching, upright]);
  return <>
    <ErrorBox retry={list.retry}>{list.error}</ErrorBox>
    <div ref={root} class="channel-list">
      {channels.map((c) => {
        const program = (watching === c.ref && current?.now) || nn.get(c.ref)?.now;
        const photo = program?.backdrop || program?.image;
        return <Link class="channel-line card" key={c.ref} data-return-key={'channels/' + c.ref} href={guidePlayHref(c.ref)}
          aria-current={watching === c.ref ? 'true' : undefined}
          onClick={(e) => {
            if (watching !== c.ref) {
              // The pinned current channel may actually belong to a later page.
              setNumberedLineup(visible, list.next ? { kind: saved ? 'saved' : 'channels', cursor: list.next } : false);
            }
            setLastChannel(c.ref);
            if (watching) {
              e.preventDefault();
              close?.();
              if (watching !== c.ref) navigate(guidePlayHref(c.ref), { replace: true });
            }
          }}>
          {watching && upright && <span class="channel-photo">
            <Poster key={photo} src={photo || c.image} alt="" class={photo ? 'object-cover' : 'object-contain'} />
            {program && <Progress pct={progressOf(program, now)} class="absolute bottom-1.5 inset-x-2" />}
          </span>}
          {watching ? <ChannelMark src={c.image} /> : <Poster src={c.image} alt="" class="size-12 object-contain" />}
          <span class="channel-text min-w-0">
            {program && <CardTitle class="program-title">{program.title}</CardTitle>}
            <CardTitle>{c.number} {c.title}</CardTitle>
            {watching && !program && (settled.has(c.ref) || (watching === c.ref && current)) && <span>No program info</span>}
            {program && (watching && upright
              ? <span class="block">{timeLeft(program.stop, now)}</span>
              : <Progress pct={progressOf(program, now)} class="block mt-2" />)}
          </span>
        </Link>;
      })}
    </div>
    {list.done && !channels.length && <p>{saved ? 'No channels saved yet.' : 'No channels available.'}</p>}
    {list.loading && <p role="status">Loading channels…</p>}
    <div ref={list.sentinel} />
  </>;
}
