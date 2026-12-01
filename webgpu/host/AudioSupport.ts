// What the engine decodes beyond the server's table of what it plays (server/internal/playback/newplayer.go), which
// depends on the browser: the page sends it with a raw ticket's request (raw_audio).
//
// HE-AAC (v1 and v2) and AAC whose ADTS headers say Main decode through the browser's WebCodecs AudioDecoder, as AAC-LC
// does: Mediabunny gives ADTS audio the codec string mp4a.40.2 with no description (webgpu/mediabunny.patch), and the
// decoder reads each ADTS header itself. Whether this browser's decoder does SBR and PS is found by decoding one frame.

// One ADTS frame of HE-AAC v2 (SBR and PS) whose header says AAC Main, at a 24 kHz mono core, as live channels send
// HE-AAC: the first frame of a quiet two-tone stereo signal at 48 kHz, made with the FDK AAC encoder at 24 kb/s, its
// profile bits then rewritten to Main. A decoder that does SBR and PS gives 2048 stereo samples at 48 kHz.
const HE_AAC_V2_MAIN_FRAME = '//EYQBACgAFAIoCjbu8AAQAAAAAAAEqAAAb1YQpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpa'
    + 'WlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWlpaWl4=';
const PROBE_TIMEOUT_MILLISECONDS = 2_000;

/** What raw_audio names: HE-AAC v1 and v2 (with explicit or implicit signaling), and AAC whose ADTS headers say Main */
export const HE_AAC = 'he-aac';

let probed: Promise<string[]> | null = null;

/** The audio, beyond the server's table, the engine decodes in this browser; probed once per page. */
export function rawAudio(): Promise<string[]> {
    probed ??= probeHEAAC().then((decodes: boolean): string[] => decodes ? [ HE_AAC ] : []);
    return probed;
}

/**
 * Whether WebCodecs decodes HE-AAC v2 from ADTS that says Main, and accepts the explicit HE-AAC codec strings MP4 and
 * Matroska files give. One deadline holds the whole probe, the capability queries as well as the decode: a raw ticket
 * waits for it, so a query that never answers counts as no (and a decoder it opened is closed).
 */
export function probeHEAAC(timeoutMilliseconds: number = PROBE_TIMEOUT_MILLISECONDS): Promise<boolean> {
    if (typeof AudioDecoder === 'undefined' || typeof EncodedAudioChunk === 'undefined') {
        return Promise.resolve(false);
    }
    return new Promise<boolean>((resolve: (decodes: boolean) => void): void => {
        let decoder: AudioDecoder | null = null;
        let decodes = false;
        let done = false;
        const finish = (): void => {
            if (done) {
                return;
            }
            done = true;
            window.clearTimeout(timer);
            if (decoder && decoder.state !== 'closed') {
                decoder.close();
            }
            resolve(decodes);
        };
        const timer = window.setTimeout(finish, timeoutMilliseconds);
        const probe = async (): Promise<void> => {
            for (const codec of [ 'mp4a.40.5', 'mp4a.40.29' ]) {
                const { supported } = await AudioDecoder.isConfigSupported({ codec, numberOfChannels: 2, sampleRate: 48_000 });
                if (done || !supported) {
                    return;
                }
            }
            decoder = new AudioDecoder({
                output: (data: AudioData): void => {
                    // The core is 24 kHz mono: SBR doubles the rate and PS makes it stereo
                    decodes = data.sampleRate === 48_000 && data.numberOfChannels === 2 && data.numberOfFrames === 2048;
                    data.close();
                },
                error: finish
            });
            // As Mediabunny configures ADTS audio: AAC-LC's string, no description
            decoder.configure({ codec: 'mp4a.40.2', numberOfChannels: 1, sampleRate: 24_000 });
            const frame = Uint8Array.from(atob(HE_AAC_V2_MAIN_FRAME), (c: string): number => c.charCodeAt(0));
            decoder.decode(new EncodedAudioChunk({ type: 'key', timestamp: 0, data: frame }));
            await decoder.flush();
        };
        // An unsupported config, a failed decode or a thrown query all end it, with what the decode gave so far
        probe().then(finish, finish);
    });
}
