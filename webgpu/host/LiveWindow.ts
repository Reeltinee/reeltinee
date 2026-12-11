// The stretch of a live raw playlist the player can seek in, in the player's own time. The engine's clock starts at 0 on
// the oldest segment listed when it opened the playlist; segments are named by their media sequence number, so each read
// of the playlist extends a map from sequence number to where that segment starts on the player's clock. The window is
// the listed segments that map: from the oldest still listed (a little after it, before the server drops it) to the
// newest's end, plus the time since the playlist was read.

/** How far after the oldest listed segment's start the window starts: the server drops it within a segment or two. */
export const LIVE_WINDOW_START_GUARD_SECONDS = 8;

export type LiveWindowSeconds = Readonly<{ start: number; end: number }>;

export type LivePlaylist = Readonly<{
    /** The first listed segment's media sequence number */
    sequence: number
    /** Each listed segment's duration, in seconds */
    durations: readonly number[]
    /** The longest a segment may last (#EXT-X-TARGETDURATION), in seconds */
    targetDuration: number
    ended: boolean
}>;

/** Reads what the window needs from a media playlist. */
export function parseLivePlaylist(text: string): LivePlaylist {
    const sequence = Number(/#EXT-X-MEDIA-SEQUENCE:(\d+)/.exec(text)?.[1] ?? 0);
    const durations = [ ...text.matchAll(/#EXTINF:([\d.]+)/g) ].map((match: RegExpMatchArray): number => Number(match[1]));
    const targetDuration = Number(/#EXT-X-TARGETDURATION:([\d.]+)/.exec(text)?.[1] ?? 1) || 1;
    return { durations, ended: text.includes('#EXT-X-ENDLIST'), sequence, targetDuration };
}

export type LiveWindow = Readonly<{
    /** Takes a read of the playlist at readAt (milliseconds, the clock now() uses) */
    read: (playlist: LivePlaylist, readAt: number) => void
    /**
     * The window at now, where the newest end stands edgeOffset seconds short of the newest segment's end: null before
     * the first read
     */
    get: (now: number, edgeOffset: number) => LiveWindowSeconds | null
    /** Where a segment starts on the player's clock, by its media sequence number; null for one never read */
    startOf: (sequence: number) => number | null
    /**
     * Whether any segment listed at the first read is still listed. Once the server has dropped them all (the session
     * is older than the window), the engine's own seek no longer lands (it reads nothing older and waits, or reads a
     * dropped segment), so a seek opens the playlist again instead.
     */
    firstReadListed: () => boolean
}>;

/**
 * Starts a window whose first read's first segment starts at originSeconds on the player's clock (0: the engine opened
 * the playlist at that segment).
 */
export function createLiveWindow(originSeconds = 0): LiveWindow {
    // Where each known segment starts on the player's clock, by sequence number, and its duration
    const starts = new Map<number, number>();
    const durations = new Map<number, number>();
    let latest: { first: number; last: number; readAt: number; targetDuration: number } | null = null;
    // The newest segment listed at the first read
    let firstReadLast: number | null = null;

    return {
        read: (playlist: LivePlaylist, readAt: number): void => {
            const { sequence } = playlist;
            if (playlist.durations.length === 0) {
                return;
            }
            if (starts.size === 0) {
                starts.set(sequence, originSeconds);
                firstReadLast = sequence + playlist.durations.length - 1;
            }
            // A read whose segments are all past the known ones (a gap longer than the window) can't be placed
            if (!starts.has(sequence) && !starts.has(sequence - 1)) {
                return;
            }
            playlist.durations.forEach((duration: number, index: number): void => {
                const number = sequence + index;
                if (!starts.has(number)) {
                    const previous = number - 1;
                    starts.set(number, (starts.get(previous) ?? 0) + (durations.get(previous) ?? 0));
                }
                durations.set(number, duration);
            });
            latest = { first: sequence, last: sequence + playlist.durations.length - 1, readAt, targetDuration: playlist.targetDuration };
        },
        get: (now: number, edgeOffset: number): LiveWindowSeconds | null => {
            if (!latest) {
                return null;
            }
            const newestEnd = (starts.get(latest.last) ?? 0) + (durations.get(latest.last) ?? 0);
            // New segments come every target duration: between reads the edge moves on with the clock, for a little while
            const sinceRead = Math.max(0, Math.min((now - latest.readAt) / 1000, latest.targetDuration * 6));
            const end = Math.max(0, newestEnd + sinceRead - edgeOffset);
            const start = Math.min(end, (starts.get(latest.first) ?? 0) + LIVE_WINDOW_START_GUARD_SECONDS);
            return { end, start };
        },
        startOf: (sequence: number): number | null => starts.get(sequence) ?? null,
        firstReadListed: (): boolean => latest !== null && firstReadLast !== null && latest.first <= firstReadLast
    };
}
