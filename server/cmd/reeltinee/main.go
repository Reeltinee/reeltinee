// Command reeltinee is the Reeltinee server.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/reeltinee/reeltinee/internal/agentapi"
	"github.com/reeltinee/reeltinee/internal/api"
	"github.com/reeltinee/reeltinee/internal/assistant"
	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/config"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/objstore"
	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/push"
	"github.com/reeltinee/reeltinee/internal/ratings"
	"github.com/reeltinee/reeltinee/internal/recorder"
	"github.com/reeltinee/reeltinee/internal/skiptimes"
	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/webui"

	// Source adapters register themselves.
	_ "github.com/reeltinee/reeltinee/internal/source/aiostreams"
	_ "github.com/reeltinee/reeltinee/internal/source/hdhr"
	_ "github.com/reeltinee/reeltinee/internal/source/jellyfin"
	_ "github.com/reeltinee/reeltinee/internal/source/m3u"
	_ "github.com/reeltinee/reeltinee/internal/source/plex"
	_ "github.com/reeltinee/reeltinee/internal/source/xtream"
)

// version is set at build time: -ldflags "-X main.version=v0.1.0".
var version = "dev"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version":
			fmt.Println(version)
			return
		case "reset-admin":
			if err := runResetAdmin(os.Args[2:]); err != nil {
				fmt.Fprintln(os.Stderr, "reeltinee:", err)
				os.Exit(1)
			}
			return
		case "db":
			if err := runDB(os.Args[2:]); err != nil {
				fmt.Fprintln(os.Stderr, "reeltinee:", err)
				os.Exit(1)
			}
			return
		}
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "reeltinee:", err)
		os.Exit(1)
	}
}

// runResetAdmin makes a user an admin again, from the server's own shell,
// when nobody can administer it (no admin left, or the only admins sign in
// through a provider that dropped them). The new password, if any, is read
// from stdin, never from an argument, so it stays out of the process list
// and shell history.
func runResetAdmin(args []string) error {
	fs := flag.NewFlagSet("reset-admin", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	noPassword := fs.Bool("no-password", false, "only make the existing user an admin; leave their sign-in alone")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: reeltinee reset-admin [--no-password] <username>")
		fmt.Fprintln(os.Stderr, "Makes <username> an enabled admin, creating it if needed. Without --no-password it reads")
		fmt.Fprintln(os.Stderr, "a new password from the first line of stdin and ends the user's sessions.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return errors.New("reset-admin: one username is required")
	}
	password := ""
	if !*noPassword {
		fmt.Fprintln(os.Stderr, "New password (one line on stdin):")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !(errors.Is(err, io.EOF) && line != "") {
			return fmt.Errorf("reset-admin: reading the password: %w", err)
		}
		if password = strings.TrimRight(line, "\r\n"); password == "" {
			return errors.New("reset-admin: empty password (use --no-password to keep the user's sign-in)")
		}
	}
	config.AdoptLegacyEnv() // a deployment still on KLIEG_* names
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	ctx := context.Background()
	st, err := store.Open(ctx, cfg.DatabaseTarget())
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer st.Close()
	created, err := auth.ResetAdmin(ctx, st, fs.Arg(0), password, time.Now())
	if err != nil {
		return err
	}
	verb := "is now an admin"
	if created {
		verb = "was created as an admin"
	}
	fmt.Fprintf(os.Stderr, "%s %s\n", strings.ToLower(fs.Arg(0)), verb)
	if cfg.PasswordLoginOff && password != "" {
		fmt.Fprintln(os.Stderr, "note: REELTINEE_PASSWORD_LOGIN=false, so the password works only once password sign-in is back on")
	}
	return nil
}

func run() error {
	started := time.Now()
	legacy := config.AdoptLegacyEnv()
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	var level slog.Level
	level.UnmarshalText([]byte(cfg.LogLevel))
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	if len(legacy.Adopted) > 0 {
		log.Warn("settings: KLIEG_* variables are deprecated; rename them REELTINEE_* (the old names stop working after 0.30)",
			"variables", legacy.Adopted)
	}
	if len(legacy.Ignored) > 0 {
		log.Warn("settings: ignored KLIEG_* variables set alongside their REELTINEE_* names; remove them",
			"variables", legacy.Ignored)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	if cfg.DatabaseURL == "" {
		if moved, err := config.AdoptLegacyDatabase(cfg.DataDir); err != nil {
			return fmt.Errorf("database: %w", err)
		} else if moved {
			log.Warn("database: renamed klieg.db to reeltinee.db; a server older than 0.29 needs it renamed back",
				"dir", cfg.DataDir)
		}
	}
	st, err := store.Open(ctx, cfg.DatabaseTarget())
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer st.Close()
	if len(st.NewerAdditive) > 0 {
		log.Warn("database has newer additive migrations than this server; starting anyway", "migrations", st.NewerAdditive)
	}
	if v, err := st.Version(ctx); err == nil {
		backend := "sqlite"
		if st.Postgres {
			backend = "postgres"
		}
		log.Info("database ready", "backend", backend, "schema", v, "migrated", st.Applied)
	}

	agentTokens, err := agentapi.FromEnv(os.Environ())
	if err != nil {
		return err
	}
	agentsOn, err := agentapi.EnabledFromEnv(os.Environ(), agentTokens)
	if err != nil {
		return err
	}
	delegates, err := agentapi.DelegatesFromEnv(os.Environ())
	if err != nil {
		return err
	}
	key, err := loadKey(cfg, st.Postgres, log)
	if err != nil {
		return fmt.Errorf("server key: %w", err)
	}
	// The servers sharing a Postgres database: one leads the background
	// work below. On SQLite this one always leads.
	cluster := store.NewCluster(st, log)
	if cluster.Shared() {
		log.Info("cluster: servers sharing this database lead background work in turn", "instance", cluster.Instance)
	}
	authn, err := auth.New(st, log, auth.Options{Config: cfg, Key: key, Leading: cluster.Leading})
	if err != nil {
		return err
	}
	if err := authn.Bootstrap(ctx); err != nil {
		return fmt.Errorf("first admin: %w", err)
	}
	go authn.Run(ctx)

	pb, placebo, closePlayback, err := startPlayback(cfg.Playback, log)
	if err != nil {
		return err
	}
	defer closePlayback()

	cat := catalog.New(st, log)
	sched := &catalog.Scheduler{Catalog: cat, Log: log}
	scores := ratings.New(st, log, ratings.Options{APIKey: cfg.MDBListAPIKey})
	keep, err := newKeep(&cfg, log)
	if err != nil {
		return err
	}
	dvrStorage, dvrPrefix, err := newDVRStorage(cfg.DVR, pb)
	if err != nil {
		return err
	}
	dlStorage, dlPrefix, err := newDownloadStorage(cfg.Downloads, dvrStorage, dvrPrefix, pb)
	if err != nil {
		return err
	}
	// Its own loopback server, when it isn't the DVR's storage.
	if c, ok := dlStorage.(interface{ Close() error }); ok && dlStorage != dvrStorage {
		defer c.Close()
	}
	var pusher api.Pusher
	if cfg.APNs.On() {
		apns, err := push.New(push.Options{KeyFile: cfg.APNs.KeyFile, KeyID: cfg.APNs.KeyID, TeamID: cfg.APNs.TeamID, Topic: cfg.APNs.Topic})
		if err != nil {
			return err
		}
		pusher = apns
		log.Info("push: APNs on", "topic", cfg.APNs.Topic)
	} else if cfg.APNs.KeyFile != "" || cfg.APNs.KeyID != "" || cfg.APNs.TeamID != "" {
		log.Warn("push: off; REELTINEE_APNS_KEY_FILE, REELTINEE_APNS_KEY_ID and REELTINEE_APNS_TEAM_ID are all needed")
	}
	var skipTimes *skiptimes.Client
	if cfg.CommunitySkipTimes {
		skipTimes = skiptimes.New("Reeltinee/"+version+" (+https://reeltinee.app)", log)
	}
	httpAPI := httpapi.New(st, log, version)
	// "Describe it": off without an Anthropic API key. Its tools read the
	// library through httpAPI as the member asking.
	asst, err := newAssistant(cfg, st, log, httpAPI)
	if err != nil {
		return err
	}
	lib, err := api.New(st, log, api.Options{Assistant: asst, SkipTimes: skipTimes, Catalog: cat, Scheduler: sched, Key: key, Playback: pb, Ratings: scores, Seerr: keep, RecheckSignIn: authn.RecheckUser,
		ImageCacheDir: cfg.ImageCacheDir, ImageCacheBytes: int64(cfg.ImageCacheMB) << 20,
		ReportDir:       filepath.Join(cfg.DataDir, "player-reports"),
		BaseURL:         cfg.BaseURL.String(),
		Server:          serverInfo(cfg, started, placebo),
		Recommendations: cfg.Recommendations, RecommendationRows: cfg.RecommendationRows,
		LogKeep: time.Duration(cfg.LogKeepDays) * 24 * time.Hour,
		DVR: &api.DVRSettings{Enabled: cfg.DVR.Enabled, Record: cfg.DVR.Record, Visibility: cfg.DVR.Visibility,
			RetentionDays: cfg.DVR.RetentionDays, RetentionGB: cfg.DVR.RetentionGB, Series: cfg.DVR.Series,
			PaddingBeforeMin: cfg.DVR.PaddingBefore, PaddingAfterMin: cfg.DVR.PaddingAfter,
			CommercialSkip: cfg.DVR.CommercialSkip, MaxConcurrent: cfg.DVR.MaxConcurrent,
			QuotaRecordings: cfg.DVR.QuotaRecordings, QuotaGB: cfg.DVR.QuotaGB},
		DVRStorage: dvrStorage, DVRPrefix: dvrPrefix, Push: pusher, Cluster: cluster,
		Downloads: &api.DownloadSettings{Enabled: cfg.Downloads.Enabled, MaxHeight: cfg.Downloads.MaxHeight,
			KeepDays: cfg.Downloads.KeepDays},
		DownloadStorage: dlStorage, DownloadPrefix: dlPrefix, Profiles: cfg.Profiles,
		DialogueSearch: cfg.DialogueSearch})
	if err != nil {
		return err
	}
	// Until profiles are on: each login's kids and source limits onto its
	// profile and household (server/docs/profiles.md).
	if n, err := lib.CopyKidsLimits(ctx); err != nil {
		// Whatever failed, it may be what says that profiles were on, and
		// going on without them would then drop limits.
		return fmt.Errorf("profiles: %w", err)
	} else if n > 0 {
		log.Info("profiles: copied kids limits", "profiles", n)
	}
	// What an admin changed under Settings, Server wins over the
	// environment from the first play on.
	if err := lib.LoadSettings(ctx); err != nil {
		return fmt.Errorf("loading settings: %w", err)
	}
	if pb != nil {
		// Probes haven't started, so their bound can still follow the
		// limit in force; it stays there until the next start.
		pb.Prober.MaxRuns = probeRuns(pb.Limits().MaxTranscodes)
	}
	if err := lib.Reload(ctx); err != nil {
		return fmt.Errorf("loading sources: %w", err)
	}
	sched.Targets = lib.Targets
	authn.OnAccountsApplied(lib.AccountsApplied)
	authn.OnOIDCSignIn(lib.BindLinkedAccounts)
	authn.OnRestricted(lib.Restricted)
	authn.OnLibrary(lib.LibraryState)
	authn.OnNewMember(lib.NewMember)
	authn.OnNewLogin(lib.LimitNewLogin)
	authn.OnLoginRights(lib.LoginRights)
	authn.OnSessionReplaced(lib.EndSessionPlays)
	var background sync.WaitGroup
	// What runs once among the servers sharing the database, on the
	// leading one (store.Cluster): catalog indexing, ratings, the DVR sync
	// and retention (api/dvr_sync.go), Reeltinee's recorder
	// (api/dvr_native.go), "Ready for you" checks (api/notify.go), dialogue search's
	// indexer (api/dialogue.go) and, below, agent token upkeep.
	cluster.Lead(func(ctx context.Context) {
		if err := sched.Run(ctx); err != nil {
			log.Error("catalog scheduler", "err", err)
		}
	})
	cluster.Lead(scores.Run)
	cluster.Lead(lib.RunDVR)
	cluster.Lead(lib.RunRecorder)
	cluster.Lead(lib.RunDownloads)
	cluster.Lead(lib.RunNotify)
	cluster.Lead(lib.RunDiagnostics)
	cluster.Lead(lib.RunDialogue)
	cluster.Lead(lib.LeadGuides)
	// Ends every play ticket at shutdown, writing their last positions;
	// the store isn't closed until it has (see below).
	playbackDone := make(chan struct{})
	background.Go(func() {
		defer close(playbackDone)
		lib.RunPlayback(ctx)
	})
	// Fetches the guides added by URL, on every server, which serves them
	// from memory; the leading one records them and matches channels
	// (api/lineupguide.go).
	background.Go(func() { lib.RunGuides(ctx) })
	// This server's plays, for the limits counted across servers
	// (api/fleet.go); nothing on SQLite.
	background.Go(func() { lib.RunFleet(ctx) })
	httpAPI.Ready = lib.Ready
	// No new play from the signal on, even while RunPlayback is busy.
	context.AfterFunc(ctx, lib.Drain)
	authn.Register(httpAPI)
	lib.Register(httpAPI, authn)
	asst.Register(httpAPI, authn)
	// Agents act as one user each through the library's own routes.
	agents := agentapi.New(agentapi.Options{Store: st, Log: log, Auth: authn, Library: httpAPI, Env: agentTokens, Enabled: agentsOn,
		Delegates: delegates, BaseURL: cfg.BaseURL.String(),
		DelegateHost: func(r *http.Request) bool { return authn.HostAllowed(r, cfg.DelegateHosts) },
		Changed:      func() { cluster.Wake(wakeAgents, "") }})
	if !cluster.Shared() {
		if err := agents.Provision(ctx); err != nil {
			return fmt.Errorf("agent tokens: %w", err)
		}
	}
	if err := agents.LoadSetting(ctx); err != nil {
		return fmt.Errorf("agents setting: %w", err)
	}
	agents.Register(httpAPI, authn)
	// The agents setting another server changed: at its wake, after a
	// lost connection, and every minute in case a wake was lost.
	reloadAgents := func() {
		rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err := agents.ReloadSetting(rctx); err != nil && ctx.Err() == nil {
			log.Warn("agents setting: reloading", "err", err)
		}
	}
	cluster.Handle(wakeAgents, func(string) { go reloadAgents() })
	cluster.OnReconnect(func() { go reloadAgents() })
	// What an admin changed on another server sharing the database
	// (sources, playback settings, the lineup), re-read every minute
	// beside the wakes that tell it at once (api/cluster.go).
	background.Go(func() { lib.RunConfig(ctx) })
	if cluster.Shared() {
		background.Go(func() {
			t := time.NewTicker(time.Minute)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					reloadAgents()
				}
			}
		})
	}
	// Sharing a database, only the leader provisions the environment's
	// tokens: a server starting with an older environment would otherwise
	// revoke a token the others were given.
	cluster.Lead(func(ctx context.Context) {
		if cluster.Shared() {
			if err := agents.Provision(ctx); err != nil && ctx.Err() == nil {
				log.Warn("agent tokens", "err", err)
			}
		}
		agents.Run(ctx)
	})
	background.Go(func() {
		cluster.Run(ctx)
		lib.CloseRecorder()
	})
	backgroundDone := make(chan struct{})
	go func() {
		background.Wait()
		close(backgroundDone)
	}()
	web, err := webui.New(cfg.WebDir)
	if err != nil {
		return err
	}
	// Everything outside /api/, /healthz and /readyz is the web app.
	httpAPI.Handle("/", web)
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           httpAPI,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	if cfg.MetricsListen != "" {
		stopMetrics, err := serveMetrics(ctx, log, cfg.MetricsListen, lib.MetricsHandler())
		if err != nil {
			return fmt.Errorf("REELTINEE_METRICS_LISTEN: %w", err)
		}
		defer stopMetrics()
	}
	log.Info("starting", "addr", cfg.Listen, "version", version, "base_url", cfg.BaseURL.String(),
		"oidc", cfg.OIDC.Enabled(), "web_dir", cfg.WebDir, "mdblist", scores.Enabled())
	err = serve(ctx, stop, log, srv, func() (net.Listener, error) { return net.Listen("tcp", cfg.Listen) },
		backgroundDone, budget{server: 20 * time.Second, background: 30 * time.Second})
	// RunPlayback bounds its own last writes, so this wait is short even
	// when the background budget ran out; closing the store under them
	// would lose the positions.
	<-playbackDone
	return err
}

// loadKey is the server key: REELTINEE_SECRET_KEY_FILE's when set (a
// mounted Secret every server sharing a database is given), else
// secret.key on the data volume, created on first start.
func loadKey(cfg config.Config, shared bool, log *slog.Logger) ([]byte, error) {
	if cfg.SecretKeyFile != "" {
		key, err := auth.LoadKey(cfg.SecretKeyFile)
		if err != nil {
			return nil, fmt.Errorf("REELTINEE_SECRET_KEY_FILE: %w", err)
		}
		log.Info("server key from REELTINEE_SECRET_KEY_FILE", "file", cfg.SecretKeyFile)
		return key, nil
	}
	if shared {
		log.Warn("server key: secret.key on the data volume; every server sharing a Postgres database needs the same key, so set REELTINEE_SECRET_KEY_FILE before running more than one")
	}
	return auth.LoadOrCreateKey(filepath.Join(cfg.DataDir, "secret.key"))
}

// detectPlacebo decides, once at startup, whether NVENC sessions tone map
// HDR with libplacebo on the GPU (REELTINEE_LIBPLACEBO), and logs the answer
// and why. VAAPI and QSV tone map on their own GPUs (tonemap_vaapi,
// vpp_qsv) and never ask.
func detectPlacebo(c config.Playback, ffmpeg string, log *slog.Logger) playback.Placebo {
	if c.Libplacebo == "off" {
		log.Info("hdr tone mapping on the CPU", "libplacebo", "off", "reason", "REELTINEE_LIBPLACEBO=off")
		return playback.PlaceboOff
	}
	p, reason := playback.DetectPlacebo(context.Background(), playback.PlaceboOptions{FFmpeg: ffmpeg, HostOnly: c.Libplacebo == "host"})
	if p == playback.PlaceboOff {
		log.Warn("hdr tone mapping on the CPU: libplacebo unavailable", "libplacebo", p.String(), "reason", reason)
	} else {
		log.Info("hdr tone mapping on the GPU with libplacebo", "libplacebo", p.String(), "reason", reason)
	}
	return p
}

// newDVRStorage is where Reeltinee's recorder writes (REELTINEE_DVR_STORAGE),
// and the prefix of its keys; nil when Dispatcharr records. It needs
// playback (FFmpeg).
func newDVRStorage(c config.DVR, pb *api.Playback) (recorder.Storage, string, error) {
	if c.Storage == "dispatcharr" {
		return nil, "", nil
	}
	if pb == nil {
		return nil, "", fmt.Errorf("REELTINEE_DVR_STORAGE=%s needs FFmpeg (playback is unavailable)", c.Storage)
	}
	switch c.Storage {
	case "filesystem":
		st, err := recorder.NewDirStorage(c.Path)
		if err != nil {
			return nil, "", fmt.Errorf("REELTINEE_DVR_PATH: %w", err)
		}
		return st, "", nil
	case "s3":
		cl, err := objstore.New(objstore.Config{Endpoint: c.S3.Endpoint, Region: c.S3.Region, Bucket: c.S3.Bucket,
			AccessKeyID: c.S3.AccessKeyID, SecretAccessKey: c.S3.SecretAccessKey, PathStyle: c.S3.PathStyle}, nil)
		if err != nil {
			return nil, "", fmt.Errorf("REELTINEE_DVR_S3_*: %w", err)
		}
		return recorder.NewS3Storage(cl), c.S3.Prefix, nil
	}
	return nil, "", fmt.Errorf("REELTINEE_DVR_STORAGE: %q", c.Storage)
}

// newDownloadStorage is where offline copies are kept, and the prefix of
// their keys: the DVR's storage when Reeltinee's recorder has one (so
// servers sharing a database share it too), else REELTINEE_DOWNLOADS_PATH.
// Nil without playback (FFmpeg makes the copies).
func newDownloadStorage(c config.Downloads, dvr recorder.Storage, dvrPrefix string, pb *api.Playback) (recorder.Storage, string, error) {
	if pb == nil {
		return nil, "", nil
	}
	if dvr != nil {
		return dvr, dvrPrefix, nil
	}
	st, err := recorder.NewDirStorage(c.Path)
	if err != nil {
		return nil, "", fmt.Errorf("REELTINEE_DOWNLOADS_PATH: %w", err)
	}
	return st, "", nil
}

// startPlayback makes the FFmpeg relay, prober and session manager. If
// FFmpeg or ffprobe can't be found the server still starts, without
// playback (POST /playback answers 503). The returned function stops
// every FFmpeg process and the relay; the Placebo is how HDR tone maps on
// the GPU, as detected.
func startPlayback(c config.Playback, log *slog.Logger) (*api.Playback, playback.Placebo, func(), error) {
	ffmpeg, err1 := exec.LookPath(c.FFmpeg)
	ffprobe, err2 := exec.LookPath(c.FFprobe)
	if err := errors.Join(err1, err2); err != nil {
		log.Warn("playback unavailable: FFmpeg not found (set REELTINEE_FFMPEG and REELTINEE_FFPROBE)", "err", err)
		return nil, playback.PlaceboOff, func() {}, nil
	}
	relay, err := api.NewRelay(log)
	if err != nil {
		return nil, playback.PlaceboOff, nil, fmt.Errorf("playback relay: %w", err)
	}
	accel := playback.Accel(c.HWAccel)
	if c.HWAccel == "none" {
		accel = playback.Software
	}
	enc := playback.Encoder{Accel: accel, VAAPIDevice: c.VAAPIDevice}
	if accel == playback.NVENC {
		// FFmpeg's CUDA filters ship as PTX, which the driver compiles for
		// the GPU in every process (7 to 10 s before the first frame)
		// unless it can keep the result: its cache is under $HOME, which
		// a container seldom has. FFmpeg inherits this.
		if os.Getenv("CUDA_CACHE_PATH") == "" {
			if err := os.MkdirAll(c.CUDACacheDir, 0o700); err != nil {
				log.Warn("playback: no CUDA kernel cache, so every conversion starts slowly", "dir", c.CUDACacheDir, "err", err)
			} else {
				os.Setenv("CUDA_CACHE_PATH", c.CUDACacheDir)
			}
		}
		enc.Libplacebo = detectPlacebo(c, ffmpeg, log)
	}
	m, err := playback.NewManager(playback.Config{
		FFmpeg:  ffmpeg,
		FFprobe: ffprobe,
		WorkDir: c.TranscodeDir,
		Encoder: enc,
		// The API applies REELTINEE_MAX_SESSIONS and _PER_USER (to direct
		// plays too, a shared live session once), ending a user's oldest
		// play only once their new one has started.
		MaxTranscodes: c.MaxTranscodes,
		LiveWindow:    c.LiveWindow,
		Policy:        relay.Policy(),
		Env:           relay.Env(),
		Log:           log,
	})
	if err != nil {
		relay.Close()
		return nil, playback.PlaceboOff, nil, err
	}
	log.Info("playback", "ffmpeg", ffmpeg, "hwaccel", c.HWAccel, "libplacebo", enc.Libplacebo.String(), "max_height", c.MaxHeight, "max_height_applies_to", c.MaxHeightAppliesTo, "prefer_streamed", c.PreferStreamed, "streamed_trickplay", c.StreamedTrickplay, "auto_skip_intros", c.AutoSkipIntros, "passthrough", c.Passthrough, "subtitle_languages", c.SubtitleLanguages, "live_window", m.LiveWindow(), "work_dir", c.TranscodeDir)
	pb := &api.Playback{
		Manager: m,
		Prober: &playback.Prober{FFprobe: ffprobe, Policy: relay.Policy(), Env: relay.Env(), Log: log, MaxRuns: probeRuns(c.MaxTranscodes),
			Upstream: relay.UpstreamTimes},
		Relay:              relay,
		MaxHeight:          c.MaxHeight,
		MaxHeightAppliesTo: c.MaxHeightAppliesTo,
		PreferStreamed:     c.PreferStreamed,
		AutoSkipIntros:     c.AutoSkipIntros,
		Passthrough:        c.Passthrough,
		LiveWarm:           c.LiveWarm,
		SubtitleLanguages:  c.SubtitleLanguages,
		MaxSessions:        c.MaxSessions,
		MaxPerUser:         c.MaxSessionsPerUser,
		MaxTranscodes:      c.MaxTranscodes,
	}
	pb.StreamedTrickplay, pb.TrickplayCacheDir = c.StreamedTrickplay, c.TrickplayCacheDir
	pb.TrickplayCacheBytes = int64(c.TrickplayCacheMB) << 20
	return pb, enc.Libplacebo, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := m.Close(ctx); err != nil {
			log.Warn("ffmpeg still running at shutdown", "err", err)
		}
		relay.Close()
	}, nil
}

// serverInfo is what the admin's Server page shows of the configuration:
// no secret is among it.
// wakeAgents is the wake servers sharing a database send when an admin
// changed the agents setting.
const wakeAgents = "agents"

// newAssistant is the "Describe it" assistant: on with an Anthropic API
// key (REELTINEE_ANTHROPIC_API_KEY or _FILE), whose value is never logged.
func newAssistant(cfg config.Config, st *store.Store, log *slog.Logger, library http.Handler) (*assistant.Service, error) {
	opts := assistant.Options{Store: st, Log: log, Library: library, CapUSD: cfg.Assistant.MonthlyCapUSD, Dialog: cfg.DialogueSearch}
	if cfg.Assistant.On() {
		key, err := cfg.Assistant.Key()
		if err != nil {
			return nil, err
		}
		opts.Key, opts.Messages = key, assistant.NewClient(key)
		log.Info("assistant: on", "model", assistant.Model, "monthly_cap_usd", cfg.Assistant.MonthlyCapUSD)
	}
	return assistant.New(opts), nil
}

func serverInfo(cfg config.Config, started time.Time, placebo playback.Placebo) api.ServerInfo {
	return api.ServerInfo{
		StartedAt: started,
		HWAccel:   cfg.Playback.HWAccel, Libplacebo: placebo.String(),
		OIDC: cfg.OIDC.Enabled(), OIDCIssuer: cfg.OIDC.Issuer,
		OIDCCreateUsers: cfg.OIDC.CreateUsers, OIDCRequireGroup: cfg.OIDC.RequireGroup,
		PasswordHosts: cfg.PasswordLoginHosts, PasswordOff: cfg.PasswordLoginOff, OIDCName: cfg.OIDC.Name,
		DataDir: cfg.DataDir, TranscodeDir: cfg.Playback.TranscodeDir,
		Limits: api.PlaybackLimits{MaxTranscodes: cfg.Playback.MaxTranscodes, MaxSessions: cfg.Playback.MaxSessions,
			MaxPerUser: cfg.Playback.MaxSessionsPerUser, MaxHeight: cfg.Playback.MaxHeight,
			MaxHeightAppliesTo: cfg.Playback.MaxHeightAppliesTo, PreferStreamed: cfg.Playback.PreferStreamed,
			AutoSkipIntros: cfg.Playback.AutoSkipIntros, Passthrough: cfg.Playback.Passthrough, SubtitleLanguages: cfg.Playback.SubtitleLanguages},
	}
}

// budget is how long shutdown waits: for in-flight requests, then,
// separately, for background work (index runs) to stop.
type budget struct{ server, background time.Duration }

// serve runs srv on the listener listen opens until ctx ends or serving
// fails. Either way it then cancels ctx (stop), which every request's
// context derives from and which stops background work, shuts srv down,
// and waits for background to close, each within its own budget, so that
// the caller's deferred cleanup (closing the database) runs after them.
func serve(ctx context.Context, stop context.CancelFunc, log *slog.Logger, srv *http.Server,
	listen func() (net.Listener, error), background <-chan struct{}, b budget) error {
	srv.BaseContext = func(net.Listener) context.Context { return ctx }
	var serveErr error
	errc := make(chan error, 1)
	if ln, err := listen(); err != nil {
		serveErr = err
		errc = nil
	} else {
		log.Info("listening", "addr", ln.Addr().String())
		go func() { errc <- srv.Serve(ln) }()
	}
	if errc != nil {
		select {
		case serveErr = <-errc:
		case <-ctx.Done():
			log.Info("shutting down")
		}
	}
	stop()

	sctx, cancel := context.WithTimeout(context.Background(), b.server)
	defer cancel()
	err := srv.Shutdown(sctx)
	if errors.Is(err, context.DeadlineExceeded) {
		log.Warn("requests still running at shutdown")
		err = nil
	}
	t := time.NewTimer(b.background)
	defer t.Stop()
	select {
	case <-background:
	case <-t.C:
		log.Warn("background work (index runs, saving playback positions) still running at shutdown")
	}
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return serveErr
	}
	return err
}

// probeRuns is how many ffprobe processes may run at once: probes are
// short, so twice the transcodes, or 8 with no limit on those.
func probeRuns(maxTranscodes int) int {
	if maxTranscodes <= 0 {
		return 8
	}
	return 2 * maxTranscodes
}

// runDB is `reeltinee db copy`: it copies a database into an empty one,
// for a server moving from SQLite to Postgres (or back). --from defaults to
// the SQLite file in REELTINEE_DATA_DIR and --to to REELTINEE_DATABASE_URL,
// so a Postgres password needn't appear in the process list. Stop every
// server using either first: both are migrated to this version, and rows
// written during the copy would be lost.
func runDB(args []string) error {
	if len(args) == 0 || args[0] != "copy" {
		return errors.New("db: usage: reeltinee db copy [--from <sqlite file or postgres:// URL>] [--to <postgres:// URL or sqlite file>]")
	}
	fs := flag.NewFlagSet("db copy", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	from := fs.String("from", "", "the database to copy (default: reeltinee.db in REELTINEE_DATA_DIR)")
	to := fs.String("to", "", "the empty database to copy into (default: REELTINEE_DATABASE_URL)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	config.AdoptLegacyEnv()
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	if *from == "" {
		*from = cfg.DatabasePath()
	}
	if *to == "" {
		*to = cfg.DatabaseURL
	}
	if *to == "" {
		return errors.New("db copy: no destination: pass --to or set REELTINEE_DATABASE_URL")
	}
	if *from == *to {
		return errors.New("db copy: --from and --to are the same database")
	}
	if !store.IsURL(*from) {
		if _, err := os.Stat(*from); err != nil {
			return fmt.Errorf("db copy: source: %w", err)
		}
	}
	ctx := context.Background()
	src, err := store.Open(ctx, *from)
	if err != nil {
		return fmt.Errorf("db copy: source: %w", err)
	}
	defer src.Close()
	dst, err := store.Open(ctx, *to)
	if err != nil {
		return fmt.Errorf("db copy: destination: %w", err)
	}
	defer dst.Close()
	started := time.Now()
	var total int64
	err = store.Copy(ctx, src, dst, func(table string, rows int64) {
		total += rows
		fmt.Fprintf(os.Stderr, "%-28s %9d rows\n", table, rows)
	})
	if err != nil {
		return fmt.Errorf("db copy: %w", err)
	}
	v, _ := dst.Version(ctx)
	fmt.Fprintf(os.Stderr, "copied %d rows at schema %d in %s\n", total, v, time.Since(started).Round(time.Millisecond))
	return nil
}

// serveMetrics serves h at /metrics on addr, a private listener apart from
// the public one, until ctx ends or the returned stop is called.
func serveMetrics(ctx context.Context, log *slog.Logger, addr string, h http.Handler) (stop func(), err error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", h)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second,
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn)}
	log.Info("metrics listening", "addr", ln.Addr().String())
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Warn("metrics listener", "err", err)
		}
	}()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			srv.Shutdown(sctx) //nolint:errcheck // shutting down
		})
	}
	go func() {
		<-ctx.Done()
		stop()
	}()
	return stop, nil
}
