package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
)

// The download worker, on the leading server: it makes each queued copy
// in turn (one at a time), and sweeps the copies' files and the expired
// downloads.
//
// A copy is made the way a play converts: the member's own view of the
// title is opened (so their access is checked again), probed through the
// relay, decided against downloadProfile, and FFmpeg writes HLS with the
// playback encoder (NVENC and GPU tone mapping where the server has
// them). Each segment is uploaded to storage once FFmpeg has finished it
// and deleted from scratch space; FFmpeg is paused while too many wait
// (runDownload), so the disk holds a few minutes of the copy, not the
// film. A copy that converts the video holds a conversion slot
// (playback.Manager.StartBackground) and gives it up to any play that
// needs one: the copy then starts over when a slot is free.

// Worker timings.
var (
	// downloadPoll is how often a running copy's new segments are
	// uploaded and its progress written.
	downloadPoll = 2 * time.Second
	// downloadTick is how often the worker looks for queued copies with
	// nothing waking it (a slot came free, another server queued one).
	downloadTick = time.Minute
	// downloadSweepEvery is how often files and expired downloads are swept.
	downloadSweepEvery = 10 * time.Minute
	// downloadProbeTimeout bounds a copy's probe.
	downloadProbeTimeout = 2 * time.Minute
	// downloadPartialKeep is how long a copy's files being written are
	// kept should the server stop before it finishes.
	downloadPartialKeep = 48 * time.Hour
	// downloadExpiredKeep is how long a download whose device copy has
	// expired is remembered.
	downloadExpiredKeep = 7 * 24 * time.Hour
)

// downloadSegment is a copy's segment length.
const downloadSegment = 6 * time.Second

// downloadBitrate caps a converted copy's video, by height.
var downloadBitrate = map[int]int64{720: 3_000_000, 1080: 6_000_000}

// downloadProfile is what a copy is made for: the iPhone's and iPad's own
// player, H.264 (8-bit, at most level 4.2) and stereo AAC in fMP4 HLS, at
// most height lines and downloadBitrate.
func downloadProfile(height int) playback.DeviceProfile {
	return playback.DeviceProfile{
		Name:       "offline download",
		Containers: []string{"hls"},
		Video:      []playback.VideoSupport{{Codec: "h264", MaxLevel: 42, MaxBitDepth: 8}},
		Audio:      []playback.AudioSupport{{Codec: "aac", MaxChannels: 2}},
		HLS:        true,
		FMP4:       true,
		MaxBitrate: downloadBitrate[height],
		MaxHeight:  height,
	}
}

// downloadDecision is how m is made into a copy of height lines: always
// through FFmpeg (never the source file as it is), copying what already
// fits the profile, without subtitles (a copy carries picture and sound).
func downloadDecision(m playback.MediaInfo, height int) (playback.Decision, error) {
	d, err := playback.Decide(m, false, downloadProfile(height), playback.DecideOptions{MaxHeight: height})
	if err != nil {
		return d, err
	}
	if d.Method == playback.Direct {
		d.Method = playback.Remux
	}
	d.Subtitles = nil
	d.Video.Burn = false
	return d, nil
}

// errNoSlot: every conversion slot is taken; the copy waits.
var errNoSlot = errors.New("no conversion slot")

// jobError is a copy that failed: permanent ones aren't tried again.
type jobError struct {
	msg       string
	permanent bool
}

func (e *jobError) Error() string { return e.msg }

// RunDownloads runs the download worker until ctx ends. Run it on the
// leading server only (store.Cluster.Lead).
func (s *Service) RunDownloads(ctx context.Context) {
	if !s.downloadsAvailable() {
		return
	}
	s.log.Info("downloads: worker running", "storage", s.dl.storage.Kind())
	term := s.cluster.Term()
	tick := time.NewTicker(downloadTick)
	defer tick.Stop()
	var swept time.Time
	for {
		// The worker runs one copy at a time. A preparing row here is
		// left over from a restart or a failed requeue. Retry on every pass.
		if err := s.resetDownloads(ctx, term); err != nil {
			if ctx.Err() != nil || errors.Is(err, store.ErrFenced) {
				return
			}
			s.log.Warn("downloads: resetting unfinished copies failed", "err", err)
		} else {
			if time.Since(swept) >= downloadSweepEvery {
				s.sweepDownloads(ctx)
				swept = time.Now()
			}
			for ctx.Err() == nil && s.nextDownload(ctx) {
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-s.dl.wake:
		case <-tick.C:
		}
	}
}

func (s *Service) resetDownloads(ctx context.Context, term store.Term) error {
	return s.st.Tx(ctx, func(tx *sql.Tx) error {
		if err := term.Check(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE download_files SET delete_at=? WHERE prefix IN
 (SELECT files_prefix FROM downloads WHERE state=? AND files_prefix<>'')`, time.Now().Unix(), downloadPreparing); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE downloads SET state=?,progress=0,files_prefix='' WHERE state=?`, downloadQueued, downloadPreparing)
		return err
	})
}

// nextDownload makes the oldest queued copy, if downloads are on: true
// when it is worth looking for another one straight away.
func (s *Service) nextDownload(ctx context.Context) bool {
	set, err := s.downloadSettings(ctx)
	if err != nil || !set.Enabled {
		return false
	}
	rows, err := s.downloadRows(ctx, `WHERE d.state = ? AND d.attempts < ? ORDER BY d.attempts, d.created_at, d.id LIMIT 1`,
		downloadQueued, maxDownloadAttempts)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("downloads: listing the queue failed", "err", err)
		}
		return false
	}
	if len(rows) == 0 {
		return false
	}
	x := rows[0]
	err = s.makeDownload(ctx, &x, set)
	switch {
	case err == nil:
		return true
	case errors.Is(err, errNoSlot):
		return false
	case errors.Is(err, errSuperseded):
		// Deleted, or asked again under another run: nothing of this run's to keep.
		return true
	case errors.Is(err, errRefused):
		// Downloads turned off, or the member no longer allowed, mid-copy.
		s.requeueDownload(context.WithoutCancel(ctx), x, false, false, "")
		return false
	case errors.Is(err, playback.ErrYielded):
		s.log.Info("downloads: copy paused for a play; it starts over later", "download", x.id)
		s.requeueDownload(context.WithoutCancel(ctx), x, false, false, "")
		return false
	case ctx.Err() != nil:
		// The server is stopping or lost the lead: the next leader starts it over.
		s.requeueDownload(context.WithoutCancel(ctx), x, false, false, "")
		return false
	}
	var je *jobError
	permanent := errors.As(err, &je) && je.permanent
	s.log.Warn("downloads: copy failed", "download", x.id, "user", x.userID, "permanent", permanent, "err", redactText(err.Error()))
	s.requeueDownload(ctx, x, true, permanent, err.Error())
	// The next try waits for the next tick: a source that is down
	// shouldn't spend every attempt at once.
	return false
}

// errSuperseded ends a run whose copy was deleted or queued again
// meanwhile; errRefused one whose member may no longer save.
var (
	errSuperseded = errors.New("downloads: copy no longer wanted")
	errRefused    = errors.New("downloads: saving is no longer allowed")
)

// requeueDownload puts id back in the queue (or fails it, once it has
// been tried maxDownloadAttempts times), dropping the files written.
func (s *Service) requeueDownload(ctx context.Context, x downloadRow, attempt, permanent bool, msg string) {
	now := time.Now()
	inc := 0
	if attempt {
		inc = 1
	}
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		// Before claiming a prefix only the original queued request can fail.
		// After the claim the prefix uniquely identifies this worker's attempt.
		res, err := tx.ExecContext(ctx, `UPDATE downloads SET
 attempts=attempts+?, state=CASE WHEN ?=1 OR attempts+? >= ? THEN ? ELSE ? END,
 error=?, progress=0, playlist='', files_prefix='', updated_at=?
 WHERE id=? AND height=? AND state=? AND files_prefix=?`,
			inc, permanent, inc, maxDownloadAttempts, downloadFailed, downloadQueued, clip(userMessage(msg), 300), now.Unix(), x.id, x.height, x.state, x.filesPrefix)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 || x.filesPrefix == "" {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE download_files SET delete_at=? WHERE download_id=? AND prefix=?`, now.Unix(), x.id, x.filesPrefix)
		return err
	})
	if err != nil {
		s.log.Warn("downloads: requeue failed", "download", x.id, "err", err)
	}
}

// userMessage is what a member is shown of a failed copy.
func userMessage(msg string) string {
	if msg == "" {
		return ""
	}
	if strings.Contains(msg, "only films and episodes") {
		return msg
	}
	return "the copy couldn't be made; try again later"
}

// downloadUser is the member a copy is for, as their access stands now.
func (s *Service) downloadUser(ctx context.Context, userID, profileID string) (*access, error) {
	var disabled, admin bool
	err := s.st.R.QueryRowContext(ctx, `SELECT u.disabled = 1, `+auth.IsAdminSQL+` FROM users u WHERE u.id = ?`, userID).
		Scan(&disabled, &admin)
	if errors.Is(err, sql.ErrNoRows) || disabled {
		return nil, &jobError{"the member is gone", true}
	}
	if err != nil {
		return nil, err
	}
	return s.accessForProfile(ctx, userID, profileID, admin)
}

// makeDownload makes x's copy and uploads it.
func (s *Service) makeDownload(ctx context.Context, x *downloadRow, set DownloadSettings) error {
	on, allowed, err := s.mayDownload(ctx, x.userID)
	if err != nil {
		return err
	}
	if !on || !allowed {
		return &jobError{"the member may not save for offline", true}
	}
	a, err := s.downloadUser(ctx, x.userID, x.profileID)
	if err != nil {
		return err
	}
	ref, err := source.ParseRef(x.itemRef)
	if err != nil {
		return &jobError{"bad item", true}
	}
	v, ok := a.sources[ref.Source]
	if !ok || !s.kidsAllows(ctx, a, v, ref) {
		return &jobError{"the member no longer sees this title", true}
	}
	_, stream, fail := s.checkDownloadable(ctx, a, v, ref)
	if fail != nil {
		return &jobError{fail.message, fail.code == "not_downloadable" || fail.code == "not_found"}
	}
	client := v.net.streams()
	if stream.Client != nil {
		client = stream.Client
	}
	relayed, token, revoke, err := s.pb.Relay.add(v.id, client, stream)
	if err != nil {
		return &jobError{"the source gave no usable stream", false}
	}
	defer revoke()
	pctx, cancel := context.WithTimeout(ctx, downloadProbeTimeout)
	media, err := s.pb.Prober.Probe(pctx, relayed, token)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &jobError{strings.ReplaceAll(err.Error(), token, "[token]"), errors.Is(err, playback.ErrNoVideo)}
	}
	height := min(x.height, set.MaxHeight)
	d, err := downloadDecision(media, height)
	if err != nil {
		return &jobError{"this title can't be converted: " + err.Error(), true}
	}
	jctx := ctx
	if d.Video.Action == playback.Encode {
		b, bctx, ok := s.pb.Manager.StartBackground(ctx)
		if !ok {
			return errNoSlot
		}
		defer b.Release()
		jctx = bctx
	}
	now := time.Now()
	prefix := s.newDownloadPrefix(x.id)
	res, err := s.st.W.ExecContext(ctx, `UPDATE downloads SET state = ?, progress = 0, error = '', files_prefix = ?,
		updated_at = ? WHERE id = ? AND state = ? AND height = ?`, downloadPreparing, prefix, now.Unix(), x.id, downloadQueued, x.height)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// Deleted or changed meanwhile: asked again at another height
		// while this run probed, it is made at that one next.
		return nil
	}
	x.state, x.filesPrefix = downloadPreparing, prefix
	if _, err := s.st.W.ExecContext(ctx, `INSERT INTO download_files (prefix, download_id, delete_at) VALUES (?, ?, ?)`,
		prefix, x.id, now.Add(downloadPartialKeep).Unix()); err != nil {
		return err
	}
	s.log.Info("downloads: making a copy", "download", x.id, "user", x.userID, "source", v.id, "item", x.itemRef,
		"height", height, "media", mediaSummary(media, d))
	out, err := s.runDownload(jctx, x.id, x.userID, prefix, playback.Job{Stream: relayed, Media: media, Decision: d,
		SegmentDuration: downloadSegment}, token)
	if err != nil {
		if cause := context.Cause(jctx); errors.Is(cause, playback.ErrYielded) {
			return playback.ErrYielded
		}
		return err
	}
	done := time.Now()
	// The files' keep first, with the settings as they are now: a copy is
	// never ready with its files about to go.
	keep := set.KeepDays
	if cur, err := s.downloadSettings(ctx); err == nil {
		keep = cur.KeepDays
	}
	if _, err := s.st.W.ExecContext(ctx, `UPDATE download_files SET delete_at = ? WHERE prefix = ?`,
		done.Add(time.Duration(keep)*24*time.Hour).Unix(), prefix); err != nil {
		return err
	}
	// height stays the height asked for (the copy may be smaller): asking
	// again for the same height keeps the copy.
	res, err = s.st.W.ExecContext(ctx, `UPDATE downloads SET state = ?, progress = 1, playlist = ?, bytes = ?, duration_ms = ?,
		ready_at = ?, updated_at = ?, error = '' WHERE id = ? AND files_prefix = ?`,
		downloadReady, out.playlist, out.bytes, out.duration.Milliseconds(), done.Unix(), done.Unix(), x.id, prefix)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil // deleted meanwhile: the sweep takes the files
	}
	s.log.Info("downloads: copy ready", "download", x.id, "bytes", out.bytes, "length", out.duration.Round(time.Second),
		"height", outHeight(media, d, height), "took", done.Sub(now).Round(time.Second))
	return nil
}

// outHeight is the copy's picture height: the source's, or the height it
// was scaled to.
func outHeight(m playback.MediaInfo, d playback.Decision, height int) int {
	if m.Video == nil {
		return height
	}
	if m.Video.Height > 0 && (d.Video.Action == playback.Copy || m.Video.Height < height) {
		return m.Video.Height
	}
	return height
}

// downloadOutput is a finished copy.
type downloadOutput struct {
	playlist string
	bytes    int64
	duration time.Duration
}

// runDownload runs FFmpeg for job in a scratch directory and uploads its
// files under prefix as they are finished.
//
// A GPU converts far faster than most servers upload: FFmpeg can finish
// a film while a tenth of it is up. So uploads go in passes of at most
// downloadPoll, each followed by the progress write (which is how a
// deletion is noticed) and the stall check, until every segment is up,
// also after FFmpeg has exited. FFmpeg is paused while more than
// downloadBacklog finished segments wait for upload, so the scratch disk
// holds a few minutes of the copy, not the film.
func (s *Service) runDownload(ctx context.Context, downloadID, userID, prefix string, job playback.Job, token string) (downloadOutput, error) {
	m := s.pb.Manager
	args, err := m.Encoder().Args(job)
	if err != nil {
		return downloadOutput{}, &jobError{err.Error(), true}
	}
	dir := filepath.Join(m.WorkDir(), "download-"+downloadID)
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return downloadOutput{}, err
	}
	defer os.RemoveAll(dir)
	files := playback.FilesFor(job.Run)
	up := &downloadUploader{s: s, dir: dir, prefix: prefix, files: files, uploaded: map[string]bool{}}
	stderr := &tailWriter{n: 64 << 10}
	// Stopped through its context, so FFmpeg that ignores SIGTERM is killed after the grace.
	rctx, stop := context.WithCancel(ctx)
	defer stop()
	cmd := m.BackgroundCommand(rctx, args, dir)
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return downloadOutput{}, err
	}
	up.proc = cmd.Process
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	// halt stops FFmpeg (continuing it first if paused) and waits for it.
	running := true
	halt := func() {
		if running {
			up.resume()
			stop()
			<-exited
			running = false
		}
	}
	defer halt()
	ffmpegTail := func() string {
		return strings.ReplaceAll(strings.TrimSpace(tail(stderr.String(), 5)), token, "[token]")
	}
	tick := time.NewTicker(downloadPoll)
	defer tick.Stop()
	total := job.Media.Duration
	recheck := time.Now()
	lastWork := time.Now()
	behind := false // the last pass ran out of time with segments still to upload
	// exit takes FFmpeg's end: an error unless it finished.
	exit := func(runErr error) error {
		running = false
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if runErr != nil {
			return &jobError{fmt.Sprintf("ffmpeg: %v: %s", runErr, ffmpegTail()), false}
		}
		s.log.Info("downloads: conversion finished", "download", downloadID, "uploaded", len(up.order), "waiting", up.pending)
		return nil
	}
	for {
		// Behind on uploads, the next pass starts at once.
		switch {
		case running && behind:
			select {
			case runErr := <-exited:
				if err := exit(runErr); err != nil {
					return downloadOutput{}, err
				}
			default:
			}
		case running:
			select {
			case runErr := <-exited:
				if err := exit(runErr); err != nil {
					return downloadOutput{}, err
				}
			case <-tick.C:
			}
		case !behind:
			select {
			case <-ctx.Done():
			case <-tick.C:
			}
		}
		if ctx.Err() != nil {
			return downloadOutput{}, ctx.Err()
		}
		worked, more, err := up.pass(ctx, time.Now().Add(downloadPoll), !running)
		if err != nil {
			return downloadOutput{}, err
		}
		behind = more
		if !s.downloadProgress(ctx, downloadID, prefix, up.length, total) {
			// Deleted or asked again meanwhile.
			return downloadOutput{}, errSuperseded
		}
		if time.Since(recheck) >= downloadRecheck {
			recheck = time.Now()
			if !s.stillMayDownload(ctx, userID) {
				return downloadOutput{}, errRefused
			}
		}
		if !running && !more {
			break
		}
		if worked {
			lastWork = time.Now()
		} else if since := time.Since(lastWork); since >= downloadStall {
			// Neither FFmpeg nor the uploads moved: a hung conversion or
			// source read. Fail the attempt, so the member sees it.
			return downloadOutput{}, &jobError{fmt.Sprintf("ffmpeg stalled: no new segment in %v: %s",
				since.Round(time.Second), ffmpegTail()), false}
		}
	}
	if !up.ended || len(up.order) == 0 {
		return downloadOutput{}, &jobError{"ffmpeg wrote no complete playlist", false}
	}
	return downloadOutput{playlist: up.vodPlaylist(), bytes: up.bytes, duration: up.length}, nil
}

// Upload and stall limits.
var (
	// downloadRecheck is how often a running copy checks that its
	// member may still save.
	downloadRecheck = 30 * time.Second
	// downloadStall fails a copy whose FFmpeg has written no segment and
	// whose uploads have not moved for this long.
	downloadStall = 5 * time.Minute
	// downloadPutTimeout bounds one segment's upload.
	downloadPutTimeout = 2 * time.Minute
	// downloadBacklog is how many finished segments may wait for upload
	// before FFmpeg is paused; it continues at half as many.
	downloadBacklog = 30
)

// stillMayDownload reports whether userID may still save for offline: a
// failed read keeps the copy going.
func (s *Service) stillMayDownload(ctx context.Context, userID string) bool {
	var disabled bool
	if err := s.st.R.QueryRowContext(ctx, `SELECT disabled = 1 FROM users WHERE id = ?`, userID).Scan(&disabled); err == nil && disabled {
		return false
	} else if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	on, allowed, err := s.mayDownload(ctx, userID)
	return err != nil || (on && allowed)
}

// downloadProgress writes a running copy's progress: false when the copy
// is no longer wanted (deleted, or queued again under another prefix).
func (s *Service) downloadProgress(ctx context.Context, downloadID, prefix string, done, total time.Duration) bool {
	p := 0.0
	if total > 0 {
		p = min(float64(done)/float64(total), 0.99)
	}
	res, err := s.st.W.ExecContext(ctx, `UPDATE downloads SET progress = ?, updated_at = ? WHERE id = ? AND files_prefix = ?`,
		p, time.Now().Unix(), downloadID, prefix)
	if err != nil {
		return ctx.Err() == nil // a failed write isn't a deletion
	}
	n, _ := res.RowsAffected()
	return n > 0
}

// downloadUploader uploads the files FFmpeg finishes in dir.
type downloadUploader struct {
	s        *Service
	dir      string
	prefix   string
	files    playback.Files
	uploaded map[string]bool
	order    []string
	lengths  map[string]time.Duration
	header   []string
	length   time.Duration
	bytes    int64
	ended    bool
	initDone bool
	// listed is how many segments FFmpeg's playlist named when last
	// read, pending how many of them weren't up yet, seen how many the
	// stall check has counted.
	listed  int
	pending int
	seen    int
	// proc is FFmpeg, paused while too many segments wait.
	proc   *os.Process
	paused bool
}

// pass uploads the segments FFmpeg's playlist lists that aren't up yet
// (the init segment first), until deadline; final is a pass after FFmpeg
// exited. The playlist is read again before each upload, so FFmpeg is
// paused as soon as it is too far ahead. worked is whether FFmpeg named a
// new segment or one was uploaded; more whether segments are left to
// upload.
func (u *downloadUploader) pass(ctx context.Context, deadline time.Time, final bool) (worked, more bool, err error) {
	for first := true; ; first = false {
		next, err := u.read(final)
		if err != nil {
			return worked, false, err
		}
		if u.listed > u.seen {
			u.seen, worked = u.listed, true
		}
		u.throttle()
		if next == "" {
			return worked, false, nil
		}
		if !first && time.Now().After(deadline) {
			return worked, true, nil
		}
		if !u.initDone {
			if err := u.put(ctx, u.files.Init, "video/mp4"); err != nil {
				return worked, true, err
			}
			u.initDone = true
		}
		if err := u.put(ctx, next, "video/iso.segment"); err != nil {
			return worked, true, err
		}
		u.uploaded[next] = true
		u.order = append(u.order, next)
		u.length += u.lengths[next]
		worked = true
	}
}

// read reads FFmpeg's playlist: the first segment it lists that isn't up
// yet, or "" when every listed one is.
func (u *downloadUploader) read(final bool) (string, error) {
	raw, err := os.ReadFile(filepath.Join(u.dir, u.files.Playlist))
	if errors.Is(err, os.ErrNotExist) {
		if final {
			return "", &jobError{"ffmpeg wrote no playlist", false}
		}
		return "", nil
	}
	if err != nil {
		return "", err
	}
	segs, lengths, header, ended := parseMediaPlaylist(string(raw))
	u.lengths, u.header, u.ended = lengths, header, ended
	u.listed = len(segs)
	u.pending = 0
	next := ""
	for _, name := range segs {
		if !u.uploaded[name] {
			if next == "" {
				next = name
			}
			u.pending++
		}
	}
	return next, nil
}

// throttle pauses FFmpeg once downloadBacklog segments wait for upload,
// and continues it once half as many do.
func (u *downloadUploader) throttle() {
	switch {
	case !u.paused && u.pending >= downloadBacklog:
		if playback.PauseGroup(u.proc) == nil {
			u.paused = true
		}
	case u.paused && u.pending <= downloadBacklog/2:
		u.resume()
	}
}

// resume continues a paused FFmpeg.
func (u *downloadUploader) resume() {
	if u.paused {
		_ = playback.ResumeGroup(u.proc)
		u.paused = false
	}
}

// put uploads one file and deletes it from scratch space.
func (u *downloadUploader) put(ctx context.Context, name, contentType string) error {
	if name == "" || strings.ContainsAny(name, "/\\") || strings.HasPrefix(name, ".") {
		return &jobError{"ffmpeg named an unexpected file", false}
	}
	p := filepath.Join(u.dir, name)
	body, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	pctx, cancel := context.WithTimeout(ctx, downloadPutTimeout)
	err = u.s.dl.storage.Put(pctx, u.prefix+name, body, contentType)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &jobError{"uploading the copy failed: " + err.Error(), false}
	}
	u.bytes += int64(len(body))
	_ = os.Remove(p)
	return nil
}

// vodPlaylist is the finished copy's playlist: a VOD playlist of the
// segments uploaded, with names relative to the copy's prefix.
func (u *downloadUploader) vodPlaylist() string {
	var b strings.Builder
	target := time.Duration(0)
	for _, n := range u.order {
		target = max(target, u.lengths[n])
	}
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:7\n")
	fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:%d\n", int((target+time.Second-1)/time.Second))
	b.WriteString("#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-INDEPENDENT-SEGMENTS\n")
	fmt.Fprintf(&b, "#EXT-X-MAP:URI=\"%s\"\n", u.files.Init)
	for _, n := range u.order {
		fmt.Fprintf(&b, "#EXTINF:%.6f,\n%s\n", u.lengths[n].Seconds(), n)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}

// parseMediaPlaylist reads FFmpeg's media playlist: its segments in order,
// their lengths, the header tags, and whether it has ended.
func parseMediaPlaylist(pl string) (segs []string, lengths map[string]time.Duration, header []string, ended bool) {
	lengths = map[string]time.Duration{}
	var next time.Duration
	for line := range strings.SplitSeq(pl, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case strings.HasPrefix(line, "#EXTINF:"):
			v, _, _ := strings.Cut(strings.TrimPrefix(line, "#EXTINF:"), ",")
			var sec float64
			if _, err := fmt.Sscanf(v, "%g", &sec); err == nil && sec > 0 {
				next = time.Duration(sec * float64(time.Second))
			}
		case line == "#EXT-X-ENDLIST":
			ended = true
		case strings.HasPrefix(line, "#"):
			if len(segs) == 0 {
				header = append(header, line)
			}
		default:
			segs = append(segs, line)
			lengths[line] = next
			next = 0
		}
	}
	return segs, lengths, header, ended
}

// tailWriter keeps the last n bytes written to it: FFmpeg's fatal error
// comes last.
type tailWriter struct {
	mu  sync.Mutex
	buf []byte
	n   int
}

func (t *tailWriter) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.n; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	return len(p), nil
}

func (t *tailWriter) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// tail is the last n lines of s.
func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// sweepDownloads deletes the files of copies no longer kept (their time
// is up, their download is gone, or a later run replaced them), and
// forgets downloads whose device copy expired a while ago.
func (s *Service) sweepDownloads(ctx context.Context) {
	now := time.Now()
	if _, err := s.st.W.ExecContext(ctx, `DELETE FROM downloads WHERE expires_at < ?`,
		now.Add(-downloadExpiredKeep).Unix()); err != nil && ctx.Err() == nil {
		s.log.Warn("downloads: forgetting expired downloads failed", "err", err)
	}
	rows, err := s.st.R.QueryContext(ctx, `SELECT f.prefix FROM download_files f
		WHERE f.delete_at <= ? OR NOT EXISTS (SELECT 1 FROM downloads d WHERE d.id = f.download_id)
		OR NOT EXISTS (SELECT 1 FROM downloads d WHERE d.id = f.download_id AND d.files_prefix = f.prefix)
		LIMIT 500`, now.Unix())
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("downloads: listing files to delete failed", "err", err)
		}
		return
	}
	var prefixes []string
	for rows.Next() {
		var p string
		if rows.Scan(&p) == nil {
			prefixes = append(prefixes, p)
		}
	}
	rows.Close()
	for _, p := range prefixes {
		if !strings.HasPrefix(p, s.dl.prefix+"downloads/") {
			continue // never anything outside the downloads' own keys
		}
		n, err := s.dl.storage.DeletePrefix(ctx, p)
		if err != nil {
			s.log.Warn("downloads: deleting a copy's files failed", "prefix", p, "err", err)
			continue
		}
		if _, err := s.st.W.ExecContext(ctx, `DELETE FROM download_files WHERE prefix = ?`, p); err != nil {
			s.log.Warn("downloads: forgetting deleted files failed", "prefix", p, "err", err)
			continue
		}
		s.log.Info("downloads: deleted a copy's files", "prefix", p, "files", n)
	}
}
