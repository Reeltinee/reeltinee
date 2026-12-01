// The add/edit source form's fields per kind, and turning the form into the
// config the API takes. Fields follow each adapter's settings struct
// (server/internal/source/<kind>). A kind the app doesn't know yet is
// edited as raw JSON.

import type { Source } from '../../api/types';

/** The server's stand-in for a secret (api.Redacted). */
export const REDACTED = '********';

export interface FieldDef {
  key: string;
  label: string;
  type: 'url' | 'text' | 'secret' | 'select';
  required?: boolean;
  placeholder?: string;
  hint?: string;
  options?: { value: string; label: string }[];
}

export interface KindDef {
  label: string;
  fields: FieldDef[];
}

/** A Dispatcharr source's recorder (server README, DVR): its API key turns recording on. */
const DVR_FIELDS: FieldDef[] = [
  {
    key: 'dvr_api_key',
    label: 'Dispatcharr API key',
    type: 'secret',
    hint: "For recording: a Dispatcharr API key. Blank, this source doesn't record",
  },
  {
    key: 'dvr_url',
    label: 'Dispatcharr URL',
    type: 'url',
    placeholder: 'http://dispatcharr:9191',
    hint: "Blank for the source's own address",
  },
];

const USER_AGENT: FieldDef = {
  key: 'user_agent',
  label: 'User-Agent',
  type: 'text',
  hint: 'Sent to the provider; blank for the default',
};

export const KINDS: Record<string, KindDef> = {
  m3u: {
    label: 'M3U Playlist',
    fields: [
      { key: 'url', label: 'URL', type: 'url', required: true, placeholder: 'http://example.com/playlist.m3u' },
      {
        key: 'epg_url',
        label: 'EPG URL',
        type: 'url',
        placeholder: 'http://example.com/epg.xml',
        hint: "Blank to use the playlist's url-tvg",
      },
      USER_AGENT,
      ...DVR_FIELDS,
    ],
  },
  xtream: {
    label: 'Xtream API',
    fields: [
      { key: 'url', label: 'URL', type: 'url', required: true, placeholder: 'https://media.example.com' },
      { key: 'username', label: 'Username', type: 'text', required: true, placeholder: 'username' },
      { key: 'password', label: 'Password', type: 'secret', required: true, placeholder: 'password' },
      USER_AGENT,
      {
        key: 'live_extension',
        label: 'Live stream format',
        type: 'select',
        options: [
          { value: '', label: 'MPEG-TS (default)' },
          { value: 'ts', label: 'MPEG-TS' },
          { value: 'm3u8', label: 'HLS (m3u8)' },
        ],
      },
      ...DVR_FIELDS,
    ],
  },
  jellyfin: {
    label: 'Jellyfin',
    fields: [
      { key: 'url', label: 'URL', type: 'url', required: true, placeholder: 'http://jellyfin:8096' },
      {
        key: 'api_key',
        label: 'API key',
        type: 'secret',
        required: true,
        hint: 'Jellyfin Dashboard, API Keys',
      },
      {
        key: 'sso_provider',
        label: 'SSO provider',
        type: 'text',
        placeholder: 'Pocket ID',
        hint: 'Optional, with SSO issuer: the SSO plugin’s provider name. A first sign-in is given the Jellyfin user linked to it (the API key must be an admin’s).',
      },
      {
        key: 'sso_issuer',
        label: 'SSO issuer',
        type: 'url',
        placeholder: 'https://id.example.org',
        hint: 'Optional: the OIDC issuer Reeltinee and the plugin both sign in with.',
      },
    ],
  },
  emby: {
    label: 'Emby',
    fields: [
      { key: 'url', label: 'URL', type: 'url', required: true, placeholder: 'http://emby:8096' },
      {
        key: 'api_key',
        label: 'API key',
        type: 'secret',
        required: true,
        hint: 'Emby Dashboard, Advanced, API Keys',
      },
    ],
  },
  hdhr: {
    label: 'HDHomeRun',
    fields: [
      { key: 'url', label: 'Tuner address', type: 'url', required: true, placeholder: 'http://192.168.1.50' },
      {
        key: 'guide_url',
        label: 'Guide (XMLTV) URL',
        type: 'url',
        placeholder: 'http://example.com/guide.xml',
        hint: 'Blank for no guide',
      },
    ],
  },
  plex: {
    label: 'Plex',
    fields: [
      { key: 'url', label: 'URL', type: 'url', required: true, placeholder: 'http://plex.local:32400' },
      {
        key: 'token',
        label: 'Token',
        type: 'secret',
        required: true,
        hint: "The server owner's X-Plex-Token. Everyone who can see this source sees the owner's libraries; watch state stays in Reeltinee",
      },
    ],
  },
  aiostreams: {
    label: 'AIOStreams',
    fields: [
      {
        key: 'manifest_url_env',
        label: 'Manifest URL variable',
        type: 'text',
        required: true,
        placeholder: 'REELTINEE_AIOSTREAMS_MANIFEST_URL',
        hint: "The name of the server's environment variable holding the manifest URL. The URL itself is never stored or typed here",
      },
    ],
  },
};

export function kindLabel(kind: string): string {
  return KINDS[kind]?.label ?? kind;
}

/** The form's values. "__json" holds the raw config for an unknown kind. */
export type Values = Record<string, string>;

export interface FormState {
  name: string;
  enabled: boolean;
  allowHosts: string;
  values: Values;
}

export function initialForm(kind: string, src?: Source): FormState {
  const values: Values = {};
  const def = KINDS[kind];
  if (def) {
    for (const f of def.fields) {
      const v = src?.config[f.key];
      // Secrets are never shown: blank means "keep" when one is stored.
      values[f.key] = f.type === 'secret' || v === undefined || v === null ? '' : String(v);
    }
  } else {
    values.__json = JSON.stringify(src?.config ?? {}, null, 2);
  }
  return {
    name: src?.name ?? '',
    enabled: src?.enabled ?? true,
    allowHosts: (src?.allow_hosts ?? []).join(', '),
    values,
  };
}

/** Whether a stored secret (or a URL with hidden parts) is set at key. */
export function secretSet(src: Source | undefined, key: string): boolean {
  return !!src?.secrets_set.includes(key);
}

export class FormError extends Error {}

/**
 * The config to send. On edit it starts from the stored (redacted) config,
 * so settings the form doesn't show are kept; a secret left blank is left
 * out, which keeps the stored one; a URL sent back as it was shown keeps
 * its hidden parts. The server keeps what an edit leaves out, so a stored
 * setting that was cleared is sent as null.
 */
export function buildConfig(kind: string, values: Values, src?: Source): Record<string, unknown> {
  const def = KINDS[kind];
  if (!def) {
    let parsed: unknown;
    try {
      parsed = JSON.parse(values.__json || '{}');
    } catch {
      throw new FormError('Settings must be valid JSON.');
    }
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new FormError('Settings must be a JSON object.');
    return cleared(parsed as Record<string, unknown>, src);
  }
  const out: Record<string, unknown> = src ? { ...src.config } : {};
  for (const f of def.fields) {
    const v = values[f.key] ?? '';
    if (f.type === 'secret') {
      if (v !== '') out[f.key] = v;
      else if (secretSet(src, f.key)) delete out[f.key];
      else if (f.required) throw new FormError(`${f.label} is required.`);
      else delete out[f.key];
      continue;
    }
    const t = v.trim();
    if (t === '') {
      if (f.required) throw new FormError(`${f.label} is required.`);
      delete out[f.key];
    } else {
      out[f.key] = t;
    }
  }
  return cleared(out, src);
}

/** out, with null for each stored setting (but a stored secret) it no longer has. */
function cleared(out: Record<string, unknown>, src?: Source): Record<string, unknown> {
  for (const k of Object.keys(src?.config ?? {})) {
    // A URL with a hidden part counts as set too, but is not a blank secret.
    if (!(k in out) && (!secretSet(src, k) || /(^|_)url$/i.test(k))) out[k] = null;
  }
  return out;
}

/** "a, b c" -> ["a", "b", "c"] */
export function parseHosts(raw: string): string[] {
  return raw
    .split(/[\s,]+/)
    .map((h) => h.trim())
    .filter(Boolean);
}

/** The URL to show in a source's summary row. */
export function sourceURL(src: Source): string {
  const u = src.config.url;
  if (typeof u === 'string') return u;
  // AIOStreams names an environment variable instead of a URL.
  const env = src.config.manifest_url_env;
  if (typeof env === 'string' && env) return src.env_set?.[env] === false ? `${env} (not set)` : env;
  return '';
}
