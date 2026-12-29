// Shapes of the Go server's /api/v1 responses (server/internal/api,
// server/internal/auth, server/internal/httpapi). Hand-written for now; an
// OpenAPI-generated client replaces this file later.

export interface ServerInfo {
  name: string;
  version: string;
  api_version: string;
  /** "password", "pairing", "oidc" */
  sign_in: string[];
  /** What to call the OIDC provider; present with "oidc". */
  oidc_name?: string;
  /** Optional features this server has switched on, such as "profiles"; absent from an older server (none). */
  capabilities?: string[];
}

export interface Me {
  id: string;
  username: string;
  display_name: string;
  email: string;
  is_admin: boolean;
  groups?: string[];
  session?: { id: string; method: string; signed_in_at: string };
  /** They have a password here to change (absent from a server before preferences). */
  has_password?: boolean;
  /** A kids profile (absent otherwise). */
  kids?: boolean;
  /** They have a PIN for switching to them on a shared TV (absent from a server before 1.16). */
  pin_set?: boolean;
  /** Whether their media server library is linked; absent when the server has none. */
  library?: 'connected' | 'not_connected';
  /** They have watched nothing yet: the first run is offered only then. */
  new_member?: boolean;
  /** With the profiles capability: the login's household (server/docs/profiles.md). */
  household?: Household;
  /** With the profiles capability: the session's active profile. `kids` and `pin_set` above follow it. */
  profile?: Profile;
  /** With the profiles capability: what this session may do now. */
  permissions?: ProfilePermissions;
  /** A paired device's grant; absent in a browser. */
  grant?: ProfileGrant;
  kids_pin_exempt?: boolean;
}

/** A switch the server allowed and hasn't made: switch_token confirms or cancels it, for expires_in seconds. */
export interface SwitchPrepared {
  switch_token: string;
  expires_in: number;
  profile: Profile;
}

/** What became of a switch: it can't happen anymore, it has, or none such waits (so it can't). */
export type SwitchFate = 'canceled' | 'committed' | 'unknown';

export type ProfileKind = 'grown_up' | 'kids';
export type ProfileGrant = 'household' | 'kids';

export interface Household {
  id: string;
  name: string;
}

/** A kids profile follows the same rules as a group's kids policy. An empty list blocks live TV. */
export interface KidsLimits {
  max_age: number;
  allow_unrated: boolean;
  live_categories: string[];
}

/** A person watching (server/docs/profiles.md, "The profile object"). */
export interface Profile {
  id: string;
  name: string;
  kind: ProfileKind;
  /** A preset id, or null for initials. */
  avatar: string | null;
  /** A preset color id: the initials' background. */
  color: string;
  /** Picking this profile asks for its PIN. Always false on a kids profile. */
  pin_set: boolean;
  kids_limits?: KidsLimits;
  created_at: string;
}

export interface ProfilePermissions {
  manage_profiles: boolean;
  record: boolean;
  keep: boolean;
  report_problems: boolean;
  admin: boolean;
}

/** GET /profiles. */
export interface ProfileList {
  household: Household;
  /** Oldest first. */
  profiles: Profile[];
  active_profile_id: string;
  grant?: ProfileGrant;
  kids_pin_exempt?: boolean;
}

/** POST /profiles. */
export interface ProfileCreate {
  name: string;
  kind: ProfileKind;
  avatar?: string | null;
  color?: string;
  kids_limits?: KidsLimits;
}

/** PATCH /profiles/{id}: only what is sent changes; avatar "" is initials. */
export interface ProfilePatch {
  name?: string;
  avatar?: string;
  color?: string;
  kids_limits?: KidsLimits;
}

/**
 * A person's own settings (GET and PATCH /me/preferences): the server
 * always answers with every key, a key never set at its default.
 */
export interface Preferences {
  /** "" for the title's own, or an ISO 639 code: the first of audio_languages on a server that has them. */
  audio_language: string;
  /** "auto": subtitles only when the audio isn't one of the person's languages (servers with the lists). */
  subtitles: 'off' | 'on' | 'auto';
  subtitle_language: string;
  /**
   * The person's languages in the order they prefer them, up to four each.
   * Absent from an older server, which keeps only the single languages.
   */
  audio_languages?: string[];
  subtitle_languages?: string[];
  autoplay_next: boolean;
  /** Skip intros by themselves: "default" follows the server's setting (auto_skip_intros_default). */
  auto_skip_intros: AutoSkipPref;
  /** The server's auto-skip setting, which "default" follows. Read-only; an older server doesn't say. */
  auto_skip_intros_default?: boolean;
  /** 0 for the best there is, or 480, 720, 1080. */
  max_height: number;
  data_saver: boolean;
  favorites_first: boolean;
  /** Channel refs left out of the guide and the live results. */
  hidden_channels: string[];
  /** A channel category's id, or "" for all channels. */
  guide_category: string;
  /** "" follows the device. */
  clock: '' | '12' | '24';
  start_page: 'home' | 'guide' | 'movies' | 'series';
  new_player: boolean;
  /** Every Home row once, in the person's order, with which they hid (lib/homeRows.ts). */
  home_rows: HomeRowPref[];
  /** Teams followed in the sports view, in the order added. */
  sports_teams: FollowedTeam[];
  /** The sports view's no-spoiler switch: scores and stats are hidden. */
  sports_hide_scores: boolean;
  /** They finished or skipped the first run (favorite channels, subtitle language) on any device. */
  first_run_done: boolean;
  /**
   * The guide's channel categories in the person's order, with which they hid
   * (lib/guideCategories.ts); undefined from a server before 1.17.1.
   */
  guide_categories?: CategoryPref[];
}

/** A team a person follows (sports_teams). */
export interface FollowedTeam {
  name: string;
  abbr?: string;
  /** "#rrggbb". */
  color?: string;
  sport?: Sport;
}

export type Sport = 'football' | 'basketball' | 'hockey' | 'baseball' | 'soccer' | 'other';

/** One side of a game (GET /sports). */
export interface SportsTeam {
  name: string;
  short?: string;
  abbr: string;
  color?: string;
  /** The team's logo, a GET /sports/logos path, when the scores source names one; draw abbr without it. */
  logo?: string;
  /** Absent when no scores source covers the game, or before it starts. */
  score?: string;
  winner?: boolean;
  followed?: boolean;
}

/** A channel of the person's that shows a game, with the guide's program. */
export interface SportsChannel {
  channel: Item;
  title: string;
  subtitle?: string;
  start: string;
  stop: string;
  /** The program is on now. */
  live?: boolean;
  catchup?: boolean;
  live_mark?: boolean;
  recording?: ProgrammeRecording;
}

/** A game on the person's channels. teams are away then home when home_known. */
export interface SportsGame {
  id: string;
  sport: Sport;
  league: string;
  start: string;
  stop: string;
  state: 'pre' | 'live' | 'post';
  /** The scores source's status ("4:12 - 3rd", "Final"). */
  detail?: string;
  clock?: string;
  period?: number;
  home_known?: boolean;
  teams: [SportsTeam, SportsTeam];
  /** A scores source covers the game. */
  scored?: boolean;
  /** For GET /sports/stats. */
  event?: string;
  followed?: boolean;
  /** Best first; none for a followed team's game no channel shows. */
  channels: SportsChannel[];
}

/** GET /sports. */
export interface SportsView {
  /** "" when the admin hasn't turned scores on. */
  scores_source: '' | 'espn';
  scores_error?: boolean;
  sports: Sport[];
  games: SportsGame[];
  /** With ?finals=1 (servers after 1.17.1): the games over in the last day, most recent first. */
  finals?: SportsGame[];
  incomplete?: boolean;
}

/** A team to follow (GET /sports/teams). */
export interface SportsTeamEntry {
  name: string;
  abbr: string;
  color?: string;
  logo?: string;
  sport: Sport;
  league?: string;
  followed?: boolean;
}

/** One quick stat: away_share is the away team's part of the bar, 0 to 1. */
export interface SportsStat {
  label: string;
  away: string;
  home: string;
  away_share: number;
}

/** GET and PUT /admin/settings/sports. */
export interface SportsSettingsBody {
  settings: { scores_source: '' | 'espn'; leagues: string[] };
  sources: { id: string; name: string; note: string }[];
  leagues: { key: string; name: string; sport: Sport }[];
  error?: string;
  /** How each picked league was last read: from ESPN, or its own feed when ESPN failed (server 1.18+). */
  status?: SportsLeagueStatus[];
}

/** Where a league's scores last came from. */
export interface SportsLeagueStatus {
  league: string;
  /** 'espn', or a league's own feed ('nhle', 'mlbam'); missing when not read yet. */
  source?: string;
  source_name?: string;
  read_at?: string;
  /** The last read's failure: ESPN's when the league's own feed took over. */
  error?: string;
}

/** One of a person's guide categories: its id (GET /categories) and whether they hid it. */
export interface CategoryPref {
  id: string;
  hidden: boolean;
}

/** One of a person's Home rows: its id and whether they hid it. */
export interface HomeRowPref {
  id: string;
  hidden: boolean;
}

/** What PATCH /me/preferences takes: any of the keys, null to put one back to its default. */
export type PreferencesPatch = { [K in Exclude<keyof Preferences, 'auto_skip_intros_default'>]?: Preferences[K] | null };

export type AutoSkipPref = 'default' | 'on' | 'off';

/** One of a person's signed-in or paired devices (GET /me/devices). */
export interface Device {
  id: string;
  name: string;
  /** "web", "tv"... */
  kind: string;
  /** How it signed in: "password", "oidc", "pairing". */
  method: string;
  created_at: string;
  last_seen_at: string;
  expires_at: string;
  /** The one asking. */
  current: boolean;
}

export interface DeviceList {
  items: Device[];
}

export interface TokenResponse {
  expires_in: number;
  refresh_expires_in: number;
  session_id: string;
  user?: Me;
}

export interface PairDevice {
  device_name: string;
  device_kind: string;
  expires_in: number;
}

/** recording: a DVR recording (GET /recordings), played like a film. */
export type ItemKind = 'channel' | 'movie' | 'series' | 'season' | 'episode' | 'recording';

export interface SourceBrief {
  id: string;
  name: string;
  kind: string;
}

export interface Item {
  ref: string;
  kind: ItemKind;
  title: string;
  year?: number;
  category?: string;
  number?: number;
  /** A path on this server, /api/v1/images/... */
  image?: string;
  rating?: number;
  /** Review-site scores, each absent when unknown. */
  ratings?: Ratings;
  genres?: string[];
  added?: string;
  /** The day a film or series came out or comes out (YYYY-MM-DD), when its source says. After today: coming soon. */
  released?: string;
  /** From a media library the server holds (Jellyfin, Emby, Plex), not a stream. Set on home rows and More like this. */
  owned?: boolean;
  /**
   * A film a media library streams rather than holds (a STRM file, such as the Discover catalog's): it may take a few
   * seconds to start, and Keep in the library asks for a copy.
   */
  streams?: boolean;
  provider_ids?: Record<string, string>;
  parent?: string;
  source: SourceBrief;
  also_in?: { ref: string; source: SourceBrief }[];
  /** A channel's program on now, in search results. */
  now?: Programme;
  /** A channel whose source keeps an archive of it: how many days back. */
  catchup?: { days: number };
}

/** IMDb and TMDb out of 10; Rotten Tomatoes critic and audience scores in percent. */
export interface Ratings {
  imdb?: number;
  rt_critic?: number;
  rt_audience?: number;
  tmdb?: number;
}

/** A trailer file the item's source holds: played by ref with trailer: true. */
export interface LocalTrailer {
  ref: string;
  title?: string;
  duration_seconds?: number;
}

export interface Detail extends Item {
  overview?: string;
  directors?: string[];
  cast?: string[];
  runtime_seconds?: number;
  backdrop?: string;
  /** The trailer on YouTube, a watch URL. */
  trailer?: string;
  local_trailers?: LocalTrailer[];
  resume_seconds?: number;
  played?: boolean;
  favorite?: boolean;
  partial?: boolean;
  /** The title plays from a stream and the user may ask for it to be kept in the library. */
  keep?: boolean;
  report_issue?: boolean;
  /** The item is a Jellyfin film or episode: its subtitles can be searched for and downloaded (GET /items/{ref}/subtitles/search). */
  subtitle_search?: boolean;
}

/** One subtitle a Jellyfin subtitle provider offers (GET /items/{ref}/subtitles/search). */
export interface SubtitleResult {
  /** For POST /items/{ref}/subtitles/{id}. */
  id: string;
  name: string;
  provider?: string;
  format?: string;
  downloads?: number;
  /** The provider matched this video file's hash. */
  hash_match?: boolean;
}

/** Where a streamed title stands for keeping in the library (GET/POST /items/{ref}/keep). */
export interface KeepState {
  state: 'none' | 'requested' | 'waiting' | 'partial' | 'available' | 'blocked';
  /** With waiting: the day the release is expected (YYYY-MM-DD), when known. */
  release?: string;
}

export interface Page {
  items: Item[];
  next?: string;
}

export interface Items {
  items: Item[];
  /** A search a source hadn't finished in time: ask again shortly for its results. */
  incomplete?: boolean;
  /**
   * On a search, the kinds asked for that have more results than these; on an
   * incomplete one, also the kinds the unfinished source serves, which may.
   */
  more?: ItemKind[];
}

/** One line of GET /api/v1/search/dialogue (with the server's dialogue_search capability). */
export interface DialogueHit {
  /** The film or episode; an episode names its series, season and number. */
  item: Item & { series?: string; series_title?: string; season?: number };
  /** When the line is spoken, in milliseconds from the start. */
  start_ms: number;
  end_ms: number;
  /** The line, without markup; before and after are those either side of it. */
  line: string;
  before?: string;
  after?: string;
  /** The line has the words as typed, in order. */
  phrase: boolean;
}

export interface DialogueHits {
  hits: DialogueHit[];
}

/** An action POST /api/v1/assistant offers (with the server's assistant capability). */
export interface AssistantAction {
  /** play a film or episode (from start_ms if set); open a title's page. */
  type: 'play' | 'open';
  item: {
    ref: string;
    kind: 'movie' | 'series' | 'episode';
    title: string;
    year?: number;
    image?: string;
    /** An episode's series ref, series title, season and number. */
    series?: string;
    series_title?: string;
    season?: number;
    episode?: number;
  };
  /** Where to start, in ms: a found line's moment. */
  start_ms?: number;
}

/** POST /api/v1/assistant's answer: "Describe it". */
export interface AssistantResponse {
  reply: string;
  actions: AssistantAction[];
  /** Send with a follow-up; empty when the conversation can't go on. */
  conversation: string;
  /** The month's spending has reached the server's cap. */
  resting?: boolean;
}

export interface Category {
  id: string;
  kind: ItemKind;
  name: string;
  items: number;
  source: SourceBrief;
  /** Whether the person hid this channel category; only with ?all=true. */
  hidden?: boolean;
}

export type Sort = 'title' | 'added' | 'year' | 'rating' | 'number';

/** A genre of films or series and how many titles have it (GET /genres). */
export interface Genre {
  name: string;
  items: number;
}

/** GET /api/v1/genres?kind=movie|series, most titles first. */
export interface Genres {
  genres: Genre[];
}

/** GET /api/v1/library/landing: what the caller has, with no recommendations. */
export interface Landing {
  genres: LandingGenre[];
  decades: LandingDecade[];
  collections: Collection[];
  favorites_count: number;
  /** Home's coming_soon row, of the landing's kind; absent when there is nothing coming. */
  coming_soon?: HomeRow;
  /** Shelves of what the caller's libraries stream rather than hold (Top rated to stream, then one per source of the catalog, then by genre); absent when none. */
  stream_now?: HomeRow[];
}

export interface LandingGenre {
  name: string;
  count: number;
  /** The poster of its best-rated item. */
  image?: string;
}

/** decade is the first year, 0 for everything before 1970 ("Older"). */
export interface LandingDecade {
  decade: number;
  label: string;
  count: number;
}

/** A Jellyfin or Emby BoxSet: count is what the caller sees, owned_count what the server holds files for. */
export interface Collection {
  ref: string;
  name: string;
  count: number;
  owned_count: number;
  image?: string;
  /** Its first three items' posters. */
  images: string[];
  source: SourceBrief;
}

/** GET /api/v1/collections/{ref}. */
export interface CollectionDetail extends Collection {
  /** Wide artwork for the hero band (the collection's own or one of its titles'); older servers send none. */
  backdrop?: string;
  /** Its description, if the source keeps one. */
  overview?: string;
  items: Item[];
}

// Admin

export interface SourceStatus {
  loaded: boolean;
  error?: string;
  identity?: 'shared' | 'per_user';
  capabilities?: string[];
}

export interface Source {
  id: string;
  kind: string;
  name: string;
  enabled: boolean;
  position: number;
  config: Record<string, unknown>;
  /** Paths of the secrets that are set (e.g. "password", "url"). */
  secrets_set: string[];
  allow_hosts: string[];
  /** For each setting naming an environment variable (AIOStreams's manifest_url_env), whether it is set. */
  env_set?: Record<string, boolean>;
  created_at: string;
  updated_at: string;
  status?: SourceStatus;
}

export interface Run {
  view: string;
  started: string;
  finished: string;
  ok: boolean;
  error?: string;
  items: number;
  changed: number;
}

export interface Account {
  user_id: string;
  username: string;
  account_id: string;
}

export interface Policy {
  admin?: boolean;
  /** Source IDs, or "*" for every enabled source. Absent: neither grants nor restricts. */
  sources?: string[];
  prefer?: string[];
  /** Kids profile: blocked content ratings and the live categories allowed. */
  kids?: KidsPolicy;
}

export interface KidsPolicy {
  /** Highest allowed age, 0 (all ages) to 18. */
  max_age: number;
  allow_unrated: boolean;
  /** Allowed live TV category names. An empty list blocks live TV. */
  live_categories: string[];
}

export interface Member {
  user_id: string;
  username: string;
}

export interface Group {
  id: string;
  name: string;
  oidc_group: string | null;
  policy: Policy;
  members: Member[];
  created_at: string;
}

/** A user as admins see it (GET /admin/users). */
export interface AdminUser {
  id: string;
  username: string;
  display_name: string;
  email: string;
  /** An admin by their own flag or by a group. */
  admin: boolean;
  /** Their own admin flag alone. */
  admin_flag: boolean;
  disabled: boolean;
  created_at: string;
  last_seen_at: string | null;
  sign_in: { password: boolean; oidc: boolean; devices: number };
  groups: { id: string; name: string; admin: boolean }[];
}

export interface UserList {
  users: AdminUser[];
}

export interface SourceList {
  sources: Source[];
}

/** The limits an admin sets on playing (GET /admin/server's settings, PUT /admin/settings/playback). */
/** PlaybackSettings.max_height_applies_to. */
export type MaxHeightAppliesTo = 'conversions' | 'all';

export interface PlaybackSettings {
  /** Conversions at once; 0 for no limit, as the two below. */
  max_transcodes: number;
  max_sessions: number;
  max_sessions_per_user: number;
  /** The tallest picture a conversion makes; 0 for no limit. */
  max_height: number;
  /**
   * What max_height limits: only conversions (a device that plays a taller
   * picture as it is gets it), or every play.
   */
  max_height_applies_to: MaxHeightAppliesTo;
  /**
   * Prefer a streamed copy to avoid a conversion: an owned film or episode
   * whose video would be converted plays a streamed copy that the device
   * plays without a conversion, as good as the conversion.
   */
  prefer_streamed: boolean;
  /**
   * Skip intros automatically, for everyone who hasn't chosen in their own
   * settings. An older server doesn't say.
   */
  auto_skip_intros?: boolean;
  /**
   * Pass channels through: a channel whose provider serves HLS the device
   * plays as it is is relayed with no FFmpeg. Off, every channel
   * is converted or repackaged. An older server doesn't say.
   */
  passthrough?: boolean;
  /** The subtitle languages kept; none for all. */
  subtitle_languages: string[];
}

/** PUT /admin/settings/playback's body: the keys to change, null to go back to the deployment's value. */
export type PlaybackSettingsPatch = { [K in keyof PlaybackSettings]?: PlaybackSettings[K] | null };

/** What the server answers after a change: the settings in force, the deployment's, and which are overridden. */
export interface PlaybackSettingsState {
  settings: PlaybackSettings;
  defaults: PlaybackSettings;
  overridden: (keyof PlaybackSettings)[];
}

/** GET /admin/server: how this server is deployed, and its playback limits. */
export interface AdminServer extends PlaybackSettingsState {
  version: string;
  /** Epoch seconds. */
  started_at: number;
  base_url: string;
  /** streamed_sources: a source of streamed copies (AIOStreams) is configured. */
  playback: { available: boolean; hwaccel: string; libplacebo: string; streamed_sources?: boolean };
  sign_in: {
    oidc: boolean;
    oidc_name?: string;
    oidc_issuer?: string;
    oidc_create_users?: boolean;
    oidc_require_group?: boolean;
    /** False when no one signs in with a password (REELTINEE_PASSWORD_LOGIN=false). */
    password?: boolean;
    password_hosts?: string[];
  };
  storage: {
    data_dir: string;
    transcode_dir: string;
    image_cache_dir: string;
    image_cache_limit_bytes: number;
    image_cache_bytes?: number;
  };
  /** "Describe it": its month's spending and cap, in US dollars (absent from an older server). */
  assistant?: { on: boolean; month: string; spent_usd: number; cap_usd: number; calls: number; resting: boolean };
}

/** A play under way, as admins see it (GET /admin/sessions). */
export interface AdminSession {
  id: string;
  user: { id: string; username: string };
  item: { ref: string; title?: string };
  source: SourceBrief;
  method: PlayMethod;
  live?: boolean;
  reasons: string[];
  started_at: string;
  last_active_at: string;
  position_ms: number;
  paused?: boolean;
  /** The server holding the play, when servers share a Postgres database. */
  server?: string;
}

export interface AdminSessions {
  sessions: AdminSession[];
}

// Playback (server/internal/api/playback.go, state.go)

/** A built-in device profile name; the server also takes a profile object. */
export type ProfileName = 'chrome' | 'edge' | 'safari' | 'default';

/** One video codec a device decodes (the server's playback.VideoSupport). */
export interface VideoSupport {
  /** ffprobe's name: h264, hevc, av1, vp9. */
  codec: string;
  /** Ten times the level for H.264 and HEVC (51 is 5.1); no limit if unset. */
  max_level?: number;
  /** 8 if unset. */
  max_bit_depth?: number;
  /** The HDR kinds shown as HDR (hdr10, hlg, dovi); others are tone-mapped. */
  hdr?: string[];
}

/** One audio codec a device decodes (playback.AudioSupport). */
export interface AudioSupport {
  /** aac, ac3, eac3, mp3, opus, flac, alac. */
  codec: string;
  /** 2 if unset. */
  max_channels?: number;
}

/** What a device says it can play (playback.DeviceProfile). */
export interface DeviceProfile {
  /** What the server's log calls the device. */
  name: string;
  /** The containers it plays as files; "hls" means it plays HLS itself. */
  containers: string[];
  video: VideoSupport[];
  audio: AudioSupport[];
  /** It plays HLS, with fragmented-MP4 segments: what the server makes. */
  hls: boolean;
  fmp4: boolean;
  /** Bits per second; no limit if unset. */
  max_bitrate?: number;
  /** The tallest picture wanted; no limit if unset. */
  max_height?: number;
}

export interface PlayRequest {
  /** The item's ref. */
  item: string;
  /** The app asking ("web" here) and its version: logged and counted by the server, never stored with the person. */
  client?: string;
  app_version?: string;
  /** The item is a local trailer: the server keeps no watch state for it. */
  trailer?: boolean;
  start_ms: number;
  /**
   * The length of the copy start_ms was measured in: the duration_ms of
   * the ticket the position is carried from. The server scales start_ms
   * to the new copy's length when the two differ by more than 1%, and
   * the ticket's start_ms says where it starts.
   */
  start_duration_ms?: number;
  /** A built-in profile's name, or what the device plays (lib/deviceProfile.ts). */
  profile?: ProfileName | DeviceProfile;
  /** An audio stream index from a ticket's tracks. */
  audio?: number;
  /**
   * A subtitle stream index from a ticket's tracks: a "none" (text) track
   * makes the ticket serve it as WebVTT, a "burn-in" one is burned into
   * the picture.
   */
  subtitle?: number;
  max_height?: number;
  /**
   * A version id from a ticket's versions: play that one rather than the
   * one the server chooses. For an item with several versions, audio and
   * subtitle count only with version (stream indexes are a version's own).
   */
  version?: string;
  /**
   * The viewer's languages (ISO 639-2, as tracks give them): the server
   * prefers a version with them, and plays those tracks when audio or
   * subtitle names none.
   */
  audio_language?: string;
  subtitle_language?: string;
  /**
   * The viewer's languages in order, and their subtitles preference
   * (servers with the lists; an older one ignores them and goes by the
   * single languages, sent too).
   */
  audio_languages?: string[];
  subtitle_languages?: string[];
  subtitles?: 'off' | 'on' | 'auto';
  /**
   * For the new player: a live channel also serves the session's raw
   * ingest (ticket.raw_url, probe_url), and a film or episode the new
   * player can play from its file is a direct ticket whose file is
   * raw_url. Ignored for anything else.
   */
  raw?: boolean;
  /**
   * On a channel: the channels before and after it in the guide's order,
   * where a channel change goes. The server probes them ahead, with a
   * connection to spare, so a change to one starts sooner.
   */
  next_channels?: string[];
  /**
   * With raw: what the new player's decoder keeps up with on this device
   * (lib/deviceProfile.ts rawDecodeLimit). A film or episode past it is
   * not played from its file but the usual way.
   */
  raw_limit?: RawLimit;
  /**
   * With raw: audio past the server's table the new player decodes in
   * this browser (its rawAudio(), webgpu/host/AudioSupport.ts): "he-aac"
   * is HE-AAC v1 and v2, and AAC whose ADTS headers say Main.
   */
  raw_audio?: string[];
  /** Convert the video even if the profile says the device plays it: the second try after the browser refused a ticket. */
  convert?: boolean;
  /** version is the one an earlier ticket chose, kept for its track indexes: not the viewer's pick. */
  version_auto?: boolean;
  /**
   * Version ids this device just refused (no frame of their tickets
   * showed): the server chooses among the others, or converts the best
   * when none of them would play with its video as it is. Ignored with
   * version.
   */
  exclude_versions?: string[];
  /**
   * version is a streamed copy the player fell back on because the owned
   * copy wouldn't play, not the viewer's pick (only the server's log
   * tells the two apart).
   */
  streamed_fallback?: boolean;
  /**
   * Low data mode: the server holds the play to 720p and about
   * 4 Mbit/s, and may prefer a small streamed copy to converting the owned one.
   */
  low_data?: boolean;
  /** The owned copy, never a streamed one the server would prefer: the retry after a streamed_preferred ticket failed. */
  owned?: boolean;
  /**
   * A past program on the channel item, from the archive: its start
   * (and stop) as the guide gives them. start_ms is then from the
   * program's start.
   */
  catchup?: CatchupRequest;
}

export interface CatchupRequest {
  start: string;
  stop?: string;
  /** The program on now, from its start (Start over): the ticket is start_over. */
  start_over?: boolean;
}

export type PlayMethod = 'direct' | 'remux' | 'transcode';

export interface AudioTrack {
  index: number;
  language?: string;
  label: string;
  codec: string;
  channels?: number;
  default?: boolean;
  selected?: boolean;
}

export interface SubtitleTrack {
  index: number;
  language?: string;
  label: string;
  forced?: boolean;
  default?: boolean;
  /** A subtitle file the media server keeps beside the video (a downloaded one), not a stream in it; always "webvtt" with a url. */
  external?: boolean;
  /**
   * "webvtt": url is a WebVTT file, growing while the session converts.
   * "burn-in": a picture-based track, shown only in a ticket asked for it
   * (POST /playback's subtitle). "picture": a picture-based track of a
   * raw direct ticket, whose url is WebVTT whose cues are pictures
   * (lib/vtt.ts PictureCue), for the page to draw over the new player's
   * picture. "none": a text track a direct ticket
   * doesn't serve; a ticket asked for it serves it as WebVTT. "captions":
   * CEA-608 closed captions (CC1) in the video, the index the video
   * stream's: in an HLS session's, shown as the captions text track hls.js
   * or the browser makes; on a raw ticket, read and shown by the Reeltinee
   * engine itself.
   */
  delivery: 'webvtt' | 'burn-in' | 'picture' | 'captions' | 'none';
  url?: string;
  /** The track the ticket was asked for (a selected burn-in track is in the picture). */
  selected?: boolean;
}

/**
 * POST /api/v1/playback. url is on the server and signed (?exp=&sig=):
 * the file itself for direct, an HLS master playlist for remux and
 * transcode, where the player's time 0 is the item's start_offset_ms.
 */
/** PlayRequest.raw_limit: 0 or absent is no limit. */
export interface RawLimit {
  /** The most pixels a second (width × height × frames a second) decoded in time. */
  max_pixel_rate?: number;
  /** The deepest video, in bits, decoded in time. */
  max_bit_depth?: number;
  /** Low data mode's cap: a file taller than this, or of a higher bitrate (bit/s), isn't decoded in the browser. */
  max_height?: number;
  max_bitrate?: number;
}

/** A picture size a ticket offers (Ticket.qualities). */
export interface Quality {
  /** The max_height a play asks for to get it. */
  height: number;
  /** Its name in a menu, such as 720p. */
  label: string;
}

export interface Ticket {
  id: string;
  method: PlayMethod;
  url: string;
  start_offset_ms: number;
  duration_ms: number;
  /**
   * The item position the ticket starts at: the request's start_ms, or
   * that scaled to this copy's length (start_duration_ms). Absent for a
   * channel, and for a start at 0.
   */
  start_ms?: number;
  tracks: { audio: AudioTrack[]; subtitles: SubtitleTrack[] };
  reasons: string[];
  /**
   * A live channel: always HLS, duration_ms and start_offset_ms 0, a
   * sliding playlist the server won't seek in (seek is a 409 not_seekable),
   * and progress that keeps the ticket alive but is never stored.
   */
  live?: boolean;
  /** A catch-up ticket's program: a finite, seekable session of its length. */
  programme?: Programme;
  /**
   * A catch-up ticket for the program on now (Start over): duration_ms is
   * the whole program, aired_ms how much of it had aired at this answer.
   * The player counts aired_ms on with its own clock as the end of its
   * seek bar and switches to the channel on reaching it; a seek past it is
   * 409 not_aired.
   */
  start_over?: boolean;
  aired_ms?: number;
  /** The item's versions when it has more than one; the selected one is playing. Streamed copies come last. */
  versions?: MediaVersion[];
  /** The ticket plays a streamed copy of the owned item (the selected version is streamed): label it so. */
  streamed?: boolean;
  /**
   * A live channel whose provider's own HLS is passed through as it is,
   * with no FFmpeg: url is the provider's playlist, signed, and there is
   * no raw_url. If the browser's player can't play it, ask again with
   * convert.
   */
  passthrough?: boolean;
  /**
   * The server chose the streamed copy itself to avoid converting the owned
   * copy: if it won't play, ask again with owned for the owned copy.
   */
  streamed_preferred?: boolean;
  /**
   * The stretches of the item a player can offer to skip, in order, in
   * item positions (as start_ms; an HLS ticket's time 0 is
   * start_offset_ms). Absent when the source knows none.
   */
  segments?: Segment[];
  /**
   * The kinds of segments the player skips by itself for this viewer
   * ("intro" with their auto-skip setting on), when playback enters one,
   * not when the viewer seeks into it. Absent: none.
   */
  auto_skip?: string[];
  /**
   * Preview thumbnails for the seek bar, when the source made them for the
   * version playing (Jellyfin 10.9+). In item time, like segments.
   */
  trickplay?: Trickplay;
  /** GET /playback/{id}/on-screen may say who is on screen (Jellyfin with the X-Ray plugin). */
  on_screen?: boolean;
  /**
   * The picture sizes below the source's a player may offer besides Auto,
   * tallest first; a play asks for one with max_height, converted on the
   * server. Absent when there is none.
   */
  qualities?: Quality[];
  /**
   * A live ticket asked with raw: the session's ingest as copied MPEG-TS
   * segments (a sliding HLS playlist) and its server-side probe
   * (probe_url plus kind=streams or kind=frame, ffprobe's JSON). A film's
   * or episode's direct ticket asked with raw: its original file (url
   * itself, read in byte ranges) and ffprobe's JSON about it; its WebVTT
   * subtitles are then read from the file (url plus from=<ms>).
   */
  raw_url?: string;
  probe_url?: string;
}

/**
 * GET /items/{ref}/next: the episode after an episode (the next in its
 * season, or the first of the next season) and that season's number;
 * item is absent when there is none.
 */
export interface NextEpisode {
  item?: Item;
  season?: number;
}

/** A stretch of an item: its intro, a recap, a preview of the next episode, or the credits. */
export interface Segment {
  type: 'intro' | 'recap' | 'preview' | 'credits';
  start_ms: number;
  end_ms: number;
  /** The community database the marker came from ("IntroDB", "SkipDB"), when the library had none. */
  credit?: string;
  /** The attribution that database's license asks for, shown with the button. */
  credit_text?: string;
}

/**
 * A ticket's seek bar preview thumbnails: count pictures of width by height
 * pixels, one every interval_ms from the item's start, on sheets of
 * tile_width across and tile_height down, in order. The sheets are
 * GET /api/v1/playback/{id}/trickplay/{n}.jpg.
 */
export interface Trickplay {
  width: number;
  height: number;
  tile_width: number;
  tile_height: number;
  count: number;
  interval_ms: number;
  sheets: number;
}

/** Someone in an item's cast; image is a path on this server. */
export interface Person {
  name: string;
  role?: string;
  kind: string;
  image?: string;
}

/**
 * Who is on screen, and when, in item time: the people of the scene where
 * start_ms <= t < end_ms, by their place in people, leading roles first.
 */
export interface OnScreen {
  /** A rough first result, better at a later play. */
  preview?: boolean;
  people: Person[];
  scenes: { start_ms: number; end_ms: number; people: number[] }[];
  /** Without scenes: the title's leading actors, on screen or not. */
  cast?: Person[];
}

/** One of an item's versions, e.g. "2160p HEVC HDR10 · TrueHD 7.1 · 31 Mbps". */
export interface MediaVersion {
  id: string;
  label: string;
  selected?: boolean;
  /**
   * A streamed copy of the owned item (AIOStreams's, found by its exact
   * IMDb or TMDB ID), listed after the library's own versions; its label
   * starts "Streamed".
   */
  streamed?: boolean;
}

/** POST /api/v1/playback/{id}/seek: time 0 is now offset_ms; reload the playlist when restarted. */
export interface SeekResult {
  offset_ms: number;
  restarted: boolean;
}

/** An item in a home row; position_ms and duration_ms are set in continue watching. */
export interface HomeItem extends Item {
  position_ms?: number;
  duration_ms?: number;
  /** In up_next: the episode's series ref, title and season. */
  series?: string;
  series_title?: string;
  season?: number;
  /** In ready_for_you: the notification it comes from (dismiss it by id) and why it's there. */
  ready?: ReadyNote;
}

export type NotificationKind = 'requested' | 'recording' | 'episode';

export interface ReadyNote {
  id: string;
  kind: NotificationKind;
  body?: string;
}

/** One item of GET /me/notifications: title is what's ready, body why. */
export interface Notification {
  id: string;
  kind: NotificationKind;
  title: string;
  body?: string;
  ref?: string;
  created_at: string;
  seen: boolean;
}

export interface Notifications {
  unseen: number;
  items: Notification[];
  /** The server can send to iPhones. */
  push: boolean;
}

export interface HomeRow {
  /** "continue_watching", "favorites", "recently_added", "top_rated", "because_you_watched" (then "_2" and on) */
  id: string;
  title: string;
  items: HomeItem[];
  /** A "Because you watched" row's title: the film or series it is for. */
  because?: Item;
}

export interface Home {
  rows: HomeRow[];
}

// The guide (server/internal/api/guide.go)

/** A guide entry. Times are RFC 3339; catchup means the source can replay it. */
export interface Programme {
  start: string;
  stop: string;
  title: string;
  subtitle?: string;
  description?: string;
  categories?: string[];
  /** It has ended and is in the channel's archive: POST /playback can play it (PlayRequest.catchup). */
  catchup?: boolean;
  /** It is on now and can be played from its start from the channel's archive (PlayRequest.catchup.start_over). */
  start_over?: boolean;
  /** The caller's recording of it, or the series rule that will record it, when the DVR is on. */
  recording?: ProgrammeRecording;
  /** Its poster or the guide's own picture, an image-proxy path; absent, show the channel's image. */
  image?: string;
  /** Its wide art, an image-proxy path, when known. */
  backdrop?: string;
}

/** A channel and its programs overlapping the window, by start. */
export interface GuideChannel {
  channel: Item;
  programmes: Programme[];
  /** The caller may record this channel's programs (POST /recordings). */
  recordable?: boolean;
}

/**
 * GET /api/v1/guide: a page of channels in channel-number order. next is
 * the cursor of the next page; incomplete means some source's guide is
 * still loading or couldn't be read, so ask again shortly.
 */
export interface Guide {
  from: string;
  to: string;
  channels: GuideChannel[];
  next?: string;
  incomplete?: boolean;
}

/** GET /api/v1/channels/{ref}/now: the program on now and the one after, each null if unknown. */
export interface NowNext {
  channel: Item;
  now: Programme | null;
  next: Programme | null;
  incomplete?: boolean;
  /** As GuideChannel's. */
  recordable?: boolean;
}

// The DVR (server/internal/api/dvr.go, dvr_settings.go).

/** A program's mark in the guide: its recording's id and state, or state "series" (no id) for the series rule that will record it. */
export interface ProgrammeRecording {
  id?: string;
  state: RecordingState | 'series';
  series?: string;
}

export type RecordingState = 'scheduled' | 'recording' | 'completed' | 'stopped' | 'interrupted' | 'failed';

/** GET /dvr: what the caller may do with the DVR. */
export interface DVRInfo {
  enabled: boolean;
  can_record: boolean;
  series: boolean;
  visibility: DVRVisibility;
  choose_visibility: boolean;
  padding_before_min: number;
  padding_after_min: number;
  retention_days: number;
  quota_recordings: number;
  scheduled: number;
  /** POST /recordings/{id}/stop is there: stop a recording under way and keep it. Absent on older servers. */
  stop?: boolean;
}

export type DVRVisibility = 'shared' | 'private' | 'per_recording';

export interface Recording {
  id: string;
  /** The ref to play, once there is something to play. */
  item?: string;
  channel: string;
  channel_name?: string;
  channel_image?: string;
  source: SourceBrief;
  title: string;
  subtitle?: string;
  description?: string;
  programme_start: string;
  programme_stop: string;
  start: string;
  stop: string;
  state: RecordingState;
  shared: boolean;
  owner: { id: string; username: string } | null;
  mine: boolean;
  can_delete: boolean;
  bytes: number;
  finished_at: string | null;
  /** When the server's retention deletes it; null if it keeps it. */
  expires_at: string | null;
  series?: string;
  overlaps: number;
  conflict: boolean;
  position_ms?: number;
  duration_ms?: number;
  played?: boolean;
}

export interface RecordingSeries {
  id: string;
  channel: string;
  channel_name?: string;
  source: SourceBrief;
  title: string;
  new_only: boolean;
  shared: boolean;
  owner: { id: string; username: string } | null;
  mine: boolean;
  can_delete: boolean;
  keep_last: number;
  recordings: number;
  created_at: string;
  /** Why the rule records nothing new now, when it can't. */
  problem?: 'channel_gone' | 'no_guide';
}

export interface ScheduleRequest {
  channel: string;
  /** The program's start, as the guide gives it. */
  start: string;
  padding_before_min?: number;
  padding_after_min?: number;
  shared?: boolean;
  series?: 'all' | 'new';
  keep_last?: number;
}

export interface DVRWarning {
  code: string;
  message: string;
  recordings?: string[];
}

export interface ScheduleResult {
  recording?: Recording;
  series?: RecordingSeries;
  warnings: DVRWarning[];
}

export interface DVRSettings {
  enabled: boolean;
  record: 'everyone' | 'admins' | 'per_user';
  visibility: DVRVisibility;
  retention_days: number;
  retention_gb: number;
  series: boolean;
  padding_before_min: number;
  padding_after_min: number;
  commercial_skip: 'off' | 'recorder';
  max_concurrent: number;
  quota_recordings: number;
  quota_gb: number;
}

export type DVRSettingsPatch = { [K in keyof DVRSettings]?: DVRSettings[K] | null };

/** GET/PUT /admin/settings/dvr. */
export interface DVRSettingsState {
  settings: DVRSettings;
  defaults: DVRSettings;
  overridden: (keyof DVRSettings)[];
  /** On, and some source can record. */
  active: boolean;
  recorders: { source: SourceBrief; max_concurrent: number }[];
  recordings: number;
  bytes: number;
}

export interface DVRUser {
  id: string;
  username: string;
  display_name: string;
  admin: boolean;
  may_record: boolean;
}
