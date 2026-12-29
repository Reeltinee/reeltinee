// A person's favorite channels and the stars that change them, shared by the
// guide and Settings. A star changes the moment it is pressed and is saved
// behind it; a failed save puts back what the server last confirmed.

import { useCallback, useEffect, useMemo, useRef, useState } from 'preact/hooks';
import { api, type Client, errorMessage } from '../api/client';
import { setFavorite } from '../api/playback';
import type { Item, Page } from '../api/types';
import { LatestSave, useGet } from './hooks';

/** Favorite channels per request: the most one page of GET /favorites holds. */
const PAGE = 500;

export interface ChannelStars {
  /** Whether the favorites are known: until then no star can be shown or pressed. */
  ready: boolean;
  /**
   * The favorites to arrange or filter rows by; null until ready. A star
   * pressed since isn't in it until view changes, so the rows stay where
   * they are under the person's finger or focus.
   */
  arranged: ReadonlySet<string> | null;
  /** Whether the channel's star is on, with what was just pressed. */
  has: (ref: string) => boolean;
  /** Turns a channel's star on or off; name is what an error calls it. */
  star: (ref: string, on: boolean, name: string) => void;
  /** Why the favorites couldn't be read (just now: ones remembered from before may still show), and asking again. */
  loadError: string;
  retry: () => void;
  /** Why the last star went back. */
  saveError: string;
}

const channelRefs = (items: Item[] | undefined) => (items ?? []).filter((it) => it.kind === 'channel').map((it) => it.ref);

/** The person's channel stars. A new view (a filter picked, say) arranges by the stars as they are then. */
export function useChannelStars(client: Client = api, view = '', enabled = true): ChannelStars {
  const first = useGet<Page>(enabled ? '/favorites' : null, { kind: 'channel', limit: PAGE }, client);
  // Past the first page, the rest: nothing is ready until all of them are in.
  const [rest, setRest] = useState<{ of: Page; refs: string[] }>();
  const [restError, setRestError] = useState('');
  useEffect(() => {
    const page = first.data;
    setRestError('');
    if (!page?.next) return;
    const ac = new AbortController();
    (async () => {
      const refs: string[] = [];
      let cursor = page.next;
      while (cursor) {
        const p: Page = await client.get<Page>('/favorites', { query: { kind: 'channel', limit: PAGE, cursor }, signal: ac.signal });
        refs.push(...channelRefs(p.items));
        cursor = p.next;
      }
      if (!ac.signal.aborted) setRest({ of: page, refs });
    })().catch((e: unknown) => {
      if (!ac.signal.aborted) setRestError(errorMessage(e));
    });
    return () => ac.abort();
  }, [first.data, client]);

  const saved = useMemo(() => {
    const page = first.data;
    if (!page || (page.next && rest?.of !== page)) return null;
    return new Set([...channelRefs(page.items), ...(page.next ? rest!.refs : [])]);
  }, [first.data, rest]);

  // Stars pressed here, over what the server last said.
  const [pressed, setPressed] = useState<ReadonlyMap<string, boolean>>(new Map());
  const pressedNow = useRef(pressed);
  pressedNow.current = pressed;
  const [saveError, setSaveError] = useState('');
  const arranged = useMemo(() => {
    if (!saved) return null;
    const refs = new Set(saved);
    for (const [ref, on] of pressedNow.current) {
      if (on) refs.add(ref);
      else refs.delete(ref);
    }
    return refs;
  }, [saved, view]);

  // One save at a time for each channel, the newest star wins (LatestSave).
  const savers = useRef(new Map<string, LatestSave<boolean>>());
  const star = useCallback(
    (ref: string, on: boolean, name: string) => {
      const show = (v: boolean) => setPressed((m) => new Map(m).set(ref, v));
      show(on);
      setSaveError('');
      let saver = savers.current.get(ref);
      if (!saver) {
        // The first press here: what was shown before it is what the server has.
        saver = new LatestSave(
          !on,
          (v) => setFavorite(ref, v, client),
          (confirmed, e) => {
            show(confirmed);
            setSaveError(`The star for ${name} was not saved. ${errorMessage(e)}`);
          },
        );
        savers.current.set(ref, saver);
      }
      saver.want(on);
    },
    [client],
  );

  const has = (ref: string) => pressed.get(ref) ?? !!saved?.has(ref);
  // Said even when a remembered answer still shows: it may be out of date.
  const loadError = first.error || restError;
  return { ready: saved !== null, arranged, has, star, loadError, retry: first.reload, saveError };
}
