package recorder

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// playlistName is the recording's playlist in the bucket.
const playlistName = "index.m3u8"

// segment is a finished segment waiting for upload.
type segment struct {
	name string
	body []byte
}

// uploader uploads one recording's segments in order, across its FFmpeg
// runs, and lists each in the playlist once it is in the bucket.
type uploader struct {
	r   *Recorder
	id  string
	rec *recording

	q         chan segment
	draining  chan struct{}
	abandoned chan struct{}
	stopped   chan struct{}
	// ctx ends when the uploader is abandoned, cutting an upload short.
	ctx      context.Context
	cancel   context.CancelFunc
	stopOnce sync.Once

	mu      sync.Mutex
	lens    map[string]time.Duration
	lensCh  chan struct{} // closed and replaced when lens grows
	seq     int
	total   int64
	dur     time.Duration
	lastRun int
	skipped bool
	breaks  int
}

func newUploader(r *Recorder, x row, rec *recording) *uploader {
	u := &uploader{r: r, id: x.ID, rec: rec, q: make(chan segment, uploadQueue), draining: make(chan struct{}),
		abandoned: make(chan struct{}), stopped: make(chan struct{}), lens: map[string]time.Duration{},
		lensCh: make(chan struct{}), total: x.Bytes, dur: x.Duration}
	// A resumed recording continues after what it has.
	var last sql.NullString
	var n sql.NullInt64
	_ = r.st.R.QueryRow(`SELECT MAX(seq) + 1, (SELECT name FROM native_segments WHERE recording_id = ? ORDER BY seq DESC LIMIT 1),
		(SELECT COUNT(*) FROM native_segments WHERE recording_id = ? AND discontinuity = 1)
		FROM native_segments WHERE recording_id = ?`, x.ID, x.ID, x.ID).Scan(&n, &last, &u.breaks)
	if n.Valid {
		u.seq = int(n.Int64)
	}
	if last.Valid {
		u.lastRun = runOf(last.String)
	}
	u.ctx, u.cancel = context.WithCancel(context.Background())
	go u.work()
	return u
}

// runOf is the FFmpeg run a segment name says it came from.
func runOf(name string) int {
	s, _, _ := strings.Cut(strings.TrimPrefix(name, "r"), "-")
	n, _ := strconv.Atoi(s)
	return n
}

func (u *uploader) segment(name string, body []byte) {
	select {
	case u.q <- segment{name, body}:
	case <-u.stopped:
	}
}

func (u *uploader) lengths(m map[string]time.Duration) {
	u.mu.Lock()
	grew := false
	for k, v := range m {
		if _, ok := u.lens[k]; !ok {
			u.lens[k] = v
			grew = true
		}
	}
	if grew {
		close(u.lensCh)
		u.lensCh = make(chan struct{})
	}
	u.mu.Unlock()
}

func (u *uploader) work() {
	defer close(u.stopped)
	for {
		select {
		case s := <-u.q:
			u.handle(s)
		case <-u.abandoned:
			return
		case <-u.draining:
			for {
				select {
				case s := <-u.q:
					u.handle(s)
				case <-u.abandoned:
					return
				default:
					return
				}
			}
		}
	}
}

// drain uploads what is queued and stops; FFmpeg has exited.
func (u *uploader) drain(ctx context.Context) {
	u.stopOnce.Do(func() { close(u.draining) })
	select {
	case <-u.stopped:
	case <-ctx.Done():
		// Out of time: what is still queued is dropped.
		u.cancel()
		select {
		case <-u.abandoned:
		default:
			close(u.abandoned)
		}
		<-u.stopped
	}
}

// abandon stops at once, uploading nothing more: the recording is being
// deleted.
func (u *uploader) abandon() {
	u.stopOnce.Do(func() { close(u.abandoned) })
	u.cancel()
	<-u.stopped
}

func (u *uploader) bytes() int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.total
}

func (u *uploader) gaps() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.breaks
}

// length is the segment's length from FFmpeg's playlist, waiting for it
// a while; FFmpeg sends the playlist just after the segment. A segment
// it never listed (FFmpeg killed in between) counts as the target length.
func (u *uploader) length(name string) time.Duration {
	deadline := time.After(3 * u.r.segLen)
	for {
		u.mu.Lock()
		d, ok := u.lens[name]
		ch := u.lensCh
		u.mu.Unlock()
		if ok {
			return d
		}
		select {
		case <-ch:
		case <-deadline:
			return u.r.segLen
		case <-u.abandoned:
			return u.r.segLen
		case <-u.draining:
			// FFmpeg is gone: a playlist on its way has arrived by now.
			select {
			case <-ch:
				continue
			case <-time.After(time.Second):
				return u.r.segLen
			}
		}
	}
}

// handle uploads one segment and lists it.
func (u *uploader) handle(s segment) {
	u.rec.mu.Lock()
	fenced := u.rec.fenced
	u.rec.mu.Unlock()
	if fenced {
		// Another server records it now: nothing more goes up.
		return
	}
	ctx := u.ctx
	key := u.r.key(u.id, s.name)
	var err error
	for try := range uploadTries {
		if try > 0 {
			select {
			case <-time.After(time.Duration(math.Min(float64(time.Second<<try), float64(30*time.Second)))):
			case <-u.abandoned:
				return
			}
		}
		pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err = u.r.storage.Put(pctx, key, s.body, "video/mp2t")
		cancel()
		if err == nil {
			break
		}
		select {
		case <-u.abandoned:
			return
		default:
		}
	}
	if err != nil {
		u.r.log.Warn("recorder: segment upload failed; skipped", "recording", u.id, "segment", s.name, "err", err)
		u.mu.Lock()
		u.skipped = true
		u.mu.Unlock()
		return
	}
	d := u.length(s.name)
	run := runOf(s.name)
	u.mu.Lock()
	disc := u.seq > 0 && (u.skipped || run != u.lastRun)
	seq := u.seq
	u.mu.Unlock()
	err = u.r.st.Tx(ctx, func(tx *sql.Tx) error {
		if err := u.rec.term.Check(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO native_segments (recording_id, seq, name, duration_ms, bytes, discontinuity)
			VALUES (?, ?, ?, ?, ?, ?)`, u.id, seq, s.name, d.Milliseconds(), len(s.body), disc); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE native_recordings SET bytes = bytes + ?, duration_ms = duration_ms + ? WHERE id = ?`,
			len(s.body), d.Milliseconds(), u.id)
		return err
	})
	if err != nil {
		// Deleted meanwhile (the row is gone), or the database failed:
		// the object is left to the delete or the lifecycle rule. Or
		// another server leads and records it now: this one stops.
		if u.r.lost(u.rec, err) {
			return
		}
		u.r.log.Warn("recorder: listing a segment", "recording", u.id, "segment", s.name, "err", err)
		return
	}
	u.mu.Lock()
	u.seq++
	u.total += int64(len(s.body))
	u.dur += d
	u.lastRun, u.skipped = run, false
	if disc {
		u.breaks++
	}
	u.mu.Unlock()
	u.writePlaylist(ctx, false)
}

// writePlaylist mirrors the recording's playlist to the bucket: segment
// names relative to it, so the folder plays on its own.
func (u *uploader) writePlaylist(ctx context.Context, ended bool) {
	// The leader's playlist only: one that lost the lead leaves it to
	// the server recording it now.
	if u.rec.term.Fences() {
		// Any failure skips this mirror: the next segment's, or the
		// final one, writes it again.
		if err := u.r.st.Tx(ctx, func(tx *sql.Tx) error { return u.rec.term.Check(ctx, tx) }); err != nil {
			u.r.lost(u.rec, err)
			return
		}
	}
	segs, err := u.r.segments(ctx, u.id)
	if err != nil || len(segs) == 0 {
		return
	}
	body := buildPlaylist(segs, ended, func(name string) string { return name })
	pctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := u.r.storage.Put(pctx, u.r.key(u.id, playlistName), []byte(body), "application/vnd.apple.mpegurl"); err != nil {
		u.r.log.Warn("recorder: writing the playlist", "recording", u.id, "err", err)
	}
}

// seg is a native_segments row.
type seg struct {
	name  string
	dur   time.Duration
	disc  bool
	bytes int64
}

func (r *Recorder) segments(ctx context.Context, id string) ([]seg, error) {
	rows, err := r.st.R.QueryContext(ctx, `SELECT name, duration_ms, discontinuity, bytes FROM native_segments
		WHERE recording_id = ? ORDER BY seq`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []seg
	for rows.Next() {
		var s seg
		var ms int64
		if err := rows.Scan(&s.name, &ms, &s.disc, &s.bytes); err != nil {
			return nil, err
		}
		s.dur = time.Duration(ms) * time.Millisecond
		out = append(out, s)
	}
	return out, rows.Err()
}

// buildPlaylist is an HLS media playlist of segs, each named by uri. One
// still being written is an EVENT playlist, without an end, that players
// reload; a finished one is VOD.
func buildPlaylist(segs []seg, ended bool, uri func(string) string) string {
	target := 1
	for _, s := range segs {
		target = max(target, int(math.Ceil(s.dur.Seconds())))
	}
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:3\n")
	fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:%d\n", target)
	if ended {
		b.WriteString("#EXT-X-PLAYLIST-TYPE:VOD\n")
	} else {
		b.WriteString("#EXT-X-PLAYLIST-TYPE:EVENT\n")
	}
	b.WriteString("#EXT-X-MEDIA-SEQUENCE:0\n")
	for _, s := range segs {
		if s.disc {
			b.WriteString("#EXT-X-DISCONTINUITY\n")
		}
		fmt.Fprintf(&b, "#EXTINF:%.3f,\n%s\n", s.dur.Seconds(), uri(s.name))
	}
	if ended {
		b.WriteString("#EXT-X-ENDLIST\n")
	}
	return b.String()
}

// Playlist is the recording's HLS playlist for a device. With storage a
// device reads itself (a bucket), every segment is a URL good for ttl
// (presigned), so the device reads the segments straight from the
// bucket; otherwise each is local(name), a URL of the server's that
// serves it (ServeSegment). live is true while it records: the playlist
// grows, and the player reloads it.
func (s *Source) Playlist(ctx context.Context, id string, ttl time.Duration, local func(name string) string) (body string, live bool, err error) {
	x, err := s.r.get(ctx, s.sourceID, id)
	if err != nil {
		return "", false, err
	}
	segs, err := s.r.segments(ctx, id)
	if err != nil {
		return "", false, err
	}
	if len(segs) == 0 {
		return "", false, source.ErrNotFound
	}
	live = !x.State.Ended()
	return buildPlaylist(segs, !live, func(name string) string {
		if u := s.r.storage.DeviceURL(s.r.key(id, name), ttl); u != "" {
			return u
		}
		return local(name)
	}), live, nil
}

// ServeSegment answers a device's GET for one of a recording's segments,
// for storage devices don't read themselves.
func (s *Source) ServeSegment(w http.ResponseWriter, r *http.Request, id, name string) {
	if !IsNative(id) || !segmentName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	if _, err := s.r.get(r.Context(), s.sourceID, id); err != nil {
		http.NotFound(w, r)
		return
	}
	s.r.storage.Serve(w, r, s.r.key(id, name))
}
