import { existsSync, readFileSync, statSync } from 'node:fs';
import { join, resolve } from 'node:path';
import type { IncomingMessage, ServerResponse } from 'node:http';
import type { Plugin } from 'vite';

/**
 * The server's playback fixtures (server/internal/playback/testdata/fixtures,
 * README.md there), served under /fx/<run>/<mode>/<file> as that README says:
 * Range answered, and a live mode's media playlist growing from three segments
 * by one every target duration, counted from the run's first request for it.
 */
export const fixturesDir = resolve(
  process.env.REELTINEE_PLAYBACK_FIXTURES ?? join(import.meta.dirname, '../../server/internal/playback/testdata/fixtures'),
);

export interface FixtureEntry {
  mode: string;
  summary: string;
  live: boolean;
  entry: string;
  segment_type: 'fmp4' | 'mpegts' | 'file';
  ticket: Record<string, unknown>;
  video: { codec: string; width?: number; height?: number };
  audio?: { codec: string; channels?: number; sample_rate?: number };
  duration_seconds: number;
  files: string[];
  probe?: string;
}

export function readManifest(): { modes: FixtureEntry[] } {
  return JSON.parse(readFileSync(join(fixturesDir, 'manifest.json'), 'utf8')) as { modes: FixtureEntry[] };
}

/** The Reeltinee engine, unpacked from its archive (webgpu/player-dist) as the image build does. */
export const engineDir = join(import.meta.dirname, '../public/webgpu');

const ENGINE_TYPES: Record<string, string> = {
  '.js': 'text/javascript',
  '.css': 'text/css',
  '.wasm': 'application/wasm',
  '.json': 'application/json',
};

const TYPES: Record<string, string> = {
  '.m3u8': 'application/vnd.apple.mpegurl',
  '.mp4': 'video/mp4',
  '.m4s': 'video/iso.segment',
  '.ts': 'video/mp2t',
  '.json': 'application/json',
};

/** A live media playlist cut to its first n segments (each a URI line and the tags before it). */
export function growing(text: string, n: number): string {
  const lines = text.split('\n');
  const first = lines.findIndex((l) => l.startsWith('#EXTINF'));
  if (first < 0) return text;
  // Tags between the header and the first #EXTINF belong to the header,
  // except per-segment ones (none are written before the first #EXTINF).
  const out = lines.slice(0, first);
  let segs = 0;
  let pending: string[] = [];
  for (const l of lines.slice(first)) {
    if (l === '' || l.startsWith('#EXT-X-ENDLIST')) continue;
    pending.push(l);
    if (!l.startsWith('#')) {
      if (segs === n) break;
      out.push(...pending);
      pending = [];
      segs++;
    }
  }
  return out.join('\n') + '\n';
}

export function fixturePlugin(): Plugin {
  const started = new Map<string, number>();
  return {
    name: 'reeltinee-playback-fixtures',
    configureServer(server) {
      server.middlewares.use((req: IncomingMessage, res: ServerResponse, next: () => void) => {
        // The engine's files as the server serves them: plain files, never
        // modules Vite transforms (its dev server refuses a public file's import).
        const w = /^\/webgpu\/([\w./-]+)$/.exec((req.url ?? '').split('?')[0] ?? '');
        if (w && !w[1]!.includes('..')) {
          const file = join(engineDir, w[1]!);
          if (!existsSync(file) || !statSync(file).isFile()) {
            res.statusCode = 404;
            return res.end();
          }
          const ext = file.slice(file.lastIndexOf('.'));
          res.setHeader('Content-Type', ENGINE_TYPES[ext] ?? 'application/octet-stream');
          return res.end(readFileSync(file));
        }
        const m = /^\/fx\/([\w-]+)\/([\w-]+)\/([\w.-]+)$/.exec((req.url ?? '').split('?')[0] ?? '');
        if (!m) return next();
        const [, run, mode, asked] = m as unknown as [string, string, string, string];
        const entry = readManifest().modes.find((e) => e.mode === mode);
        // probe_url, with the kind the engine adds: the server's ffprobe answer.
        const kind = new URL(req.url ?? '', 'http://x').searchParams.get('kind');
        const name = entry?.probe && asked === entry.probe && kind ? `${entry.probe}-${kind}.json` : asked;
        const path = join(fixturesDir, mode, name);
        if (!entry || !entry.files.includes(name)) {
          res.statusCode = 404;
          return res.end();
        }
        const ext = name.slice(name.lastIndexOf('.'));
        let body: Buffer = readFileSync(path);
        if (ext === '.m3u8' && entry.live && body.toString().includes('#EXTINF')) {
          const key = run + '/' + mode + '/' + name;
          const t0 = started.get(key) ?? Date.now();
          started.set(key, t0);
          const target = Number(/#EXT-X-TARGETDURATION:(\d+)/.exec(body.toString())?.[1] ?? '1');
          const n = 3 + Math.floor((Date.now() - t0) / 1000 / target);
          body = Buffer.from(growing(body.toString(), n));
        }
        res.setHeader('Content-Type', TYPES[ext] ?? 'application/octet-stream');
        res.setHeader('Accept-Ranges', 'bytes');
        res.setHeader('Cache-Control', 'no-cache');
        const range = /^bytes=(\d+)-(\d*)$/.exec(req.headers.range ?? '');
        if (range && ext !== '.m3u8') {
          const size = statSync(path).size;
          const a = Number(range[1]);
          const b = Math.min(range[2] ? Number(range[2]) : size - 1, size - 1);
          if (a >= size) {
            res.statusCode = 416;
            res.setHeader('Content-Range', `bytes */${size}`);
            return res.end();
          }
          res.statusCode = 206;
          res.setHeader('Content-Range', `bytes ${a}-${b}/${size}`);
          body = body.subarray(a, b + 1);
        }
        res.setHeader('Content-Length', String(body.length));
        res.end(req.method === 'HEAD' ? undefined : body);
      });
    },
  };
}
