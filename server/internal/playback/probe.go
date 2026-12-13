package playback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Probe sizes: live MPEG-TS at 1080p60 can need several MB and seconds
// before the sequence header gives the picture size; 1 MB/1.5 s left the
// height at 0 (ffmpeg_command._PROBE_SIZE_BYTES). VOD containers answer
// sooner, so the same sizes cost them nothing.
const (
	probeSize            = "5000000"
	probeAnalyzeDuration = "5000000"
	// A channel arrives no faster than it plays, and FFmpeg never ends an
	// MPEG-TS probe early (the stream may add streams later), so its probe
	// waits out whatever it analyzes before every first tune. The relay
	// hands a channel on from a picture that carries its parameter sets
	// (api's tsJoin), so half a second of it names its streams: the
	// picture's size, the frame rate, every audio track's format.
	liveAnalyzeDuration = "500000"
	// liveAnalyzeLonger is a channel's second probe, when the first left
	// the picture's size or an audio track's format unknown: a stream the
	// relay couldn't find such a picture in, or one that isn't MPEG-TS.
	liveAnalyzeLonger = "2000000"
)

// captionScanPackets is how many packets (of every stream) a probe
// decodes to find closed captions in the video: ffprobe reports
// closed_captions only once its own decoder has met them, and plain
// -show_streams decodes nothing. About two seconds of a broadcast, read
// mostly from what the stream probe already buffered. A channel's probe
// decodes liveCaptionScanPackets, about half a second: a broadcast that
// carries captions puts them in every picture (blank ones too), and its
// first pictures are those the probe read.
const (
	captionScanPackets     = 120
	liveCaptionScanPackets = 30
)

// FFprobe 8.0 and later print closed_captions only with -analyze_frames
// (which decodes the -read_intervals packets itself); -count_frames
// alone still decodes them but no longer reports what it saw. Older
// ffprobe has no -analyze_frames and refuses to run with it, so a probe
// that ffprobe rejects for it runs again with -count_frames, and the
// Prober remembers.
const analyzeFramesOpt = "analyze_frames"

// Prober runs ffprobe on streams.
type Prober struct {
	// FFprobe is the program; "ffprobe" (found on PATH) if empty.
	FFprobe string
	// Timeout bounds each run; 30 seconds if zero.
	Timeout time.Duration
	// Policy is what source.CheckURL enforces before ffprobe reads a URL.
	Policy source.URLPolicy
	// Env is added to ffprobe's environment.
	Env []string
	Log *slog.Logger
	// MaxRuns bounds the ffprobe processes running at once; a Probe waits
	// for a slot until its context ends. 0 for none.
	MaxRuns int

	semOnce sync.Once
	sem     chan struct{}
	// noAnalyzeFrames: FFprobe refused -analyze_frames (before 8.0).
	noAnalyzeFrames atomic.Bool

	// Upstream, if set, reports how the source answered the read a
	// channel's probe made of it (the relay's live tap), for the probed
	// log line: how much of a probe was the source's wait and how much
	// ffprobe's own work.
	Upstream func(s source.Stream) (UpstreamTimes, bool)
}

// UpstreamTimes is when a read of a channel reached each step. A zero
// time is a step it never reached.
type UpstreamTimes struct {
	// Asked: the reader's request arrived (ffprobe has started).
	Asked time.Time
	// Answered: the source's response headers arrived.
	Answered time.Time
	// FirstByte: the first bytes of the stream arrived.
	FirstByte time.Time
	// Joined: the picture the stream is handed on from was found, or
	// given up on (JoinFound false).
	Joined    time.Time
	JoinFound bool
}

// upstreamAttrs are u's steps for a log line, each the time since the
// one before, from began (the probe's start).
func (u UpstreamTimes) attrs(began time.Time) []any {
	var out []any
	prev := began
	for _, step := range []struct {
		name string
		at   time.Time
	}{{"to_request", u.Asked}, {"to_answer", u.Answered}, {"to_first_byte", u.FirstByte}, {"to_join", u.Joined}} {
		if step.at.IsZero() {
			break
		}
		out = append(out, step.name, step.at.Sub(prev).Round(time.Millisecond).String())
		prev = step.at
	}
	if !u.Joined.IsZero() {
		out = append(out, "join_found", u.JoinFound)
	}
	return out
}

// Probe describes the media at s. redact names secrets (an Xtream
// username and password) to keep out of logs and errors, beyond the ones
// NewRedactor finds itself. It returns ErrNoVideo for input without
// video. A stream that is a playlist (HLS) is probed again as HLS if the
// first attempt fails.
func (p *Prober) Probe(ctx context.Context, s source.Stream, redact ...string) (MediaInfo, error) {
	if err := source.CheckURL(ctx, s.URL, p.Policy); err != nil {
		return MediaInfo{}, err
	}
	asked := time.Now()
	release, err := p.acquire(ctx)
	if err != nil {
		return MediaInfo{}, err
	}
	defer release()
	r := NewRedactor(s, redact...)
	began := time.Now()
	hls := s.Container == "hls"
	m, err := p.run(ctx, s, r, hls, false)
	if err != nil && !errors.Is(err, ErrNoVideo) && s.Container != "hls" && looksLikeHLS(s.URL) {
		hls = true
		m, err = p.run(ctx, s, r, hls, false)
	}
	longer := false
	if err == nil && s.Live && !m.complete() {
		longer = true
		p.logger().Info("probe: the picture or sound unknown, probing the channel longer",
			"after", time.Since(began).Round(time.Millisecond).String())
		if m2, err2 := p.run(ctx, s, r, hls, true); err2 == nil {
			m = m2
		}
	}
	if err == nil {
		// queued is the wait for a run slot, before ffprobe ran. A
		// channel read through the relay adds its steps, each the time
		// since the one before: to_request is ffprobe's start, to_answer
		// and to_first_byte the source's wait, to_join the wait for a
		// picture to start from; what's left of took is ffprobe's own.
		attrs := []any{"live", s.Live, "took", time.Since(began).Round(time.Millisecond).String(),
			"queued", began.Sub(asked).Round(time.Millisecond).String(), "longer", longer}
		if p.Upstream != nil && s.Live {
			if u, ok := p.Upstream(s); ok {
				attrs = append(attrs, u.attrs(began)...)
			}
		}
		p.logger().Info("probed", attrs...)
	}
	return m, err
}

// complete reports whether a probe found what a channel's start needs:
// the picture's size, and the format of the sound it plays by default
// (an audio track the channel lists but never sends mustn't make every
// probe of it the longer one).
func (m MediaInfo) complete() bool {
	if m.Video == nil || m.Video.Width <= 0 || m.Video.Height <= 0 {
		return false
	}
	if i := m.DefaultAudio(); i >= 0 {
		a, _ := m.AudioByIndex(i)
		return a.Channels > 0 && a.SampleRate > 0
	}
	return true
}

// acquire waits for a run slot, if MaxRuns limits them.
func (p *Prober) acquire(ctx context.Context) (func(), error) {
	if p.MaxRuns <= 0 {
		return func() {}, nil
	}
	p.semOnce.Do(func() { p.sem = make(chan struct{}, p.MaxRuns) })
	select {
	case p.sem <- struct{}{}:
		return func() { <-p.sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *Prober) run(ctx context.Context, s source.Stream, r *Redactor, hls, longer bool) (MediaInfo, error) {
	for {
		analyze := scanCaptions(s) && !p.noAnalyzeFrames.Load()
		m, stderr, err := p.runOnce(ctx, s, r, hls, analyze, longer)
		if err != nil && analyze && ctx.Err() == nil && rejectsAnalyzeFrames(stderr) {
			p.logger().Info("ffprobe has no -analyze_frames; scanning for captions with -count_frames")
			p.noAnalyzeFrames.Store(true)
			continue
		}
		return m, err
	}
}

// rejectsAnalyzeFrames reports whether ffprobe's stderr says it has no
// -analyze_frames: "Failed to set value '-i' for option
// 'analyze_frames': Option not found" (7.1) or "Unrecognized option
// 'analyze_frames'".
func rejectsAnalyzeFrames(stderr string) bool {
	return strings.Contains(stderr, "option '"+analyzeFramesOpt+"'") && strings.Contains(stderr, "Option not found") ||
		strings.Contains(stderr, "Unrecognized option '"+analyzeFramesOpt+"'")
}

// runOnce runs ffprobe once and returns, as well as what it found, the
// tail of its stderr.
func (p *Prober) runOnce(ctx context.Context, s source.Stream, r *Redactor, hls, analyze, longer bool) (MediaInfo, string, error) {
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	analyzeFor, scanPackets := probeAnalyzeDuration, captionScanPackets
	switch {
	case s.Live && longer:
		analyzeFor = liveAnalyzeLonger
	case s.Live:
		analyzeFor, scanPackets = liveAnalyzeDuration, liveCaptionScanPackets
	}
	args := []string{
		"-v", "error",
		"-probesize", probeSize,
		"-analyzeduration", analyzeFor,
		"-print_format", "json",
		"-show_streams", "-show_format",
	}
	if scanCaptions(s) {
		scan := "-count_frames"
		if analyze {
			scan = "-" + analyzeFramesOpt
		}
		args = append(args, scan, "-read_intervals", "%+#"+strconv.Itoa(scanPackets))
	}
	args = append(args, inputArgs(s, hls)...)
	path := orDefault(p.FFprobe, "ffprobe")
	log := p.logger()
	log.Debug("probing", "cmd", strings.Join(r.Args(append([]string{path}, args...)), " "))

	stdout := &limitWriter{max: 8 << 20}
	stderr := newRing(4 << 10)
	cmd := command(ctx, path, args, p.Env, "", 2*time.Second)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Start(); err != nil {
		return MediaInfo{}, "", fmt.Errorf("ffprobe: %w", err)
	}
	if err := wait(cmd); err != nil {
		msg := r.Text(tail(stderr.String(), 5))
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if analyze && ctx.Err() == nil && rejectsAnalyzeFrames(msg) {
			return MediaInfo{}, msg, fmt.Errorf("ffprobe: %w", err) // run tries again
		}
		log.Warn("probe failed", "err", err, "stderr", msg)
		return MediaInfo{}, msg, fmt.Errorf("ffprobe: %w", err)
	}
	m, err := ParseProbe(stdout.buf)
	if hls && m.Container == "" {
		m.Container = "hls"
	}
	if err == nil && !s.Live && m.Video.HDR == "" && m.Video.BitDepth >= 10 && unknownTransfer(stdout.buf, m.Video.Index) {
		p.frameTransfer(ctx, s, r, hls, m.Video)
	}
	return m, "", err
}

// frameTransfer reads the transfer characteristics of v's first decoded
// picture, for a video whose stream gives none, and sets v.HDR from them.
// FFmpeg 8.0 and later take color from the container as a whole once it
// signals any of it: an MKV whose Colour gives the matrix alone (as
// FFmpeg muxes an x265 HDR10 encode) probes with no transfer, where the
// HEVC VUI says PQ. Only a video of ten bits or more, not live, costs
// this second run; on failure v is left as it is.
func (p *Prober) frameTransfer(ctx context.Context, s source.Stream, r *Redactor, hls bool, v *VideoStream) {
	args := []string{
		"-v", "error",
		"-probesize", probeSize,
		"-analyzeduration", probeAnalyzeDuration,
		"-select_streams", strconv.Itoa(v.Index),
		"-read_intervals", "%+#1",
		"-show_entries", "frame=color_transfer",
		"-print_format", "json",
	}
	args = append(args, inputArgs(s, hls)...)
	path := orDefault(p.FFprobe, "ffprobe")
	log := p.logger()
	log.Debug("probing a frame's color", "cmd", strings.Join(r.Args(append([]string{path}, args...)), " "))
	stdout := &limitWriter{max: 1 << 20}
	stderr := newRing(4 << 10)
	cmd := command(ctx, path, args, p.Env, "", 2*time.Second)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Start(); err != nil {
		log.Warn("frame color probe failed", "err", err)
		return
	}
	if err := wait(cmd); err != nil {
		log.Warn("frame color probe failed", "err", err, "stderr", r.Text(tail(stderr.String(), 5)))
		return
	}
	var out struct {
		Frames []struct {
			ColorTransfer string `json:"color_transfer"`
		} `json:"frames"`
	}
	if json.Unmarshal(stdout.buf, &out) != nil || len(out.Frames) == 0 {
		return
	}
	v.HDR = hdrKind(out.Frames[0].ColorTransfer, v.DolbyVision)
}

func (p *Prober) logger() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.New(slog.DiscardHandler)
}

// scanCaptions reports whether a probe of s decodes its first packets to
// find closed captions (captionScanPackets): for channels and MPEG-TS
// (catch-up archives, broadcast recordings), where CEA-608 lives. Films
// in MKV or MP4 rarely carry it, and decoding the start of a 4K HEVC
// one would only slow every play down.
func scanCaptions(s source.Stream) bool {
	return s.Live || s.Container == "ts" || s.Container == "mpegts"
}

// looksLikeHLS reports whether u names an .m3u8 playlist.
func looksLikeHLS(u string) bool {
	pu, err := url.Parse(u)
	return err == nil && strings.HasSuffix(strings.ToLower(pu.Path), ".m3u8")
}

// inputArgs are the options before and including -i for reading s:
// the user agent, other headers, the HLS demuxer when hls is set, and no
// seeking for a source.Stream.Sequential.
// Header values never go in a log (Redactor.Args blanks -headers).
func inputArgs(s source.Stream, hls bool) []string {
	var args []string
	var lines []string
	keys := make([]string, 0, len(s.Header))
	for k := range s.Header {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		for _, v := range s.Header[k] {
			if strings.ContainsAny(k+v, "\r\n") {
				continue // would split into another header
			}
			if http.CanonicalHeaderKey(k) == "User-Agent" {
				args = append(args, "-user_agent", v)
				continue
			}
			lines = append(lines, k+": "+v+"\r\n")
		}
	}
	if len(lines) > 0 {
		args = append(args, "-headers", strings.Join(lines, ""))
	}
	args = append(args, "-protocol_whitelist", protocolWhitelist(s.URL), "-format_whitelist", formatWhitelist)
	if hls {
		// Providers serve segments with odd extensions; FFmpeg 6.1+ refuses
		// them unless told not to be picky.
		args = append(args, "-f", "hls", "-extension_picky", "0")
	} else if s.Sequential && reconnectArgs(s.URL) != nil {
		// An http(s) URL: one request from the start, no Range, which
		// the read the relay holds for the next reader answers (api's
		// heldRead).
		args = append(args, "-seekable", "0")
	}
	return append(args, "-i", s.URL)
}

// formatWhitelist is the demuxers FFmpeg may use for a provider's input,
// and, through the HLS demuxer, for its segments and renditions: the
// containers the library and channels come in (MKV and WebM, MP4 and
// MOV, MPEG-TS and M2TS, AVI, FLV, MPEG-PS, ASF/WMV, Ogg) and HLS with
// its MPEG-TS, fragmented MP4, raw audio and WebVTT segments. Nothing a
// provider sends can pick any other of FFmpeg's demuxers by its bytes,
// such as concat, image2 or a playlist format that names files of its own.
const formatWhitelist = "hls,mpegts,mov,matroska,avi,flv,live_flv,mpeg,asf,ogg,aac,mp3,ac3,eac3,webvtt"

// protocolWhitelist is what FFmpeg may open for an input at raw: its own
// scheme's protocols, and crypto for encrypted HLS segments. In the server
// that is the relay's http alone, so nothing a playlist or container names
// can make FFmpeg read a file, a data: URI with a playlist of its own, or
// any other protocol.
func protocolWhitelist(raw string) string {
	scheme := ""
	if u, err := url.Parse(raw); err == nil {
		scheme = strings.ToLower(u.Scheme)
	}
	switch scheme {
	case "https":
		return "crypto,http,https,tcp,tls"
	case "file":
		return "crypto,file"
	default:
		return "crypto,http,tcp"
	}
}

func orDefault(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
