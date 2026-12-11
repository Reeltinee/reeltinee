// Send Log (Settings, About): the app's setup and recent log, sent to the
// member's own server when they ask (POST /diagnostics/logs), so an admin
// can see what went wrong on a device nobody can attach a console to.
//
// installLogCapture keeps the console's last lines, uncaught errors and
// rejected promises in memory (never in storage). composeLog writes the
// setup and those lines as text and redacts it here, before it leaves the
// device: tokens, signed URLs' signatures, passwords, credentials in URLs
// and Xtream paths. The server redacts once more as it stores the log.

import type { Client } from '../api/client';

/** How many lines are kept, and how long one may be. */
export const MAX_LINES = 1000;
export const MAX_LINE = 2000;
/** The most a sent log may be; the server refuses over 512 KiB. Older lines go first. */
export const MAX_LOG_CHARS = 400_000;

export interface LogLine {
  at: number;
  level: 'debug' | 'log' | 'info' | 'warn' | 'error';
  text: string;
}

const lines: LogLine[] = [];

/** Keeps a line, the oldest going once MAX_LINES are kept. */
export function recordLine(level: LogLine['level'], args: unknown[], at = Date.now()): void {
  let text = args.map(show).join(' ');
  if (text.length > MAX_LINE) text = text.slice(0, MAX_LINE) + ' […]';
  lines.push({ at, level, text });
  if (lines.length > MAX_LINES) lines.splice(0, lines.length - MAX_LINES);
}

/** The lines kept, oldest first. */
export function recentLines(): readonly LogLine[] {
  return lines;
}

/** Forgets the lines kept (tests). */
export function clearLines(): void {
  lines.length = 0;
}

function show(v: unknown): string {
  if (typeof v === 'string') return v;
  if (v instanceof Error) return `${v.name}: ${v.message}${v.stack ? '\n' + v.stack : ''}`;
  if (v === undefined) return 'undefined';
  try {
    return JSON.stringify(v) ?? String(v);
  } catch {
    return String(v);
  }
}

let installed = false;

/** Keeps a copy of what goes to the console, and uncaught errors, from now on. Once per page. */
export function installLogCapture(con: Console = console, win: Window = window): void {
  if (installed) return;
  installed = true;
  for (const level of ['debug', 'log', 'info', 'warn', 'error'] as const) {
    const orig = con[level].bind(con);
    con[level] = (...args: unknown[]) => {
      try {
        recordLine(level, args);
      } catch {
        // Never let keeping a line break the console.
      }
      orig(...args);
    };
  }
  win.addEventListener('error', (e) => {
    recordLine('error', ['Uncaught', e.error ?? e.message, e.filename ? `${e.filename}:${e.lineno}:${e.colno}` : '']);
  });
  win.addEventListener('unhandledrejection', (e) => {
    recordLine('error', ['Unhandled rejection', e.reason]);
  });
}

// What redact takes out. Each keeps what says what it was and replaces the value.
const R = '[redacted]';
const PATTERNS: [RegExp, string | ((...m: string[]) => string)][] = [
  // Headers: Authorization, Cookie and the media servers' token headers, to the end of the line.
  [/\b(authorization|proxy-authorization|cookie|set-cookie|x-api-key|x-emby-token|x-plex-token|x-mediabrowser-token)(\s*[:=]\s*)("?)[^"\r\n]+/gi, `$1$2$3${R}`],
  [/\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}/gi, `$1 ${R}`],
  // A JSON Web Token and an agent token.
  [/\beyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]*/g, R],
  [/\bkag_[A-Za-z0-9_-]{20,}/g, R],
  // Credentials in a URL: user:password@host.
  [/\b([a-z][a-z0-9+.-]*:\/\/)[^\s/?#@"']+@/gi, `$1${R}@`],
  // Xtream's /live/USER/PASS/1.ts (and movie, series, timeshift).
  [/\/(live|movie|series|timeshift)\/[^\s/?#"']+\/[^\s/?#"']+\//gi, `/$1/${R}/${R}/`],
  // A full URL's query (a signed URL's signature and expiry, an API key).
  [/\b(https?:\/\/[^\s?#"'<>]+)\?[^\s#"'<>]*/gi, `$1?${R}`],
  // password: x, "token": "x", sig=x and their kin, anywhere else (a relative URL's query, JSON).
  [
    /("?)\b([a-z0-9_-]*(?:password|passwd|secret|token|api[_-]?key|apikey|signature|credential)[a-z0-9_-]*|sig|pass|pwd)("?\s*[:=]\s*)("(?:[^"\\]|\\.)*"|'[^']*'|[^\s,;&}\]"'[][^\s,;&}\]"']*)/gi,
    (_m, q1: string, key: string, sep: string, v: string) => q1 + key + sep + (v.startsWith('"') ? `"${R}"` : v.startsWith("'") ? `'${R}'` : R),
  ],
];

/** text with what looks like a token, a password or a credential in a URL taken out. */
export function redact(text: string): string {
  let out = text;
  for (const [re, by] of PATTERNS) out = out.replace(re, by as string);
  return out;
}

export interface LogSetup {
  /** The app's version (the web app's is its server's). */
  appVersion: string;
  /** What the app calls the device. */
  device: string;
  /** Anything else worth knowing, one line each. */
  extra?: Record<string, string | number | boolean | undefined>;
}

/** The device's setup as lines of "name: value". */
export function setupLines(setup: LogSetup, win: Window = window): string[] {
  const nav = win.navigator;
  const out: Record<string, string | number | boolean | undefined> = {
    App: `web ${setup.appVersion}`,
    Device: setup.device,
    'User agent': nav.userAgent,
    Language: nav.language,
    'Time zone': Intl.DateTimeFormat().resolvedOptions().timeZone,
    Screen: `${win.screen?.width ?? 0}x${win.screen?.height ?? 0} @${win.devicePixelRatio ?? 1}x, window ${win.innerWidth}x${win.innerHeight}`,
    'Installed (home screen)': win.matchMedia?.('(display-mode: standalone)').matches ?? false,
    Online: nav.onLine,
    Page: win.location.pathname,
    WebGPU: 'gpu' in nav,
    ...setup.extra,
  };
  const lines = Object.entries(out)
    .filter(([, v]) => v !== undefined && v !== '')
    .map(([k, v]) => `${k}: ${String(v)}`);
  // This device's settings: Reeltinee's keys in local storage.
  try {
    const keys = Object.keys(win.localStorage)
      .filter((k) => k.startsWith('reeltinee.'))
      .sort();
    for (const k of keys) {
      const v = win.localStorage.getItem(k) ?? '';
      lines.push(`Setting ${k}: ${v.length > 300 ? v.slice(0, 300) + ' […]' : v}`);
    }
  } catch {
    // Storage blocked: no settings.
  }
  return lines;
}

/** The text sent: the setup, then the recent lines, redacted, its oldest lines left out past MAX_LOG_CHARS. */
export function composeLog(setup: LogSetup, now = new Date(), win: Window = window): string {
  const head = [`Reeltinee log, ${now.toISOString()}`, ...setupLines(setup, win), '', `Recent log (${lines.length} lines):`].join('\n');
  const body = lines.map((l) => `${new Date(l.at).toISOString()} ${l.level.toUpperCase().padEnd(5)} ${l.text}`);
  let text = redact(head + '\n' + body.join('\n'));
  if (text.length > MAX_LOG_CHARS) {
    const h = redact(head);
    const room = MAX_LOG_CHARS - h.length - 40;
    const tail = redact(body.join('\n'));
    text = h + '\n[… older lines left out …]\n' + tail.slice(Math.max(0, tail.length - room));
  }
  return text;
}

/** POST /diagnostics/logs's answer. */
export interface LogSent {
  id: string;
  /** The code to quote, XXXX-XXXX. */
  code: string;
  created_at: string;
  expires_at: string;
}

/** Sends the log; resolves to its code. */
export function sendLog(client: Client, setup: LogSetup, note: string): Promise<LogSent> {
  return client.post<LogSent>('/diagnostics/logs', {
    platform: 'web',
    device: setup.device,
    app_version: setup.appVersion,
    note: redact(note.trim()).slice(0, 1000),
    log: composeLog(setup),
  });
}
