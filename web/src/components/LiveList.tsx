import { useEffect, useRef } from 'preact/hooks';
import type { Client } from '../api/client';
import type { NowNext } from '../api/types';
import { useClock } from '../lib/hooks';
import { useChannelStars } from '../lib/channelStars';
import { progressOf } from '../lib/home';
import { Link } from '../lib/router';
import { timeLeft, timeOfDay } from '../lib/format';
import { spring } from '../lib/motion';
import { Guide, type GuidePlay } from '../pages/Guide';
import { ChannelList } from './ChannelList';
import { CheckIcon, ControlsIcon, FullscreenIcon, GuideIcon, PlusIcon, StopIcon } from './Icons';
import { Poster, Progress } from './ui';

export function LiveLabel({ info }: { info: NowNext }) {
  const [now] = useClock(15000);
  const c = info.channel;
  return <aside class="live-caption">
    <Poster src={c.image} alt="" class="object-contain" />
    <span class="min-w-0">
      <span>{c.number} {c.title}</span>
      {info.now && <>
        <strong class="display block truncate">{info.now.title}</strong>
        <Progress pct={progressOf(info.now, now)} class="block my-2" />
      </>}
      {info.next && <span class="block truncate">Next at {timeOfDay(Date.parse(info.next.start))} · {info.next.title}</span>}
    </span>
  </aside>;
}

function PlayingNow({ info, title }: { info: NowNext | null; title: string }) {
  const [now] = useClock(15000);
  const channel = info?.channel;
  const program = info?.now, next = info?.next;
  return <div class="playing-now">
    <p>{channel ? [channel.number, channel.title].filter(Boolean).join(' ') : title}</p>
    {program && <>
      <h1 class="display">{program.title}</h1>
      <Progress pct={progressOf(program, now)} class="airtime" />
    </>}
    {info && <p>
      {program ? timeLeft(program.stop, now) : 'No program info'}
      {next && <>. Next at {timeOfDay(Date.parse(next.start))}: {next.title}</>}
    </p>}
  </div>;
}

export function LiveList({ compact, client, item, title, info, upright, guide, setGuide, onPlay, recordings, close, controls, leave }: {
  client: Client; item: string; title: string; info: NowNext | null; upright: boolean; recordings: boolean;
  compact?: boolean; onPlay?: GuidePlay; guide: boolean; setGuide: (open: boolean) => void;
  close: () => void; controls: () => void; leave: () => void;
}) {
  const stars = useChannelStars(client);
  const saved = stars.has(item);
  const list = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (upright) return;
    const el = list.current!;
    const enter = spring(0, .2, (p) => { el.style.opacity = String(p); });
    enter.to(1);
    return enter.stop;
  }, [upright]);
  const save = <button disabled={!stars.ready} aria-pressed={saved}
    onClick={() => stars.star(item, !saved, info?.channel.title ?? item)}>
    {saved ? <CheckIcon /> : <PlusIcon />}{saved ? 'Saved' : 'Save'}
  </button>;
  const stop = <button onClick={leave}><StopIcon />Leave live TV</button>;
  const pages = <>
    <Link href="/sports">Sports</Link>
    {recordings && <Link href="/recordings">Recordings</Link>}
  </>;
  return <div class="watch-list" role={upright ? 'region' : 'dialog'} aria-label="Channels">
    {compact ? null : upright ? <>
      <PlayingNow info={info} title={title} />
      <div class="watch-actions">{save}{stop}</div>
      <nav class="watch-tabs" aria-label="Live TV">
        <button aria-current={!guide ? 'page' : undefined} onClick={() => setGuide(false)}>Channels</button>
        <button aria-current={guide ? 'page' : undefined} onClick={() => setGuide(true)}>Guide</button>
        {pages}
      </nav>
    </> : <><nav class="watch-actions" aria-label="Live TV">
      <Link href="/channels"><GuideIcon />Guide</Link>
      {pages}{save}
      <button onClick={controls}><ControlsIcon />Controls</button>
      {stop}
    </nav>
      <button class="watch-expand" onClick={close} aria-label="Full screen" title="Full screen"><FullscreenIcon /></button>
    </>}
    {(stars.loadError || stars.saveError) && <p role="alert">{stars.loadError || stars.saveError}</p>}
    {guide && upright && !compact
      ? <Guide embedded onPlay={onPlay} query={new URLSearchParams({ channel: item, category: '' })} client={client} />
      : <div ref={list} class="watch-rows" data-scroll="">
        <ChannelList client={client} watching={item} current={info} upright={upright} close={close} />
      </div>}
  </div>;
}
