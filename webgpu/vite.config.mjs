// Builds Reeltinee's host for the WebGPU player engine into $OUT_DIR (build.sh runs it with the engine's vite).
// ENGINE_DIR is an engine checkout with engine.patch applied; the host uses its sandbox session, whose
// ffmpeg.wasm tool is replaced by host/ServerFFprobeTool.ts.
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const ENGINE = process.env.ENGINE_DIR;
const OUT_DIR = process.env.OUT_DIR;
if (!ENGINE || !OUT_DIR) {
    throw new Error('Set ENGINE_DIR (the engine checkout) and OUT_DIR');
}
const HOST = path.dirname(fileURLToPath(import.meta.url));

export default {
    publicDir: false,
    resolve: {
        alias: [
            { find: /^\.\/FFmpegTool$/, replacement: path.join(HOST, 'host/ServerFFprobeTool.ts') },
            { find: /^webgpu-player\//, replacement: `${ENGINE}/src/` },
            { find: /^sandbox\//, replacement: `${ENGINE}/sandbox/src/` },
            { find: /^mediabunny$/, replacement: `${ENGINE}/vendor/mediabunny` }
        ]
    },
    root: HOST,
    build: {
        emptyOutDir: true,
        lib: {
            entry: path.join(HOST, 'host/main.ts'),
            cssFileName: 'reeltinee-webgpu',
            fileName: () => 'reeltinee-webgpu.js',
            formats: [ 'es' ]
        },
        outDir: OUT_DIR
    },
    worker: { format: 'es' }
};
