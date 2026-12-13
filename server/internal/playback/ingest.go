package playback

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Live restarts when the source's timestamps jump: at most
// liveRestartLimit in liveRestartWindow, the second at least 5 seconds
// after the first and later ones 15 (playback_policy.LiveRecoveryPolicy).
// With the budget spent a jump is only logged and the pipeline carries
// on.
const (
	liveRestartLimit  = 3
	liveRestartWindow = 5 * time.Minute
)

// sinkQueue is how many reads of the ingest's output a pipe to the
// encoder may fall behind the other before the copy waits for it.
const sinkQueue = 1024

// ingestFlowing is how much of the ingest's output is logged as flowing.
const ingestFlowing = 1 << 20

// liveIngest is a live run's ingest FFmpeg and the copy of its output to
// the encoder: to its stdin, and with split audio to a second pipe.
type liveIngest struct {
	s      *Session
	r      *run
	cmd    *exec.Cmd
	ctx    context.Context // the ingest's; the raw segmenter runs in it too
	cancel context.CancelFunc
	// out is the ingest's stdout, outW its end of the pipe.
	out, outW *os.File
	// video and audio are the server's ends of the encoder's input
	// pipes, videoR and audioR the encoder's (audio is nil unsplit).
	video, videoR *os.File
	audio, audioR *os.File
	done          chan struct{} // closed once the ingest exited and the copy ended
	// seam is the jump that restarted the pipeline into this run, if one
	// did (Session.seam).
	seam *clockSeam
	err  error // the ingest's exit; read after done

	// The raw segmenter (raw.go), if a viewer asked for the raw ingest:
	// it gets a copy of what the encoder gets, without ever holding the
	// encoder up. rawGen counts the segmenters started; copyEnded is set
	// once the copy has ended, after which none starts.
	rawMu     sync.Mutex
	raw       *rawSegmenter
	rawGen    int
	rawAll    []*rawSegmenter // every one started, for finish to wait on
	copyEnded bool
	// outBegan is set once the ingest's output began: a segmenter
	// started before that reads the copy from its start (RawArgs).
	outBegan bool

	// outs are the encoders of the channel's rungs (ladder.go): each gets
	// a copy of what the session's own encoder gets, and one that falls a
	// whole queue behind is cut off rather than holding the copy up.
	// Under rawMu, as copyEnded is.
	outs []*rungFeed
}

// rungFeed is one rung encoder's input from the ingest: its video pipe
// and, split, its audio pipe.
type rungFeed struct {
	sinks []*pipeSink
	// cut is closed once the feed ended: the copy ended or the encoder
	// fell behind (behind is then set). The encoder sees its pipes close.
	cut    chan struct{}
	behind atomic.Bool
	// waiting is set until the feed has begun: at the stream's next video
	// keyframe (keyframeScan), or after rungJoinWait if none is marked.
	// since is when it was attached. Both under the ingest's rawMu.
	waiting bool
	since   time.Time
	// trim starts the audio pipe (split) near the keyframe it joined at
	// (audioTrim); nil once done, or with no audio pipe.
	trim *audioTrim
}

// rungJoinWait is how long a rung's feed waits for a marked keyframe
// before it begins wherever the stream is (a variable for tests).
var rungJoinWait = 10 * time.Second

// newLiveIngest prepares run r's ingest and connects enc, the encoder
// (not yet started), to its pipes; a raw-only run has none (nil). Nothing
// runs until start.
func (s *Session) newLiveIngest(ctx context.Context, r *run, enc *exec.Cmd, args []string, split bool) (*liveIngest, error) {
	g := &liveIngest{s: s, r: r, done: make(chan struct{})}
	s.mu.Lock()
	g.seam, s.seam = s.seam, nil
	s.mu.Unlock()
	var err error
	pipe := func(rd, wr **os.File) {
		if err == nil {
			*rd, *wr, err = os.Pipe()
		}
	}
	pipe(&g.out, &g.outW)
	if enc != nil {
		pipe(&g.videoR, &g.video)
	}
	if split {
		pipe(&g.audioR, &g.audio)
	}
	if err != nil {
		g.discard()
		return nil, err
	}
	ictx, cancel := context.WithCancel(ctx)
	g.ctx, g.cancel = ictx, cancel
	m := s.m
	g.cmd = command(ictx, m.c.FFmpeg, args, m.c.Env, s.dir, m.c.StopGrace)
	// The ingest only copies to a pipe and has nothing to finish, so it is
	// killed outright. FFmpeg blocked on a source that went silent reads on
	// through a first SIGTERM (it breaks off its I/O only at a second), which
	// held every restart after a silence for the whole grace.
	cmd := g.cmd
	cmd.Cancel = func() error {
		killGroup(cmd.Process)
		return nil
	}
	g.cmd.Stdout = g.outW
	g.cmd.Stderr = r.stderr
	if enc == nil {
		// A raw-only run: the output goes to the raw segmenter alone.
		return g, nil
	}
	enc.Stdin = g.videoR
	if split {
		enc.ExtraFiles = []*os.File{g.audioR} // file descriptor 3: LiveAudioInput
	}
	return g, nil
}

// discard closes everything of an ingest that never started. It may be
// called on nil.
func (g *liveIngest) discard() {
	if g == nil {
		return
	}
	if g.cancel != nil {
		g.cancel()
	}
	for _, f := range []*os.File{g.out, g.outW, g.video, g.videoR, g.audio, g.audioR} {
		if f != nil {
			f.Close()
		}
	}
}

// start runs the ingest once the encoder has started (it holds its ends
// of the pipes, so the server's copies are closed). On an error the
// encoder's inputs are closed and it ends. It may be called on nil.
func (g *liveIngest) start() error {
	if g == nil {
		return nil
	}
	if g.videoR != nil {
		g.videoR.Close()
	}
	if g.audioR != nil {
		g.audioR.Close()
	}
	g.videoR, g.audioR = nil, nil
	if err := g.cmd.Start(); err != nil {
		g.discard()
		return err
	}
	g.outW.Close()
	g.outW = nil
	waited := make(chan struct{})
	go func() {
		g.err = wait(g.cmd)
		close(waited)
	}()
	go func() {
		g.copy()
		<-waited
		close(g.done)
	}()
	return nil
}

// finish stops the ingest, if it still runs, and waits for it, the copy
// and any raw segmenter; it returns the ingest's exit.
func (g *liveIngest) finish() error {
	g.cancel()
	<-g.done
	g.rawMu.Lock()
	all := g.rawAll
	g.rawMu.Unlock()
	for _, k := range all {
		<-k.done
	}
	return g.err
}

// copy passes the ingest's output to the encoder's pipes until the
// ingest ends, reading the video timestamps on the way. Each pipe drains
// on its own goroutine, so FFmpeg pausing one input never holds up the
// other (fast_start.feed_encoder).
func (g *liveIngest) copy() {
	var sinks []*pipeSink
	if g.video != nil {
		sinks = append(sinks, newPipeSink(g.video))
	}
	if g.audio != nil {
		sinks = append(sinks, newPipeSink(g.audio))
	}
	g.video, g.audio = nil, nil
	var w ptsWatch
	kf := newKeyframeScan()
	// A run restarted for a jump skips the source's replay of the old
	// clock (seamGate).
	var gate *seamGate
	if g.seam != nil {
		gate = newSeamGate(*g.seam)
	}
	var restarting atomic.Bool
	// waitingSince is when the pending read of the ingest's output began,
	// in Unix nanoseconds, once its output has begun; 0 between reads.
	// Only the source can keep that read waiting: the ingest copies.
	var waitingSince atomic.Int64
	watched := make(chan struct{})
	defer close(watched)
	go g.watchSilence(&waitingSince, &restarting, watched)
	// When the ingest's output began and passed ingestFlowing, in the
	// log: a slow channel start is the source's (nothing arrives), the
	// ingest's probe, or the encoder's, and these tell them apart.
	began, total, flowing := time.Now(), 0, false
	for {
		buf := make([]byte, 64<<10)
		if total > 0 {
			waitingSince.Store(time.Now().UnixNano())
		}
		n, err := g.out.Read(buf)
		waitingSince.Store(0)
		if n > 0 {
			if total == 0 {
				g.rawMu.Lock()
				g.outBegan = true
				g.rawMu.Unlock()
				g.s.m.log.Info("playback: ingest output began", "session", g.s.id, "run", g.r.n,
					"after", time.Since(began).Round(time.Millisecond))
			}
			if total += n; !flowing && total >= ingestFlowing {
				flowing = true
				g.s.m.log.Info("playback: ingest output flowing", "session", g.s.id, "run", g.r.n,
					"bytes", total, "after", time.Since(began).Round(time.Millisecond))
			}
			b := buf[:n]
			if gate != nil {
				if b = gate.pass(b, time.Now()); gate.open {
					g.s.m.log.Info("playback: live restart is past the jump", "session", g.s.id, "run", g.r.n,
						"skipped_replay", gate.dropped, "after", time.Since(began).Round(time.Millisecond))
					gate = nil
				}
			}
			if !restarting.Load() && len(b) > 0 {
				w.feed(b, func(d time.Duration, to int64) {
					if !restarting.Load() && g.s.sourceJumped(g.r, d, clockSeam{old: w.last, new: to}) {
						restarting.Store(true)
					}
				})
			}
			if len(b) > 0 {
				for _, k := range sinks {
					k.ch <- b
				}
				g.feedRaw(b)
				g.feedRungs(b, kf.scan(b))
			}
		}
		if err != nil {
			break
		}
	}
	g.endRaw()
	g.endRungs()
	g.out.Close()
	for _, k := range sinks {
		close(k.ch)
		<-k.done
	}
}

// watchSilence restarts the pipeline once the ingest's output has been
// silent for Config.LiveSilence (see waitingSince in copy), until done is
// closed. With the restart budget spent it says so once per silence and
// tries again as the budget allows.
func (g *liveIngest) watchSilence(waitingSince *atomic.Int64, restarting *atomic.Bool, done <-chan struct{}) {
	limit := g.s.m.c.LiveSilence
	tick := time.NewTicker(min(time.Second, limit/4))
	defer tick.Stop()
	warned := int64(0)
	for {
		select {
		case <-done:
			return
		case <-g.ctx.Done():
			return
		case <-tick.C:
		}
		since := waitingSince.Load()
		if since == 0 || restarting.Load() {
			continue
		}
		silent := time.Since(time.Unix(0, since))
		if silent < limit {
			continue
		}
		if g.s.sourceSilent(g.r, silent, warned != since) {
			restarting.Store(true)
			return
		}
		warned = since
	}
}

// attachRung connects a rung's encoder cmd (not yet started) to the
// ingest's output: its stdin and, with split, file descriptor 3 (as
// newLiveIngest connects the session's own encoder). Call commit once cmd
// has started, or abort if it didn't; until commit nothing is fed. The
// encoder joins the channel where it is, part way into a GOP: its input
// probes longer (Job.Joined).
func (g *liveIngest) attachRung(cmd *exec.Cmd, split bool) (commit func() (*rungFeed, error), abort func(), err error) {
	var ends []*os.File // the encoder's, closed once it holds them
	var ours []*os.File
	closeAll := func() {
		for _, f := range append(ends, ours...) {
			f.Close()
		}
	}
	n := 1
	if split {
		n = 2
	}
	for range n {
		rd, wr, err := os.Pipe()
		if err != nil {
			closeAll()
			return nil, nil, err
		}
		ends, ours = append(ends, rd), append(ours, wr)
	}
	cmd.Stdin = ends[0]
	if split {
		cmd.ExtraFiles = []*os.File{ends[1]}
	}
	abort = closeAll
	commit = func() (*rungFeed, error) {
		for _, f := range ends {
			f.Close()
		}
		f := &rungFeed{cut: make(chan struct{}), waiting: true, since: time.Now()}
		for _, w := range ours {
			f.sinks = append(f.sinks, newPipeSink(w))
		}
		g.rawMu.Lock()
		defer g.rawMu.Unlock()
		if g.copyEnded {
			f.end()
			return nil, ErrNotFound
		}
		g.outs = append(g.outs, f)
		return f, nil
	}
	return commit, abort, nil
}

// end closes the feed's pipes, once their queues are written. Under the
// ingest's rawMu, or before the feed is shared.
func (f *rungFeed) end() {
	select {
	case <-f.cut:
		return
	default:
	}
	for _, k := range f.sinks {
		close(k.ch)
	}
	close(f.cut)
}

// feedRungs gives each rung encoder a read of the ingest's output. One
// whose queue is full is cut off: its encoder ends and its session with
// it (the viewers start the channel again), but the channel goes on.
func (g *liveIngest) feedRungs(b, join []byte) {
	g.rawMu.Lock()
	defer g.rawMu.Unlock()
	kept := g.outs[:0]
	for _, f := range g.outs {
		send := b
		if f.waiting {
			// A feed begins at a keyframe, led by the PAT and PMT (join),
			// as the session's own encoder's does at the ingest's start.
			switch {
			case join != nil:
				send = join
				if len(f.sinks) > 1 {
					f.trim = newAudioTrim(join)
				}
			case time.Since(f.since) >= rungJoinWait:
				g.s.m.log.Warn("playback: no keyframe marked in the channel, a rung joins it where it is",
					"session", g.s.id, "run", g.r.n)
			default:
				kept = append(kept, f)
				continue
			}
			f.waiting = false
		}
		full := false
		for _, k := range f.sinks {
			if len(k.ch) == cap(k.ch) {
				full = true
			}
		}
		if full {
			f.behind.Store(true)
			f.end()
			g.s.m.log.Warn("playback: a rung's encoder fell behind the channel, stopping it", "session", g.s.id, "run", g.r.n)
			continue
		}
		for i, k := range f.sinks {
			b := send
			if i == 1 && f.trim != nil {
				b = f.trim.trim(send)
				if f.trim.done {
					f.trim = nil
				}
			}
			k.ch <- b
		}
		kept = append(kept, f)
	}
	clear(g.outs[len(kept):])
	g.outs = kept
}

// endRungs ends every rung encoder's input once the ingest's output ends.
func (g *liveIngest) endRungs() {
	g.rawMu.Lock()
	defer g.rawMu.Unlock()
	for _, f := range g.outs {
		f.end()
	}
	g.outs = nil
}

// detachRung ends rung feed f's input, if it still has one (its encoder
// is stopping).
func (g *liveIngest) detachRung(f *rungFeed) {
	g.rawMu.Lock()
	defer g.rawMu.Unlock()
	f.end()
	g.outs = slices.DeleteFunc(g.outs, func(o *rungFeed) bool { return o == f })
}

// copyDone reports whether the ingest's copy has ended (the ingest exited
// or was stopped): its rungs' inputs have closed with it.
func (g *liveIngest) copyDone() bool {
	g.rawMu.Lock()
	defer g.rawMu.Unlock()
	return g.copyEnded
}

// pipeSink writes what it is sent to f, at f's reader's pace, and closes
// f once its channel is closed. After a write error (the reader is gone)
// it discards the rest.
type pipeSink struct {
	f    *os.File
	ch   chan []byte
	done chan struct{}
}

func newPipeSink(f *os.File) *pipeSink {
	k := &pipeSink{f: f, ch: make(chan []byte, sinkQueue), done: make(chan struct{})}
	go func() {
		defer close(k.done)
		broken := false
		for b := range k.ch {
			if !broken {
				_, err := k.f.Write(b)
				broken = err != nil
			}
		}
		k.f.Close()
	}()
	return k
}

// sourceJumped is called by run r's copy when the source's timestamps
// jump by d, at seam. It restarts the pipeline if the restart budget allows and
// reports whether a restart is under way. Called while r runs, so the
// Manager's wait group is above zero.
func (s *Session) sourceJumped(r *run, d time.Duration, seam clockSeam) bool {
	m := s.m
	m.log.Warn("playback: live source timestamps jumped", "session", s.id, "run", r.n, "jump", d)
	if !s.permitRestart(time.Now()) {
		m.log.Warn("playback: live source jumped but the restart budget is spent", "session", s.id, "run", r.n)
		return false
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		s.restartLiveAt(r, "source timestamps jumped", &seam)
	}()
	return true
}

// sourceSilent is called by run r's copy when the source has sent nothing
// for silent. It restarts the pipeline if the restart budget allows and
// reports whether a restart is under way; warn logs a refusal.
func (s *Session) sourceSilent(r *run, silent time.Duration, warn bool) bool {
	m := s.m
	if !s.permitRestart(time.Now()) {
		if warn {
			m.log.Warn("playback: live source silent but the restart budget is spent", "session", s.id, "run", r.n,
				"silent", silent.Round(time.Second))
		}
		return false
	}
	m.log.Warn("playback: live source silent, reconnecting", "session", s.id, "run", r.n, "silent", silent.Round(time.Second))
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		s.restartLive(r, "source went silent")
	}()
	return true
}

// permitRestart takes a restart from the session's budget, if there is
// one left (playback_policy.LiveRecoveryPolicy.permit_restart).
func (s *Session) permitRestart(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.restarts[:0]
	for _, t := range s.restarts {
		if now.Sub(t) < liveRestartWindow {
			kept = append(kept, t)
		}
	}
	s.restarts = kept
	if len(kept) >= liveRestartLimit {
		return false
	}
	if n := len(kept); n > 0 {
		cooldown := 5 * time.Second
		if n > 1 {
			cooldown = 15 * time.Second
		}
		if now.Sub(kept[n-1]) < cooldown {
			return false
		}
	}
	s.restarts = append(s.restarts, now)
	return true
}

// restartLive replaces run r of a live session with a new run, unless the
// session stopped or r was already replaced; reason is for the log.
func (s *Session) restartLive(r *run, reason string) { s.restartLiveAt(r, reason, nil) }

// restartLiveAt is restartLive for a jump in the source's timestamps at
// seam, if not nil: the new run's ingest skips the source's replay of the
// old clock (seamGate).
func (s *Session) restartLiveAt(r *run, reason string, seam *clockSeam) {
	s.seekMu.Lock()
	defer s.seekMu.Unlock()
	s.mu.Lock()
	if s.stopped || s.run != r {
		s.mu.Unlock()
		return
	}
	s.busy++
	s.seam = seam
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy--
		s.seam = nil
		s.mu.Unlock()
	}()
	nr, err := s.startRun(0)
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrClosed):
	case err != nil:
		s.m.log.Error("playback: live restart failed", "session", s.id, "err", s.redactor.Text(err.Error()))
		s.Stop()
	default:
		s.m.log.Info("playback: live pipeline restarted", "session", s.id, "run", nr.n, "reason", reason)
	}
}

// nextSegment is the number after the last segment the playlist at path
// lists; 0 if it lists none.
func nextSegment(path string) int {
	p, _ := readPlaylist(path)
	if len(p.Segments) == 0 {
		return 0
	}
	sub := segmentName.FindStringSubmatch(filepath.Base(p.Segments[len(p.Segments)-1].Name))
	if sub == nil {
		return 0
	}
	n, _ := strconv.Atoi(sub[2])
	return n + 1
}
