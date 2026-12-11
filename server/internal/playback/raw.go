package playback

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
)

// The raw ingest, for the web app's new player (WebGPU, webgpu/README.md):
// it decodes a channel in the browser, so it reads the ingest's MPEG-TS
// as the source sends it rather than the session's HLS. Nothing of it
// runs until a viewer asks (Session.EnableRaw, the API's raw ticket
// option): then a segmenter FFmpeg gets a copy of what the ingest gives
// the encoder and writes it, copied, as a sliding HLS playlist of MPEG-TS
// segments (the Python server's input.m3u8: 1-second segments, the last
// two minutes). It never holds up the encoder: one that falls behind is
// stopped, and the next request for the playlist starts another. It ends
// with its run (a live restart starts it again for the new run, whose
// numbering starts over: the player rejoins) and its files go with the
// run's. ServeRawProbe answers the player's ffprobe questions on the
// server, so the page needs no ffmpeg.wasm.

// The names the raw ingest is served under.
const (
	RawPlaylist = "raw.m3u8"
	RawProbe    = "probe"
)

const (
	// rawSegmentSeconds and rawWindowSegments are the raw playlist's
	// segment length and how many it lists (fast_start.ingest_command).
	rawSegmentSeconds = 1
	rawWindowSegments = 120
	// rawProbeTimeout bounds one ffprobe run of ServeRawProbe, and
	// rawProbeRuns how many run at once across sessions.
	rawProbeTimeout = 10 * time.Second
	rawProbeRuns    = 4
	// rawProbeMax bounds what ffprobe may print.
	rawProbeMax = 1 << 20
	// rawProbeBack is which segment the probe reads, counting back from
	// the newest, or the oldest while the playlist lists fewer: a probe
	// waits (up to SegmentWait) only for the first.
	rawProbeBack = 3
)

// ErrNotLive: only a live session has a raw ingest.
var ErrNotLive = errors.New("only a live session has a raw ingest")

// ErrNoRaw: a pass session (StartPass) runs no ingest to copy.
var ErrNoRaw = errors.New("a passed-through stream has no raw ingest")

// Raw probe kinds, as the player asks for them: the container and its
// streams, or the first video frame (ffmpeg_command.BROWSER_PROBE_KINDS).
var rawProbeKinds = map[string][]string{
	"streams": {"-show_format", "-show_streams"},
	"frame":   {"-select_streams", "v:0", "-read_intervals", "%+#1", "-show_frames"},
}

// rawSegmentName is a raw segment: run, segmenter, number.
var rawSegmentName = regexp.MustCompile(`^r([0-9]{1,6})_raw([0-9]{1,6})_([0-9]{6,9})\.ts$`)

func rawPlaylistFile(run, gen int) string { return fmt.Sprintf("r%d_raw%d.m3u8", run, gen) }
func rawSegmentPattern(run, gen int) string {
	return fmt.Sprintf("r%d_raw%d_%%06d.ts", run, gen)
}

// RawArgs builds the raw segmenter's arguments: the ingest's MPEG-TS on
// stdin, its video and audio copied into MPEG-TS HLS segments named for
// run n and segmenter gen. A segmenter that replaces another (a live
// restart, or one that fell behind) numbers its segments from start, where
// the last one stopped, and marks its first segment a discontinuity: the
// playlist's media sequence then only ever goes forward, so a player
// reading it carries on across the break instead of finding its place
// gone (a sequence that started over at 0 left an Apple TV waiting for
// segments it had already played, until it gave up on the channel).
//
// H.264 gets its parameter sets (SPS, PPS) ahead of every keyframe. A
// channel may send them only with its IDR pictures and mark other
// I-pictures as keyframes too (open GOPs: a news channel's every half second), and
// the segmenter cuts at any keyframe; FFmpeg's MPEG-TS muxer repeats them
// only ahead of IDR pictures. A segment cut at another keyframe then had
// none: the raw probe of it found no picture size or profile, and the
// Reeltinee engine refused the channel (codec-unsupported), or its
// demuxer found no decoder configuration.
//
// fromStart says the segmenter reads the ingest's copy from its first
// byte, which is a keyframe with its parameter sets (FFmpeg starts a copy
// at one): half a second of it names the streams, where FFmpeg's default
// probe waited out five seconds of a channel arriving no faster than it
// plays before the first segment. A segmenter that joins the copy later
// (a replacement) starts mid-picture-group and keeps the default, long
// enough to reach the next parameter sets.
func RawArgs(n, gen, start int, videoCodec string, fromStart bool) []string {
	flags := "delete_segments+temp_file"
	var number []string
	if start > 0 {
		flags += "+discont_start"
		number = []string{"-start_number", strconv.Itoa(start)}
	}
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-fflags", "+discardcorrupt"}
	if fromStart {
		args = append(args, "-probesize", rawFromStartProbeSize, "-analyzeduration", rawFromStartAnalyze)
	}
	args = append(args, "-protocol_whitelist", "pipe", "-f", "mpegts", "-i", "pipe:0",
		"-map", "0:v:0", "-map", "0:a?", "-c", "copy")
	if videoCodec == "h264" {
		args = append(args, "-bsf:v", "dump_extra=freq=keyframe")
	}
	args = append(args,
		"-f", "hls", "-hls_time", strconv.Itoa(rawSegmentSeconds), "-hls_list_size", strconv.Itoa(rawWindowSegments),
		"-hls_flags", flags, "-hls_segment_type", "mpegts")
	args = append(args, number...)
	return append(args, "-hls_segment_filename", rawSegmentPattern(n, gen), rawPlaylistFile(n, gen))
}

// The raw segmenter's probe when it reads the ingest's copy from its start
// (RawArgs): half a second, and room for it at a broadcast's bitrate.
const (
	rawFromStartProbeSize = "2000000"
	rawFromStartAnalyze   = "500000"
)

// rawResumeWait bounds how long a new raw segmenter waits for the one it
// replaces to exit, so as to number on from its last segment.
const rawResumeWait = 3 * time.Second

// nextRawSegment is the number after the last segment the raw playlist at
// path lists; 0 if it lists none.
func nextRawSegment(path string) int {
	p, _ := readPlaylist(path)
	if len(p.Segments) == 0 {
		return 0
	}
	sub := rawSegmentName.FindStringSubmatch(filepath.Base(p.Segments[len(p.Segments)-1].Name))
	if sub == nil {
		return 0
	}
	n, _ := strconv.Atoi(sub[3])
	return n + 1
}

// noteRawEnd records that a raw segmenter of the session stopped with next
// as its next segment number.
func (s *Session) noteRawEnd(next int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rawNext = max(s.rawNext, next)
}

// rawStart is the number the session's next raw segmenter starts from.
func (s *Session) rawStart() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rawNext
}

// rawSegmenter is one raw segmenter FFmpeg and the pipe feeding it.
type rawSegmenter struct {
	gen      int
	playlist string
	sink     *pipeSink
	done     chan struct{} // closed once it exited and its pipe is closed
	stderr   *ring
}

func (k *rawSegmenter) exited() bool {
	select {
	case <-k.done:
		return true
	default:
		return false
	}
}

// attachRaw starts a raw segmenter on the ingest's output, unless one
// runs or the ingest has ended, and returns the one running (nil after
// the ingest's end). A new one's earlier segmenters' files are removed.
func (g *liveIngest) attachRaw() (*rawSegmenter, error) {
	// The segmenter this one replaces, if it is still exiting, records
	// where its numbering ended as it does.
	g.rawMu.Lock()
	var last *rawSegmenter
	if g.raw == nil && len(g.rawAll) > 0 {
		last = g.rawAll[len(g.rawAll)-1]
	}
	g.rawMu.Unlock()
	if last != nil {
		select {
		case <-last.done:
		case <-time.After(rawResumeWait):
		}
	}
	g.rawMu.Lock()
	defer g.rawMu.Unlock()
	if g.copyEnded || g.ctx.Err() != nil {
		return nil, nil
	}
	if g.raw != nil {
		return g.raw, nil
	}
	s, m := g.s, g.s.m
	prefix := fmt.Sprintf("r%d_raw", g.r.n)
	if entries, err := os.ReadDir(s.dir); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), prefix) {
				os.Remove(filepath.Join(s.dir, e.Name()))
			}
		}
	}
	g.rawGen++
	k := &rawSegmenter{gen: g.rawGen, playlist: rawPlaylistFile(g.r.n, g.rawGen), done: make(chan struct{}), stderr: newRing(8 << 10)}
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	codec := ""
	if s.media.Video != nil {
		codec = s.media.Video.Codec
	}
	args := RawArgs(g.r.n, k.gen, s.rawStart(), codec, !g.outBegan)
	cmd := command(g.ctx, m.c.FFmpeg, args, m.c.Env, s.dir, m.c.StopGrace)
	cmd.Stdin = pr
	cmd.Stderr = k.stderr
	if err := cmd.Start(); err != nil {
		pr.Close()
		pw.Close()
		return nil, err
	}
	pr.Close()
	k.sink = newPipeSink(pw)
	g.raw = k
	g.rawAll = append(g.rawAll, k)
	m.log.Info("playback: starting raw segmenter", "session", s.id, "run", g.r.n, "segmenter", k.gen,
		"cmd", strings.Join(append([]string{m.c.FFmpeg}, args...), " "))
	go func() {
		err := wait(cmd)
		g.rawMu.Lock()
		if g.raw == k {
			g.raw = nil
			close(k.sink.ch)
		}
		g.rawMu.Unlock()
		<-k.sink.done
		s.noteRawEnd(nextRawSegment(filepath.Join(s.dir, k.playlist)))
		if err != nil && g.ctx.Err() == nil {
			m.log.Warn("playback: raw segmenter failed", "session", s.id, "run", g.r.n, "segmenter", k.gen,
				"err", err, "stderr", s.redactor.Text(tail(k.stderr.String(), 5)))
		}
		close(k.done)
	}()
	return k, nil
}

// rawFeedWait is how long a raw-only run's copy waits for a raw segmenter
// whose queue is full before stopping it, looking every rawFeedPoll.
var rawFeedWait = 5 * time.Second

const rawFeedPoll = 5 * time.Millisecond

// feedRaw gives the raw segmenter, if any, a read of the ingest's output.
// Beside an encoder, one that is a whole queue behind is stopped: the
// encoder never waits for it. A raw-only run has nothing else to feed,
// so its copy waits for the segmenter, as it would for an encoder: a
// source that sends its first seconds in one burst fills the queue
// before the segmenter has started reading. Only one that takes nothing
// for rawFeedWait is stopped.
func (g *liveIngest) feedRaw(b []byte) {
	var deadline time.Time
	for {
		k, sent := g.offerRaw(b)
		if k == nil || sent {
			return
		}
		if g.r.rawOnly && g.ctx.Err() == nil {
			if deadline.IsZero() {
				deadline = time.Now().Add(rawFeedWait)
			}
			if time.Now().Before(deadline) {
				time.Sleep(rawFeedPoll)
				continue
			}
		}
		g.rawMu.Lock()
		if g.raw == k {
			g.raw = nil
			close(k.sink.ch)
			g.s.m.log.Warn("playback: raw segmenter fell behind, stopping it", "session", g.s.id, "run", g.r.n, "segmenter", k.gen)
		}
		g.rawMu.Unlock()
		return
	}
}

// offerRaw queues b for the raw segmenter if its queue has room. It
// returns the segmenter, nil if none runs, and whether b was queued.
func (g *liveIngest) offerRaw(b []byte) (*rawSegmenter, bool) {
	g.rawMu.Lock()
	defer g.rawMu.Unlock()
	k := g.raw
	if k == nil {
		return nil, false
	}
	select {
	case k.sink.ch <- b:
		return k, true
	default:
		return k, false
	}
}

// endRaw ends the raw segmenter's input once the ingest's output ends.
func (g *liveIngest) endRaw() {
	g.rawMu.Lock()
	defer g.rawMu.Unlock()
	g.copyEnded = true
	if g.raw != nil {
		close(g.raw.sink.ch)
		g.raw = nil
	}
}

// currentRaw is the raw segmenter running, or nil.
func (g *liveIngest) currentRaw() *rawSegmenter {
	g.rawMu.Lock()
	defer g.rawMu.Unlock()
	return g.raw
}

// EnableRaw has the live session write its raw ingest from now on, for
// as long as it runs (its runs after a restart too). It returns once the
// segmenter has started, not once it has written a segment.
func (s *Session) EnableRaw() error {
	if s.live == nil {
		return ErrNotLive
	}
	if s.parent != nil {
		s.Touch()
		return s.parent.EnableRaw()
	}
	if s.pass != nil {
		return ErrNoRaw
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return ErrNotFound
	}
	s.raw = true
	r := s.run
	s.mu.Unlock()
	if r == nil || r.ing == nil {
		return nil
	}
	_, err := r.ing.attachRaw()
	return err
}

// rawHost is the session whose raw ingest session s serves: its channel's
// for a rung (whose encoder reads that ingest), s's own otherwise. A
// rung's request counts as its own activity.
func (s *Session) rawHost() *Session {
	if s.parent == nil {
		return s
	}
	s.Touch()
	return s.parent
}

// rawRun is the run whose raw ingest session s serves, if it has asked
// for one.
func (s *Session) rawRun() *run {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.copy {
		return s.run
	}
	if !s.raw || s.run == nil || s.run.ing == nil {
		return nil
	}
	return s.run
}

// ServeRaw answers a request for session id's raw ingest: RawPlaylist,
// or a segment it lists. The playlist is waited for, up to SegmentWait,
// until it lists a segment; a segmenter that stopped is started again.
// rewrite is as ServePlaylist's. A session that never asked for its raw
// ingest (EnableRaw) has none.
func (m *Manager) ServeRaw(w http.ResponseWriter, r *http.Request, id, name string, rewrite func(string) string) {
	s, ok := m.Get(id)
	if !ok {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such playback session")
		return
	}
	s = s.rawHost()
	cur := s.rawRun()
	if cur == nil {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	s.Touch()
	if name == RawPlaylist {
		playlist, ok := m.rawPlaylist(r, s, cur)
		if !ok {
			w.Header().Set("Retry-After", "1")
			httpapi.Error(w, http.StatusServiceUnavailable, "unavailable", "playlist not ready")
			return
		}
		b, err := os.ReadFile(filepath.Join(s.dir, playlist))
		if err != nil {
			w.Header().Set("Retry-After", "1")
			httpapi.Error(w, http.StatusServiceUnavailable, "unavailable", "playlist not ready")
			return
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		// ServeContent sizes it and answers a Range: the new player reads the
		// playlist with "Range: bytes=0-" and refuses an unsized whole body.
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(rewritePlaylist(string(b), rewrite)))
		return
	}
	sub := rawSegmentName.FindStringSubmatch(name)
	if sub == nil || sub[1] != strconv.Itoa(cur.n) {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	// The playlist lists only whole segments (temp_file): one it doesn't
	// list any more is gone for good, so nothing is waited for.
	f, err := os.Open(filepath.Join(s.dir, name))
	if err != nil {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

// rawPlaylist is the name of run cur's raw playlist, once it lists a
// segment (waited for up to SegmentWait): a live run's raw segmenter's,
// started if none runs, or a copy run's own playlist. ok is false if it
// lists none by then.
func (m *Manager) rawPlaylist(r *http.Request, s *Session, cur *run) (name string, ok bool) {
	if cur.ing == nil {
		return cur.files.Playlist, m.waitRaw(r, cur, cur.exited, filepath.Join(s.dir, cur.files.Playlist), 1)
	}
	k, err := cur.ing.attachRaw()
	if err != nil {
		m.log.Warn("playback: raw segmenter didn't start", "session", s.id, "err", s.redactor.Text(err.Error()))
	}
	if k == nil {
		return "", false
	}
	return k.playlist, m.waitRaw(r, cur, k.exited, filepath.Join(s.dir, k.playlist), 1)
}

// waitRaw waits up to SegmentWait for the raw playlist at path to list n
// segments, and reports whether it lists any by then; its writer having
// exited (gone) ends the wait.
func (m *Manager) waitRaw(r *http.Request, cur *run, gone func() bool, path string, n int) bool {
	deadline := time.Now().Add(m.c.SegmentWait)
	for {
		if p, _ := readPlaylist(path); len(p.Segments) >= n {
			return true
		}
		if gone() || cur.exited() || time.Now().After(deadline) || !sleep(r, pollInterval) {
			p, _ := readPlaylist(path)
			return len(p.Segments) > 0
		}
	}
}

// rawProbe is a probe answered, kept for the next question of the same
// kind about the same segment (a player rejoining asks again).
type rawProbe struct {
	segment string
	body    []byte
}

// ServeRawProbe answers the player's ffprobe question about session id's
// raw ingest, kind "streams" or "frame" (see rawProbeKinds): ffprobe's
// JSON for the third newest segment the raw playlist lists (the oldest,
// while it lists fewer), which is whole and stays listed while ffprobe
// reads it (the legacy
// /transcode/probe route). ffprobe runs in the session's directory on the
// segment's name, so its output names no server path.
func (m *Manager) ServeRawProbe(w http.ResponseWriter, r *http.Request, id, kind string) {
	args, ok := rawProbeKinds[kind]
	if !ok {
		httpapi.Error(w, http.StatusBadRequest, "bad_request", "kind must be streams or frame")
		return
	}
	s, ok := m.Get(id)
	if !ok {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such playback session")
		return
	}
	s = s.rawHost()
	cur := s.rawRun()
	if cur == nil {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	s.Touch()
	// The player asks as soon as it starts, which is as soon as the
	// segmenter does: wait for the segment it is to read.
	var p mediaPlaylist
	if playlist, ok := m.rawPlaylist(r, s, cur); ok {
		p, _ = readPlaylist(filepath.Join(s.dir, playlist))
	}
	if len(p.Segments) == 0 {
		w.Header().Set("Retry-After", "1")
		httpapi.Error(w, http.StatusServiceUnavailable, "unavailable", "the live session has no segments yet")
		return
	}
	segment := filepath.Base(p.Segments[max(0, len(p.Segments)-rawProbeBack)].Name)
	if !rawSegmentName.MatchString(segment) {
		httpapi.Error(w, http.StatusBadGateway, "probe_failed", "ffprobe could not read the live session")
		return
	}
	// One question per session at a time, and a few across sessions.
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	if c, ok := s.probes[kind]; ok && c.segment == segment {
		writeProbe(w, c.body)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), rawProbeTimeout)
	defer cancel()
	select {
	case m.probeSlots <- struct{}{}:
		defer func() { <-m.probeSlots }()
	case <-ctx.Done():
		httpapi.Error(w, http.StatusServiceUnavailable, "unavailable", "the server is busy; try again")
		return
	}
	full := append([]string{"-hide_banner", "-v", "error"}, args...)
	// The segment is the raw segmenter's own MPEG-TS, read as that alone:
	// a file, by no other protocol or demuxer, whatever the provider's
	// bytes in it look like.
	full = append(full, "-of", "json", "-protocol_whitelist", "file", "-format_whitelist", "mpegts", "-f", "mpegts", segment)
	cmd := command(ctx, m.c.FFprobe, full, m.c.Env, s.dir, time.Second)
	out := &capped{max: rawProbeMax}
	stderr := newRing(4 << 10)
	cmd.Stdout, cmd.Stderr = out, stderr
	err := cmd.Start()
	if err == nil {
		err = wait(cmd)
	}
	if err != nil || out.over || !bytes.HasPrefix(bytes.TrimSpace(out.b.Bytes()), []byte("{")) {
		if r.Context().Err() == nil {
			m.log.Warn("playback: raw probe failed", "session", s.id, "kind", kind, "err", err,
				"stderr", s.redactor.Text(tail(stderr.String(), 5)))
		}
		httpapi.Error(w, http.StatusBadGateway, "probe_failed", "ffprobe could not read the live session")
		return
	}
	body := out.b.Bytes()
	if s.probes == nil {
		s.probes = map[string]rawProbe{}
	}
	s.probes[kind] = rawProbe{segment: segment, body: body}
	writeProbe(w, body)
}

func writeProbe(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(body)
}

// capped keeps up to max bytes written to it and notes more.
type capped struct {
	b    bytes.Buffer
	max  int
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if c.b.Len()+len(p) > c.max {
		c.over = true
		return 0, errors.New("output too long")
	}
	return c.b.Write(p)
}

// hlsStart is EnableHLS's start of a raw-only session's encoder: done is
// closed once it has written its first segments, or failed (err).
type hlsStart struct {
	done chan struct{}
	err  error
}

// EnableHLS gives a live session started RawOnly its encoder, if it has
// none yet, and waits (as long as ctx allows) until its HLS is written:
// a viewer of the usual player joined, or the new player fell back. The
// encoder needs a conversion slot (ErrCapacity without one, the session
// carrying on raw-only); the pipeline restarts with it, so the raw
// playlist starts over too (the new player rejoins). Viewers asking at
// once share one start.
func (s *Session) EnableHLS(ctx context.Context) error {
	if s.live == nil {
		return nil
	}
	m := s.m
	s.mu.Lock()
	switch {
	case s.stopped:
		s.mu.Unlock()
		return ErrNotFound
	case s.encoding && s.hlsStart == nil:
		s.mu.Unlock()
		return nil
	}
	st := s.hlsStart
	if st == nil {
		st = &hlsStart{done: make(chan struct{})}
		s.hlsStart = st
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			st.err = s.startHLS()
			s.mu.Lock()
			s.hlsStart = nil
			s.mu.Unlock()
			close(st.done)
		}()
	}
	s.mu.Unlock()
	select {
	case <-st.done:
		return st.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// needsEncoder reports whether s is a live session with no encoder yet,
// or one still starting.
func (s *Session) needsEncoder() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.live != nil && (!s.encoding || s.hlsStart != nil)
}

// startHLS admits the session's encoder, restarts its pipeline with it
// and waits for the first segments; a failure after the restart stops
// the session, as a live start's failure does.
func (s *Session) startHLS() error {
	m := s.m
	if err := m.admitEncoder(s); err != nil {
		return err
	}
	s.seekMu.Lock()
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		s.seekMu.Unlock()
		return ErrNotFound
	}
	s.busy++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy--
		s.lastAccess = time.Now()
		s.mu.Unlock()
	}()
	r, err := s.startRun(0)
	s.seekMu.Unlock()
	if err == nil {
		m.log.Info("playback: live encoder started for HLS", "session", s.id, "run", r.n)
		err = s.waitReady(context.Background(), r, m.c.StartTimeout)
		// A run that failed in Vulkan, or whose probe ended before the
		// video's parameters, is replaced by its waiter (restartLive) or
		// here, whichever comes first: wait for that one.
		if err != nil && s.retryable(r) {
			_, err = s.retryRun(context.Background(), r, 0, m.c.StartTimeout)
		} else if cur := s.current(); err != nil && cur != nil && cur != r && !cur.rawOnly {
			err = s.waitReady(context.Background(), cur, m.c.StartTimeout)
		}
	}
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrClosed):
		return err
	case err != nil:
		m.log.Error("playback: live encoder didn't start", "session", s.id, "err", s.redactor.Text(err.Error()))
		s.Stop()
		return err
	}
	return nil
}

// admitEncoder takes a conversion slot for s's encoder, under the same
// limit as admit, and marks s as encoding.
func (m *Manager) admitEncoder(s *Session) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ErrClosed
	}
	var yielded *Background
	if s.decision.encodesVideo() && m.maxTranscodes > 0 {
		transcodes := m.transcodesLocked(s)
		if transcodes+len(m.background) >= m.maxTranscodes {
			if transcodes < m.maxTranscodes {
				yielded = m.yieldBackgroundLocked()
			}
			if yielded == nil {
				m.mu.Unlock()
				return ErrCapacity
			}
		}
	}
	s.mu.Lock()
	s.encoding = true
	s.mu.Unlock()
	m.mu.Unlock()
	m.waitYielded(yielded)
	return nil
}
