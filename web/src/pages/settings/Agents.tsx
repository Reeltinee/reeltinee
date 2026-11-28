// The Agents tab (admins): assistants that use Reeltinee as one person each,
// over MCP (server/README.md, "Agents"). Each token acts as its user and
// can never see or record more than they may; Revoke stops it at once.
// Tokens the environment provisions show as "from the server's settings".
// Agents are off by default: the switch at the top turns them
// on, and the tokens show only while they are.

import { useState } from 'preact/hooks';
import { api, type Client } from '../../api/client';
import type { UserList } from '../../api/types';
import { Badge, BTN_DANGER, BTN_PRIMARY, BTN_SMALL, CHECKBOX, Field, INPUT, LINK, SECTION, SECTION_TITLE, SELECT } from '../../components/ui';
import { when } from '../../lib/format';
import { useGet } from '../../lib/hooks';
import { AdminError, resolveUser, UserPicker } from './common';

/** GET and PUT /admin/settings/agents. */
export interface AgentsSetting {
  enabled: boolean;
  default: boolean;
  overridden: boolean;
}

export interface AgentToken {
  id: string;
  name: string;
  user: { id: string; username: string; display_name?: string };
  can_record: boolean;
  per_minute: number;
  source: 'env' | 'app';
  created_at: string;
  used_at?: string;
  revoked_at?: string;
  token?: string;
}

export function AgentsSection({ client = api }: { client?: Client }) {
  const q = useGet<{ agents: AgentToken[] }>('/admin/agents', undefined, client, { fresh: true });
  const settingQ = useGet<AgentsSetting>('/admin/settings/agents', undefined, client, { fresh: true });
  const [setting, setSetting] = useState<AgentsSetting | null>(null);
  const shown = setting ?? settingQ.data;
  // A server without the setting (an older release) has agents on.
  const on = shown ? shown.enabled : !!settingQ.failure;
  const usersQ = useGet<UserList>('/admin/users', undefined, client);
  const users = (usersQ.data?.users ?? []).map((u) => ({ id: u.id, username: u.username }));
  const [name, setName] = useState('');
  const [who, setWho] = useState('');
  const [record, setRecord] = useState(true);
  const [made, setMade] = useState<AgentToken | null>(null);
  const [err, setErr] = useState<unknown>(null);
  const live = (q.data?.agents ?? []).filter((a) => !a.revoked_at);

  async function create(e: Event) {
    e.preventDefault();
    setErr(null);
    try {
      const t = await client.post<AgentToken>('/admin/agents', { name: name.trim(), user: resolveUser(users, who), can_record: record });
      setMade(t);
      setName('');
      setWho('');
      q.reload(true);
    } catch (x) {
      setErr(x);
    }
  }

  async function turn(enabled: boolean | null) {
    setErr(null);
    try {
      setSetting(await client.put<AgentsSetting>('/admin/settings/agents', { enabled }));
    } catch (x) {
      setErr(x);
    }
  }

  async function revoke(a: AgentToken) {
    setErr(null);
    try {
      await client.delete(`/admin/agents/${a.id}`);
      q.reload(true);
    } catch (x) {
      setErr(x);
    }
  }

  async function setCanRecord(a: AgentToken, on: boolean) {
    setErr(null);
    try {
      await client.patch(`/admin/agents/${a.id}`, { can_record: on });
      q.reload(true);
    } catch (x) {
      setErr(x);
    }
  }

  return (
    <div id="agents" class={SECTION}>
      <h2 class={SECTION_TITLE}>Agents</h2>
      <p class="text-sm text-gray-400 mb-3">
        Assistants that use Reeltinee as one person: what's on, search, the guide, Continue watching and My list, and, if allowed, recording. Each sees and records
        only what its person may.
      </p>
      {shown && (
        <div class="mb-4">
          <Field label="Let assistants use Reeltinee" htmlFor="agents-enabled">
            <select
              id="agents-enabled"
              class={SELECT + ' w-full sm:w-48'}
              value={shown.enabled ? 'on' : 'off'}
              onChange={(e) => turn((e.target as HTMLSelectElement).value === 'on')}
            >
              <option value="on">On</option>
              <option value="off">Off</option>
            </select>
          </Field>
          <p class="text-xs text-gray-400 mt-1">
            Deployment default: {shown.default ? 'on' : 'off'}
            {shown.overridden && (
              <>
                {' '}
                <Badge class="ml-1">changed here</Badge>{' '}
                <button type="button" class={LINK + ' ml-1'} onClick={() => turn(null)}>
                  Reset
                </button>
              </>
            )}
          </p>
        </div>
      )}
      <AdminError err={q.failure || err} />
      {!on && shown && <p class="text-sm text-gray-400 mb-3">Agents are off: no assistant can use Reeltinee, whatever token it holds.</p>}
      {on && (
        <>
      {q.loading && !q.data && (
        <p class="text-sm text-gray-400 mb-3" role="status">
          Loading agents...
        </p>
      )}
      {q.data && live.length === 0 && <p class="text-sm text-gray-400 mb-3">No agents yet.</p>}
      <ul class="space-y-2 mb-4">
        {live.map((a) => (
          <li key={a.id} class="flex flex-wrap items-center gap-3 rounded-lg bg-gray-800/60 px-3 py-2">
            <div class="flex-1 min-w-0">
              <div class="font-medium">
                {a.name} <span class="text-gray-400 font-normal">as {a.user.display_name || a.user.username}</span>{' '}
                {a.source === 'env' && <Badge>from the server's settings</Badge>}
              </div>
              <div class="text-xs text-gray-400">{a.used_at ? `Last used ${when(a.used_at)}` : 'Never used'}</div>
            </div>
            <label class="text-sm flex items-center gap-2">
              <input type="checkbox" class={CHECKBOX} checked={a.can_record} onChange={(e) => setCanRecord(a, (e.target as HTMLInputElement).checked)} />
              May record
            </label>
            <button type="button" class={BTN_DANGER + ' ' + BTN_SMALL} onClick={() => revoke(a)}>
              Revoke
            </button>
          </li>
        ))}
      </ul>
      {made?.token && (
        <div class="rounded-lg border border-amber-500/40 bg-amber-500/10 p-3 mb-4" role="status">
          <p class="text-sm mb-2">{made.name}'s token. Put it in the assistant's settings now: it isn't shown again.</p>
          <input readOnly value={made.token} class={INPUT + ' font-mono'} onFocus={(e) => (e.target as HTMLInputElement).select()} aria-label="New token" />
        </div>
      )}
      <form class="grid gap-3 sm:grid-cols-2" onSubmit={create}>
        <Field label="Agent's name" htmlFor="agent-name">
          <input id="agent-name" class={INPUT} value={name} maxLength={40} onInput={(e) => setName((e.target as HTMLInputElement).value)} />
        </Field>
        <Field label="Acts as" htmlFor="agent-user">
          <UserPicker id="agent-user" users={users} value={who} onChange={setWho} />
        </Field>
        <label class="text-sm flex items-center gap-2">
          <input type="checkbox" class={CHECKBOX} checked={record} onChange={(e) => setRecord((e.target as HTMLInputElement).checked)} />
          May schedule and cancel recordings
        </label>
        <div class="sm:text-right">
          <button type="submit" class={BTN_PRIMARY} disabled={!name.trim() || !who.trim()}>
            New token
          </button>
        </div>
      </form>
        </>
      )}
    </div>
  );
}
