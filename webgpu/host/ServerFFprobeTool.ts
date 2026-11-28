// Stands in for the sandbox's ffmpeg.wasm tool (the build aliases its ./FFmpegTool here): Reeltinee's server runs
// ffprobe on the live session's newest segment, or on the movie's or episode's file, so the page loads no ffmpeg.wasm.
import type { FFmpegTool } from 'sandbox/session/FFmpegTool';

let probeEndpoint: string | null = null;

/** Sets the server endpoint that probes the current live session or file, before the session opens media. */
export function setProbeEndpoint(endpoint: string): void {
    probeEndpoint = endpoint;
}

/** The session asks for the streams, then for the first video frame; the server knows both requests by name. */
function probeKind(options: readonly string[]): 'frame' | 'streams' {
    return options.includes('-show_frames') ? 'frame' : 'streams';
}

export function createFFmpegTool(): FFmpegTool {
    return {
        convertSubtitleToWebVTT: (): Promise<string> => Promise.reject(new Error('Subtitles are not converted in Reeltinee')),
        probe: async (_file: File, options: readonly string[]): Promise<string> => {
            if (probeEndpoint === null) {
                throw new Error('No probe endpoint is set');
            }
            const url = new URL(probeEndpoint, window.location.href);
            url.searchParams.set('kind', probeKind(options));
            const response = await fetch(url, { cache: 'no-store', credentials: 'same-origin' });
            if (!response.ok) {
                throw new Error(`probe: HTTP ${response.status}`);
            }
            return response.text();
        }
    };
}

export type { FFmpegTool };
