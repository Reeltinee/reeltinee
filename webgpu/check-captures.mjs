// Reads synthetic clips of live channels' raw ingest (server/internal/playback/testdata/live-captures) with the
// engine's built Mediabunny, as the engine opens a live segment, and fails unless each gives a decoder configuration
// for its video and audio and a first key packet.
//
// Usage: node webgpu/check-captures.mjs <vendor/mediabunny> [<captures dir>]
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL, fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const [ mediabunnyDir, capturesDir = path.join(here, '../server/internal/playback/testdata/live-captures') ] = process.argv.slice(2);
const mb = await import(pathToFileURL(path.join(mediabunnyDir, 'dist/modules/src/index.js')).href);

// What each capture must give: its video codec string, and its audio codec string as the engine sees it
const expected = {
    // SPS, PPS, AUD, SEI, IDR: the parameter sets ahead of the delimiter
    'h264-ps-before-aud.ts': { video: 'avc1.640028', audio: 'mp4a.40.2' },
    // ADTS headers that say AAC Main at 24 kHz, as live channels' HE-AAC does: given as AAC-LC, since WebCodecs has no
    // string for Main and its decoder reads each ADTS header itself (webgpu/mediabunny.patch)
    'aac-main-24k.ts': { video: 'avc1.64002a', audio: 'mp4a.40.2' },
    // MP3 in QuickTime under the ".mp3" sample entry, as FFmpeg's mov muxer writes it (webgpu/mediabunny.patch)
    'mp3-in-mov.mov': { video: 'avc1.64000a', audio: 'mp3' }
};

let failed = false;
for (const [ name, want ] of Object.entries(expected)) {
    const input = new mb.Input({ source: new mb.BufferSource(fs.readFileSync(path.join(capturesDir, name))), formats: mb.ALL_FORMATS });
    try {
        const video = await input.getPrimaryVideoTrack();
        const audio = await input.getPrimaryAudioTrack();
        const videoConfig = await video?.getDecoderConfig();
        const audioConfig = await audio?.getDecoderConfig();
        const first = video && await new mb.PacketReader(video).getFirst();
        const got = { video: videoConfig?.codec, audio: audioConfig?.codec };
        if (got.video !== want.video || got.audio !== want.audio || first?.type !== 'key') {
            throw new Error(`video ${got.video}, first packet ${first?.type ?? 'none'}, audio ${got.audio}; `
                + `want ${want.video}, a key packet, ${want.audio}`);
        }
        console.log(`${name}: ${got.video}, ${got.audio}`);
    } catch (error) {
        failed = true;
        console.error(`${name}: ${error instanceof Error ? error.message : error}`);
    } finally {
        input.dispose();
    }
}
process.exit(failed ? 1 : 0);
