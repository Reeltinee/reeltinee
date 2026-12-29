import { BackIcon } from './Icons';
import { useTextScale } from '../lib/useWide';
import { playbackSentence } from '../lib/player';

export function ChannelTrouble({ channel, message, retry, close, channels, inactive }: {
  channel: string; message: string; retry: () => void; close: () => void;
  channels?: () => void; inactive: boolean;
}) {
  const { unit, scale } = useTextScale();
  const plain = scale >= 1.75;
  return <div class="channel-trouble" inert={inactive}>
    <span ref={unit} aria-hidden="true" class="absolute invisible w-4" />
    <button type="button" class="trouble-close" onClick={close} aria-label="Close player"><BackIcon /></button>
    <div class="trouble-scene">
      {!plain && <img src="/brand/cat-retry.webp" alt="" width="2100" height="1260" />}
      <div role="alert" class="trouble-reason">
        <h1 class="display">{channel || 'This channel'} isn't playing</h1>
        <p>{playbackSentence(message)}</p>
      </div>
      <div class="trouble-actions">
        <button type="button" data-retry="" onClick={retry}>Retry</button>
        {channels && <button type="button" onClick={channels}>Other channels</button>}
      </div>
    </div>
  </div>;
}
