package playback

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Config sets up a Manager.
type Config struct {
	// FFmpeg is the program; "ffmpeg" (found on PATH) if empty.
	FFmpeg string
	// FFprobe answers the raw ingest's probes (ServeRawProbe); "ffprobe"
	// (found on PATH) if empty.
	FFprobe string
	// WorkDir holds one directory per session, deleted when the session
	// ends. Use scratch space (an emptyDir, /data/transcode): session
	// directories left by an earlier process are deleted at start.
	WorkDir string
	Encoder Encoder
	// SegmentDuration; DefaultSegmentDuration if zero.
	SegmentDuration time.Duration
	// IdleTimeout ends a session nobody has requested a playlist or segment
	// of (or touched) for this long; 90 seconds if zero.
	IdleTimeout time.Duration
	// StartTimeout and SeekTimeout bound the wait for FFmpeg's first
	// segments; 30 and 40 seconds if zero (a seek reads further in).
	StartTimeout time.Duration
	SeekTimeout  time.Duration
	// SegmentWait bounds how long a request for a segment FFmpeg is about
	// to write waits for it; 10 seconds if zero.
	SegmentWait time.Duration
	// StopGrace is how long FFmpeg gets after SIGTERM before SIGKILL;
	// 5 seconds if zero.
	StopGrace time.Duration
	// Limits; 0 for none. MaxSessions counts every session, MaxTranscodes
	// only those that encode video (the GPU's limit); converting only the
	// audio runs on the CPU and does not count. A user at MaxPerUser who
	// starts another session loses their oldest, as today's server does.
	MaxSessions   int
	MaxPerUser    int
	MaxTranscodes int
	// LiveWindow is how much of a live channel its playlist keeps (older
	// segments are deleted); DefaultLiveWindow if zero.
	LiveWindow time.Duration
	// LiveSilence is how long a live ingest may send nothing, once its
	// output began, before the pipeline reconnects; 15 seconds if zero.
	// An upstream that stalls with its connection held open (Dispatcharr
	// waiting out a provider, for 30 to 50 s at times) otherwise holds the
	// channel frozen for as long as it likes. The restart takes from the
	// same budget as a timestamp jump.
	LiveSilence time.Duration
	// LiveOutputStall is how long a live run may write no new segment,
	// once it has written one, while its source still sends, before the
	// pipeline reconnects; LiveSilence if zero. FFmpeg can stop writing
	// after a source switched under it (Dispatcharr failing over: other
	// timestamps, other streams) and never say so, the picture frozen
	// until the viewer leaves. Bursty feeds pause for up to about 10 s,
	// so it isn't shorter than that. The restart takes from the same
	// budget as a silence.
	LiveOutputStall time.Duration
	// Policy is what source.CheckURL enforces before FFmpeg reads a URL.
	Policy source.URLPolicy
	// Env is added to FFmpeg's environment (e.g. LIBVA_DRIVER_NAME).
	Env []string
	Log *slog.Logger
	// OnLiveAudioChanged, if set, is called when a live channel's source
	// audio format changes mid-stream and the pipeline restarts for it,
	// with the session's ItemKey (StartRequest.ItemKey). The API uses it
	// to drop the channel's cached probe, so a later start probes again.
	OnLiveAudioChanged func(itemKey string)
}

// Errors from Start, Seek and Stop. Their messages never carry a URL.
var (
	// ErrCapacity: the server converts as many items as it may at once.
	ErrCapacity = errors.New("transcoding capacity reached")
	// ErrBusy: the server runs as many sessions as it may at once.
	ErrBusy = errors.New("too many playback sessions")
	// ErrNotFound: no such session, or it has ended.
	ErrNotFound = errors.New("no such playback session")
	// ErrNoSession: a direct play reads the source itself; there is
	// nothing to start.
	ErrNoSession = errors.New("direct play needs no session")
	// ErrLive: Start was given a live stream; live streams play through
	// StartLive.
	ErrLive = errors.New("live streams play through StartLive")
	// ErrLiveSeek: a live session plays the channel as it airs; the
	// player seeks only within the playlist's window.
	ErrLiveSeek = errors.New("a live stream can't be seeked")
	// ErrSourceBusy: the source plays as many live streams at once as it
	// can (a tuner's tuners all in use).
	ErrSourceBusy = errors.New("the source is playing as many streams as it can")
	// ErrFailed: FFmpeg failed or produced nothing in time. Session.Diagnostics
	// and the log say why.
	ErrFailed = errors.New("ffmpeg failed")
	// ErrClosed: the manager is shutting down.
	ErrClosed = errors.New("playback is shutting down")
)

// minSegmentBytes: a first segment smaller than this is not yet worth
// starting on (ffmpeg_session._MIN_SEGMENT_SIZE_BYTES).
const minSegmentBytes = 1000

// readySegments is how many segments must exist before a start or seek
// returns, so the player doesn't stall right away
// (ffmpeg_session._do_start_transcode waited for two).
const readySegments = 2

// pollInterval is how often the files FFmpeg writes are checked.
const pollInterval = 100 * time.Millisecond

// Manager runs playback sessions: one FFmpeg process at a time each,
// writing HLS into the session's directory.
type Manager struct {
	c   Config
	log *slog.Logger

	mu       sync.Mutex
	sessions map[string]*Session
	// maxTranscodes is Config.MaxTranscodes until SetMaxTranscodes
	// changes it.
	maxTranscodes int
	// yieldWait bounds a play's wait for a background conversion it
	// stopped (YieldWait; tests shorten it).
	yieldWait time.Duration
	// background are the conversion slots background jobs hold
	// (background.go); a play takes one back when it needs it.
	background map[*Background]struct{}
	// stopping counts, per group, sessions stopped whose FFmpeg hasn't
	// exited yet: they still hold their tuner.
	stopping map[string]int
	closed   bool
	wg       sync.WaitGroup // FFmpeg waiters and the reaper
	stop     chan struct{}
	// probeSlots bounds the raw probes running at once (raw.go).
	probeSlots chan struct{}
	// placeboFailed is set once a run tone mapping with libplacebo failed
	// in Vulkan: later runs tone map on the CPU, until a restart detects
	// again (DetectPlacebo).
	placeboFailed atomic.Bool
	// longProbe holds the item keys of the channels whose encoder needed
	// the long probe (Job.LongProbe): their later runs start with it.
	longProbe sync.Map
}

// encoder is the Encoder for a new run: Config.Encoder, without
// libplacebo once it failed.
// DefaultLiveWindow is how much of a channel a live playlist keeps unless
// REELTINEE_LIVE_WINDOW says otherwise.
const DefaultLiveWindow = 3 * time.Minute

// LiveWindow is how much of a channel FFmpeg's live playlists keep.
func (m *Manager) LiveWindow() time.Duration { return m.c.LiveWindow }

// FFmpegPath is the ffmpeg binary the Manager runs.
func (m *Manager) FFmpegPath() string { return m.c.FFmpeg }

// Encoder is how the manager encodes video now: Config.Encoder, with GPU
// tone mapping off once it failed. Background jobs build their FFmpeg
// arguments with it.
func (m *Manager) Encoder() Encoder { return m.encoder() }

func (m *Manager) encoder() Encoder {
	e := m.c.Encoder
	if m.placeboFailed.Load() {
		e.Libplacebo = PlaceboOff
	}
	return e
}

// vulkanFailure matches what FFmpeg writes (at -loglevel error) when the
// Vulkan device can't be made or lost, libplacebo fails, or frames can't
// move between CUDA and Vulkan.
var vulkanFailure = regexp.MustCompile(`(?i)vulkan|libplacebo|vk_error|hwupload`)

// placeboFailedIn checks run r's failure: if r tone mapped with
// libplacebo and FFmpeg's errors are Vulkan's, libplacebo is turned off
// for every later run. Called after r failed, before r.done is closed.
func (s *Session) placeboFailedIn(r *run) {
	if !r.placebo || !vulkanFailure.MatchString(r.stderr.String()) {
		return
	}
	if s.m.placeboFailed.CompareAndSwap(false, true) {
		s.m.log.Error("playback: GPU tone mapping (libplacebo, Vulkan) failed; HDR tone maps on the CPU until the server restarts",
			"session", s.id, "run", r.n, "stderr", s.redactor.Text(tail(r.stderr.String(), 10)))
	}
}

// missingParameters matches what FFmpeg writes (at -loglevel error) when
// its probe of the video ended before the stream's parameter sets: slices
// naming a PPS or SPS it hasn't seen, and a muxer refusing a picture with
// no size.
var missingParameters = regexp.MustCompile(`non-existing [PS]PS|dimensions not set`)

// streamsGone is FFmpeg refusing a -map whose stream the source no longer has.
var streamsGone = regexp.MustCompile(`matches no streams`)

// streamsChangedIn checks live run r's failure: if r restarted a channel
// (r.n > 1) with the probed stream numbers and FFmpeg found them gone,
// the provider behind the channel changed its streams. r is marked to be
// started again on the first video and audio (Job.LooseMaps), and the
// channel's cached probe is dropped so its next start probes afresh.
// Called after r failed, before r.done is closed.
func (s *Session) streamsChangedIn(r *run) {
	if s.live == nil || s.parent != nil || r.n < 2 || r.looseMaps || !streamsGone.MatchString(r.stderr.String()) {
		return
	}
	r.streamsChanged = true
	s.mu.Lock()
	s.looseMaps = true
	s.mu.Unlock()
	s.m.mu.Lock()
	hook := s.m.c.OnLiveAudioChanged
	s.m.mu.Unlock()
	if hook != nil {
		hook(s.itemKey)
	}
	s.m.log.Warn("playback: the channel's streams changed; starting again on its first video and audio",
		"session", s.id, "run", r.n, "item", s.itemKey)
}

// needsLongProbe reports whether the channel with item key item needed
// the long probe before.
func (m *Manager) needsLongProbe(item string) bool {
	_, ok := m.longProbe.Load(item)
	return ok
}

// probeFailedIn checks live run r's failure: if r had the short probe and
// FFmpeg's errors say the video's parameters came after it, r is marked
// to be started again, and the channel gets the long probe from now on.
// Called after r failed, before r.done is closed.
func (s *Session) probeFailedIn(r *run) {
	if s.live == nil || r.rawOnly || r.longProbe || !missingParameters.MatchString(r.stderr.String()) {
		return
	}
	r.probeFailed = true
	s.m.longProbe.Store(s.itemKey, struct{}{})
	s.m.log.Warn("playback: the channel's video parameters came after the probe; starting again with the long probe",
		"session", s.id, "run", r.n, "item", s.itemKey)
}

// NewManager makes WorkDir, deletes session directories an earlier
// process left there, and starts reaping idle sessions.
func NewManager(c Config) (*Manager, error) {
	if c.WorkDir == "" {
		return nil, errors.New("playback: no work directory")
	}
	c.FFmpeg = orDefault(c.FFmpeg, "ffmpeg")
	c.FFprobe = orDefault(c.FFprobe, "ffprobe")
	setDefault(&c.SegmentDuration, DefaultSegmentDuration)
	setDefault(&c.IdleTimeout, 90*time.Second)
	setDefault(&c.StartTimeout, 30*time.Second)
	setDefault(&c.SeekTimeout, 40*time.Second)
	setDefault(&c.SegmentWait, 10*time.Second)
	setDefault(&c.StopGrace, 5*time.Second)
	setDefault(&c.LiveWindow, DefaultLiveWindow)
	setDefault(&c.LiveSilence, 15*time.Second)
	setDefault(&c.LiveOutputStall, c.LiveSilence)
	if c.Log == nil {
		c.Log = slog.New(slog.DiscardHandler)
	}
	if err := os.MkdirAll(c.WorkDir, 0o700); err != nil {
		return nil, fmt.Errorf("playback: %w", err)
	}
	entries, err := os.ReadDir(c.WorkDir)
	if err != nil {
		return nil, fmt.Errorf("playback: %w", err)
	}
	for _, e := range entries {
		// A session's directory, or a background job's (download-<id>).
		if rest, _ := strings.CutPrefix(e.Name(), "download-"); e.IsDir() && id.Valid(rest) {
			os.RemoveAll(filepath.Join(c.WorkDir, e.Name()))
		}
	}
	m := &Manager{c: c, log: c.Log, sessions: map[string]*Session{}, stopping: map[string]int{}, stop: make(chan struct{}),
		maxTranscodes: c.MaxTranscodes,
		yieldWait:     YieldWait,
		probeSlots:    make(chan struct{}, rawProbeRuns)}
	m.wg.Add(1)
	go m.reap()
	return m, nil
}

func setDefault(d *time.Duration, v time.Duration) {
	if *d <= 0 {
		*d = v
	}
}

// StartRequest is what Start needs: who, what, and how (from Decide).
type StartRequest struct {
	UserID string
	// ItemKey names the item for the admin page and logs (a source.Ref).
	ItemKey  string
	Stream   source.Stream
	Media    MediaInfo
	Decision Decision
	// StartAt is where to begin in the item.
	StartAt time.Duration
	// Redact names secrets to keep out of logs, such as an Xtream
	// username and password; see NewRedactor.
	Redact []string
	// Source is the ID of the source the item is from, for logs.
	Source string
	// Group is the source the session reads; with MaxInGroup set, at most
	// that many sessions of the group (live channels and catch-up
	// programs alike: each holds one of the source's connections) run
	// at once, and one more is ErrSourceBusy. StartLive takes them from
	// LiveOptions.
	Group      string
	MaxInGroup int
	// Reopen, if set, is called before each FFmpeg run of a (non-live)
	// session with the item position the run starts at. It points the
	// session's Stream at a copy of the item that begins at or shortly
	// before that position, and returns how far into that copy the
	// position is; the run then begins at the copy's start, so Offset
	// can be up to that far before the position asked for. A catch-up
	// program seeks this way: its archive is opened again from the
	// minute the position falls in instead of being read through from
	// the program's start (an archive can't be byte-seeked).
	Reopen func(ctx context.Context, at time.Duration) (skip time.Duration, err error)
	// Copy makes a copy session for the Reeltinee engine (copy.go): the
	// source's video and Decision's audio track copied, never encoded, and
	// served as its raw ingest. Not for live; Decision.Method must be
	// Remux.
	Copy bool
	// pass is StartPass's: the session relays the stream's HLS (pass.go).
	pass bool
	// StartTimeout, if set, bounds the wait for the first run's first
	// segments in place of Config.StartTimeout: a remux the caller can
	// fall back from (to a transcode) fails sooner.
	StartTimeout time.Duration
}

// reopenTimeout bounds one Reopen call.
const reopenTimeout = 30 * time.Second

// reopenLead is how much of a reopened copy FFmpeg skips at least.
const reopenLead = time.Second

// Session is one viewer playing one item. Its methods are safe for
// concurrent use.
type Session struct {
	m        *Manager
	id       string
	userID   string
	itemKey  string
	sourceID string // for logs
	stream   source.Stream
	media    MediaInfo
	decision Decision
	subs     []SubtitlePlan // the WebVTT ones, in output order
	redactor *Redactor
	dir      string
	created  time.Time
	// live is set for a channel's shared session (StartLive).
	live *LiveOptions
	// parent is set for a rung (ladder.go): the channel's session, whose
	// ingest its encoder reads. rungs are a channel session's rungs, under
	// mu; while it has any it isn't reaped, and each holds one of its refs.
	parent *Session
	rungs  map[*Session]struct{}
	// group and maxInGroup are StartRequest's: the source whose
	// connections the session holds, and how many it has.
	group      string
	maxInGroup int
	reopen     func(ctx context.Context, at time.Duration) (time.Duration, error)
	// copy is StartRequest.Copy.
	copy bool
	// pass is set for a pass session (StartPass), which has no run.
	pass *passState
	// refs counts a live session's viewers, under m.mu; at zero it stops.
	refs int

	seekMu sync.Mutex // one restart at a time

	mu         sync.Mutex
	run        *run
	runs       int
	lastAccess time.Time
	busy       int // starts and seeks in progress; not reaped meanwhile
	stopped    bool
	// restarts are when a live session's pipeline was restarted, for the
	// restart budget (permitRestart).
	restarts []time.Time
	// seam is the jump a live restart in progress is for, for the new
	// run's ingest (restartLiveAt).
	seam *clockSeam
	// ingestMedia, if set, is the media the live ingest's arguments are
	// built from after the source's audio changed format (restartLiveFor):
	// the mapped track as the new source sends it, converted to keep the
	// format the session began with. Media, tickets and the encoder keep
	// s.media, which describes what the ingest writes.
	ingestMedia *MediaInfo
	// looseMaps: a restart found the channel's streams changed, and its
	// ingest maps the first video and audio from then on (Job.LooseMaps).
	looseMaps bool
	// raw is set once a viewer asked for the live session's raw ingest
	// (EnableRaw): each run writes it from then on.
	raw bool
	// rawNext is the number the next raw segmenter starts its segments
	// from: one past the last segment any earlier one wrote (RawArgs).
	rawNext int
	// encoding is false while a live session started RawOnly has no
	// encoder; set (under m.mu and s.mu) once EnableHLS admits one.
	encoding bool
	// hlsStart is EnableHLS's start of the encoder while it runs.
	hlsStart *hlsStart

	// probeMu serializes the raw probes; probes keeps the last answer of
	// each kind (raw.go).
	probeMu sync.Mutex
	probes  map[string]rawProbe
}

// run is one FFmpeg process of a session.
type run struct {
	n      int
	start  time.Duration
	files  Files
	cancel context.CancelFunc
	done   chan struct{} // closed once FFmpeg has exited and been reaped
	err    error         // FFmpeg's exit; read after done
	// settled is made, under Session.mu, before a live run is stopped for
	// another in its place, and closed once that one is in place or was
	// given up.
	settled chan struct{}
	stderr  *ring
	ing     *liveIngest // a live run's ingest
	// placebo: the run tone maps with libplacebo.
	placebo bool
	// longProbe: the run's video input probes for up to joinedProbe.
	// probeFailed: a live run without it exited before its first segment
	// for want of the video's parameters; set before done is closed.
	longProbe, probeFailed bool
	// looseMaps: the run's ingest mapped the first video and audio
	// (Job.LooseMaps). streamsChanged: a restart run with the probed
	// stream numbers found them gone (streamsChangedIn).
	looseMaps, streamsChanged bool
	// rawOnly: a live run with no encoder, only the ingest and its raw
	// segmenter; it lasts as long as the ingest.
	rawOnly bool
	// A rung's run: on is its channel's run whose ingest it reads, feed
	// its input from that ingest.
	on   *run
	feed *rungFeed
}

func (r *run) exited() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// Start begins a remux or transcode session and returns once FFmpeg has
// written the first segments. If ctx ends first (the viewer left), the
// session is stopped and its directory removed.
func (m *Manager) Start(ctx context.Context, req StartRequest) (*Session, error) {
	if req.Stream.Live {
		return nil, ErrLive
	}
	return m.start(ctx, req, nil, nil)
}

// LiveOptions make a session a live channel's, shared by its viewers.
type LiveOptions struct {
	// Key names what is played and how (the source, the channel, the
	// viewer's account on it); JoinLive finds sessions by it.
	Key string
	// Group is the source; with MaxInGroup set, at most that many live
	// sessions of the group run at once (a tuner's tuners), and one more
	// is ErrSourceBusy.
	Group      string
	MaxInGroup int
	// OnStop runs once the session has stopped and its FFmpeg exited
	// (the API revokes the stream's relay token).
	OnStop func()
	// RawOnly starts the session for the new player alone: the ingest
	// and its raw segmenter run, the encoder doesn't, and the session
	// takes no conversion slot. The first request for its HLS starts the
	// encoder (EnableHLS).
	RawOnly bool
}

// StartLive begins a live session for a channel: FFmpeg reads the stream
// as it airs and writes a sliding HLS window (Config.LiveWindow), with no
// seeking. The session has one viewer, the caller; others join it with
// JoinLive, and each leaves with Release: it stops when the last one
// does, when nobody fetches from it for IdleTimeout, or when FFmpeg ends
// (the stream dropped for good). Live sessions count toward MaxSessions
// and MaxTranscodes but belong to no user, so MaxPerUser never evicts
// one; the API limits each viewer's plays itself.
func (m *Manager) StartLive(ctx context.Context, req StartRequest, lo LiveOptions) (*Session, error) {
	if !req.Stream.Live {
		return nil, errors.New("playback: StartLive needs a live stream")
	}
	req.StartAt = 0
	req.Decision = liveDecision(req.Decision)
	req.Group, req.MaxInGroup, req.Reopen = lo.Group, lo.MaxInGroup, nil
	return m.start(ctx, req, &lo, nil)
}

// liveDecision is d for a live run, which writes no WebVTT; a burned-in
// track is in the picture and closed captions in the video, so those
// stay listed.
func liveDecision(d Decision) Decision {
	d.Subtitles = slices.DeleteFunc(slices.Clone(d.Subtitles), func(sp SubtitlePlan) bool { return sp.Action == WebVTT })
	return d
}

// start begins a session; with parent set, a rung of that channel's
// session (live then has its Key), whose encoder reads its ingest.
func (m *Manager) start(ctx context.Context, req StartRequest, live *LiveOptions, parent *Session) (*Session, error) {
	switch {
	case req.Decision.Method == Direct:
		return nil, ErrNoSession
	case req.Decision.Method != Remux && req.Decision.Method != Transcode:
		return nil, fmt.Errorf("playback: unknown method %q", req.Decision.Method)
	case req.Media.Video == nil:
		return nil, ErrNoVideo
	case req.Copy && (live != nil || req.Decision.Method != Remux):
		return nil, errors.New("playback: a copy session is a remux that isn't live")
	}
	// A rung never opens the stream: its channel's ingest did, checked.
	if parent == nil {
		if err := source.CheckURL(ctx, req.Stream.URL, m.c.Policy); err != nil {
			return nil, err
		}
	}
	if req.StartAt < 0 {
		req.StartAt = 0
	}
	req.StartAt = m.clamp(req.StartAt, req.Media.Duration)

	s := &Session{
		m:        m,
		id:       id.New(),
		userID:   req.UserID,
		itemKey:  req.ItemKey,
		sourceID: req.Source,
		stream:   req.Stream,
		media:    req.Media,
		decision: req.Decision,
		redactor: NewRedactor(req.Stream, req.Redact...),
		created:  time.Now(),
		busy:     1,
		live:     live,
		parent:   parent,
		group:    req.Group,
		reopen:   req.Reopen,
		copy:     req.Copy,
		encoding: live == nil || !live.RawOnly,
		raw:      live != nil && live.RawOnly,
	}
	if parent != nil {
		s.redactor = parent.redactor
	}
	if req.pass {
		ps, err := newPassState(req.Stream.URL)
		if err != nil {
			return nil, err
		}
		s.pass = ps
	}
	if req.Group != "" {
		s.maxInGroup = req.MaxInGroup
	}
	if live != nil {
		s.refs = 1
	}
	s.lastAccess = s.created
	s.dir = filepath.Join(m.c.WorkDir, s.id)
	for _, sp := range req.Decision.Subtitles {
		if sp.Action == WebVTT {
			s.subs = append(s.subs, sp)
		}
	}

	evict, yielded, err := m.admit(s)
	if err != nil {
		return nil, err
	}
	m.waitYielded(yielded)
	for _, old := range evict {
		m.log.Info("playback: user at session limit, stopping their oldest", "session", old.id, "user", old.userID)
		old.Stop()
	}

	fail := func(err error) (*Session, error) {
		s.Stop()
		return nil, err
	}
	if err := os.Mkdir(s.dir, 0o700); err != nil {
		return fail(fmt.Errorf("playback: %w", err))
	}
	master := masterPlaylist(s.media, s.decision, s.subs)
	if s.copy || s.pass != nil {
		// Served as its raw ingest alone, or as the stream's own
		// playlists: no master of its own, no subtitles.
		master, s.subs = "", nil
	} else if err := os.WriteFile(filepath.Join(s.dir, MasterPlaylist), []byte(master), 0o600); err != nil {
		return fail(fmt.Errorf("playback: %w", err))
	}
	// A rung for the new player alone runs nothing until its HLS is asked
	// for (EnableHLS): the player reads its channel's raw ingest.
	switch {
	case s.pass != nil:
		// No run: the stream's playlist read is the start.
		rctx, cancel := context.WithTimeout(ctx, m.c.StartTimeout)
		_, err := s.passList(rctx, s.pass.root.String())
		cancel()
		if err != nil {
			return fail(fmt.Errorf("%w: passing the stream through: %s", ErrFailed, s.redactor.Text(err.Error())))
		}
	case parent == nil || s.encoding:
		timeout := m.c.StartTimeout
		if req.StartTimeout > 0 {
			timeout = req.StartTimeout
		}
		if _, err := s.startReady(ctx, req.StartAt, timeout); err != nil {
			return fail(err)
		}
	}
	// The master names the stream's codecs once the first run has written
	// its init segment: Apple's HLS authoring rules require CODECS on every
	// variant, and without it Safari's own player must fetch media to learn
	// what it is. Every run of a session writes the same codecs.
	if cur := s.current(); cur != nil && !s.copy {
		if init, err := os.ReadFile(filepath.Join(s.dir, cur.files.Init)); err == nil {
			if codecs, ok := initCodecs(init); ok {
				if err := os.WriteFile(filepath.Join(s.dir, MasterPlaylist), []byte(withCodecs(master, codecs)), 0o600); err != nil {
					return fail(fmt.Errorf("playback: %w", err))
				}
			}
		}
	}
	s.mu.Lock()
	s.busy--
	s.lastAccess = time.Now()
	s.mu.Unlock()
	if parent != nil {
		m.log.Info("playback: rung started", "session", s.id, "channel", parent.id, "user", s.userID, "item", s.itemKey,
			"method", s.decision.Method, "height", s.decision.Video.MaxHeight, "max_bitrate", s.decision.Video.MaxBitrate,
			"reasons", strings.Join(s.decision.Reasons, "; "))
		return s, nil
	}
	m.log.Info("playback: session started", "session", s.id, "user", s.userID, "item", s.itemKey,
		"method", s.decision.Method, "mode", ModeOf(s.decision, live != nil, s.copy, live != nil && live.RawOnly),
		"start", req.StartAt, "live", live != nil, "reasons", strings.Join(s.decision.Reasons, "; "))
	return s, nil
}

// SetMaxTranscodes changes Config.MaxTranscodes while the manager runs; 0
// for no limit. Sessions that start, and live encoders that are asked for,
// from now on are held to n; none already converting is stopped.
func (m *Manager) SetMaxTranscodes(n int) {
	m.mu.Lock()
	m.maxTranscodes = max(n, 0)
	m.mu.Unlock()
}

// SetOnLiveAudioChanged sets Config.OnLiveAudioChanged after the Manager
// is made, for the API to install its probe cache hook once the service
// that owns it exists.
func (m *Manager) SetOnLiveAudioChanged(fn func(itemKey string)) {
	m.mu.Lock()
	m.c.OnLiveAudioChanged = fn
	m.mu.Unlock()
}

// admit checks the limits and adds s, returning sessions to stop to make
// room under the per-user limit and the background conversion that gave
// up its slot for s, if any (wait for it with waitYielded).
func (m *Manager) admit(s *Session) (evict []*Session, yielded *Background, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, nil, ErrClosed
	}
	if p := s.parent; p != nil {
		p.mu.Lock()
		gone := p.stopped || p.refs <= 0
		p.mu.Unlock()
		if gone {
			return nil, nil, ErrNotFound
		}
	}
	var mine []*Session
	inGroup := 0
	for _, o := range m.sessions {
		if s.group != "" && o.group == s.group {
			inGroup++
		}
		if o.live == nil && o.userID == s.userID {
			mine = append(mine, o)
		}
	}
	if s.group != "" {
		inGroup += m.stopping[s.group]
	}
	if s.maxInGroup > 0 && inGroup >= s.maxInGroup {
		return nil, nil, ErrSourceBusy
	}
	if s.live == nil && m.c.MaxPerUser > 0 && len(mine) >= m.c.MaxPerUser {
		slices.SortFunc(mine, func(a, b *Session) int { return a.created.Compare(b.created) })
		evict = mine[:len(mine)-m.c.MaxPerUser+1]
	}
	total, transcodes := 0, 0
	for _, o := range m.sessions {
		if slices.Contains(evict, o) {
			continue
		}
		total++
		if o.encoding && o.decision.encodesVideo() {
			transcodes++
		}
	}
	if m.c.MaxSessions > 0 && total >= m.c.MaxSessions {
		return nil, nil, ErrBusy
	}
	if s.encoding && s.decision.encodesVideo() && m.maxTranscodes > 0 && transcodes+len(m.background) >= m.maxTranscodes {
		if transcodes >= m.maxTranscodes {
			return nil, nil, ErrCapacity
		}
		if yielded = m.yieldBackgroundLocked(); yielded == nil {
			return nil, nil, ErrCapacity
		}
	}
	for _, o := range evict {
		delete(m.sessions, o.id)
	}
	m.sessions[s.id] = s
	if p := s.parent; p != nil {
		// The rung holds its channel until it stops (Stop releases it).
		p.refs++
		p.mu.Lock()
		if p.rungs == nil {
			p.rungs = map[*Session]struct{}{}
		}
		p.rungs[s] = struct{}{}
		p.mu.Unlock()
	}
	return evict, yielded, nil
}

// clamp keeps a start position inside the item, a segment short of its end.
func (m *Manager) clamp(at, duration time.Duration) time.Duration {
	if duration > 0 && at > duration-m.c.SegmentDuration {
		at = max(0, duration-m.c.SegmentDuration)
	}
	return at
}

// startRun stops the current run, deletes its files and starts FFmpeg at
// position at.
func (s *Session) startRun(at time.Duration) (*run, error) {
	m := s.m
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil, ErrNotFound
	}
	old := s.run
	s.runs++
	n := s.runs
	rawOnly := !s.encoding
	ingestMedia := s.media
	if s.ingestMedia != nil {
		ingestMedia = *s.ingestMedia
	}
	looseMaps := s.looseMaps
	settle := func() {}
	if s.live != nil && old != nil && old.settled == nil {
		old.settled = make(chan struct{})
		settle = sync.OnceFunc(func() { close(old.settled) })
	}
	s.mu.Unlock()
	defer settle()
	// A live restart continues the segment numbering of the run it
	// replaces, so players keep their place, and marks the break.
	startNumber := 0
	if old != nil {
		old.cancel()
		<-old.done
		if s.live != nil {
			startNumber = nextSegment(filepath.Join(s.dir, old.files.Playlist))
		}
		s.removeRunFiles(old)
	}
	inputStart := at
	if s.reopen != nil && s.live == nil {
		ctx, cancel := context.WithTimeout(context.Background(), reopenTimeout)
		skip, err := s.reopen(ctx, at)
		cancel()
		if err != nil {
			return nil, fmt.Errorf("%w: reopening the source: %s", ErrFailed, s.redactor.Text(err.Error()))
		}
		// The run begins where the reopened copy does, and the player
		// seeks the rest within the playlist: FFmpeg skipping the seconds
		// over took 10 to 15 s against an archive relayed at about real
		// time, a copy's start under 5 s. Only what lies before the
		// item's start is still skipped.
		//
		// FFmpeg still skips a little: an archive cut at the minute can
		// begin with a broken AAC frame that the fMP4 muxer refuses
		// ("Malformed AAC bitstream", FFmpeg exits) and a partial
		// picture; a skip drops them, as -ss had done before.
		skip = max(skip, 0)
		begin := max(at-skip, 0)
		before := skip - (at - begin) // what lies before the item's start
		inputStart = max(before, reopenLead)
		at = begin + inputStart - before
		if d := s.media.Duration; d > 0 && at > d {
			at = d
		}
	}

	job := Job{
		Stream:          s.stream,
		Media:           s.media,
		Decision:        s.decision,
		Start:           inputStart,
		Unseekable:      s.reopen != nil,
		Run:             n,
		SegmentDuration: m.c.SegmentDuration,
		Live:            s.live != nil,
		LiveSegments:    max(readySegments+1, int(m.c.LiveWindow/m.c.SegmentDuration)),
		StartNumber:     startNumber,
		Discontinuity:   old != nil && s.live != nil,
		Joined:          s.parent != nil,
		LongProbe:       s.live != nil && m.needsLongProbe(s.itemKey),
		LooseMaps:       s.live != nil && looseMaps,
	}
	var args []string
	var err error
	files := FilesFor(n)
	switch {
	case s.copy:
		if args, err = CopyArgs(job); err != nil {
			return nil, err
		}
		files = copyFiles(n)
	case !rawOnly:
		if args, err = m.encoder().Args(job); err != nil {
			return nil, err
		}
	}
	var ingestArgs []string
	if job.Live && s.parent == nil {
		ingestJob := job
		ingestJob.Media = ingestMedia
		if ingestArgs, err = IngestArgs(ingestJob); err != nil {
			return nil, err
		}
	}
	// A rung's encoder reads its channel's ingest, as it runs now.
	var on *run
	if s.parent != nil {
		if on = s.parent.current(); on == nil || on.ing == nil {
			return nil, ErrNotFound
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &run{n: n, start: at, files: files, cancel: cancel, done: make(chan struct{}), stderr: newRing(32 << 10),
		placebo: slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "libplacebo=") }), rawOnly: rawOnly,
		longProbe: job.Joined || job.LongProbe, looseMaps: job.LooseMaps}
	// A raw-only run has no encoder: the ingest is its process.
	var cmd *exec.Cmd
	if !rawOnly {
		cmd = command(ctx, m.c.FFmpeg, args, m.c.Env, s.dir, m.c.StopGrace)
		cmd.Stderr = r.stderr
	}
	var ing *liveIngest
	var commitFeed func() (*rungFeed, error)
	abortFeed := func() {}
	if on != nil {
		r.on = on
		if commitFeed, abortFeed, err = on.ing.attachRung(cmd, SplitAudio(job)); err != nil {
			cancel()
			return nil, fmt.Errorf("%w: %s", ErrFailed, err)
		}
	}
	if job.Live && on == nil {
		ing, err = s.newLiveIngest(ctx, r, cmd, ingestArgs, !rawOnly && SplitAudio(job))
		if err != nil {
			cancel()
			return nil, fmt.Errorf("%w: %s", ErrFailed, err)
		}
		r.ing = ing
		v := s.media.Video
		m.log.Info("playback: starting ingest", "session", s.id, "run", n, "raw_only", rawOnly, "split_audio", ing.audio != nil,
			"video", v.Codec, "height", v.Height, "interlaced", v.Interlaced, "frame_rate", orDefault(v.FrameRate, "unknown"),
			"audio", audioSummary(s.media, job),
			"cmd", strings.Join(s.redactor.Args(append([]string{m.c.FFmpeg}, ingestArgs...)), " "))
	}

	if cmd != nil {
		m.log.Info("playback: starting ffmpeg", "session", s.id, "run", n,
			"cmd", strings.Join(s.redactor.Args(append([]string{m.c.FFmpeg}, args...)), " "))
	}

	// Install the run before starting it, under both locks, so Stop and
	// Close either see it or keep it from starting.
	m.mu.Lock()
	s.mu.Lock()
	if m.closed || s.stopped {
		closed := m.closed
		s.mu.Unlock()
		m.mu.Unlock()
		cancel()
		ing.discard()
		abortFeed()
		if closed {
			return nil, ErrClosed
		}
		return nil, ErrNotFound
	}
	if cmd != nil {
		if err := cmd.Start(); err != nil {
			s.mu.Unlock()
			m.mu.Unlock()
			cancel()
			ing.discard()
			abortFeed()
			return nil, fmt.Errorf("%w: %s", ErrFailed, s.redactor.Text(err.Error()))
		}
	}
	if commitFeed != nil {
		feed, err := commitFeed()
		if err != nil {
			// The channel's ingest ended meanwhile: it is restarting or
			// stopping, and either sees to its rungs.
			s.mu.Unlock()
			m.mu.Unlock()
			cancel()
			wait(cmd) // its input pipes are closed: it ends at once
			return nil, err
		}
		r.feed = feed
	}
	if err := ing.start(); err != nil {
		s.mu.Unlock()
		m.mu.Unlock()
		cancel()
		if cmd != nil {
			wait(cmd) // its input pipes are closed: it ends at once
		}
		return nil, fmt.Errorf("%w: %s", ErrFailed, s.redactor.Text(err.Error()))
	}
	s.run = r
	wantRaw := s.raw && ing != nil
	m.wg.Add(1)
	s.mu.Unlock()
	m.mu.Unlock()
	settle()
	if wantRaw {
		if _, err := ing.attachRaw(); err != nil {
			m.log.Warn("playback: raw segmenter didn't start", "session", s.id, "run", n, "err", s.redactor.Text(err.Error()))
		}
	}

	if s.parent == nil && old != nil {
		// A channel restarted: its rungs' encoders read the new ingest.
		for _, k := range s.rungList() {
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				if kr := k.current(); kr != nil {
					k.restartLive(kr, "the channel restarted")
				}
			}()
		}
	}

	go func() {
		defer m.wg.Done()
		if cmd != nil {
			r.err = wait(cmd)
			if r.feed != nil {
				on.ing.detachRung(r.feed)
			}
		} else {
			// A raw-only run lasts as long as its ingest.
			<-ing.done
		}
		if ing != nil {
			// The encoder is gone: stop the ingest, if it isn't already,
			// and wait for it and the copy to the encoder.
			if ierr := ing.finish(); r.err == nil && ierr != nil && ctx.Err() == nil {
				r.err = fmt.Errorf("ingest: %w", ierr)
			}
		}
		if r.err != nil && ctx.Err() == nil {
			s.placeboFailedIn(r)
			s.probeFailedIn(r)
			s.streamsChangedIn(r)
		}
		// Decided first: once done closes, a start may replace this run,
		// which cancels ctx, and the failure would go unlogged.
		failed := r.err != nil && ctx.Err() == nil
		close(r.done)
		if failed {
			m.log.Warn("playback: ffmpeg failed", "session", s.id, "run", n, "source", s.sourceID, "item", s.itemKey,
				"method", s.decision.Method, "err", r.err, "stderr", s.redactor.Text(tail(r.stderr.String(), 10)))
		}
		if s.live != nil && ctx.Err() == nil && r.placebo && m.placeboFailed.Load() {
			// Vulkan failed (here or in another session): the channel
			// goes on, tone mapped on the CPU. While the session is
			// still starting, startReady may have restarted it already.
			s.restartLive(r, "GPU tone mapping failed")
			return
		}
		if s.live != nil && ctx.Err() == nil && r.probeFailed {
			// Once more, with the long probe; startReady may have
			// restarted it already.
			s.restartLive(r, "the video's parameters came after the probe")
			return
		}
		if s.live != nil && ctx.Err() == nil && r.streamsChanged {
			s.restartLive(r, "the source's streams changed")
			return
		}
		if on != nil && ctx.Err() == nil {
			// A rung's encoder ended. If its channel's ingest ended too,
			// the channel is restarting (and starts the rung again) or
			// stopping (and stops it); otherwise the rung failed or fell
			// behind on its own and ends, so its viewers start again.
			if !r.feed.behind.Load() && on.ing.copyDone() {
				return
			}
			m.log.Info("playback: rung ended", "session", s.id, "channel", s.parent.id, "behind", r.feed.behind.Load())
			s.Stop()
			return
		}
		if s.live != nil && ctx.Err() == nil {
			// A channel has no end: FFmpeg stopping means the stream is
			// gone (its reconnects gave up). End the session, so viewers
			// get a clean 404 and can start the channel again.
			m.log.Info("playback: live stream ended", "session", s.id)
			s.Stop()
		}
	}()
	return r, nil
}

// startReady starts a run at position at and waits until it can play
// there: its first segments, and for a run that began before at, the
// segments up to it.
func (s *Session) startReady(ctx context.Context, at, timeout time.Duration) (*run, error) {
	r, err := s.startReadyRun(ctx, at, timeout)
	if err != nil || s.live != nil || at <= r.start {
		return r, err
	}
	return r, s.waitCovered(ctx, r, at, timeout)
}

// waitCovered waits until r has written past position at, for a run that
// began before it (a reopened catch-up program begins at the minute):
// players load the new playlist at at, and one shorter than that left
// Safari at the run's start and AVPlayer seconds late. A run that ends
// before that has failed: what it wrote stops short of at.
func (s *Session) waitCovered(ctx context.Context, r *run, at, timeout time.Duration) error {
	want := at + s.m.c.SegmentDuration
	if d := s.media.Duration; d > 0 {
		want = min(want, d)
	}
	// A run that failed writes an end to its playlist too, before it exits:
	// only a run that finished, or is still going, covers the position. An
	// ended playlist short of it counts only once its run has exited
	// cleanly (a short item); until then the exit is still to come.
	covered := func() bool {
		p, _ := readPlaylist(filepath.Join(s.dir, r.files.Playlist))
		exited := r.exited()
		if exited && r.err != nil {
			return false
		}
		return r.start+p.Duration() >= want || (p.EndList && exited)
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	for !covered() {
		select {
		case <-r.done:
			if covered() {
				return nil
			}
			s.m.log.Error("playback: ffmpeg exited before the position", "session", s.id, "run", r.n,
				"at", at, "err", r.err, "stderr", s.redactor.Text(tail(r.stderr.String(), 10)))
			return fmt.Errorf("%w: stopped before the position", ErrFailed)
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("%w: the position wasn't reached after %s", ErrFailed, timeout)
		case <-tick.C:
		}
	}
	return nil
}

// startReadyRun starts a run at position at and waits for its first
// segments. If the run exited in a way another try fixes (retryable), it
// tries once more.
func (s *Session) startReadyRun(ctx context.Context, at, timeout time.Duration) (*run, error) {
	r, err := s.startRun(at)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	r, err = s.waitStarted(ctx, r, deadline, timeout)
	if err == nil || !s.retryable(r) || ctx.Err() != nil {
		return r, err
	}
	return s.retryRun(ctx, r, at, deadline, timeout)
}

// errReplaced is waitReady's answer for a live run that a restart stopped
// and replaced before it was ready.
var errReplaced = errors.New("playback: the run was replaced while starting")

// waitStarted is waitReady for a start that ends at deadline, its limit
// being limit: a live run that a restart replaces while it is starting (its
// source's clock jumped before the first segment) hasn't failed, so the
// wait goes on with the run in its place, to the same deadline. The restart
// budget (permitRestart) bounds how often a run is replaced. It returns the
// run it waited for last.
func (s *Session) waitStarted(ctx context.Context, r *run, deadline time.Time, limit time.Duration) (*run, error) {
	for {
		// waitReady looks at the files first: a viewer who left, or a limit
		// that passed, before this wait mustn't become a start.
		if err := startOver(ctx, deadline, limit); err != nil {
			return r, err
		}
		err := s.waitReadyFor(ctx, r, time.Until(deadline), limit)
		if !errors.Is(err, errReplaced) {
			return r, err
		}
		r = s.current()
	}
}

// startOver is why a start may not go on: its viewer left, or its deadline
// passed.
func startOver(ctx context.Context, deadline time.Time, limit time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !time.Now().Before(deadline) {
		return fmt.Errorf("%w: no segments after %s", ErrFailed, limit)
	}
	return nil
}

// handover is the channel closed once the run a restart stopped r for is
// in place or given up; nil if r, a run that exited, wasn't stopped for
// another, or if it is one that another try fixes (retryRun sees to it).
func (s *Session) handover(r *run) <-chan struct{} {
	if s.retryable(r) {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return r.settled
}

// retryable reports whether run r exited in a way another try fixes: it
// tone mapped with libplacebo and Vulkan failed (the next run tone maps on
// the CPU), its probe ended before the video's parameters (the next run
// probes longer), or it restarted a channel whose streams had moved (the
// next run maps the first video and audio).
func (s *Session) retryable(r *run) bool {
	return r.exited() && ((r.placebo && s.m.placeboFailed.Load()) || r.probeFailed || r.streamsChanged)
}

// retryRun starts a run again at at in place of r, which failed in a way
// another try fixes, and waits for its first segments. The start it is
// part of ends at deadline. Only a channel whose streams moved keeps to
// that: r was already in another's place, so this is the same wait
// (waitStarted). The other tries have the limit anew.
func (s *Session) retryRun(ctx context.Context, r *run, at time.Duration, deadline time.Time, limit time.Duration) (*run, error) {
	anew := !r.streamsChanged
	if anew {
		deadline = time.Now().Add(limit)
	}
	s.m.log.Warn("playback: starting again", "session", s.id, "run", r.n, "without_libplacebo", r.placebo && s.m.placeboFailed.Load(),
		"long_probe", r.probeFailed, "streams_changed", r.streamsChanged)
	var nr *run
	var err error
	if s.live != nil {
		// The run's waiter restarts a live run too (restartLive):
		// whichever comes first replaces r, and the other uses its run.
		// A restart may hold seekMu: the viewer leaving and the limit still
		// end the wait for it.
		for !s.seekMu.TryLock() {
			if err := startOver(ctx, deadline, limit); err != nil {
				return nil, err
			}
			time.Sleep(retryPoll)
		}
		if err := startOver(ctx, deadline, limit); err != nil {
			s.seekMu.Unlock()
			return nil, err
		}
		s.mu.Lock()
		cur, stopped := s.run, s.stopped
		s.mu.Unlock()
		switch {
		case stopped:
			err = ErrNotFound
		case cur == r:
			nr, err = s.startRun(at)
		default:
			nr = cur
		}
		s.seekMu.Unlock()
	} else {
		// Seek holds seekMu, and nothing else restarts a VOD run.
		nr, err = s.startRun(at)
	}
	if err != nil {
		return nil, err
	}
	if anew {
		deadline = time.Now().Add(limit)
	}
	return s.waitStarted(ctx, nr, deadline, limit)
}

// retryPoll is how often retryRun looks whether a restart is over.
const retryPoll = 10 * time.Millisecond

// rawReadyStarts is how many times waitReady starts a raw-only run's
// stopped raw segmenter again.
const rawReadyStarts = 3

// waitReady waits until r has written enough to play: readySegments
// segments with the first of a useful size, or the whole (short) item. It
// returns errReplaced if a restart replaced r first (waitStarted).
func (s *Session) waitReady(ctx context.Context, r *run, timeout time.Duration) error {
	return s.waitReadyFor(ctx, r, timeout, timeout)
}

// waitReadyFor is waitReady for what is left of a start's limit, which it
// names if that runs out.
func (s *Session) waitReadyFor(ctx context.Context, r *run, timeout, limit time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	// ready reports whether enough is written to play: two segments, the
	// first a real one, or a finished playlist (a short item).
	rawStarts := 0
	ready := func() bool {
		if r.rawOnly {
			// A raw-only run is ready once its raw playlist lists a segment.
			// A segmenter that was stopped is started again, a few times
			// at most: nothing else asks for one before the play starts.
			k := r.ing.currentRaw()
			if k == nil && rawStarts < rawReadyStarts {
				rawStarts++
				k, _ = r.ing.attachRaw()
			}
			if k == nil {
				return false
			}
			p, _ := readPlaylist(filepath.Join(s.dir, k.playlist))
			return len(p.Segments) > 0
		}
		p, _ := readPlaylist(filepath.Join(s.dir, r.files.Playlist))
		if n := len(p.Segments); n > 0 && (p.EndList || n >= readySegments) {
			fi, err := os.Stat(filepath.Join(s.dir, p.Segments[0].Name))
			return err == nil && (p.EndList || fi.Size() > minSegmentBytes)
		}
		return false
	}
	tooSlow := func() error {
		s.m.log.Error("playback: ffmpeg too slow to start", "session", s.id, "run", r.n,
			"source", s.sourceID, "item", s.itemKey, "method", s.decision.Method,
			"timeout", limit, "stderr", s.redactor.Text(tail(r.stderr.String(), 10)))
		return fmt.Errorf("%w: no segments after %s", ErrFailed, limit)
	}
	for {
		// Check the files before the exit: a short item can be complete
		// and FFmpeg gone by the first look.
		if ready() {
			return nil
		}
		select {
		case <-r.done:
			if settled := s.handover(r); settled != nil {
				select {
				case <-settled:
				case <-ctx.Done():
					return ctx.Err()
				case <-deadline.C:
					return tooSlow()
				}
				if s.current() != r {
					return errReplaced
				}
			}
			// One last look: FFmpeg may have written them between the two
			// checks. If it failed after that, what it wrote still plays.
			if ready() {
				return nil
			}
			s.m.log.Error("playback: ffmpeg exited before the first segments", "session", s.id, "run", r.n,
				"source", s.sourceID, "item", s.itemKey, "method", s.decision.Method,
				"err", r.err, "stderr", s.redactor.Text(tail(r.stderr.String(), 10)))
			if r.err != nil {
				return fmt.Errorf("%w: %s", ErrFailed, s.redactor.Text(r.err.Error()))
			}
			return fmt.Errorf("%w: no segments written", ErrFailed)
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return tooSlow()
		case <-tick.C:
		}
	}
}

func (s *Session) removeRunFiles(r *run) {
	entries, _ := os.ReadDir(s.dir)
	prefix := "r" + fmt.Sprint(r.n) + "_"
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			os.Remove(filepath.Join(s.dir, e.Name()))
		}
	}
}

// SeekResult says where the session's playlist now begins.
type SeekResult struct {
	// Offset is the item position of the video playlist's start; the
	// player plays position At at At-Offset in its own timeline.
	Offset time.Duration
	// Restarted is true when FFmpeg was restarted and the player must
	// reload the playlist.
	Restarted bool
}

// Seek moves the session to position at. If the current run has written
// at (or is about to), nothing changes and the player seeks within the
// playlist; a target it is about to write is answered once it has
// (awaitWritten). Otherwise FFmpeg restarts there: the run's files are deleted
// and the new run's playlist begins at at, as ffmpeg_session.seek_transcode
// does. Seek returns once the new run's first segments exist.
func (s *Session) Seek(ctx context.Context, at time.Duration) (SeekResult, error) {
	if s.live != nil {
		return SeekResult{}, ErrLiveSeek
	}
	s.seekMu.Lock()
	unlocked := false
	defer func() {
		if !unlocked {
			s.seekMu.Unlock()
		}
	}()
	m := s.m
	at = m.clamp(max(at, 0), s.media.Duration)

	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return SeekResult{}, ErrNotFound
	}
	s.lastAccess = time.Now()
	r := s.run
	s.busy++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy--
		s.lastAccess = time.Now()
		s.mu.Unlock()
	}()

	if r != nil {
		p, _ := readPlaylist(filepath.Join(s.dir, r.files.Playlist))
		end := r.start + p.Duration()
		// Ahead of the encoder by up to three segments is a short wait,
		// cheaper than a restart.
		ahead := end + 3*m.c.SegmentDuration
		if p.EndList || r.exited() {
			ahead = end
		}
		if at >= r.start && at <= ahead {
			s.seekMu.Unlock()
			unlocked = true
			s.awaitWritten(ctx, r, at+seekReachRoom)
			return SeekResult{Offset: r.start}, nil
		}
	}
	nr, err := s.startReady(ctx, at, m.c.SeekTimeout)
	if err != nil {
		return SeekResult{}, err
	}
	m.log.Info("playback: seek restarted ffmpeg", "session", s.id, "run", nr.n, "at", at, "offset", nr.start)
	return SeekResult{Offset: nr.start, Restarted: true}, nil
}

// A seek within the run that its encoder hasn't written yet answers once
// the run's playlist reaches the target plus seekReachRoom, checked every
// seekReachPoll, for up to seekReachWait. The player's reload of the
// playlist then has the target at once: hls.js would otherwise reload
// only every target duration (4 s), and a player that jumps on the answer
// would be clamped to the playlist's end (an auto-skip 0.5 s into a
// conversion landed at 0:08, not 0:19). Past the wait, the answer goes
// anyway and the player waits on.
const (
	seekReachRoom = time.Second
	seekReachPoll = 100 * time.Millisecond
)

var seekReachWait = 15 * time.Second // a var for tests

// awaitWritten returns once run r has written up to item position at, or
// has ended, been replaced or stopped, or ctx ends, or seekReachWait.
// It holds no lock: a later seek isn't kept waiting behind it.
func (s *Session) awaitWritten(ctx context.Context, r *run, at time.Duration) {
	written := func() bool {
		p, _ := readPlaylist(filepath.Join(s.dir, r.files.Playlist))
		return p.EndList || r.start+p.Duration() >= at
	}
	if written() {
		return
	}
	start := time.Now()
	deadline := time.NewTimer(seekReachWait)
	defer deadline.Stop()
	tick := time.NewTicker(seekReachPoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			s.m.log.Warn("playback: seek target not written in time", "session", s.id, "run", r.n,
				"at", at, "waited", seekReachWait)
			return
		case <-r.done:
			return
		case <-tick.C:
		}
		s.mu.Lock()
		gone := s.stopped || s.run != r
		s.mu.Unlock()
		if gone {
			return
		}
		if written() {
			s.m.log.Debug("playback: seek waited for the encoder", "session", s.id, "run", r.n,
				"at", at, "waited", time.Since(start).Round(time.Millisecond))
			return
		}
	}
}

// Stop ends the session: FFmpeg is stopped and the directory removed.
// Stopping a stopped session does nothing.
func (s *Session) Stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	r := s.run
	s.mu.Unlock()

	s.finishStop(r)
}

// finishStop runs once after the transition to stopped, without either lock.
func (s *Session) finishStop(r *run) {
	// A session's FFmpeg holds its source connection (a tuner) until it
	// exits, so the session counts toward its group until then.
	m := s.m
	held := s.group != "" && r != nil && !r.exited()
	m.mu.Lock()
	if m.sessions[s.id] == s {
		delete(m.sessions, s.id)
	}
	if held {
		m.stopping[s.group]++
	}
	m.mu.Unlock()

	// A channel's rungs end with it, at once: their input is its ingest.
	var rungs sync.WaitGroup
	for _, k := range s.rungList() {
		rungs.Go(k.Stop)
	}
	if r != nil {
		r.cancel()
		<-r.done
	}
	rungs.Wait()
	if held {
		m.mu.Lock()
		if m.stopping[s.group]--; m.stopping[s.group] <= 0 {
			delete(m.stopping, s.group)
		}
		m.mu.Unlock()
	}
	os.RemoveAll(s.dir)
	if s.live != nil && s.live.OnStop != nil {
		s.live.OnStop()
	}
	if p := s.parent; p != nil {
		p.mu.Lock()
		delete(p.rungs, s)
		p.mu.Unlock()
		p.Release()
	}
	s.m.log.Info("playback: session stopped", "session", s.id)
}

// rungList is a channel session's rungs.
func (s *Session) rungList() []*Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Session, 0, len(s.rungs))
	for k := range s.rungs {
		out = append(out, k)
	}
	return out
}

// Release ends one viewer's use of the session: a live session stops
// when its last viewer leaves, any other at once (as Stop).
func (s *Session) Release() {
	if s.live != nil {
		s.m.mu.Lock()
		s.refs--
		last := s.refs <= 0
		s.m.mu.Unlock()
		if !last {
			return
		}
	}
	s.Stop()
}

// JoinLive adds a viewer to a running live session with key whose media
// and decision accept approves (see Plays), and returns it; the viewer
// leaves with Release. ok is false if there is none: start one with
// StartLive.
func (m *Manager) JoinLive(key string, accept func(MediaInfo, Decision) bool) (s *Session, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var found []*Session
	for _, o := range m.sessions {
		if o.live != nil && o.live.Key == key && o.refs > 0 {
			found = append(found, o)
		}
	}
	// The oldest first, so viewers gather on one session.
	slices.SortFunc(found, func(a, b *Session) int { return a.created.Compare(b.created) })
	for _, o := range found {
		o.mu.Lock()
		usable := !o.stopped && o.busy == 0
		o.mu.Unlock()
		if usable && accept(o.media, o.decision) {
			o.refs++
			o.mu.Lock()
			o.lastAccess = time.Now()
			o.mu.Unlock()
			return o, true
		}
	}
	return nil, false
}

// GroupSessions counts the sessions of group (a source): its live
// channels and catch-up programs, those stopping whose FFmpeg hasn't
// exited included.
func (m *Manager) GroupSessions(group string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := m.stopping[group]
	for _, o := range m.sessions {
		if group != "" && o.group == group {
			n++
		}
	}
	return n
}

// GroupCounts is GroupSessions of every group that has a session (or one
// stopping), for servers sharing their counts.
func (m *Manager) GroupCounts() map[string]int {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]int{}
	for g, n := range m.stopping {
		if g != "" && n > 0 {
			out[g] += n
		}
	}
	for _, o := range m.sessions {
		if o.group != "" {
			out[o.group]++
		}
	}
	return out
}

// IdleTimeout is how long a session nobody fetches from lives.
func (m *Manager) IdleTimeout() time.Duration { return m.c.IdleTimeout }

// Media is what the session plays, as probed.
func (s *Session) Media() MediaInfo { return s.media }

// Live reports whether the session is a live channel's (StartLive).
func (s *Session) Live() bool { return s.live != nil }

// Touch marks the session as in use, as a playlist or segment request
// does; the API calls it for progress reports.
func (s *Session) Touch() {
	s.mu.Lock()
	s.lastAccess = time.Now()
	s.mu.Unlock()
}

// ID is the session's ID.
func (s *Session) ID() string { return s.id }

// UserID is whose session it is; the API checks it before acting on one.
func (s *Session) UserID() string { return s.userID }

// Decision is how the session plays its item.
func (s *Session) Decision() Decision { return s.decision }

// SubtitleOutput is a converted subtitle track and its served names.
type SubtitleOutput struct {
	SubtitlePlan
	File     string // whole WebVTT, for web players
	Playlist string // HLS rendition, for native players
}

// Info is a snapshot of a session, for the API and the admin page.
type Info struct {
	ID       string
	UserID   string
	ItemKey  string
	Method   Method
	Decision Decision
	// Master and Video are the served playlist names.
	Master, Video string
	Subtitles     []SubtitleOutput
	// Offset is the item position where the video playlist begins.
	Offset time.Duration
	// Duration is the item's; Ready is how much of it, from Offset, the
	// current run has written.
	Duration time.Duration
	Ready    time.Duration
	// Running is true while FFmpeg runs; Complete once it has written the
	// rest of the item.
	Running, Complete bool
	// Live is set for a live channel's session; Viewers counts the
	// viewers sharing it.
	Live    bool
	Viewers int
	// RawOnly is set while a live session has no encoder (LiveOptions.RawOnly).
	RawOnly bool
	// Channel is set for a rung (Manager.AddRung): the ID of the channel's
	// session, whose ingest it reads.
	Channel    string
	Started    time.Time
	LastAccess time.Time
}

// Info returns a snapshot of the session.
func (s *Session) Info() Info {
	s.m.mu.Lock()
	viewers := s.refs
	s.m.mu.Unlock()
	s.mu.Lock()
	r, last, encoding := s.run, s.lastAccess, s.encoding
	viewers -= len(s.rungs) // each holds a ref; their viewers are theirs
	s.mu.Unlock()
	in := Info{
		Live: s.live != nil, Viewers: viewers, RawOnly: !encoding,
		ID: s.id, UserID: s.userID, ItemKey: s.itemKey,
		Method: s.decision.Method, Decision: s.decision,
		Master: MasterPlaylist, Video: VideoPlaylist,
		Duration: s.media.Duration, Started: s.created, LastAccess: last,
	}
	for i, sp := range s.subs {
		in.Subtitles = append(in.Subtitles, SubtitleOutput{SubtitlePlan: sp, File: SubtitleFile(i), Playlist: SubtitlePlaylist(i)})
	}
	if s.parent != nil {
		in.Channel = s.parent.id
	}
	if s.parent != nil {
		in.Channel = s.parent.id
	}
	if r != nil {
		p, _ := readPlaylist(filepath.Join(s.dir, r.files.Playlist))
		in.Offset, in.Ready = r.start, p.Duration()
		in.Running = !r.exited()
		in.Complete = p.EndList && !in.Running && r.err == nil
	}
	return in
}

// Diagnostics returns the end of the current FFmpeg run's error output,
// with credentials removed.
func (s *Session) Diagnostics() string {
	s.mu.Lock()
	r := s.run
	s.mu.Unlock()
	if r == nil {
		return ""
	}
	return s.redactor.Text(r.stderr.String())
}

// Get returns a running session.
func (m *Manager) Get(id string) (*Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	return s, ok
}

// Stop ends session id.
func (m *Manager) Stop(id string) error {
	s, ok := m.Get(id)
	if !ok {
		return ErrNotFound
	}
	s.Stop()
	return nil
}

// Sessions lists the running sessions, oldest first.
func (m *Manager) Sessions() []Info {
	m.mu.Lock()
	all := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		all = append(all, s)
	}
	m.mu.Unlock()
	slices.SortFunc(all, func(a, b *Session) int { return a.created.Compare(b.created) })
	out := make([]Info, len(all))
	for i, s := range all {
		out[i] = s.Info()
	}
	return out
}

// reap stops sessions idle for longer than IdleTimeout.
func (m *Manager) reap() {
	defer m.wg.Done()
	every := min(max(m.c.IdleTimeout/4, 10*time.Millisecond), 15*time.Second)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
		}
		now := time.Now()
		var idle []*Session
		m.mu.Lock()
		for _, s := range m.sessions {
			s.mu.Lock()
			// A channel whose rungs are watched lives as long as they do.
			if s.idleLocked(now) {
				idle = append(idle, s)
			}
			s.mu.Unlock()
		}
		m.mu.Unlock()
		for _, s := range idle {
			m.stopIdle(s, now)
		}
	}
}

func (s *Session) idleLocked(now time.Time) bool {
	return !s.stopped && s.busy == 0 && len(s.rungs) == 0 && now.Sub(s.lastAccess) > s.m.c.IdleTimeout
}

// JoinLive can refresh a candidate while we wait for another session to
// exit. Recheck and claim the stop under the same locks as a join.
func (m *Manager) stopIdle(s *Session, now time.Time) {
	m.mu.Lock()
	s.mu.Lock()
	if m.sessions[s.id] != s || !s.idleLocked(now) {
		s.mu.Unlock()
		m.mu.Unlock()
		return
	}
	s.stopped = true
	r := s.run
	s.mu.Unlock()
	m.mu.Unlock()
	m.log.Info("playback: session idle, stopping", "session", s.id)
	s.finishStop(r)
}

// Close stops every session, waits for their FFmpeg processes to exit
// (each gets StopGrace after SIGTERM before it is killed) and removes
// their directories. Start fails with ErrClosed afterwards. Close returns
// ctx's error if it ends first.
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	close(m.stop)
	for b := range m.background {
		delete(m.background, b)
		b.cancel(ErrClosed)
	}
	all := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		all = append(all, s)
	}
	m.mu.Unlock()

	var stops sync.WaitGroup
	for _, s := range all {
		stops.Go(s.Stop)
	}
	done := make(chan struct{})
	go func() {
		stops.Wait()
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// audioSummary describes, for the ingest log, the audio track a live run
// plays as the probe saw it and what the run does with it, e.g.
// "track 1: aac LC 48000 Hz 2 ch, copy".
func audioSummary(m MediaInfo, j Job) string {
	a, ok := m.AudioByIndex(j.Decision.Audio.Index)
	if !ok {
		return "none"
	}
	action := "copy"
	if j.Decision.Audio.Action == Encode {
		action = "encode " + j.Decision.Audio.Codec
	}
	return fmt.Sprintf("track %d: %s %s %d Hz %d ch, %s", a.Index, a.Codec, orDefault(a.Profile, "(no profile)"), a.SampleRate, a.Channels, action)
}
