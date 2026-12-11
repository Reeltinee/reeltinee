import { afterEach, describe, expect, it } from 'vitest';
import { json, routedFetch } from '../test/fakes';
import { clearLines, composeLog, installLogCapture, MAX_LINES, MAX_LOG_CHARS, recentLines, recordLine, redact, sendLog } from './sendLog';

afterEach(() => {
  clearLines();
  localStorage.clear();
});

// Made-up values that look like what a log may hold.
const PW = 'hunter' + '2';
const TOKEN = 'abcdefgh' + '12345678';

describe('redact', () => {
  const cases: [string, string][] = [
    [`Authorization: Bearer ${TOKEN}`, 'Authorization: [redacted]'],
    [`fetch with bearer ${TOKEN} ok`, 'fetch with bearer [redacted] ok'],
    ['Cookie: reeltinee_access=abc; reeltinee_refresh=def', 'Cookie: [redacted]'],
    ['X-Emby-Token: 0123456789abcdef', 'X-Emby-Token: [redacted]'],
    ['{"username":"ana","password":"p@ss w0rd"}', '{"username":"ana","password":"[redacted]"}'],
    ['{"refresh_token":"r1","access_token":"a1"}', '{"refresh_token":"[redacted]","access_token":"[redacted]"}'],
    ["apiKey: 'k-123'", "apiKey: '[redacted]'"],
    ['loading /api/v1/playback/t1/seg3.ts?sig=abc123&exp=99', 'loading /api/v1/playback/t1/seg3.ts?sig=[redacted]&exp=99'],
    ['GET https://tv.example.com/api/v1/playback/t1/index.m3u8?sig=abc&exp=1 404', 'GET https://tv.example.com/api/v1/playback/t1/index.m3u8?[redacted] 404'],
    [`http://ana:${PW}@iptv.example:8080/get.php`, 'http://[redacted]@iptv.example:8080/get.php'],
    [`http://iptv.example/live/ana/${PW}/1234.ts`, 'http://iptv.example/live/[redacted]/[redacted]/1234.ts'],
    ['token eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1In0.sig-nature_', 'token [redacted]'],
    ['agent kag_' + 'A'.repeat(43), 'agent [redacted]'],
    // Ordinary lines stay as they are.
    ['signal: aborted; tokens left 3', 'signal: aborted; tokens left 3'],
    ['key: ArrowDown pressed', 'key: ArrowDown pressed'],
    ['hls.js: level 2 loaded, 6 segments', 'hls.js: level 2 loaded, 6 segments'],
  ];
  it.each(cases)('%s', (input, want) => {
    expect(redact(input)).toBe(want);
  });
});

describe('log capture', () => {
  it('keeps console lines and uncaught errors, and still writes to the console', () => {
    const out: unknown[][] = [];
    const con = { debug: () => {}, log: (...a: unknown[]) => out.push(a), info: () => {}, warn: () => {}, error: () => {} } as unknown as Console;
    const win = new EventTarget() as unknown as Window;
    installLogCapture(con, win);
    con.log('player', { state: 'playing' });
    win.dispatchEvent(Object.assign(new Event('error'), { error: new Error('boom'), message: 'boom', filename: 'app.js', lineno: 1, colno: 2 }));
    win.dispatchEvent(Object.assign(new Event('unhandledrejection'), { reason: 'nope' }));
    expect(out).toEqual([['player', { state: 'playing' }]]);
    const texts = recentLines().map((l) => `${l.level} ${l.text}`);
    expect(texts[0]).toBe('log player {"state":"playing"}');
    expect(texts[1]).toMatch(/^error Uncaught Error: boom/);
    expect(texts[2]).toBe('error Unhandled rejection nope');
  });

  it('keeps only the newest lines', () => {
    for (let i = 0; i < MAX_LINES + 10; i++) recordLine('info', ['line ' + i]);
    expect(recentLines()).toHaveLength(MAX_LINES);
    expect(recentLines()[0]!.text).toBe('line 10');
  });
});

describe('composeLog', () => {
  it('writes the setup and the lines, redacted', () => {
    localStorage.setItem('reeltinee.prefs', '{"clock":"12h"}');
    localStorage.setItem('other.key', 'not ours');
    recordLine('warn', [`GET http://ana:${PW}@iptv.example/live/ana/${PW}/1.ts failed`]);
    const text = composeLog({ appVersion: '1.17.1', device: 'Chrome (web)' }, new Date('2026-12-10T12:00:00Z'));
    expect(text).toContain('Reeltinee log, 2026-12-10T12:00:00.000Z');
    expect(text).toContain('App: web 1.17.1');
    expect(text).toContain('Device: Chrome (web)');
    expect(text).toContain('Setting reeltinee.prefs: {"clock":"12h"}');
    expect(text).not.toContain('other.key');
    expect(text).toContain('WARN  GET http://[redacted]@iptv.example/live/[redacted]/[redacted]/1.ts failed');
    expect(text).not.toContain(PW);
  });

  it('leaves out the oldest lines past the cap', () => {
    for (let i = 0; i < MAX_LINES; i++) recordLine('info', [`${i} ` + 'x'.repeat(1000)]);
    const text = composeLog({ appVersion: '1', device: 'd' });
    expect(text.length).toBeLessThanOrEqual(MAX_LOG_CHARS);
    expect(text).toContain('older lines left out');
    expect(text).toContain(`${MAX_LINES - 1} xxx`);
    expect(text).toContain('App: web 1');
  });
});

describe('sendLog', () => {
  it('posts the redacted log and note', async () => {
    recordLine('error', [`Authorization: Bearer ${TOKEN}`]);
    const f = routedFetch({
      'POST /api/v1/diagnostics/logs': () => json(201, { id: 'l1', code: 'K7QM-4ZTX', created_at: '', expires_at: '' }),
    });
    const sent = await sendLog(f.client, { appVersion: '1.17.1', device: 'Chrome (web)' }, `  my password=${PW} `);
    expect(sent.code).toBe('K7QM-4ZTX');
    const body = f.calls[0]!.body as Record<string, string>;
    expect(body.platform).toBe('web');
    expect(body.app_version).toBe('1.17.1');
    expect(body.device).toBe('Chrome (web)');
    expect(body.note).toBe('my password=[redacted]');
    expect(body.log).toContain('Authorization: [redacted]');
    expect(body.log).not.toContain(TOKEN);
  });
});
