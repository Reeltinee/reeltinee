import { useState } from 'preact/hooks';
import { api, type Client } from '../../api/client';
import type { Household, Profile, SourceList } from '../../api/types';
import { BTN_DANGER, BTN_PRIMARY, BTN_SECONDARY, CHECKBOX, Field, INPUT, Notice, SECTION, SECTION_TITLE, SELECT } from '../../components/ui';
import { useGet } from '../../lib/hooks';
import { profilesOn } from '../../lib/profiles';
import { useSession } from '../../lib/session';
import { AdminError } from './common';

type Named = { id: string; name: string };
type Listed = Household & { logins: { id: string; username: string }[]; profiles: number };
type Plan = { household_id: string; merge_ids: string[]; sources: 'intersection' | 'all' | string[] };
type Device = { name: string; kind: string; paired: boolean; last_seen_at: string };
type Login = {
  id: string; username: string; display_name: string; admin: boolean; disabled: boolean; from_household_id: string;
  default_profile_id: string; sources_gained: Named[]; sources_lost: Named[]; devices: Device[]; downloads: number;
};
type Moved = Profile & { from_household_id: string; login_ids: string[]; history: number; favorites: number; upstream_history: boolean };
type Recording = { id: string; title: string; from_household_id: string; private?: boolean; newly_visible?: boolean; in_progress?: boolean };
type Note = { message: string; login_ids?: string[]; profile_ids?: string[] };
type Preview = {
  digest: string; can_merge: boolean; profiles_on: boolean; household: Household & { sources: string[] | null };
  logins: Login[]; profiles: Moved[];
  recordings: { total: number; newly_visible: number; private: number; in_progress: number; series: number; items: Recording[]; rules: Recording[] };
  ends: { sessions: number; paired: number; pairings: number; push_devices: number; invitations: number; own_session: boolean };
  blockers: Note[]; warnings: Note[];
};
type Invite = { id: string; expires_at: string };

function Invitations({ client, household }: { client: Client; household: Listed }) {
  const path = '/admin/households/' + encodeURIComponent(household.id) + '/invitations';
  const invitations = useGet<{ items: Invite[] }>(path, undefined, client, { fresh: true });
  const [issued, setIssued] = useState<(Invite & { token: string }) | null>(null);
  const [error, setError] = useState<unknown>();
  const [busy, setBusy] = useState(false);
  const { server } = useSession();
  async function change(id?: string) {
    setBusy(true);
    setError(null);
    try {
      if (id) {
        await client.delete(path + '/' + encodeURIComponent(id));
        if (issued?.id === id) setIssued(null);
      } else {
        setIssued(await client.post<Invite & { token: string }>(path, {}));
      }
      invitations.reload();
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  }
  return (
    <section class={SECTION + ' space-y-3'}>
      <h2 class={SECTION_TITLE}>Invite a grown-up to {household.name}</h2>
      <AdminError err={error || invitations.failure} />
      <p>A new login gets a grown-up profile and access to this household’s profiles, sources and recordings. Each link works once for seven days. Share it privately.</p>
      {server?.sign_in.includes('password') ? (
        <button class={BTN_SECONDARY} disabled={busy} onClick={() => void change()}>Create invitation</button>
      ) : <p>Use a server address that offers password sign-in to create invitations.</p>}
      {issued && (
        <Field label="Private link (shown only here)" htmlFor="invite-link">
          <input id="invite-link" class={INPUT} readOnly value={location.origin + '/join#' + issued.token} onFocus={(e) => e.currentTarget.select()} />
        </Field>
      )}
      {invitations.data?.items.map((i) => (
        <div key={i.id} class="flex flex-wrap items-center justify-between gap-2">
          <span>{issued?.id === i.id ? 'New link' : 'Invitation ' + i.id.slice(-6)} · Expires {new Date(i.expires_at).toLocaleString()}</span>
          <button class={BTN_SECONDARY} disabled={busy} onClick={() => void change(i.id)}>Revoke</button>
        </div>
      ))}
    </section>
  );
}

const count = (n: number, noun: string, plural = noun + 's') => n + ' ' + (n === 1 ? noun : plural);
const sourceLabel = (s: Named) => s.name + ' (' + s.id + ')';

function Details({ preview: p, households, sources }: { preview: Preview; households: Listed[]; sources: Named[] }) {
  const origin = (id: string) => (households.find((h) => h.id === id)?.name ?? 'Household') + ' (' + id + ')';
  function describe(note: Note) {
    const people = [
      ...(note.login_ids ?? []).map((id) => p.logins.find((l) => l.id === id)?.username ?? id),
      ...(note.profile_ids ?? []).map((id) => (p.profiles.find((v) => v.id === id)?.name ?? 'Profile') + ' (' + id + ')'),
    ];
    return [note.message, people.join(', ')].filter(Boolean).join(' ');
  }
  const r = p.recordings;
  const end = p.ends;
  return (
    <div class="space-y-4 border-t border-white/20 pt-5 wrap-anywhere">
      <h2 class={SECTION_TITLE}>Preview for {p.household.name}</h2>
      <p class="text-muted">{count(p.logins.length, 'login')} · {count(p.profiles.length, 'profile')} · {count(r.total, 'recording')}</p>
      <p>Nothing has moved. Everyone keeps their login and default profile. Watch history and saved items stay separate.</p>
      {!p.profiles_on && <Notice>Profiles are off. These are the projected limits at activation. Apple TV may remove other sign-ins at activation, even outside this household. Preview again after activation before merging.</Notice>}
      {!p.can_merge && <h3 class="font-bold text-red-300">Resolve before merging</h3>}
      {p.blockers?.map((b) => <p role="alert" class="text-red-300">{describe(b)}</p>)}
      {!!p.warnings?.length && <h3 class="font-bold">Changes to review</h3>}
      {p.warnings?.map((w) => <p class="text-amber-200">{describe(w)}</p>)}
      <p>Sources after merge · {p.household.sources?.map((id) => sourceLabel(sources.find((s) => s.id === id) ?? { id, name: 'Source' })).join(', ') || (p.household.sources ? 'None' : 'All')}</p>
      <h3 class="font-bold">Logins and devices</h3>
      {p.logins.map((l) => (
        <div key={l.id} class="border-l-2 border-white/20 pl-3">
          <strong>{l.username}</strong> {l.display_name} {l.admin && '· Admin'} {l.disabled && '· Disabled'} · From {origin(l.from_household_id)}
          <p>Starts on {p.profiles.find((v) => v.id === l.default_profile_id)?.name} ({l.default_profile_id})</p>
          {l.sources_gained?.length > 0 && <p>Gains {l.sources_gained.map(sourceLabel).join(', ')}</p>}
          {l.sources_lost?.length > 0 && <p>Loses {l.sources_lost.map(sourceLabel).join(', ')}</p>}
          <p>{count(l.downloads, 'download')} · Signing out can erase offline copies on iPhone and iPad.</p>
          {l.devices?.map((d) => <p>{d.name} ({d.kind}) · {d.paired ? 'Pair again' : 'Sign in again'} · Last seen {new Date(d.last_seen_at).toLocaleString()}</p>)}
        </div>
      ))}
      <h3 class="font-bold">Profiles</h3>
      {p.profiles.map((v) => (
        <div key={v.id} class="border-l-2 border-white/20 pl-3">
          <strong>{v.name}</strong> ({v.id}) · From {origin(v.from_household_id)}
          <p>{v.kind === 'kids' ? 'Kids' : 'Grown-up'} · {v.pin_set ? 'PIN set' : 'No PIN'} · {count(v.history, 'history entry', 'history entries')} and {count(v.favorites, 'saved item')} stored here</p>
          {v.kids_limits && <p>Maximum age {v.kids_limits.max_age} · Unrated {v.kids_limits.allow_unrated ? 'allowed' : 'blocked'} · Live TV {v.kids_limits.live_categories?.join(', ') || 'off'}</p>}
          {v.upstream_history && <p>Library history stays with the default login. A TV paired by another login uses separate local history.</p>}
        </div>
      ))}
      <h3 class="font-bold">Recordings and rules</h3>
      <p>Source access and kids limits still apply. {count(r.total, 'recording')} · {r.newly_visible} newly visible, including {r.private} previously private · {r.in_progress} recording now · {count(r.series, 'recording rule')}</p>
      {[...(r.items ?? []), ...(r.rules ?? [])].map((x) => (
        <p key={x.id}>{r.rules?.includes(x) ? 'Rule' : 'Recording'} · {x.title} ({x.id}) · From {origin(x.from_household_id)} {x.private && '· Previously private'} {x.newly_visible && '· Newly visible to the household'} {x.in_progress && '· Recording now'}</p>
      ))}
      <h3 class="font-bold">Everyone signs out</h3>
      <p>All sessions and unused invitations end, including those created after this preview. Currently {count(end.sessions, 'session')} ({end.paired} paired), {count(end.pairings, 'approved pairing')} awaiting collection, {count(end.push_devices, 'push registration')} and {count(end.invitations, 'unused invitation')} will end. {end.own_session && 'This includes your session.'}</p>
    </div>
  );
}

export function Households({ client = api }: { client?: Client }) {
  const { server } = useSession();
  const households = useGet<{ items: Listed[] }>('/admin/households', undefined, client, { fresh: true });
  const sources = useGet<SourceList>('/admin/sources', undefined, client);
  const [plan, setPlan] = useState<Plan>({ household_id: '', merge_ids: [], sources: 'intersection' });
  const [preview, setPreview] = useState<Preview | null>(null);
  const [confirmed, setConfirmed] = useState(false);
  const [error, setError] = useState<unknown>();
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState('');
  const all = households.data?.items ?? [];
  const kept = all.find((h) => h.id === plan.household_id);
  const label = (h: Listed) => h.name + ' · ' + h.logins.map((l) => l.username).join(', ') + ' (' + count(h.profiles, 'profile') + ')';
  function update(change: Partial<Plan>) {
    setPreview(null);
    setConfirmed(false);
    setMessage('');
    setError(null);
    setPlan({ ...plan, ...change });
  }
  async function run(commit: boolean) {
    if (busy || !kept || !plan.merge_ids.length) return;
    setError(null);
    setBusy(true);
    try {
      if (commit) {
        if (!preview?.can_merge || !preview.profiles_on || !confirmed) return;
        const result = await client.post<{ signed_out: boolean; sessions_ended: number }>('/admin/households/merge', { ...plan, digest: preview.digest });
        if (result.signed_out) {
          location.replace('/login');
          return;
        }
        update({ household_id: '', merge_ids: [], sources: 'intersection' });
        setMessage('Households merged. Sessions ended · ' + result.sessions_ended + '.');
        households.reload();
      } else {
        setConfirmed(false);
        setPreview(await client.post<Preview>('/admin/households/merge/preview', plan));
      }
    } catch (e) {
      setPreview(null);
      setConfirmed(false);
      setError(e);
    } finally {
      setBusy(false);
    }
  }
  const ids = plan.sources;
  const toggle = (list: string[], id: string) => list.includes(id) ? list.filter((v) => v !== id) : [...list, id];
  return (
    <>
      <section class={SECTION + ' space-y-3'}>
        <h2 class={SECTION_TITLE}>Households</h2>
        <p>Choose the household to keep. Preview shows what everyone will share before you make a change.</p>
        <AdminError err={households.failure || sources.failure} />
        <Notice>{message}</Notice>
        <fieldset disabled={busy} class="space-y-4 min-w-0">
          <Field label="Household to keep" htmlFor="kept">
            <select id="kept" class={SELECT + ' w-full'} value={plan.household_id} onChange={(e) => update({ household_id: e.currentTarget.value, merge_ids: [], sources: 'intersection' })}>
              <option value="">Choose a household</option>
              {all.map((h) => <option key={h.id} value={h.id}>{label(h)}</option>)}
            </select>
          </Field>
          {kept && all.length > 1 && (
            <fieldset>
              <legend class="mb-1 font-bold">Households to join</legend>
              {all.filter((h) => h !== kept).map((h) => (
                <label key={h.id} class="flex gap-2 items-center min-h-10">
                  <input type="checkbox" class={CHECKBOX} checked={plan.merge_ids.includes(h.id)} onChange={() => update({ merge_ids: toggle(plan.merge_ids, h.id) })} />
                  {label(h)}
                </label>
              ))}
            </fieldset>
          )}
          {plan.merge_ids.length > 0 && (
            <>
              <Field label="Sources after merge" htmlFor="merge-sources">
                <select id="merge-sources" class={SELECT + ' w-full'} value={Array.isArray(ids) ? 'list' : ids}
                  onChange={(e) => update({ sources: e.currentTarget.value === 'list' ? [] : e.currentTarget.value === 'all' ? 'all' : 'intersection' })}>
                  <option value="intersection">Only sources allowed in every household</option>
                  <option value="list">Choose sources</option>
                  <option value="all">All server sources</option>
                </select>
              </Field>
              {Array.isArray(ids) && sources.data?.sources.map((s) => (
                <label key={s.id} class="flex gap-2 items-center min-h-10">
                  <input type="checkbox" class={CHECKBOX} checked={ids.includes(s.id)} onChange={() => update({ sources: toggle(ids, s.id) })} />
                  {sourceLabel(s)}
                </label>
              ))}
              <button class={BTN_PRIMARY} disabled={Array.isArray(ids) && !ids.length} onClick={() => void run(false)}>Preview merge</button>
            </>
          )}
          <AdminError err={error} />
          {preview && <Details preview={preview} households={all} sources={sources.data?.sources ?? []} />}
          {preview?.can_merge && preview.profiles_on && profilesOn(server) && (
            <>
              <label class="flex items-start gap-2">
                <input type="checkbox" class={CHECKBOX} checked={confirmed} onChange={(e) => setConfirmed(e.currentTarget.checked)} />
                I reviewed the people, access and recordings. Everyone will be signed out and outstanding invitations will expire. Undo requires restoring a backup.
              </label>
              <button class={BTN_DANGER} disabled={!confirmed} onClick={() => void run(true)}>Merge households</button>
            </>
          )}
        </fieldset>
      </section>
      {kept && !plan.merge_ids.length && profilesOn(server) && <Invitations key={kept.id} household={kept} client={client} />}
    </>
  );
}
