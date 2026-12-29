package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/recorder"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Offline downloads.
//
// A member may save a film or an episode from their own media library
// (a Jellyfin or Emby server) to watch on their iPhone or iPad without a
// connection. The server converts it to a lighter copy (H.264 and AAC in
// fragmented-MP4 HLS, at most 720 or 1080 lines; download_job.go) on the
// GPU, keeps the copy in storage for KeepDays, and the app downloads it
// into its own sandbox.
//
// What may be saved is decided here, not by the app (App Store guideline
// 5.2.3): only a film or episode of a library source
// whose media is a file the library holds. Live TV, catch-up, recordings,
// IPTV films (Xtream, M3U), AIOStreams, a library's streamed titles (STRM
// files, Gelato's, Discover's) and trailers are refused.
//
// The device's copy plays until expires_at, 30 days after it was saved or
// last synced: each POST /downloads/sync moves it on, as long as downloads
// are on, the member may download and still sees the title. Otherwise the
// sync answers the download revoked and the app deletes it. Turning
// downloads off (Settings, Downloads, or REELTINEE_DOWNLOADS_ENABLED) thus
// takes every copy off every device at its next sync, with no app release.

// Download limits.
// A member may ask for 20 copies at once (a season), then one every 3 s.
const (
	downloadAskBurst = 20
	downloadAskEvery = 3 * time.Second
)

const (
	// downloadLicense is how long a device's copy plays without a sync.
	downloadLicense = 30 * 24 * time.Hour
	// downloadURLTTL is how long a ready copy's signed URLs are good for:
	// a download in the background can take hours on a slow network.
	downloadURLTTL = 24 * time.Hour
	// maxDownloadsPerUser bounds a member's downloads.
	maxDownloadsPerUser = 200
	// maxDownloadAttempts is how often a copy is tried before it fails.
	maxDownloadAttempts = 3
	// maxDownloadSync bounds the entries of one sync.
	maxDownloadSync = 500
	// downloadSourceTimeout bounds each call to the source.
	downloadSourceTimeout = 30 * time.Second
)

// Download states.
const (
	downloadQueued    = "queued"
	downloadPreparing = "preparing"
	downloadReady     = "ready"
	downloadFailed    = "failed"
)

// Why a sync revokes a download (DownloadRevoked.Reason).
const (
	revokedOff         = "downloads_off" // the server's switch is off
	revokedDenied      = "not_allowed"   // the member may not download
	revokedGone        = "gone"          // no such download (deleted)
	revokedUnavailable = "unavailable"   // the member no longer sees the title
)

// downloadKinds are the source kinds whose films and episodes may be
// saved: media servers holding the member's own files.
var downloadKinds = []string{"jellyfin", "emby"}

// downloadHeights are the copies a member may ask for.
var downloadHeights = []int{720, 1080}

// DownloadSettings are the downloads' settings, as the API shows them;
// the keys are those of PUT /api/v1/admin/settings/downloads.
type DownloadSettings struct {
	// Enabled is the server's switch: off, nothing can be saved and every
	// sync revokes every device's copies.
	Enabled bool `json:"enabled"`
	// MaxHeight is the tallest copy a member may save: 720 or 1080.
	MaxHeight int `json:"max_height"`
	// KeepDays is how long the server keeps a ready copy for devices to
	// fetch, 1 to 30; a device's own copy doesn't need it.
	KeepDays int `json:"keep_days"`
}

// DefaultDownloadSettings are the built-in defaults.
func DefaultDownloadSettings() DownloadSettings {
	return DownloadSettings{Enabled: true, MaxHeight: 1080, KeepDays: 7}
}

var downloadSettingKeys = []string{"enabled", "max_height", "keep_days"}

const downloadSettingsKey = "downloads"

func (d *DownloadSettings) set(key string, raw json.RawMessage) error {
	switch key {
	case "enabled":
		var b bool
		if json.Unmarshal(raw, &b) != nil {
			return &userError{"enabled: true or false"}
		}
		d.Enabled = b
	case "max_height":
		var n int
		if json.Unmarshal(raw, &n) != nil || !slices.Contains(downloadHeights, n) {
			return &userError{"max_height: 720 or 1080"}
		}
		d.MaxHeight = n
	case "keep_days":
		var n int
		if json.Unmarshal(raw, &n) != nil || n < 1 || n > 30 {
			return &userError{"keep_days: 1 to 30"}
		}
		d.KeepDays = n
	default:
		return &userError{"unknown setting " + key}
	}
	return nil
}

// valid is d with any value out of bounds replaced by the default's.
func (d DownloadSettings) valid() DownloadSettings {
	out := DefaultDownloadSettings()
	out.Enabled = d.Enabled
	if slices.Contains(downloadHeights, d.MaxHeight) {
		out.MaxHeight = d.MaxHeight
	}
	if d.KeepDays >= 1 && d.KeepDays <= 30 {
		out.KeepDays = d.KeepDays
	}
	return out
}

type downloadOverrides map[string]json.RawMessage

func (o downloadOverrides) apply(d DownloadSettings) DownloadSettings {
	for _, k := range downloadSettingKeys {
		if v, ok := o[k]; ok {
			_ = d.set(k, v)
		}
	}
	return d
}

func (o downloadOverrides) keys() []string {
	out := []string{}
	for _, k := range downloadSettingKeys {
		if _, ok := o[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

func (s *Service) downloadOverrides(ctx context.Context) (downloadOverrides, error) {
	var raw string
	err := s.st.R.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, downloadSettingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return downloadOverrides{}, nil
	}
	if err != nil {
		return nil, err
	}
	var o downloadOverrides
	if err := json.Unmarshal([]byte(raw), &o); err != nil || o == nil {
		s.log.Warn("stored download settings unreadable; using the environment's", "err", err)
		return downloadOverrides{}, nil
	}
	return o, nil
}

// downloadSettings are the settings in force.
func (s *Service) downloadSettings(ctx context.Context) (DownloadSettings, error) {
	o, err := s.downloadOverrides(ctx)
	if err != nil {
		return DownloadSettings{}, err
	}
	return o.apply(s.dl.defaults), nil
}

// downloadsAvailable reports whether this server can make copies at all:
// it has storage and FFmpeg.
func (s *Service) downloadsAvailable() bool {
	return s.dl.storage != nil && s.pb != nil && s.pb.Manager != nil && s.pb.Relay != nil && s.pb.Prober != nil
}

// mayDownload reports whether userID may save copies now: downloads are
// available and on, and an admin hasn't turned the member off.
func (s *Service) mayDownload(ctx context.Context, userID string) (on, allowed bool, err error) {
	if !s.downloadsAvailable() {
		return false, false, nil
	}
	set, err := s.downloadSettings(ctx)
	if err != nil {
		return false, false, err
	}
	var denied bool
	if err := s.st.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM download_denied WHERE user_id = ?)`, userID).
		Scan(&denied); err != nil {
		return false, false, err
	}
	return set.Enabled, !denied, nil
}

// downloadSource reports whether v is a source whose items may be saved.
func downloadSource(v visible) bool {
	if !slices.Contains(downloadKinds, v.kind) || !source.Has(v.src, source.Play) {
		return false
	}
	_, ok := v.src.(source.Player)
	return ok
}

// downloadableItem reports whether it, an item of v, may be saved as the
// listings know it: a film or an episode that isn't streamed. The series
// of an episode is checked by the caller (seriesStreamed).
func downloadableItem(v visible, it source.Item) bool {
	if it.Kind != source.KindMovie && it.Kind != source.KindEpisode {
		return false
	}
	if _, rec := source.RecordingID(it.ID); rec {
		return false
	}
	return downloadSource(v) && !it.Remote
}

// indexedOwned reports whether the catalog lists itemID of v as a file
// its library holds: listed, and not a stream it relays (a STRM file, a
// Gelato stub). Only a listing reads an item's path, so the index knows
// better than an item's detail, and a title the index doesn't list (a
// search's stand-in) isn't the member's own.
func (s *Service) indexedOwned(ctx context.Context, a *access, v visible, itemID string) bool {
	if itemID == "" {
		return false
	}
	e, err := s.cat.Get(ctx, a.catalog, catalog.ItemKey{SourceID: v.id, ViewKey: v.scope.ViewKey, ItemID: itemID})
	return err == nil && !e.Remote
}

// ownedTitle reports whether d, a film or an episode of v, is one the
// index lists as owned: the film itself, or the episode's series.
func (s *Service) ownedTitle(ctx context.Context, a *access, v visible, d source.Item) bool {
	switch d.Kind {
	case source.KindMovie:
		return s.indexedOwned(ctx, a, v, d.ID)
	case source.KindEpisode:
		return s.indexedOwned(ctx, a, v, d.SeriesID)
	}
	return false
}

// downloadsOffered reports whether the caller is offered "Save for
// offline" on v's items at all.
func (s *Service) downloadsOffered(ctx context.Context, a *access, v visible) bool {
	if !downloadSource(v) {
		return false
	}
	on, allowed, err := s.mayDownload(ctx, a.userID)
	return err == nil && on && allowed
}

// downloadFail is why a title can't be saved.
var errNotDownloadable = &playFail{http.StatusUnprocessableEntity, "not_downloadable",
	"only films and episodes from your own library can be saved for offline"}

// checkDownloadable opens ref as viewer to check it may be saved: its
// detail (a film or episode, not streamed, its series not streamed), and
// its stream (a file of the library, not live, not relayed from
// elsewhere). It returns the detail and the opened stream.
func (s *Service) checkDownloadable(ctx context.Context, a *access, v visible, ref source.Ref) (source.Detail, source.Stream, *playFail) {
	if !downloadSource(v) {
		return source.Detail{}, source.Stream{}, errNotDownloadable
	}
	if _, rec := source.RecordingID(ref.Item); rec {
		return source.Detail{}, source.Stream{}, errNotDownloadable
	}
	det, ok := v.src.(source.Detailer)
	if !ok {
		return source.Detail{}, source.Stream{}, errNotDownloadable
	}
	viewer := v.viewer(a.userID)
	sctx, cancel := context.WithTimeout(ctx, downloadSourceTimeout)
	d, err := det.Detail(sctx, viewer, ref.Item)
	cancel()
	if err != nil {
		if errors.Is(err, source.ErrNotFound) || errors.Is(err, source.ErrNoAccount) {
			return source.Detail{}, source.Stream{}, &playFail{http.StatusNotFound, "not_found", "no such item"}
		}
		return source.Detail{}, source.Stream{}, &playFail{http.StatusBadGateway, "source_unavailable", "the source couldn't be read; try again later"}
	}
	d.ID = ref.Item
	if !downloadableItem(v, d.Item) || !s.ownedTitle(ctx, a, v, d.Item) {
		return d, source.Stream{}, errNotDownloadable
	}
	sctx, cancel = context.WithTimeout(ctx, downloadSourceTimeout)
	stream, err := v.src.(source.Player).Open(sctx, viewer, ref.Item)
	cancel()
	if err != nil {
		return d, source.Stream{}, &playFail{http.StatusBadGateway, "source_unavailable", "the source couldn't open this item; try again later"}
	}
	if stream.Live || stream.Remote {
		return d, source.Stream{}, errNotDownloadable
	}
	return d, stream, nil
}

// Download is a member's offline copy of a title.
type Download struct {
	ID string `json:"id"`
	// Item is the title's ref.
	Item        string `json:"item"`
	Kind        string `json:"kind"`
	Title       string `json:"title"`
	SeriesTitle string `json:"series_title,omitempty"`
	Season      int    `json:"season,omitempty"`
	Episode     int    `json:"episode,omitempty"`
	// Height is the copy's picture height: 720 or 1080 at most.
	Height int `json:"height"`
	// State is queued, preparing (being converted: see Progress), ready
	// (PlaylistURL can be downloaded) or failed (Error says why).
	State    string  `json:"state"`
	Progress float64 `json:"progress"`
	Error    string  `json:"error,omitempty"`
	// Bytes and DurationMs are the ready copy's size and length.
	Bytes      int64      `json:"bytes,omitempty"`
	DurationMs int64      `json:"duration_ms,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	ReadyAt    *time.Time `json:"ready_at,omitempty"`
	// ExpiresAt is when the device's copy stops playing unless the app
	// syncs (POST /api/v1/downloads/sync) before.
	ExpiresAt time.Time `json:"expires_at"`
	// PlaylistURL, once ready and while the server keeps the copy
	// (AvailableUntil), is the copy's HLS playlist, signed: no sign-in is
	// needed to fetch it or its segments until URLExpiresAt.
	PlaylistURL    string     `json:"playlist_url,omitempty"`
	URLExpiresAt   *time.Time `json:"url_expires_at,omitempty"`
	AvailableUntil *time.Time `json:"available_until,omitempty"`
}

// DownloadList is GET /api/v1/downloads.
type DownloadList struct {
	// Enabled is the server's switch; Allowed is whether the caller may
	// download. Both are needed to save anything.
	Enabled   bool       `json:"enabled"`
	Allowed   bool       `json:"allowed"`
	MaxHeight int        `json:"max_height"`
	Downloads []Download `json:"downloads"`
}

// CreateDownloadRequest is POST /api/v1/downloads.
type CreateDownloadRequest struct {
	Item string `json:"item"`
	// Height is 720 or 1080 (at most the server's max_height); 0 for the
	// server's max_height.
	Height int `json:"height"`
}

// DownloadSyncRequest is POST /api/v1/downloads/sync: the downloads the
// device holds, and where it got to in each while offline.
type DownloadSyncRequest struct {
	Downloads []DownloadSyncEntry `json:"downloads"`
}

// DownloadSyncEntry is one download the device holds.
type DownloadSyncEntry struct {
	ID string `json:"id"`
	// PositionMs, if set, is where the member stopped watching offline,
	// at WatchedAt; it is saved as the title's position unless a newer
	// play has moved it since.
	PositionMs *int64     `json:"position_ms,omitempty"`
	Played     bool       `json:"played,omitempty"`
	WatchedAt  *time.Time `json:"watched_at,omitempty"`
}

// DownloadSyncResponse answers a sync: the downloads renewed, with their
// new expiry, and those the device must delete.
type DownloadSyncResponse struct {
	Pending []string          `json:"pending,omitempty"` // IDs whose position should be sent again
	Enabled bool              `json:"enabled"`
	Allowed bool              `json:"allowed"`
	Renewed []Download        `json:"renewed"`
	Revoked []DownloadRevoked `json:"revoked"`
}

// DownloadRevoked is a download the device must delete, and why.
type DownloadRevoked struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// downloadRow is a downloads row.
type downloadRow struct {
	id, userID, profileID, itemRef, sourceID, kind, title, seriesTitle string
	seriesID                                                           string // an episode's series at its source
	season, episode, height                                            int
	state                                                              string
	progress                                                           float64
	errMsg                                                             string
	attempts                                                           int
	durationMs, bytes                                                  int64
	playlist, filesPrefix                                              string
	createdAt, updatedAt                                               int64
	readyAt                                                            sql.NullInt64
	expiresAt                                                          int64
	deleteAt                                                           sql.NullInt64 // the current files' download_files.delete_at
}

const downloadColumns = `d.id, d.user_id, d.profile_id, d.item_ref, d.source_id, d.kind, d.title, d.series_title, d.series_id, d.season, d.episode,
	d.height, d.state, d.progress, d.error, d.attempts, d.duration_ms, d.bytes, d.playlist, d.files_prefix, d.created_at, d.updated_at,
	d.ready_at, d.expires_at, f.delete_at`

const downloadFrom = ` FROM downloads d LEFT JOIN download_files f ON f.prefix = d.files_prefix AND d.files_prefix <> '' `

func scanDownload(sc interface{ Scan(...any) error }) (downloadRow, error) {
	var x downloadRow
	err := sc.Scan(&x.id, &x.userID, &x.profileID, &x.itemRef, &x.sourceID, &x.kind, &x.title, &x.seriesTitle, &x.seriesID, &x.season, &x.episode,
		&x.height, &x.state, &x.progress, &x.errMsg, &x.attempts, &x.durationMs, &x.bytes, &x.playlist, &x.filesPrefix, &x.createdAt,
		&x.updatedAt, &x.readyAt, &x.expiresAt, &x.deleteAt)
	return x, err
}

func (s *Service) downloadRows(ctx context.Context, where string, args ...any) ([]downloadRow, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT `+downloadColumns+downloadFrom+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []downloadRow
	for rows.Next() {
		x, err := scanDownload(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Service) downloadRow(ctx context.Context, profileID, id string) (downloadRow, error) {
	return scanDownload(s.st.R.QueryRowContext(ctx, `SELECT `+downloadColumns+downloadFrom+
		`WHERE d.id = ? AND d.profile_id = ?`, id, profileID))
}

// downloadFileName is the playlist's name among a copy's files.
const downloadPlaylistName = "index.m3u8"

// downloadSigID is what a copy's URLs are signed for.
func downloadSigID(id string) string { return "download:" + id }

// downloadJSON is x as the API shows it, with signed URLs when ready.
func (s *Service) downloadJSON(x downloadRow, now time.Time) Download {
	d := Download{
		ID: x.id, Item: x.itemRef, Kind: x.kind, Title: x.title, SeriesTitle: x.seriesTitle, Season: x.season,
		Episode: x.episode, Height: x.height, State: x.state, Progress: x.progress, Error: x.errMsg,
		CreatedAt: time.Unix(x.createdAt, 0).UTC(), ExpiresAt: time.Unix(x.expiresAt, 0).UTC(),
	}
	if x.state == downloadReady {
		d.Progress, d.Bytes, d.DurationMs = 1, x.bytes, x.durationMs
		if x.readyAt.Valid {
			t := time.Unix(x.readyAt.Int64, 0).UTC()
			d.ReadyAt = &t
		}
		if x.deleteAt.Valid && x.deleteAt.Int64 > now.Unix() {
			until := time.Unix(x.deleteAt.Int64, 0).UTC()
			exp := now.Add(downloadURLTTL).Truncate(time.Second)
			if exp.After(until) {
				exp = until
			}
			d.AvailableUntil, d.URLExpiresAt = &until, &exp
			d.PlaylistURL = s.baseURL + s.downloadFileURL(x, downloadPlaylistName, exp)
		}
	}
	return d
}

// downloadFileURL is the signed path of one of x's files.
func (s *Service) downloadFileURL(x downloadRow, name string, exp time.Time) string {
	return "/api/v1/downloads/" + url.PathEscape(x.id) + "/files/" + url.PathEscape(name) + "?" +
		s.media.query(downloadSigID(x.id), x.userID, name, exp)
}

func (s *Service) listDownloads(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	on, allowed, err := s.mayDownload(r.Context(), u.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	set, err := s.downloadSettings(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	rows, err := s.downloadRows(r.Context(), `WHERE d.profile_id = ? ORDER BY d.created_at DESC, d.id`, currentProfile(r))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := DownloadList{Enabled: on, Allowed: allowed, MaxHeight: set.MaxHeight, Downloads: []Download{}}
	now := time.Now()
	for _, x := range rows {
		out.Downloads = append(out.Downloads, s.downloadJSON(x, now))
	}
	httpapi.JSON(w, http.StatusOK, out)
}

func (s *Service) getDownload(w http.ResponseWriter, r *http.Request) {
	x, err := s.downloadRow(r.Context(), currentProfile(r), r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		notFound(w)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, s.downloadJSON(x, time.Now()))
}

// downloadRefused answers a request to save while the member may not.
func downloadRefused(w http.ResponseWriter, on, allowed bool) bool {
	switch {
	case !on:
		httpapi.Error(w, http.StatusForbidden, "downloads_off", "saving for offline is turned off on this server")
	case !allowed:
		httpapi.Error(w, http.StatusForbidden, "downloads_not_allowed", "your server's admin hasn't allowed you to save for offline")
	default:
		return false
	}
	return true
}

// createDownload is POST /api/v1/downloads: it checks the title may be
// saved and queues its copy. Asking again for a title already saved
// answers that download (200), queued again if it had failed or the
// height asked for differs.
func (s *Service) createDownload(w http.ResponseWriter, r *http.Request) {
	var req CreateDownloadRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	u := currentUser(r)
	on, allowed, err := s.mayDownload(ctx, u.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if downloadRefused(w, on, allowed) {
		return
	}
	set, err := s.downloadSettings(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	height := req.Height
	switch {
	case height == 0:
		height = set.MaxHeight
	case !slices.Contains(downloadHeights, height):
		badRequest(w, "height: 720 or 1080")
		return
	}
	height = min(height, set.MaxHeight)
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	ref, v, ok := s.refIn(ctx, w, a, req.Item)
	if !ok {
		return
	}
	d, _, fail := s.checkDownloadable(ctx, a, v, ref)
	if fail != nil {
		fail.write(w, r)
		return
	}
	itemRef := ref.String()
	now := time.Now()
	existing, err := scanDownload(s.st.R.QueryRowContext(ctx, `SELECT `+downloadColumns+downloadFrom+
		`WHERE d.profile_id = ? AND d.item_ref = ?`, currentProfile(r), itemRef))
	switch {
	case err == nil:
		// A ready copy whose files the server no longer keeps is made again.
		swept := existing.state == downloadReady && (!existing.deleteAt.Valid || existing.deleteAt.Int64 <= now.Unix())
		if existing.state == downloadFailed || existing.height != height || swept {
			if _, err := s.st.W.ExecContext(ctx, `UPDATE downloads SET state = ?, height = ?, progress = 0, error = '',
				attempts = 0, playlist = '', files_prefix = '', bytes = 0, duration_ms = 0, ready_at = NULL, updated_at = ?, expires_at = ?
				WHERE id = ?`, downloadQueued, height, now.Unix(), now.Add(downloadLicense).Unix(), existing.id); err != nil {
				s.internalError(w, r, err)
				return
			}
			// The old copy's files go; the new copy writes under a prefix of its own.
			if err := s.dropDownloadFiles(ctx, existing.id, now); err != nil {
				s.internalError(w, r, err)
				return
			}
			s.pokeDownloads()
		}
		x, err := s.downloadRow(ctx, currentProfile(r), existing.id)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		httpapi.JSON(w, http.StatusOK, s.downloadJSON(x, now))
		return
	case !errors.Is(err, sql.ErrNoRows):
		s.internalError(w, r, err)
		return
	}
	var n int
	if err := s.st.R.QueryRowContext(ctx, `SELECT count(*) FROM downloads WHERE profile_id = ?`, currentProfile(r)).Scan(&n); err != nil {
		s.internalError(w, r, err)
		return
	}
	if n >= maxDownloadsPerUser {
		httpapi.Error(w, http.StatusConflict, "too_many_downloads", "delete some downloads before saving more")
		return
	}
	title := d.Title
	if title == "" {
		title = s.titleOf(ctx, a, v, ref)
	}
	newID := id.New()
	seriesID := ""
	if d.Kind == source.KindEpisode {
		seriesID = d.SeriesID
	}
	_, err = s.st.W.ExecContext(ctx, `INSERT INTO downloads (id, profile_id, user_id, item_ref, source_id, kind, title, series_title,
		series_id, season, episode, height, state, created_at, updated_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (profile_id, item_ref) DO NOTHING`,
		newID, currentProfile(r), u.ID, itemRef, v.id, string(d.Kind), clip(title, 500), clip(d.SeriesTitle, 500), seriesID, int(d.Season), int(d.Number),
		height, downloadQueued, now.Unix(), now.Unix(), now.Add(downloadLicense).Unix())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	x, err := scanDownload(s.st.R.QueryRowContext(ctx, `SELECT `+downloadColumns+downloadFrom+
		`WHERE d.profile_id = ? AND d.item_ref = ?`, currentProfile(r), itemRef))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.log.Info("downloads: queued", "download", x.id, "user", u.ID, "source", v.id, "item", itemRef, "height", height)
	s.pokeDownloads()
	httpapi.JSON(w, http.StatusCreated, s.downloadJSON(x, now))
}

// deleteDownload is DELETE /api/v1/downloads/{id}: the server forgets it
// and deletes its copy; the app deletes its own.
func (s *Service) deleteDownload(w http.ResponseWriter, r *http.Request) {
	res, err := s.st.W.ExecContext(r.Context(), `DELETE FROM downloads WHERE id = ? AND profile_id = ?`, r.PathValue("id"), currentProfile(r))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		notFound(w)
		return
	}
	// A copy being made stops at its next progress write; its files are
	// swept with the download gone.
	s.pokeDownloads()
	w.WriteHeader(http.StatusNoContent)
}

// dropDownloadFiles marks every file of downloadID in storage for the
// sweep now.
func (s *Service) dropDownloadFiles(ctx context.Context, downloadID string, now time.Time) error {
	_, err := s.st.W.ExecContext(ctx, `UPDATE download_files SET delete_at = ? WHERE download_id = ?`, now.Unix(), downloadID)
	return err
}

// syncDownloads is POST /api/v1/downloads/sync. For each download the
// device holds it renews the copy for downloadLicense, or answers it
// revoked: downloads are off, the member may not download, the download
// is gone, or the member no longer sees its title. It saves where the
// member got to offline, unless the title was played since.
func (s *Service) syncDownloads(w http.ResponseWriter, r *http.Request) {
	var req DownloadSyncRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if len(req.Downloads) > maxDownloadSync {
		badRequest(w, "downloads: too many entries")
		return
	}
	ctx := r.Context()
	u := currentUser(r)
	on, allowed, err := s.mayDownload(ctx, u.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := DownloadSyncResponse{Enabled: on, Allowed: allowed, Renewed: []Download{}, Revoked: []DownloadRevoked{}}
	revokeAll := ""
	switch {
	case !on:
		revokeAll = revokedOff
	case !allowed:
		revokeAll = revokedDenied
	}
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	now := time.Now()
	seen := map[string]bool{}
	// When each source last played the titles, asked once per source and
	// only if a position is handed in: a play since wins over offline watching.
	played := downloadPlays{}
	for _, e := range req.Downloads {
		if e.ID == "" || seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		x, err := s.downloadRow(ctx, currentProfile(r), e.ID)
		if errors.Is(err, sql.ErrNoRows) {
			out.Revoked = append(out.Revoked, DownloadRevoked{e.ID, revokedGone})
			continue
		}
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		ref, v, visible := s.downloadVisible(ctx, a, x)
		if visible && (e.PositionMs != nil || e.Played) {
			if !s.syncPosition(ctx, a, v, ref, x, e, played) {
				out.Pending = append(out.Pending, e.ID)
			}
		}
		reason := revokeAll
		if reason == "" && !visible {
			reason = revokedUnavailable
		}
		if reason != "" {
			out.Revoked = append(out.Revoked, DownloadRevoked{e.ID, reason})
			continue
		}
		exp := now.Add(downloadLicense).Unix()
		if _, err := s.st.W.ExecContext(ctx, `UPDATE downloads SET expires_at = ?, updated_at = ? WHERE id = ?`,
			exp, now.Unix(), x.id); err != nil {
			s.internalError(w, r, err)
			return
		}
		x.expiresAt = exp
		out.Renewed = append(out.Renewed, s.downloadJSON(x, now))
	}
	if revokeAll != "" && len(out.Revoked) > 0 {
		s.log.Info("downloads: sync revoked the device's copies", "user", u.ID, "reason", revokeAll, "count", len(out.Revoked))
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// downloadVisible reports whether the member still sees x's title: its
// source is one of theirs, of a kind that may be saved, and a kids
// profile's rating allows it. The source isn't asked: a sync must answer
// while a library is down.
func (s *Service) downloadVisible(ctx context.Context, a *access, x downloadRow) (source.Ref, visible, bool) {
	ref, err := source.ParseRef(x.itemRef)
	if err != nil {
		return ref, visible{}, false
	}
	v, ok := a.sources[ref.Source]
	if !ok || !downloadSource(v) || !s.kidsAllowDownload(ctx, a, v, x, ref) {
		return ref, visible{}, false
	}
	return ref, v, true
}

// kidsAllowDownload is kidsAllows from the catalog alone, never the
// source: a film by its own entry, an episode by its series'. The
// episode's own rating was checked when it was saved and made. A title
// the index no longer lists is gone; a store error revokes nothing.
func (s *Service) kidsAllowDownload(ctx context.Context, a *access, v visible, x downloadRow, ref source.Ref) bool {
	if !a.restricted() {
		return true
	}
	item := ref.Item
	if x.kind == string(source.KindEpisode) {
		if x.seriesID == "" {
			return false
		}
		item = x.seriesID
	}
	known, ok, err := s.cat.Allowed(ctx, a.catalog, catalogKey(v, source.Ref{Source: v.id, Item: item}))
	if err != nil {
		return true
	}
	return known && ok
}

// syncPosition saves where the member got to offline in x, unless a play
// since moved the title on: a play later than e.WatchedAt wins, by the
// source's own record when it keeps watch state, else Reeltinee's.
func (s *Service) syncPosition(ctx context.Context, a *access, v visible, ref source.Ref, x downloadRow, e DownloadSyncEntry, plays downloadPlays) bool {
	dur := time.Duration(x.durationMs) * time.Millisecond
	at := dur
	if e.PositionMs != nil {
		at = time.Duration(max(*e.PositionMs, 0)) * time.Millisecond
	}
	if dur > 0 && at > dur {
		at = dur
	}
	p := source.Position{At: at, Duration: dur, Played: e.Played}
	// Older devices may omit the timestamp or send its zero value.
	if e.WatchedAt != nil && !e.WatchedAt.IsZero() {
		p.WatchedAt = *e.WatchedAt
		if now := time.Now(); p.WatchedAt.After(now) {
			p.WatchedAt = now
		}
		if tracksProgressAt(v) {
			keep, err := plays.keepSource(ctx, a, v, ref.Item, p.WatchedAt)
			if err != nil {
				return false
			}
			if keep {
				return true
			}
		}
		// Local watch state checks the time atomically in the upsert.
	}
	wctx, cancel := context.WithTimeout(ctx, downloadSourceTimeout)
	defer cancel()
	if err := s.writePosition(wctx, v, a.userID, a.profileID, ref, p); err != nil {
		s.log.Warn("downloads: saving an offline position failed", "download", x.id, "source", v.id, "err", redactText(err.Error()))
		return false
	}
	return true
}

// downloadPlays is, per source, when the member last played each title
// there (source.History), read once per sync.
type downloadPlays map[string]map[string]time.Time

// downloadPlaysLimit is how many recent plays a sync reads per source.
const downloadPlaysLimit = 500

// keepSource keeps existing progress if it is newer or has no date
// to compare. Only a failed lookup needs another sync.
func (p downloadPlays) keepSource(ctx context.Context, a *access, v visible, itemID string, watched time.Time) (bool, error) {
	m, ok := p[v.id]
	if !ok {
		m = map[string]time.Time{}
		if h, isHistory := v.src.(source.History); isHistory && !v.localState {
			hctx, cancel := context.WithTimeout(ctx, downloadSourceTimeout)
			list, err := h.RecentlyPlayed(hctx, v.viewer(a.userID), downloadPlaysLimit)
			cancel()
			if err != nil {
				p[v.id] = nil
				return false, source.ErrUnavailable
			}
			for _, r := range list {
				if r.LastPlayed.After(m[r.ItemID]) {
					m[r.ItemID] = r.LastPlayed
				}
			}
		}
		p[v.id] = m
	}
	if m == nil {
		return false, source.ErrUnavailable
	}
	if t, ok := m[itemID]; ok {
		return t.After(watched), nil
	}
	h, ok := v.src.(interface {
		LastPlayed(context.Context, source.Viewer, string) (time.Time, bool, error)
	})
	if !ok {
		return false, source.ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, downloadSourceTimeout)
	defer cancel()
	last, hasState, err := h.LastPlayed(ctx, v.viewer(a.userID), itemID)
	return hasState && (last.IsZero() || last.After(watched)), err
}

// tracksProgressAt reports whether v keeps watch state itself.
func tracksProgressAt(v visible) bool {
	_, ok := tracksProgress(v)
	return ok
}

// serveDownloadFile is GET /api/v1/downloads/{id}/files/{name}: a ready
// copy's playlist or one of its files, by a signed URL (downloadJSON). The
// member must still be allowed to download, and the copy still kept.
func (s *Service) serveDownloadFile(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	dlID, name := r.PathValue("id"), r.PathValue("name")
	q := r.URL.Query()
	x, err := scanDownload(s.st.R.QueryRowContext(ctx, `SELECT `+downloadColumns+downloadFrom+`WHERE d.id = ?`, dlID))
	if err != nil || !s.media.verify(downloadSigID(dlID), x.userID, name, q.Get("exp"), q.Get("sig"), time.Now()) {
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			s.internalError(w, r, err)
			return
		}
		notFound(w)
		return
	}
	now := time.Now()
	if x.state != downloadReady || !x.deleteAt.Valid || x.deleteAt.Int64 <= now.Unix() {
		notFound(w)
		return
	}
	// Disabled, or refused by the OIDC provider: their URLs stop with
	// their sessions, as playback's do (signInCurrent).
	var disabled bool
	if err := s.st.R.QueryRowContext(ctx, `SELECT disabled = 1 OR oidc_revoked_at IS NOT NULL FROM users WHERE id = ?`,
		x.userID).Scan(&disabled); err != nil || disabled {
		notFound(w)
		return
	}
	on, allowed, err := s.mayDownload(ctx, x.userID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if downloadRefused(w, on, allowed) {
		return
	}
	prefix := x.filesPrefix
	if name == downloadPlaylistName {
		// A playlist hands out new file addresses: only to a member who
		// still sees the title.
		a, err := s.downloadUser(ctx, x.userID, x.profileID)
		if err != nil {
			notFound(w)
			return
		}
		if _, _, visible := s.downloadVisible(ctx, a, x); !visible {
			notFound(w)
			return
		}
		exp := now.Add(downloadURLTTL).Truncate(time.Second)
		if until := time.Unix(x.deleteAt.Int64, 0); exp.After(until) {
			exp = until
		}
		if exp.Sub(now) < time.Minute {
			notFound(w) // about to be swept
			return
		}
		body := rewriteDownloadPlaylist(x.playlist, func(file string) string {
			if u := s.dl.storage.DeviceURL(prefix+file, exp.Sub(now)); u != "" {
				return u
			}
			return s.downloadFileURL(x, file, exp)
		})
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "private, no-store")
		_, _ = w.Write([]byte(body))
		return
	}
	if !downloadFileListed(x.playlist, name) {
		notFound(w)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=3600")
	s.dl.storage.Serve(w, r, prefix+name)
}

// newDownloadPrefix starts the keys of one run's files of a copy in
// storage: each run writes under its own, so a sweep of an earlier run's
// never deletes a later one's.
func (s *Service) newDownloadPrefix(downloadID string) string {
	return s.dl.prefix + "downloads/" + downloadID + "/" + id.New() + "/"
}

// rewriteDownloadPlaylist is a copy's stored playlist with each file it
// names (segments, and the init segment of EXT-X-MAP) given by uri.
func rewriteDownloadPlaylist(pl string, uri func(name string) string) string {
	var b strings.Builder
	for line := range strings.SplitSeq(strings.TrimRight(pl, "\n"), "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			if i := strings.Index(line, `URI="`); i >= 0 {
				rest := line[i+5:]
				if j := strings.IndexByte(rest, '"'); j >= 0 {
					line = line[:i+5] + uri(rest[:j]) + rest[j:]
				}
			}
		case line != "" && !strings.HasPrefix(line, "#"):
			line = uri(line)
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

// downloadFileListed reports whether name is a file pl names.
func downloadFileListed(pl, name string) bool {
	if name == "" || strings.ContainsAny(name, "/\\") {
		return false
	}
	found := false
	rewriteDownloadPlaylist(pl, func(f string) string {
		found = found || f == name
		return f
	})
	return found
}

// downloadState is the downloads' part of the Service.
type downloadState struct {
	defaults DownloadSettings
	storage  recorder.Storage
	prefix   string
	wake     chan struct{}
}

// pokeDownloads wakes the download worker, here or on the leading server.
func (s *Service) pokeDownloads() {
	select {
	case s.dl.wake <- struct{}{}:
	default:
	}
	s.cluster.Wake(wakeDownloads, "")
}

// Admin: settings and members.

// DownloadSettingsBody is GET and PUT /api/v1/admin/settings/downloads.
type DownloadSettingsBody struct {
	Settings   DownloadSettings `json:"settings"`
	Defaults   DownloadSettings `json:"defaults"`
	Overridden []string         `json:"overridden"`
	// Available is false when the server can't make copies (no FFmpeg).
	Available bool `json:"available"`
	// Storage is where copies are kept: "s3" or "filesystem".
	Storage   string `json:"storage,omitempty"`
	Downloads int    `json:"downloads"`
	Bytes     int64  `json:"bytes"`
}

func (s *Service) downloadSettingsBody(ctx context.Context, o downloadOverrides) (DownloadSettingsBody, error) {
	out := DownloadSettingsBody{Settings: o.apply(s.dl.defaults), Defaults: s.dl.defaults, Overridden: o.keys(),
		Available: s.downloadsAvailable()}
	if s.dl.storage != nil {
		out.Storage = s.dl.storage.Kind()
	}
	// Bytes counts only the copies whose files the server still keeps.
	err := s.st.R.QueryRowContext(ctx, `SELECT count(*), COALESCE(SUM(CASE WHEN d.state = ? AND f.delete_at > ? THEN d.bytes ELSE 0 END), 0)`+
		downloadFrom, downloadReady, time.Now().Unix()).Scan(&out.Downloads, &out.Bytes)
	return out, err
}

func (s *Service) getDownloadSettings(w http.ResponseWriter, r *http.Request) {
	o, err := s.downloadOverrides(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	body, err := s.downloadSettingsBody(r.Context(), o)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, body)
}

// putDownloadSettings is PUT /api/v1/admin/settings/downloads: the keys
// to change, each with its value or null for the environment's.
func (s *Service) putDownloadSettings(w http.ResponseWriter, r *http.Request) {
	var req map[string]json.RawMessage
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	o, err := s.downloadOverrides(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	changed := make([]string, 0, len(req))
	for key, raw := range req {
		if string(raw) == "null" {
			if !slices.Contains(downloadSettingKeys, key) {
				s.writeErr(w, r, &userError{"unknown setting " + key})
				return
			}
			delete(o, key)
		} else {
			probe := s.dl.defaults
			if err := probe.set(key, raw); err != nil {
				s.writeErr(w, r, err)
				return
			}
			o[key] = raw
		}
		changed = append(changed, key)
	}
	slices.Sort(changed)
	if _, err := s.st.W.ExecContext(r.Context(), `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, downloadSettingsKey, mustJSON(o)); err != nil {
		s.internalError(w, r, err)
		return
	}
	u := currentUser(r)
	body, err := s.downloadSettingsBody(r.Context(), o)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.log.Info("download settings changed", "by", u.Username, "user_id", u.ID, "changed", changed,
		"enabled", body.Settings.Enabled)
	s.pokeDownloads()
	httpapi.JSON(w, http.StatusOK, body)
}

// DownloadUser is a member and whether they may save for offline.
type DownloadUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Admin       bool   `json:"admin"`
	MayDownload bool   `json:"may_download"`
	Downloads   int    `json:"downloads"`
}

// DownloadUserList is GET /api/v1/admin/downloads/users.
type DownloadUserList struct {
	Users []DownloadUser `json:"users"`
}

// DownloadUserRequest is PUT /api/v1/admin/downloads/users/{id}.
type DownloadUserRequest struct {
	MayDownload bool `json:"may_download"`
}

func (s *Service) listDownloadUsers(w http.ResponseWriter, r *http.Request) {
	rows, err := s.st.R.QueryContext(r.Context(), `SELECT u.id, u.username, u.display_name, `+auth.IsAdminSQL+`,
		NOT EXISTS (SELECT 1 FROM download_denied d WHERE d.user_id = u.id),
		(SELECT count(*) FROM downloads x WHERE x.user_id = u.id)
		FROM users u WHERE u.disabled = 0 ORDER BY u.username`)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer rows.Close()
	out := DownloadUserList{Users: []DownloadUser{}}
	for rows.Next() {
		var u DownloadUser
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Admin, &u.MayDownload, &u.Downloads); err != nil {
			s.internalError(w, r, err)
			return
		}
		out.Users = append(out.Users, u)
	}
	if err := rows.Err(); err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, out)
}

func (s *Service) putDownloadUser(w http.ResponseWriter, r *http.Request) {
	var req DownloadUserRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	uid := r.PathValue("id")
	var exists bool
	if err := s.st.R.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE id = ?)`, uid).Scan(&exists); err != nil {
		s.internalError(w, r, err)
		return
	}
	if !exists {
		notFound(w)
		return
	}
	var err error
	if req.MayDownload {
		_, err = s.st.W.ExecContext(r.Context(), `DELETE FROM download_denied WHERE user_id = ?`, uid)
	} else {
		_, err = s.st.W.ExecContext(r.Context(), `INSERT INTO download_denied (user_id, created_at) VALUES (?, ?)
			ON CONFLICT (user_id) DO NOTHING`, uid, time.Now().Unix())
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	u := currentUser(r)
	s.log.Info("download user changed", "by", u.Username, "user_id", uid, "may_download", req.MayDownload)
	w.WriteHeader(http.StatusNoContent)
}
