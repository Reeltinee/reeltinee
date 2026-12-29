// The Downloads tab (admins): whether members may save titles from their
// own library for offline on the iPhone and iPad app (GET/PUT
// /admin/settings/downloads), each setting the deployment's
// REELTINEE_DOWNLOADS_* value until changed here, and each member's
// "Allow downloads". Only films and episodes from a Jellyfin or Emby
// library can be saved; live TV, IPTV and streamed titles never can.

import type { ComponentChildren } from "preact";
import { useEffect, useMemo, useState } from "preact/hooks";
import { api, type Client } from "../../api/client";
import {
  listDownloadUsers,
  putDownloadSettings,
  putDownloadUser,
  type DownloadSettings,
  type DownloadSettingsPatch,
  type DownloadSettingsState,
  type DownloadUser,
} from "../../api/downloads";
import {
  Badge,
  BTN_PRIMARY,
  INPUT,
  LINK,
  Notice,
  SECTION,
  SECTION_TITLE,
  SELECT,
  SETTING_ROWS,
  Toggle,
} from "../../components/ui";
import { bytes } from "../../lib/format";
import { useGet } from "../../lib/hooks";
import { AdminError } from "./common";

type Key = keyof DownloadSettings;

/** The keys whose draft differs from what is in force, with the drafts; reset keys as null. */
export function downloadsPatch(
  draft: DownloadSettings,
  now: DownloadSettings,
  resets: ReadonlySet<Key>,
): DownloadSettingsPatch {
  const out: Record<string, unknown> = {};
  for (const k of Object.keys(draft) as Key[]) {
    if (resets.has(k)) out[k] = null;
    else if (draft[k] !== now[k]) out[k] = draft[k];
  }
  return out as DownloadSettingsPatch;
}

/** The keep-days field's problem, or "". */
export function downloadsProblem(d: DownloadSettings): string {
  if (!Number.isInteger(d.keep_days) || d.keep_days < 1 || d.keep_days > 30)
    return "Keep copies for 1 to 30 days.";
  return "";
}

export function DownloadsSection({ client = api }: { client?: Client }) {
  const q = useGet<DownloadSettingsState>(
    "/admin/settings/downloads",
    undefined,
    client,
  );
  return (
    <div id="downloads">
      <AdminError err={q.failure} />
      {q.loading && !q.data && (
        <p class="text-sm text-gray-400 mb-3" role="status">
          Loading the download settings...
        </p>
      )}
      {q.data && <DownloadsForm initial={q.data} client={client} />}
    </div>
  );
}

function DownloadsForm({
  initial,
  client,
}: {
  initial: DownloadSettingsState;
  client: Client;
}) {
  const [state, setState] = useState(initial);
  const [draft, setDraft] = useState<DownloadSettings>(initial.settings);
  const [resets, setResets] = useState<ReadonlySet<Key>>(new Set());
  const [failure, setFailure] = useState<unknown>(null);
  const [saved, setSaved] = useState(false);
  const [busy, setBusy] = useState(false);
  const problem = downloadsProblem(draft);
  const patch = useMemo(
    () => downloadsPatch(draft, state.settings, resets),
    [draft, state, resets],
  );
  const changed = Object.keys(patch).length > 0;

  function edit<K extends Key>(k: K, v: DownloadSettings[K]) {
    setDraft((d) => ({ ...d, [k]: v }));
    setResets((r) => new Set([...r].filter((x) => x !== k)));
    setSaved(false);
  }
  function reset(k: Key) {
    setDraft((d) => ({ ...d, [k]: state.defaults[k] }));
    setResets((r) => new Set(r).add(k));
    setSaved(false);
  }
  async function submit(e: Event) {
    e.preventDefault();
    if (problem || !changed) return;
    setBusy(true);
    setFailure(null);
    try {
      const next = await putDownloadSettings(patch, client);
      setState(next);
      setDraft(next.settings);
      setResets(new Set());
      setSaved(true);
    } catch (err) {
      setFailure(err);
    } finally {
      setBusy(false);
    }
  }

  const changedHere = (k: Key) =>
    state.overridden.includes(k) && !resets.has(k);
  const row = (
    k: Key,
    label: string,
    hint: string,
    control: ComponentChildren,
  ) => (
    <div
      key={k}
      class="flex flex-col sm:flex-row sm:items-start justify-between gap-x-6 gap-y-2.5 py-3.5"
    >
      <div class="min-w-0">
        <label
          id={"dl-" + k + "-label"}
          for={k === "enabled" ? undefined : "dl-" + k}
          class="block text-[15px] font-medium"
        >
          {label}
          {changedHere(k) && <Badge class="ml-2">changed here</Badge>}
        </label>
        <p class="mt-0.5 text-[13px] leading-snug text-gray-400">{hint}</p>
      </div>
      <div class="flex-shrink-0 w-full sm:w-56">
        {control}
        {changedHere(k) && (
          <p class="mt-1 text-xs text-gray-400">
            <button
              type="button"
              class={LINK}
              aria-label={`Reset ${label} to the deployment default`}
              onClick={() => reset(k)}
            >
              Reset
            </button>
          </p>
        )}
      </div>
    </div>
  );

  return (
    <>
      <form
        class={SECTION}
        onSubmit={(e) => void submit(e)}
        aria-labelledby="dl-title"
      >
        <h2 id="dl-title" class={SECTION_TITLE + " !mb-1"}>
          Downloads
        </h2>
        <p class="text-[13px] leading-snug text-gray-400 mb-2">
          {state.available
            ? `Members save movies and episodes from your own library for offline in the iPhone and iPad app. Reeltinee supplies no content: live TV, IPTV and streamed titles can't be saved. ${state.downloads} saved, ${bytes(state.bytes)} on the server.`
            : "This server has no FFmpeg, so it can’t make offline copies."}
        </p>
        <AdminError err={failure} />
        {problem && <p class="text-sm text-red-300 mb-2">{problem}</p>}
        <Notice class="mb-3">{saved && "Saved."}</Notice>
        <div class={SETTING_ROWS + " !my-0"}>
          {row(
            "enabled",
            "Allow downloads",
            "Off, nothing can be saved, and every device's saved copies are deleted the next time its app connects.",
            <Toggle
              labelledBy="dl-enabled-label"
              checked={draft.enabled}
              onChange={(on) => edit("enabled", on)}
            />,
          )}
          {row(
            "max_height",
            "Best quality",
            "The tallest copy a member may save; the server converts it on the GPU.",
            <select
              id="dl-max_height"
              class={SELECT + " w-full"}
              value={String(draft.max_height)}
              onChange={(e) =>
                edit(
                  "max_height",
                  Number((e.target as HTMLSelectElement).value),
                )
              }
            >
              <option value="1080">1080p</option>
              <option value="720">720p</option>
            </select>,
          )}
          {row(
            "keep_days",
            "Keep copies on the server for",
            "Days a ready copy waits for the device to fetch it. A device keeps its own copy for 30 days after it last connects.",
            <input
              id="dl-keep_days"
              type="number"
              inputMode="numeric"
              min={1}
              max={30}
              step={1}
              value={draft.keep_days ? String(draft.keep_days) : ""}
              onInput={(e) => {
                const v = (e.target as HTMLInputElement).value;
                edit("keep_days", v === "" ? 0 : Number(v));
              }}
              class={INPUT}
            />,
          )}
        </div>
        <div class="mt-3">
          <button
            type="submit"
            class={BTN_PRIMARY}
            disabled={busy || !changed || !!problem}
          >
            {busy ? "Saving..." : "Save"}
          </button>
        </div>
      </form>
      <DownloadUsers client={client} />
    </>
  );
}

function DownloadUsers({ client }: { client: Client }) {
  const [users, setUsers] = useState<DownloadUser[] | null>(null);
  const [failure, setFailure] = useState<unknown>(null);
  const [pending, setPending] = useState<Set<string>>(new Set());
  useEffect(() => {
    const ac = new AbortController();
    listDownloadUsers(client, ac.signal)
      .then((u) => !ac.signal.aborted && setUsers(u))
      .catch((e: unknown) => !ac.signal.aborted && setFailure(e));
    return () => ac.abort();
  }, [client]);
  const set = async (u: DownloadUser, on: boolean) => {
    if (pending.has(u.id)) return;
    setFailure(null);
    setPending((p) => new Set(p).add(u.id));
    try {
      await putDownloadUser(u.id, on, client);
      setUsers(
        (list) =>
          list?.map((x) => (x.id === u.id ? { ...x, may_download: on } : x)) ??
          null,
      );
    } catch (e) {
      setFailure(e);
    } finally {
      setPending((p) => {
        const next = new Set(p);
        next.delete(u.id);
        return next;
      });
    }
  };
  return (
    <section class={SECTION} aria-labelledby="dl-users-title">
      <h2 id="dl-users-title" class={SECTION_TITLE + " !mb-1"}>
        Who may save for offline
      </h2>
      <p class="text-[13px] leading-snug text-gray-400 mb-2">
        Turning someone off deletes their saved copies the next time their app
        connects.
      </p>
      <AdminError err={failure} />
      {users === null && !failure && (
        <p class="text-sm text-gray-400 py-2.5">Loading...</p>
      )}
      <div class={SETTING_ROWS + " !my-0"}>
        {(users ?? []).map((u) => (
          <div
            key={u.id}
            class="flex items-center justify-between gap-4 py-2.5"
          >
            <span id={"dl-user-" + u.id} class="min-w-0 truncate">
              {u.display_name || u.username}
              {u.admin && <Badge class="ml-2">admin</Badge>}
              {u.downloads > 0 && (
                <span class="ml-2 text-xs text-gray-400">
                  {u.downloads} saved
                </span>
              )}
            </span>
            <Toggle
              labelledBy={"dl-user-" + u.id}
              checked={u.may_download}
              disabled={pending.has(u.id)}
              onChange={(on) => void set(u, on)}
            />
          </div>
        ))}
      </div>
    </section>
  );
}
