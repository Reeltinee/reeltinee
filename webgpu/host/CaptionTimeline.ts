// The closed captions the engine read, shown as the session's clock reaches them (host/main.ts). It has no engine
// imports, so host.test.ts covers it.

// How far behind the clock caption events are kept, in microseconds (a seek back further reads them again)
export const CAPTION_HISTORY_MICROSECONDS = 120_000_000;

/** A batch of caption events, as the session hands them over (sandbox's SandboxClosedCaptions). */
export type CaptionBatch = Readonly<{
    events: readonly Readonly<{ text: string, timeMicroseconds: number }>[]
    /** Where the scan that posted it starts: what an earlier scan posted from there on no longer holds */
    fromMicroseconds: number | null
}>;

/** The closed captions the engine read, which it shows as the session's clock reaches them. */
export type CaptionTimeline = Readonly<{
    add: (captions: CaptionBatch) => void
    /** Forgets every event, as a live rejoin starts a new clock and a seek a new scan */
    clear: () => void
    /** Matches the text shown to the clock; the timer calls it */
    tick: () => void
    stop: () => void
}>;

/**
 * Keeps the closed caption events in time order and calls onCaptions with the text of the latest one the clock has
 * reached, each time it changes. A batch that starts a new scan replaces the events from its start on. Events more than
 * CAPTION_HISTORY_MICROSECONDS behind the clock go, all but the last at or before that cutoff, which still says what
 * showed from then on.
 */
export function createCaptionTimeline(
    clock: () => number,
    onCaptions: (text: string) => void,
    tickMilliseconds: number
): CaptionTimeline {
    let events: { text: string, time: number }[] = [];
    let shown = '';
    const tick = (): void => {
        const now = clock();
        const cutoff = now - CAPTION_HISTORY_MICROSECONDS;
        let index = events.length - 1;
        while (index >= 0 && events[index]!.time > now) {
            index -= 1;
        }
        const text = index >= 0 ? events[index]!.text : '';
        // The baseline: the last event at or before the cutoff (the one shown, or before it)
        let base = index;
        while (base > 0 && events[base]!.time > cutoff) {
            base -= 1;
        }
        if (base > 0) {
            events = events.slice(base);
        }
        if (text !== shown) {
            shown = text;
            onCaptions(text);
        }
    };
    const timer = window.setInterval(tick, tickMilliseconds);
    return {
        add: ({ events: added, fromMicroseconds }: CaptionBatch): void => {
            if (fromMicroseconds !== null) {
                events = events.filter((event): boolean => event.time < fromMicroseconds);
            }
            for (const { text, timeMicroseconds } of added) {
                let index = events.length;
                while (index > 0 && events[index - 1]!.time > timeMicroseconds) {
                    index -= 1;
                }
                events.splice(index, 0, { text, time: timeMicroseconds });
            }
        },
        clear: (): void => {
            events = [];
        },
        tick,
        stop: (): void => {
            window.clearInterval(timer);
        }
    };
}
