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
	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/config"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/objstore"
	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/ratings"
	"github.com/reeltinee/reeltinee/internal/recorder"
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
	st, err := store.Open(ctx, cfg.DatabasePath())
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
	if moved, err := config.AdoptLegacyDatabase(cfg.DataDir); err != nil {
		return fmt.Errorf("database: %w", err)
	} else if moved {
		log.Warn("database: renamed klieg.db to reeltinee.db; a server older than 0.29 needs it renamed back",
			"dir", cfg.DataDir)
	}
	st, err := store.Open(ctx, cfg.DatabasePath())
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer st.Close()
	if v, err := st.Version(ctx); err == nil {
		log.Info("database ready", "schema", v, "migrated", st.Applied)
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
	key, err := auth.LoadOrCreateKey(filepath.Join(cfg.DataDir, "secret.key"))
	if err != nil {
		return fmt.Errorf("server key: %w", err)
	}
	authn, err := auth.New(st, log, auth.Options{Config: cfg, Key: key})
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
	lib, err := api.New(st, log, api.Options{Catalog: cat, Scheduler: sched, Key: key, Playback: pb, Ratings: scores, Seerr: keep, RecheckSignIn: authn.RecheckUser,
		ImageCacheDir: cfg.ImageCacheDir, ImageCacheBytes: int64(cfg.ImageCacheMB) << 20,
		ReportDir:       filepath.Join(cfg.DataDir, "player-reports"),
		BaseURL:         cfg.BaseURL.String(),
		Server:          serverInfo(cfg, started, placebo),
		Recommendations: cfg.Recommendations, RecommendationRows: cfg.RecommendationRows,
		DVR: &api.DVRSettings{Enabled: cfg.DVR.Enabled, Record: cfg.DVR.Record, Visibility: cfg.DVR.Visibility,
			RetentionDays: cfg.DVR.RetentionDays, RetentionGB: cfg.DVR.RetentionGB, Series: cfg.DVR.Series,
			PaddingBeforeMin: cfg.DVR.PaddingBefore, PaddingAfterMin: cfg.DVR.PaddingAfter,
			CommercialSkip: cfg.DVR.CommercialSkip, MaxConcurrent: cfg.DVR.MaxConcurrent,
			QuotaRecordings: cfg.DVR.QuotaRecordings, QuotaGB: cfg.DVR.QuotaGB},
		DVRStorage: dvrStorage, DVRPrefix: dvrPrefix})
	if err != nil {
		return err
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
	var background sync.WaitGroup
	background.Go(func() {
		if err := sched.Run(ctx); err != nil {
			log.Error("catalog scheduler", "err", err)
		}
	})
	background.Go(func() { scores.Run(ctx) })
	// Ends every play ticket at shutdown, writing their last positions;
	// the store isn't closed until it has (see below).
	playbackDone := make(chan struct{})
	background.Go(func() {
		defer close(playbackDone)
		lib.RunPlayback(ctx)
	})
	// Follows the recorders and deletes expired recordings (api/dvr_sync.go).
	background.Go(func() { lib.RunDVR(ctx) })
	// Reeltinee's own recorder, with REELTINEE_DVR_STORAGE (api/dvr_native.go).
	background.Go(func() { lib.RunRecorder(ctx) })
	// Fetches the guides added by URL and matches channels to them
	// (api/lineupguide.go).
	background.Go(func() { lib.RunGuides(ctx) })
	backgroundDone := make(chan struct{})
	go func() {
		background.Wait()
		close(backgroundDone)
	}()

	httpAPI := httpapi.New(st, log, version)
	authn.Register(httpAPI)
	lib.Register(httpAPI, authn)
	// Agents act as one user each through the library's own routes.
	agents := agentapi.New(agentapi.Options{Store: st, Log: log, Auth: authn, Library: httpAPI, Env: agentTokens, Enabled: agentsOn,
		Delegates: delegates, BaseURL: cfg.BaseURL.String(),
		DelegateHost: func(r *http.Request) bool { return authn.HostAllowed(r, cfg.DelegateHosts) }})
	if err := agents.Provision(ctx); err != nil {
		return fmt.Errorf("agent tokens: %w", err)
	}
	if err := agents.LoadSetting(ctx); err != nil {
		return fmt.Errorf("agents setting: %w", err)
	}
	agents.Register(httpAPI, authn)
	go agents.Run(ctx)
	web, err := webui.New(cfg.WebDir)
	if err != nil {
		return err
	}
	// Everything outside /api/ and /healthz is the web app.
	httpAPI.Handle("/", web)
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           httpAPI,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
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
		Log:           log,
	})
	if err != nil {
		relay.Close()
		return nil, playback.PlaceboOff, nil, err
	}
	log.Info("playback", "ffmpeg", ffmpeg, "hwaccel", c.HWAccel, "libplacebo", enc.Libplacebo.String(), "max_height", c.MaxHeight, "max_height_applies_to", c.MaxHeightAppliesTo, "prefer_streamed", c.PreferStreamed, "passthrough", c.Passthrough, "subtitle_languages", c.SubtitleLanguages, "live_window", m.LiveWindow(), "work_dir", c.TranscodeDir)
	pb := &api.Playback{
		Manager:            m,
		Prober:             &playback.Prober{FFprobe: ffprobe, Policy: relay.Policy(), Log: log, MaxRuns: probeRuns(c.MaxTranscodes)},
		Relay:              relay,
		MaxHeight:          c.MaxHeight,
		MaxHeightAppliesTo: c.MaxHeightAppliesTo,
		PreferStreamed:     c.PreferStreamed,
		Passthrough:        c.Passthrough,
		SubtitleLanguages:  c.SubtitleLanguages,
		MaxSessions:        c.MaxSessions,
		MaxPerUser:         c.MaxSessionsPerUser,
		MaxTranscodes:      c.MaxTranscodes,
	}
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
			Passthrough: cfg.Playback.Passthrough, SubtitleLanguages: cfg.Playback.SubtitleLanguages},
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
