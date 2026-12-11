// Channels & guide, the admin's endpoints of /api/v1/admin: the lineup as
// each source sends it and as people see it, edits, rules, groups and
// favorites lists (server/internal/api/lineup.go), and the extra guides,
// matching, health and program fixes (server/internal/api/guides.go).
// Channel refs are opaque strings: always encode them in a path.

import { api, type Client } from './client';

const enc = encodeURIComponent;

export interface ChannelGroupRef {
  ref: string;
  name: string;
  custom?: boolean;
}

/** A channel's fields, as its source sends them or as people see them. */
export interface ChannelValues {
  name: string;
  number: number;
  group?: ChannelGroupRef;
  image?: string;
  epg_id?: string;
  hidden: boolean;
}

/** An admin's edit of one channel: only the fields they set. */
export interface ChannelEdit {
  name?: string;
  number?: number;
  group?: string;
  image?: string;
  hidden?: boolean;
  guide_mode?: GuideMode;
  guide_id?: string;
  guide_channel?: string;
  offset_min?: number;
  placeholder_min?: number;
  version: number;
  updated_at: string;
  updated_by?: string;
}

/** What set each field: "source", "default", "review", "strip", "rule:<id>", "group:<id>", "guide" or "edit". */
export interface SetBy {
  name: string;
  number: string;
  group: string;
  image: string;
  hidden: string;
  guide: string;
  offset: string;
  placeholder: string;
}

export type GuideMethod = 'own' | 'guide_id' | 'name' | 'number' | 'fuzzy' | 'manual' | 'none';
export type GuideMode = 'auto' | 'own' | 'manual' | 'none';

export interface ChannelGuide {
  guide_id?: string;
  guide_name?: string;
  channel_id?: string;
  method: GuideMethod;
  offset_min: number;
  /** The matched guide channel's logo, on GET of one channel. */
  icon?: string;
}

export interface Airing {
  title: string;
  start: string;
  stop: string;
  placeholder?: boolean;
}

export interface ChannelBrief {
  ref: string;
  name: string;
  source: string;
}

export interface AdminChannel {
  ref: string;
  source: { id: string; name: string; kind: string };
  source_values: ChannelValues;
  effective: ChannelValues;
  edit?: ChannelEdit;
  set_by: SetBy;
  guide: ChannelGuide;
  placeholder_min: number;
  review: 'reviewed' | 'waiting';
  lost: boolean;
  backups?: ChannelBrief[];
  now?: Airing;
  /** Only on GET of one channel. */
  next?: Airing[];
}

export type ChannelState = 'shown' | 'hidden' | 'no_guide' | 'placeholder' | 'edited' | 'review' | 'lost';

export interface ChannelCounts {
  all: number;
  shown: number;
  hidden: number;
  no_guide: number;
  placeholder: number;
  edited: number;
  review: number;
  lost: number;
}

export interface ChannelPage {
  channels: AdminChannel[];
  counts: ChannelCounts;
  total: number;
  next?: string;
}

export interface ChannelFilter {
  q?: string;
  source?: string;
  group?: string;
  state?: string;
}

export interface ChannelQuery extends ChannelFilter {
  sort?: 'number' | 'name' | 'source';
  limit?: number;
  cursor?: string;
}

/** A PATCH of a channel: null goes back to the source's value. */
export interface ChannelPatch {
  name?: string | null;
  number?: number | null;
  group?: string | null;
  image?: string | null;
  hidden?: boolean | null;
  guide_mode?: GuideMode | null;
  guide_id?: string | null;
  guide_channel?: string | null;
  offset_min?: number | null;
  placeholder_min?: number | null;
  version?: number;
}

export type BulkChange =
  | { set: ChannelPatch }
  | { number_from: number }
  | { review: 'shown' | 'hidden' }
  | { undo: true };

export type BulkTarget = { refs: string[] } | { filter: ChannelFilter };

export interface LostEdit {
  ref: string;
  source: { id: string; name: string; kind: string };
  seen_name: string;
  lost_at: string;
  candidates: ChannelBrief[];
}

export type RuleField = 'source' | 'group' | 'name';
export type RuleOp = 'is' | 'is_not' | 'matches' | 'not_matches';
export type RuleDo = 'show' | 'hide' | 'group' | 'rename' | 'offset' | 'placeholder';

export interface RuleCond {
  field: RuleField;
  op: RuleOp;
  values: string[];
}

export interface RuleAction {
  do: RuleDo;
  group?: string;
  find?: string;
  replace?: string;
  minutes?: number;
}

export interface ChannelRule {
  id: string;
  position: number;
  enabled: boolean;
  match: { all: RuleCond[] };
  action: RuleAction;
  version: number;
  matched: number;
}

export interface RulePreview {
  channels: number;
  groups: number;
  shown: number;
  before: number;
  sample: AdminChannel[];
}

export interface CustomGroup {
  id: string;
  kind: 'group' | 'list';
  name: string;
  position: number;
  number_from: number | null;
  version: number;
  channels: number;
}

export interface SourceGroup {
  ref: string;
  source: string;
  name: string;
  channels: number;
  shown: number;
  /** What decides its shown count: "source" or "default" (the source's default), "review", "edit", "rule:<id>" or "mixed". */
  decided_by: string;
}

export interface ListChannel {
  ref: string;
  /** The list's own name for it. */
  name?: string;
  channel: string;
  source: string;
  image?: string;
  hidden: boolean;
}

export interface ChannelDefaults {
  unmatched: 'shown' | 'hidden';
  hold_new: boolean;
  logos: 'source' | 'guide' | 'guide_if_missing';
  index_min: number | null;
  records_series_via?: string;
}

export interface NameStrip {
  id?: string;
  enabled: boolean;
  source?: string;
  text: string;
  place: 'prefix' | 'suffix' | 'anywhere';
}

export interface NameSample {
  source: string;
  before: string;
  after: string;
}

export interface ChannelNames {
  strips: NameStrip[];
  suggested: NameStrip[];
  sample: NameSample[];
}

export interface GuideSettings {
  placeholder_min: number;
  methods: string[];
  fuzzy_accept: number;
}

export interface GuideSource {
  id: string;
  name: string;
  position: number;
  /** Set for a source's own guide. */
  source_id?: string;
  source_name?: string;
  url?: string;
  allow_hosts: string[];
  refresh_min: number;
  offset_min: number;
  enabled: boolean;
  version: number;
  state: 'ok' | 'failing' | 'loading' | 'off' | 'never';
  last_read?: string;
  last_error?: string;
  failures: number;
  took_ms: number;
  bytes: number;
  programs: number;
  channels: number;
  channels_used: number;
  /** The last program's end. */
  reaches?: string;
}

export interface GuideSourceInput {
  name?: string;
  url?: string;
  allow_hosts?: string[];
  refresh_min?: number;
  offset_min?: number;
  enabled?: boolean;
  version?: number;
}

export interface GuideCandidate {
  guide_id: string;
  guide_name: string;
  channel_id: string;
  names: string[];
  icon?: string;
  /** "same_id", "same_name", "same_number", "similar_name" or "search". */
  why: string[];
  score: number;
  now?: Airing;
}

export interface GuideSuggestion {
  ref: string;
  name: string;
  source: string;
  guide_id: string;
  guide_name: string;
  channel_id: string;
  channel_name: string;
  score: number;
}

export interface HealthIssue {
  kind: 'guide_failing' | 'lost_guide' | 'lost_edit' | 'review' | string;
  title: string;
  detail: string;
  guide_id?: string;
  ref?: string;
  to?: string;
  refs?: string[];
}

export interface GuideHealth {
  counts: {
    shown: number;
    total: number;
    sources: number;
    with_guide: number;
    placeholder: number;
    no_guide: number;
    edits: number;
    lost: number;
    waiting: number;
  };
  issues: HealthIssue[];
  guides: GuideSource[];
}

export interface ProgramFix {
  id?: string;
  enabled: boolean;
  guide_id?: string;
  field: 'title' | 'description' | 'both';
  find: string;
  replace: string;
  regex: boolean;
}

export interface ProgramFixes {
  fixes: ProgramFix[];
  sample: { guide: string; before: string; after: string }[];
}

// Channels

export function listChannels(q: ChannelQuery, c: Client = api, signal?: AbortSignal): Promise<ChannelPage> {
  return c.get<ChannelPage>('/admin/channels', { query: { ...q }, signal });
}

export function getChannel(ref: string, c: Client = api): Promise<AdminChannel> {
  return c.get<AdminChannel>('/admin/channels/' + enc(ref));
}

export function patchChannel(ref: string, patch: ChannelPatch, c: Client = api): Promise<AdminChannel> {
  return c.patch<AdminChannel>('/admin/channels/' + enc(ref), patch);
}

/** Undoes every edit of a channel. */
export function undoChannel(ref: string, version: number | undefined, c: Client = api): Promise<void> {
  return c.delete<void>('/admin/channels/' + enc(ref) + '/edit', { query: { version } });
}

export function bulkChannels(target: BulkTarget, change: BulkChange, c: Client = api): Promise<{ changed: number }> {
  return c.post<{ changed: number }>('/admin/channels/bulk', { ...target, ...change });
}

export async function lostEdits(c: Client = api): Promise<LostEdit[]> {
  const r = await c.get<{ edits: LostEdit[] | null }>('/admin/channels/lost');
  return r.edits ?? [];
}

export function moveEdit(ref: string, to: string, c: Client = api): Promise<AdminChannel> {
  return c.post<AdminChannel>('/admin/channels/' + enc(ref) + '/move-edit', { to });
}

export interface DuplicateChannel {
  ref: string;
  name: string;
  source: string;
  number: number;
  hidden: boolean;
  backups: string[];
}

export interface DuplicateGroup {
  name: string;
  channels: DuplicateChannel[];
}

export async function duplicates(c: Client = api): Promise<DuplicateGroup[]> {
  const r = await c.get<{ groups: DuplicateGroup[] | null }>('/admin/channels/duplicates');
  return r.groups ?? [];
}

/** Keeps one channel, hides the others and makes them its backups, in order. */
export function mergeDuplicates(keep: string, others: string[], c: Client = api): Promise<{ changed: number }> {
  return c.post<{ changed: number }>('/admin/channels/duplicates/merge', { keep, others });
}

export function putBackups(ref: string, refs: string[], c: Client = api): Promise<AdminChannel> {
  return c.put<AdminChannel>('/admin/channels/' + enc(ref) + '/backups', { refs });
}

export async function guideCandidates(ref: string, q: string, c: Client = api, signal?: AbortSignal): Promise<GuideCandidate[]> {
  const r = await c.get<{ candidates: GuideCandidate[] | null }>('/admin/channels/' + enc(ref) + '/guide-candidates', { query: { q }, signal });
  return r.candidates ?? [];
}

// Rules

export async function listRules(c: Client = api): Promise<ChannelRule[]> {
  const r = await c.get<{ rules: ChannelRule[] | null }>('/admin/channel-rules');
  return r.rules ?? [];
}

export function createRule(rule: { enabled: boolean; match: ChannelRule['match']; action: RuleAction; position?: number }, c: Client = api): Promise<ChannelRule> {
  return c.post<ChannelRule>('/admin/channel-rules', rule);
}

export function patchRule(id: string, patch: { enabled?: boolean; match?: ChannelRule['match']; action?: RuleAction; version: number }, c: Client = api): Promise<ChannelRule> {
  return c.patch<ChannelRule>('/admin/channel-rules/' + enc(id), patch);
}

export function deleteRule(id: string, version: number, c: Client = api): Promise<void> {
  return c.delete<void>('/admin/channel-rules/' + enc(id), { query: { version } });
}

export async function orderRules(ids: string[], c: Client = api): Promise<ChannelRule[]> {
  const r = await c.put<{ rules: ChannelRule[] | null }>('/admin/channel-rules/order', { ids });
  return r.rules ?? [];
}

export function previewRule(
  req: { id?: string; position?: number; match: ChannelRule['match']; action: RuleAction },
  c: Client = api,
  signal?: AbortSignal,
): Promise<RulePreview> {
  return c.post<RulePreview>('/admin/channel-rules/preview', req, { signal });
}

// Groups and favorites lists

export async function listGroups(c: Client = api): Promise<CustomGroup[]> {
  const r = await c.get<{ groups: CustomGroup[] | null }>('/admin/channel-groups');
  return r.groups ?? [];
}

export function createGroup(g: { kind: 'group' | 'list'; name: string; number_from?: number | null }, c: Client = api): Promise<CustomGroup> {
  return c.post<CustomGroup>('/admin/channel-groups', g);
}

export function patchGroup(id: string, patch: { name?: string; number_from?: number | null; version: number }, c: Client = api): Promise<CustomGroup> {
  return c.patch<CustomGroup>('/admin/channel-groups/' + enc(id), patch);
}

export function deleteGroup(id: string, version: number, c: Client = api): Promise<void> {
  return c.delete<void>('/admin/channel-groups/' + enc(id), { query: { version } });
}

export async function orderGroups(kind: 'group' | 'list', ids: string[], c: Client = api): Promise<CustomGroup[]> {
  const r = await c.put<{ groups: CustomGroup[] | null }>('/admin/channel-groups/order', { ids }, { query: { kind } });
  return r.groups ?? [];
}

export async function sourceGroups(q: { source?: string; q?: string }, c: Client = api): Promise<SourceGroup[]> {
  const r = await c.get<{ groups: SourceGroup[] | null }>('/admin/channel-groups/source', { query: { ...q } });
  return r.groups ?? [];
}

export async function listChannelsOf(id: string, c: Client = api): Promise<ListChannel[]> {
  const r = await c.get<{ channels: ListChannel[] | null }>('/admin/channel-groups/' + enc(id) + '/channels');
  return r.channels ?? [];
}

export async function putListChannels(id: string, channels: { ref: string; name?: string | null }[], c: Client = api): Promise<ListChannel[]> {
  const r = await c.put<{ channels: ListChannel[] | null }>('/admin/channel-groups/' + enc(id) + '/channels', { channels });
  return r.channels ?? [];
}

// Per-source defaults, names and guide settings

export function getDefaults(source: string, c: Client = api): Promise<ChannelDefaults> {
  return c.get<ChannelDefaults>('/admin/channel-defaults/' + enc(source));
}

export function putDefaults(source: string, d: ChannelDefaults, c: Client = api): Promise<ChannelDefaults> {
  const body: Partial<ChannelDefaults> = { ...d };
  delete body.records_series_via;
  return c.put<ChannelDefaults>('/admin/channel-defaults/' + enc(source), body);
}

export function getNames(c: Client = api): Promise<ChannelNames> {
  return c.get<ChannelNames>('/admin/channel-names');
}

export function putNames(strips: NameStrip[], c: Client = api): Promise<ChannelNames> {
  return c.put<ChannelNames>('/admin/channel-names', { strips });
}

export function getGuideSettings(c: Client = api): Promise<GuideSettings> {
  return c.get<GuideSettings>('/admin/settings/guide');
}

export function putGuideSettings(s: GuideSettings, c: Client = api): Promise<GuideSettings> {
  return c.put<GuideSettings>('/admin/settings/guide', s);
}

// Guide sources

export async function listGuideSources(c: Client = api): Promise<GuideSource[]> {
  const r = await c.get<{ guides: GuideSource[] | null }>('/admin/guide-sources');
  return r.guides ?? [];
}

export function createGuideSource(g: GuideSourceInput, c: Client = api): Promise<GuideSource> {
  return c.post<GuideSource>('/admin/guide-sources', g);
}

export function patchGuideSource(id: string, patch: GuideSourceInput, c: Client = api): Promise<GuideSource> {
  return c.patch<GuideSource>('/admin/guide-sources/' + enc(id), patch);
}

export function deleteGuideSource(id: string, version: number, c: Client = api): Promise<void> {
  return c.delete<void>('/admin/guide-sources/' + enc(id), { query: { version } });
}

export async function orderGuideSources(ids: string[], c: Client = api): Promise<GuideSource[]> {
  const r = await c.put<{ guides: GuideSource[] | null }>('/admin/guide-sources/order', { ids });
  return r.guides ?? [];
}

export function refreshGuideSource(id: string, c: Client = api): Promise<void> {
  return c.post<void>('/admin/guide-sources/' + enc(id) + '/refresh');
}

export async function guideSuggestions(c: Client = api): Promise<GuideSuggestion[]> {
  const r = await c.get<{ suggestions: GuideSuggestion[] | null }>('/admin/guide/suggestions');
  return r.suggestions ?? [];
}

export function acceptSuggestions(by: { refs: string[] } | { min_score: number }, c: Client = api): Promise<{ changed: number }> {
  return c.post<{ changed: number }>('/admin/guide/suggestions/accept', by);
}

/** Turns down each channel's current suggestion; it stays off the list across matcher runs. */
export function dismissSuggestions(refs: string[], c: Client = api): Promise<{ changed: number }> {
  return c.post<{ changed: number }>('/admin/guide/suggestions/dismiss', { refs });
}

export function guideHealth(c: Client = api): Promise<GuideHealth> {
  return c.get<GuideHealth>('/admin/guide/health');
}

export function getProgramFixes(c: Client = api): Promise<ProgramFixes> {
  return c.get<ProgramFixes>('/admin/program-fixes');
}

export function putProgramFixes(fixes: ProgramFix[], c: Client = api): Promise<ProgramFixes> {
  return c.put<ProgramFixes>('/admin/program-fixes', { fixes });
}
