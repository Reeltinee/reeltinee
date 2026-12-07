// A group's access policy as the form edits it (see server/README.md,
// "Sources and access").

import type { Policy } from '../../api/types';

export type SourcesMode = 'unset' | 'all' | 'some';

export interface PolicyForm {
  admin: boolean;
  mode: SourcesMode;
  ids: string[];
  /** Comma-separated source kinds, best first. */
  prefer: string;
  kids: boolean;
  /** Highest allowed age: 0 (all ages), 7, 10, 13 or 16. */
  maxAge: number;
  allowUnrated: boolean;
  liveCategories: string[];
}

export const RATING_CHOICES = [
  { age: 0, label: 'All ages' },
  { age: 7, label: '7+' },
  { age: 10, label: '10+' },
  { age: 13, label: '13+' },
  { age: 16, label: '16+' },
];

export function policyToForm(p: Policy | undefined): PolicyForm {
  const sources = p?.sources;
  let mode: SourcesMode = 'unset';
  if (sources) mode = sources.includes('*') ? 'all' : 'some';
  return {
    admin: !!p?.admin,
    mode,
    ids: sources?.filter((s) => s !== '*') ?? [],
    prefer: (p?.prefer ?? []).join(', '),
    kids: !!p?.kids,
    maxAge: p?.kids?.max_age ?? 0,
    allowUnrated: !!p?.kids?.allow_unrated,
    liveCategories: p?.kids?.live_categories ?? [],
  };
}

export function formToPolicy(f: PolicyForm): Policy {
  const p: Policy = {};
  if (f.admin) p.admin = true;
  if (f.mode === 'all') p.sources = ['*'];
  else if (f.mode === 'some') p.sources = [...f.ids];
  const prefer = f.prefer
    .split(/[\s,]+/)
    .map((s) => s.trim().toLowerCase())
    .filter(Boolean);
  if (prefer.length) p.prefer = [...new Set(prefer)];
  if (f.kids) p.kids = { max_age: f.maxAge, allow_unrated: f.allowUnrated, live_categories: [...f.liveCategories] };
  return p;
}

/** A one-line summary for a group's row. */
export function describePolicy(p: Policy, sourceName: (id: string) => string): string {
  const parts: string[] = [];
  if (p.admin) parts.push('admins');
  if (!p.sources) parts.push('sources not set');
  else if (p.sources.includes('*')) parts.push('every source');
  else if (p.sources.length === 0) parts.push('no sources');
  else parts.push(p.sources.map(sourceName).join(', '));
  if (p.kids) parts.push(p.kids.max_age > 0 ? `kids ${p.kids.max_age}+` : 'kids');
  return parts.join(' · ');
}
