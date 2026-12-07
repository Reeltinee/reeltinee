// Package api serves the library side of Reeltinee's HTTP API: the catalog
// (films, series, channels, search, item details, images), playback (play
// tickets, signed media URLs, progress; see playback.go) and watch state
// (played, favorites, home rows) and each account's preferences for
// signed-in users, and source, source-account, group, access-policy, user,
// playback-session and playback-settings administration for admins.
//
// It keeps the configured sources loaded (Reload, at startup and after
// every admin change), tells the catalog scheduler what to index (Targets),
// and works out from a user's groups which (source, view) scopes they may
// read (see policy.go). Everything a client sees names items by opaque refs;
// upstream URLs and credentials stay on the server.
package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/ratings"
	"github.com/reeltinee/reeltinee/internal/recorder"
	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/watch"
)

// Guard is the authentication middleware (auth.Service).
type Guard interface {
	RequireUser(http.Handler) http.Handler
	RequireAdmin(http.Handler) http.Handler
}

// Resolver looks up host names, for CheckURL and the image fetcher.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Options configure a Service.
type Options struct {
	Catalog   *catalog.Catalog
	Scheduler *catalog.Scheduler
	// Key is the server key (auth.LoadOrCreateKey); image refs are sealed
	// with a key derived from it.
	Key []byte
	// Resolver looks up the hosts sources and images are fetched from;
	// net.DefaultResolver if nil. Each source reads through its own guarded
	// client (see guard.go).
	Resolver Resolver
	// Playback plays items (see playback.go); nil, or a nil Manager, and
	// POST /playback answers 503 playback_unavailable.
	Playback *Playback
	// ImageCacheDir is where fetched images are kept (see imagecache.go),
	// up to ImageCacheBytes of them, 0 for no cap; empty and none are kept.
	ImageCacheDir   string
	ImageCacheBytes int64
	// ReportDir keeps the new player's failure reports (see report.go);
	// empty and they are only logged.
	ReportDir string
	// BaseURL prefixes the media URLs in play tickets (e.g.
	// https://tv.example.com), so a cast receiver can use them as they
	// are; empty leaves them as paths on this server.
	BaseURL string
	// Server is what the admin's Server page shows of how the server was
	// started (see server_settings.go).
	Server ServerInfo
	// Recommendations turns on "More like this" and Home's "Because you
	// watched" rows (see recommend.go); RecommendationRows is how many of
	// those rows Home shows, 0 for none, at most MaxRecommendationRows.
	Recommendations    bool
	RecommendationRows int
	// Ratings adds the review-site scores kept from MDBList to items;
	// nil for only those the sources give.
	Ratings *ratings.Service
	// DVR are the DVR's settings from the environment (REELTINEE_DVR_*), the
	// defaults an admin's changes override (see dvr_settings.go); nil
	// for DefaultDVRSettings.
	DVR *DVRSettings
	// DVRStorage, when set, is where Reeltinee's own recorder writes
	// (internal/recorder; REELTINEE_DVR_STORAGE): every IPTV source then
	// records with it, and recordings Dispatcharr already holds are kept
	// until they expire (see dvr_native.go). It needs Playback (FFmpeg and
	// the relay). DVRPrefix starts its keys.
	DVRStorage recorder.Storage
	DVRPrefix  string
	// DVRFFmpeg is the ffmpeg the recorder runs; Playback's if empty.
	DVRFFmpeg string
	// Seerr turns on "Keep in the library" for streamed films and series
	// (see keep.go; only with the seerr build tag); nil for off.
	Seerr *Keeper
	// RecheckSignIn asks the sign-in provider, when it is due, whether
	// userID is still let in (auth.Service.RecheckUser). The playback
	// recheck calls it for every user with a ticket, so signed media URLs,
	// which skip the auth middleware, stop with a provider revocation
	// rather than at their expiry. Nil skips it.
	RecheckSignIn func(ctx context.Context, userID string) error
}

// Service is the library API.
type Service struct {
	st  *store.Store
	log *slog.Logger
	// late keeps the sources' searches that outlast a request (sourcesearch.go).
	late lateSearches
	// recheckSignIn: see Options.RecheckSignIn.
	recheckSignIn func(ctx context.Context, userID string) error
	cat           *catalog.Catalog
	sched         *catalog.Scheduler
	res           Resolver
	reg           *registry
	img           *imageProxy
	watch         *watch.Store
	// ratings: see Options.Ratings.
	ratings *ratings.Service
	// seerr: see Options.Seerr.
	seerr *Keeper

	// telemetry limits each user's player-reports, -fallbacks and -plays.
	telemetry *userLimiter
	// starts limits each user's play starts.
	starts *userLimiter
	// keeps limits each user's requests to keep a title (see keep.go).
	keeps *userLimiter
	// subtitles limits each user's subtitle searches and downloads (see subtitles.go).
	subtitles *userLimiter

	pb      *Playback
	media   *mediaSigner
	plays   plays
	guides  guideCache
	art     liveArt
	baseURL string
	// reportDir: see Options.ReportDir.
	reportDir string
	// fallbacks are the new player's last fallbacks (see fallback.go).
	fallbacks fallbackLog
	// streamed keeps titles' streamed versions a little while (see streamed.go).
	streamed streamedCache

	// info, imageDir and imageMax are Options' Server, ImageCacheDir and
	// ImageCacheBytes; version is the server's, known from Register.
	info     ServerInfo
	imageDir string
	imageMax int64
	version  string
	// settingsMu orders changes to the playback settings (see
	// server_settings.go).
	settingsMu sync.Mutex
	// dvr orders DVR syncs; dvrDefaults are Options.DVR (see dvr.go).
	dvr         dvrState
	dvrDefaults DVRSettings
	// native is Reeltinee's own recorder, nil when the DVR records only
	// through Dispatcharr (see dvr_native.go).
	native *recorder.Recorder
	// guideHook, if set, is told when the guide's settings change.
	guideHook func()
	// gm manages extra guides, matching and resolving lineup guide keys.
	gm *guideMgr

	// recs is Options' Recommendations and RecommendationRows; similar
	// keeps sources' suggestions (see recommend.go).
	recs struct {
		on   bool
		rows int
	}
	similar similarCache
	// overviews, colls and watched keep the Library landing's counts,
	// sources' collections and per-user sources' watched lists (see
	// landing.go).
	overviews flightCache[overviewKey, catalog.Overview]
	colls     flightCache[accountKey, []source.Collection]
	watched   flightCache[accountKey, []string]
}

// New makes the service. Call Reload before serving.
func New(st *store.Store, log *slog.Logger, opts Options) (*Service, error) {
	if opts.Catalog == nil || opts.Scheduler == nil {
		return nil, errors.New("api: a catalog and a scheduler are required")
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	res := opts.Resolver
	if res == nil {
		res = net.DefaultResolver
	}
	img, err := newImageProxy(opts.Key)
	if err != nil {
		return nil, err
	}
	if opts.ImageCacheDir != "" {
		// Images still work without it, each fetched as it is asked for.
		if img.cache, err = openImageCache(opts.ImageCacheDir, opts.ImageCacheBytes); err != nil {
			log.Warn("image cache unavailable", "dir", opts.ImageCacheDir, "err", err)
		}
	}
	media, err := newMediaSigner(opts.Key)
	if err != nil {
		return nil, err
	}
	s := &Service{
		st: st, log: log, cat: opts.Catalog, sched: opts.Scheduler,
		res: res, img: img, watch: watch.New(st), ratings: opts.Ratings, seerr: opts.Seerr, recheckSignIn: opts.RecheckSignIn,
		pb: opts.Playback, media: media, plays: plays{tickets: map[string]*ticket{}, probing: map[string]int{}, recheck: make(chan struct{}, 1), live: map[string]*liveLock{},
			liveFailed: map[string]liveFailure{}, liveProbed: map[string]liveProbe{}, startingUser: map[string]int{}, startingLive: map[string]int{}},
		baseURL:   strings.TrimRight(opts.BaseURL, "/"),
		reportDir: opts.ReportDir,
		info:      opts.Server, imageDir: opts.ImageCacheDir, imageMax: opts.ImageCacheBytes,
	}
	if s.info.StartedAt.IsZero() {
		s.info.StartedAt = time.Now()
	}
	s.dvrDefaults = DefaultDVRSettings()
	if opts.DVR != nil {
		s.dvrDefaults = opts.DVR.valid()
	}
	s.dvr.wake = make(chan struct{}, 1)
	s.telemetry = newUserLimiter(telemetryBurst, telemetryEvery)
	s.starts = newUserLimiter(playStartBurst, playStartEvery)
	s.keeps = newUserLimiter(keepBurst, keepEvery)
	s.subtitles = newUserLimiter(subtitleBurst, subtitleEvery)
	s.recs.on, s.recs.rows = opts.Recommendations, min(max(opts.RecommendationRows, 0), MaxRecommendationRows)
	s.overviews.max, s.colls.max, s.watched.max = cacheEntries, cacheEntries, cacheEntries
	s.reg = &registry{s: s}
	s.guides.entries = map[catalog.Scope]*guideEntry{}
	s.gm = newGuideMgr()
	if opts.DVRStorage != nil {
		if s.pb == nil || s.pb.Relay == nil || s.pb.Manager == nil {
			return nil, errors.New("api: the DVR's storage needs playback (FFmpeg)")
		}
		ff := opts.DVRFFmpeg
		if ff == "" {
			ff = s.pb.Manager.FFmpegPath()
		}
		rec, err := recorder.New(recorder.Options{Store: st, Storage: opts.DVRStorage, Prefix: opts.DVRPrefix,
			FFmpeg: ff, Open: s.openForRecording, Log: log})
		if err != nil {
			return nil, err
		}
		s.native = rec
	}
	return s, nil
}

// Register adds the library and admin endpoints to api.
func (s *Service) Register(api *httpapi.Server, g Guard) {
	user := func(pattern string, h http.HandlerFunc) { api.Handle(pattern, g.RequireUser(h)) }
	admin := func(pattern string, h http.HandlerFunc) { api.Handle(pattern, g.RequireAdmin(h)) }
	// An admin change to who may see what has play tickets checked again.
	change := func(pattern string, h http.HandlerFunc) {
		admin(pattern, func(w http.ResponseWriter, r *http.Request) {
			h(w, r)
			s.Recheck()
		})
	}

	s.version = api.Version

	// The API description is public, like the health probe.
	api.HandleFunc("GET /api/v1/openapi.json", s.openapiSpec)

	user("GET /api/v1/movies", s.listHandler(source.KindMovie))
	user("GET /api/v1/series", s.listHandler(source.KindSeries))
	user("GET /api/v1/channels", s.listHandler(source.KindChannel))
	user("GET /api/v1/channels/{ref}/now", s.channelNow)
	user("GET /api/v1/guide", s.guide)
	user("GET /api/v1/search", s.search)
	user("GET /api/v1/categories", s.categories)
	user("GET /api/v1/genres", s.genres)
	user("GET /api/v1/library/landing", s.landing)
	user("GET /api/v1/collections/{ref}", s.collection)
	user("GET /api/v1/items/{ref}", s.item)
	user("GET /api/v1/items/{ref}/next", s.nextEpisode)
	user("GET /api/v1/items/{ref}/similar", s.similarItems)
	s.registerKeep(user)
	user("GET /api/v1/series/{ref}/seasons", s.seasons)
	user("GET /api/v1/series/{ref}/seasons/{season}/episodes", s.episodes)
	user("GET /api/v1/images/{ref}", s.image)
	user("GET /api/v1/items/{ref}/subtitles/search", limited(s.subtitles, s.searchSubtitles))
	user("POST /api/v1/items/{ref}/subtitles/{id}", limited(s.subtitles, s.downloadSubtitle))
	user("PUT /api/v1/items/{ref}/played", s.setPlayed(true))
	user("DELETE /api/v1/items/{ref}/played", s.setPlayed(false))
	user("PUT /api/v1/items/{ref}/favorite", s.setFavorite(true))
	user("DELETE /api/v1/items/{ref}/favorite", s.setFavorite(false))
	user("GET /api/v1/home", s.home)
	user("GET /api/v1/dvr", s.dvrInfo)
	user("GET /api/v1/recordings", s.listRecordings)
	user("POST /api/v1/recordings", s.createRecording)
	user("GET /api/v1/recordings/{id}", s.getRecording)
	user("DELETE /api/v1/recordings/{id}", s.deleteRecording)
	user("GET /api/v1/recording-series", s.listSeries)
	user("DELETE /api/v1/recording-series/{id}", s.deleteSeries)
	user("GET /api/v1/me/preferences", s.getPreferences)
	user("PATCH /api/v1/me/preferences", s.patchPreferences)

	user("POST /api/v1/player-reports", limited(s.telemetry, s.playerReport))
	user("POST /api/v1/player-fallbacks", limited(s.telemetry, s.playerFallback))
	user("POST /api/v1/player-plays", limited(s.telemetry, s.playerPlay))
	user("POST /api/v1/playback", limited(s.starts, s.play))
	user("POST /api/v1/playback/{id}/seek", s.seek)
	user("POST /api/v1/playback/{id}/progress", s.progress)
	user("DELETE /api/v1/playback/{id}", s.stopPlay)
	user("GET /api/v1/playback/{id}/trickplay/{name}", s.trickplaySheet)
	// Signed, or signed in: players fetch these without credentials.
	api.Handle("GET /api/v1/playback/{id}/{name}", s.mediaHandler(g))
	api.HandleFunc("OPTIONS /api/v1/playback/{id}/{name}", mediaPreflight)
	admin("GET /api/v1/admin/sessions", s.adminSessions)
	admin("DELETE /api/v1/admin/sessions/{id}", s.adminStopSession)
	admin("GET /api/v1/admin/player-fallbacks", s.adminFallbacks)

	admin("GET /api/v1/admin/source-kinds", s.sourceKinds)
	admin("GET /api/v1/admin/sources", s.listSources)
	admin("POST /api/v1/admin/sources", s.createSource)
	admin("PUT /api/v1/admin/sources/order", s.reorderSources)
	admin("GET /api/v1/admin/sources/{id}", s.getSource)
	change("PATCH /api/v1/admin/sources/{id}", s.updateSource)
	change("DELETE /api/v1/admin/sources/{id}", s.deleteSource)
	admin("POST /api/v1/admin/sources/{id}/enable", s.enableSource(true))
	change("POST /api/v1/admin/sources/{id}/disable", s.enableSource(false))
	admin("POST /api/v1/admin/sources/{id}/refresh", s.refreshSource)
	admin("GET /api/v1/admin/sources/{id}/runs", s.sourceRuns)
	admin("GET /api/v1/admin/sources/{id}/accounts", s.listAccounts)
	change("PUT /api/v1/admin/sources/{id}/accounts/{user}", s.setAccount)
	change("DELETE /api/v1/admin/sources/{id}/accounts/{user}", s.deleteAccount)
	admin("GET /api/v1/admin/sources/{id}/pending-accounts", s.listPendingAccounts)
	change("PUT /api/v1/admin/sources/{id}/pending-accounts", s.setPendingAccount)
	admin("DELETE /api/v1/admin/sources/{id}/pending-accounts", s.deletePendingAccount)

	admin("GET /api/v1/admin/groups", s.listGroups)
	change("POST /api/v1/admin/groups", s.createGroup)
	admin("GET /api/v1/admin/groups/{id}", s.getGroup)
	change("PATCH /api/v1/admin/groups/{id}", s.updateGroup)
	change("DELETE /api/v1/admin/groups/{id}", s.deleteGroup)
	change("PUT /api/v1/admin/groups/{id}/members/{user}", s.addMember)
	change("DELETE /api/v1/admin/groups/{id}/members/{user}", s.removeMember)
	admin("GET /api/v1/admin/settings/default-policy", s.getDefaultPolicy)
	change("PUT /api/v1/admin/settings/default-policy", s.putDefaultPolicy)
	admin("GET /api/v1/admin/server", s.serverOverview)
	admin("PUT /api/v1/admin/settings/playback", s.putPlaybackSettings)
	admin("GET /api/v1/admin/settings/dvr", s.getDVRSettings)
	change("PUT /api/v1/admin/settings/dvr", s.putDVRSettings)
	admin("GET /api/v1/admin/dvr/users", s.listDVRUsers)
	admin("PUT /api/v1/admin/dvr/users/{id}", s.putDVRUser)

	s.registerLineup(admin, change)

	admin("GET /api/v1/admin/users", s.listUsers)
	admin("POST /api/v1/admin/users", s.createUser)
	admin("GET /api/v1/admin/users/{id}", s.getUser)
	change("PATCH /api/v1/admin/users/{id}", s.updateUser)
	change("DELETE /api/v1/admin/users/{id}", s.deleteUser)
}

// Reload loads the enabled sources from the store, rebuilding only those
// whose settings changed. A source whose settings no longer build is left
// out (and its error shown to admins) rather than failing the rest.
func (s *Service) Reload(ctx context.Context) error {
	err := s.reg.reload(ctx)
	// Plays of sources rebuilt or removed end.
	s.Recheck()
	return err
}

// Targets is the scheduler's list of sources to index: every loaded
// source, and for a per-user source one view per distinct account mapped
// to an enabled user.
func (s *Service) Targets(ctx context.Context) ([]catalog.Target, error) {
	srcs := s.reg.snapshot()
	views, err := s.accountViews(ctx)
	if err != nil {
		return nil, err
	}
	every := map[string]time.Duration{}
	if rows, err := s.st.R.QueryContext(ctx, `SELECT source_id, index_min FROM channel_source_defaults WHERE index_min IS NOT NULL`); err == nil {
		for rows.Next() {
			var id string
			var m int
			if rows.Scan(&id, &m) == nil {
				every[id] = time.Duration(m) * time.Minute
			}
		}
		rows.Close()
	}
	out := make([]catalog.Target, 0, len(srcs))
	for _, l := range srcs {
		t := catalog.Target{Source: l.src, Every: every[l.id]}
		if l.src.Identity() == source.PerUser {
			t.Views = views[l.id]
		}
		out = append(out, t)
	}
	return out, nil
}

// accountViews returns, per source, a view for each distinct account an
// enabled user is mapped to, with one such user as the viewer.
func (s *Service) accountViews(ctx context.Context) (map[string][]catalog.View, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT sa.source_id, sa.account_id, MIN(sa.user_id)
		FROM source_accounts sa JOIN users u ON u.id = sa.user_id
		WHERE u.disabled = 0 GROUP BY sa.source_id, sa.account_id ORDER BY sa.source_id, sa.account_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]catalog.View{}
	for rows.Next() {
		var src, acct, uid string
		if err := rows.Scan(&src, &acct, &uid); err != nil {
			return nil, err
		}
		out[src] = append(out[src], catalog.View{Key: viewKey(acct), Viewer: source.Viewer{UserID: uid, Account: acct}})
	}
	return out, rows.Err()
}

// viewKey is the catalog view of a per-user source for one account. Users
// share a view only when they share the account: Reeltinee can't yet see each
// account's permissions on the source (its libraries, parental limit), so
// it never assumes two accounts see the same catalog.
func viewKey(account string) string {
	return catalog.ViewKey(struct {
		Account string `json:"account"`
	}{account})
}

// internalError logs err and answers 500.
func (s *Service) internalError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	s.log.Error("api", "path", r.URL.Path, "err", redactText(err.Error()))
	httpapi.Error(w, http.StatusInternalServerError, "internal", "internal error")
}

func notFound(w http.ResponseWriter) {
	httpapi.Error(w, http.StatusNotFound, "not_found", "not found")
}

func badRequest(w http.ResponseWriter, format string, args ...any) {
	httpapi.Error(w, http.StatusBadRequest, "bad_request", fmt.Sprintf(format, args...))
}

// currentUser is the signed-in user (RequireUser guarantees one).
func currentUser(r *http.Request) *auth.User { return auth.UserFrom(r.Context()) }
