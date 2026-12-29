import { canAdmin } from '../../lib/profiles';
// About: this server's name and version, a link to the help pages on the
// project's website, the credits the skip-time databases' license asks
// for, and Send Log, which sends this
// device's setup and recent log to the server (lib/sendLog.ts) when the
// member asks, and shows a short code for them to quote. Admins also see
// the logs members sent, to read, download or delete.

import { useState } from 'preact/hooks';
import { api, deviceName, url, type Client } from '../../api/client';
import type { ServerInfo } from '../../api/types';
import { APP_NAME, HELP_URL } from '../../brand/theme';
import { BTN_DANGER, BTN_PRIMARY, BTN_SMALL, ErrorBox, Field, INPUT, LINK, SECTION, SECTION_TITLE } from '../../components/ui';
import { bytes, when } from '../../lib/format';
import { useGet } from '../../lib/hooks';
import { useSession } from '../../lib/session';
import { sendLog, type LogSent } from '../../lib/sendLog';
import { AdminError } from './common';

/** GET /admin/diagnostics/logs's entries. */
export interface SentLog {
  id: string;
  code: string;
  user_id: string;
  username: string;
  platform: 'web' | 'ios' | 'tvos' | 'android';
  device: string;
  app_version: string;
  note: string;
  bytes: number;
  created_at: string;
  expires_at: string;
}

const PLATFORMS: Record<SentLog['platform'], string> = { web: 'Web', ios: 'iPhone/iPad', tvos: 'Apple TV', android: 'Android' };

export function AboutSection({ client = api }: { client?: Client }) {
  const { me } = useSession();
  const serverQ = useGet<ServerInfo>('/server', undefined, client);
  const version = serverQ.data?.version ?? '';
  return (
    <div id="about">
      <section class={SECTION} aria-labelledby="about-title">
        <h2 id="about-title" class={SECTION_TITLE}>
          {APP_NAME}
        </h2>
        <dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-sm">
          <dt class="text-gray-400">Server</dt>
          <dd>{serverQ.data?.name || '…'}</dd>
          <dt class="text-gray-400">Version</dt>
          <dd>{version || '…'}</dd>
          <dt class="text-gray-400">This device</dt>
          <dd>{deviceName()}</dd>
        </dl>
      </section>
      <section class={SECTION} aria-labelledby="help-title">
        <h2 id="help-title" class={SECTION_TITLE}>
          Help
        </h2>
        <p class="text-sm text-gray-300 mb-2">Short answers about signing in, live TV, picture and sound, kids profiles and privacy, with the steps for each device.</p>
        <a class={LINK} href={HELP_URL} target="_blank" rel="noopener noreferrer">
          Open {APP_NAME} help
        </a>
      </section>
      <section class={SECTION} aria-labelledby="data-title">
        <h2 id="data-title" class={SECTION_TITLE}>
          Data sources
        </h2>
        <p class="text-sm text-gray-300 mb-2">
          Where the library has no intro or credits markers, skip buttons can come from community skip-time databases. The server asks them; this device never
          does.
        </p>
        <ul class="text-sm text-gray-300 list-disc pl-5 space-y-1">
          <li>
            Contains data from IntroDB (
            <a class={LINK} href="https://introdb.app" target="_blank" rel="noopener noreferrer">
              introdb.app
            </a>
            ), available under the{' '}
            <a class={LINK} href="https://opendatacommons.org/licenses/odbl/1-0/" target="_blank" rel="noopener noreferrer">
              ODbL
            </a>
            .
          </li>
          <li>
            Contains data from SkipDB (
            <a class={LINK} href="https://skipdb.tv" target="_blank" rel="noopener noreferrer">
              skipdb.tv
            </a>
            ), available under the{' '}
            <a class={LINK} href="https://opendatacommons.org/licenses/odbl/1-0/" target="_blank" rel="noopener noreferrer">
              ODbL
            </a>
            .
          </li>
        </ul>
      </section>
      <SendLogSection client={client} version={version} />
      {canAdmin(me) && <SentLogsSection client={client} />}
    </div>
  );
}

function SendLogSection({ client, version }: { client: Client; version: string }) {
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const [sent, setSent] = useState<LogSent | null>(null);
  const [err, setErr] = useState<unknown>(null);

  async function send(e: Event) {
    e.preventDefault();
    setBusy(true);
    setErr(null);
    try {
      setSent(await sendLog(client, { appVersion: version, device: deviceName() }, note));
      setNote('');
    } catch (x) {
      setErr(x);
    } finally {
      setBusy(false);
    }
  }

  return (
    <section class={SECTION} aria-labelledby="send-log-title">
      <h2 id="send-log-title" class={SECTION_TITLE}>
        Send Log
      </h2>
      <p class="text-sm text-gray-300 mb-3">
        Something not working? Send this device's setup and recent log to your server, then tell your server's admin the code it shows. It goes only to
        your own server. Passwords, tokens and sign-in links are taken out first.
      </p>
      {sent && (
        <div class="rounded-lg border border-white/15 bg-white/5 p-4 mb-4" role="status">
          <p class="text-sm text-gray-300">Sent. Your code:</p>
          <p class="font-mono text-3xl font-bold tracking-widest my-1" data-testid="log-code">
            {sent.code}
          </p>
          <p class="text-xs text-gray-400">Your admin can read it until {when(sent.expires_at)}.</p>
        </div>
      )}
      {!!err && <ErrorBox class="mb-3">{errorText(err)}</ErrorBox>}
      <form onSubmit={send} class="grid gap-3">
        <Field label="What happened? (optional)" htmlFor="send-log-note">
          <textarea
            id="send-log-note"
            class={INPUT + ' min-h-20'}
            maxLength={1000}
            value={note}
            onInput={(e) => setNote((e.target as HTMLTextAreaElement).value)}
          />
        </Field>
        <div>
          <button type="submit" class={BTN_PRIMARY} disabled={busy}>
            {busy ? 'Sending…' : 'Send Log'}
          </button>
        </div>
      </form>
    </section>
  );
}

function errorText(err: unknown): string {
  const status = (err as { status?: number })?.status;
  if (status === 429) return "You've sent a few logs just now. Try again in a few minutes.";
  if (status === 404) return "This server can't take logs yet. It needs a newer version.";
  return (err as { message?: string })?.message || "The log couldn't be sent. Try again in a moment.";
}

function SentLogsSection({ client }: { client: Client }) {
  const q = useGet<{ logs: SentLog[] }>('/admin/diagnostics/logs', undefined, client, { fresh: true });
  const [find, setFind] = useState('');
  const [err, setErr] = useState<unknown>(null);
  const wanted = find.replace(/[\s-]/g, '').toUpperCase();
  const logs = (q.data?.logs ?? []).filter((l) => !wanted || l.code.replace('-', '').includes(wanted));

  async function remove(l: SentLog) {
    setErr(null);
    try {
      await client.delete(`/admin/diagnostics/logs/${l.id}`);
      q.reload(true);
    } catch (x) {
      setErr(x);
    }
  }

  return (
    <section class={SECTION} aria-labelledby="sent-logs-title">
      <h2 id="sent-logs-title" class={SECTION_TITLE}>
        Sent logs
      </h2>
      <p class="text-sm text-gray-400 mb-3">Logs members sent from their apps, newest first. Each is deleted after the server's retention period.</p>
      <AdminError err={q.failure || err} />
      <Field label="Find a code" htmlFor="sent-logs-find">
        <input id="sent-logs-find" class={INPUT + ' sm:w-48 font-mono'} value={find} onInput={(e) => setFind((e.target as HTMLInputElement).value)} />
      </Field>
      {q.loading && !q.data && (
        <p class="text-sm text-gray-400 mt-3" role="status">
          Loading logs...
        </p>
      )}
      {q.data && logs.length === 0 && <p class="text-sm text-gray-400 mt-3">{wanted ? 'No log has that code.' : 'No logs yet.'}</p>}
      <ul class="space-y-2 mt-3">
        {logs.map((l) => (
          <li key={l.id} class="flex flex-wrap items-center gap-3 rounded-lg bg-gray-800/60 px-3 py-2">
            <div class="flex-1 min-w-0">
              <div class="font-medium">
                <span class="font-mono">{l.code}</span> <span class="text-gray-400 font-normal">from {l.username || l.user_id}</span>
              </div>
              <div class="text-xs text-gray-400">
                {[PLATFORMS[l.platform] ?? l.platform, l.app_version, l.device].filter(Boolean).join(' · ')} · {when(l.created_at)} · {bytes(l.bytes)}
              </div>
              {l.note && <div class="text-sm text-gray-300 mt-1 break-words">“{l.note}”</div>}
            </div>
            <a class={LINK + ' text-sm'} href={url(`/admin/diagnostics/logs/${l.id}/download`)} download>
              Download
            </a>
            <button type="button" class={BTN_DANGER + ' ' + BTN_SMALL} onClick={() => remove(l)}>
              Delete
            </button>
          </li>
        ))}
      </ul>
    </section>
  );
}
