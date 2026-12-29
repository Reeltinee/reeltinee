package recorder

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/objstore"
	"github.com/reeltinee/reeltinee/internal/objstore/objstoretest"
	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

// channelTS makes a seconds-long MPEG-TS "channel" (H.264 with a
// keyframe each second, AAC) once per test binary.
func channelTS(t *testing.T, seconds int) []byte {
	t.Helper()
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	out := filepath.Join(t.TempDir(), "ch.ts")
	cmd := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=320x180:rate=25",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", strconv.Itoa(seconds), "-c:v", "mpeg2video",
		"-g", "25", "-c:a", "aac", "-f", "mpegts", out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("making the channel: %v %s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// paced serves ts in real time, as a live channel does; cutAfter, if set,
// ends the first request that long in.
func paced(t *testing.T, ts []byte, seconds int, cutAfter time.Duration) (*httptest.Server, *atomic.Int32) {
	var opens atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := opens.Add(1)
		w.Header().Set("Content-Type", "video/mp2t")
		chunks := seconds * 10
		size := (len(ts) + chunks - 1) / chunks
		start := time.Now()
		for i := 0; i < len(ts); i += size {
			if n == 1 && cutAfter > 0 && time.Since(start) > cutAfter {
				return
			}
			end := min(i+size, len(ts))
			if _, err := w.Write(ts[i:end]); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &opens
}

type env struct {
	st   *store.Store
	rec  *Recorder
	fake *objstoretest.Fake
	dir  string
	stop context.CancelFunc
	done chan struct{}
}

func newEnv(t *testing.T, url string, dir bool, opts ...func(*Options)) *env {
	t.Helper()
	return newEnvAt(t, url, dir, time.Now, opts...)
}

func newEnvAt(t *testing.T, url string, dir bool, now func() time.Time, opts ...func(*Options)) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, storetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.W.Exec(`INSERT INTO sources (id, kind, name) VALUES ('iptv', 'xtream', 'IPTV')`); err != nil {
		t.Fatal(err)
	}
	e := &env{st: st}
	var storage Storage
	if dir {
		e.dir = t.TempDir()
		ds, err := NewDirStorage(e.dir)
		if err != nil {
			t.Fatal(err)
		}
		storage = ds
	} else {
		e.fake = objstoretest.New(t, "recs")
		c, err := objstore.New(objstore.Config{Endpoint: e.fake.Endpoint(), Region: objstoretest.Region, Bucket: "recs",
			AccessKeyID: objstoretest.Key, SecretAccessKey: objstoretest.Secret, PathStyle: true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		storage = NewS3Storage(c)
	}
	open := func(ctx context.Context, sourceID, channelID string) (string, func(), error) {
		if sourceID != "iptv" || channelID != "ch1" {
			return "", nil, source.ErrNotFound
		}
		return url, func() {}, nil
	}
	o := Options{Store: st, Storage: storage, Prefix: "recordings/", FFmpeg: "ffmpeg", Open: open, SegmentSeconds: 2}
	for _, f := range opts {
		f(&o)
	}
	r, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	r.now = now
	r.retry = 200 * time.Millisecond
	e.rec = r
	rctx, cancel := context.WithCancel(ctx)
	e.stop, e.done = cancel, make(chan struct{})
	go func() { r.Run(rctx); close(e.done) }()
	t.Cleanup(func() { e.shutdown(); r.Close() })
	return e
}

func (e *env) shutdown() {
	e.stop()
	<-e.done
}

func (e *env) waitState(t *testing.T, id string, want func(source.RecordingState) bool, within time.Duration) source.Recording {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		list, err := e.rec.For("iptv").Recordings(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range list {
			if x.ID == id && want(x.State) {
				return x
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("recording %s never reached the state wanted: %+v", id, list)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func schedule(t *testing.T, e *env, d time.Duration) source.Recording {
	t.Helper()
	now := e.rec.now()
	got, err := e.rec.For("iptv").Schedule(context.Background(), source.RecordRequest{ChannelID: "ch1", Start: now.Add(-time.Minute),
		Stop: now.Add(d), Programme: source.Programme{EPGID: "ch1.epg", Title: "News", Start: now.Add(-time.Minute)}})
	if err != nil {
		t.Fatal(err)
	}
	if !IsNative(got.ID) || got.State != source.RecordingScheduled || got.Start.Before(now.Add(-time.Second)) {
		t.Fatalf("scheduled %+v", got)
	}
	return got
}

func ffprobeDuration(t *testing.T, url string) float64 {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-protocol_whitelist", "http,https,tcp,tls,crypto",
		"-show_entries", "format=duration", "-of", "default=nw=1:nk=1", url).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe: %v %s", err, out)
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		t.Fatalf("ffprobe said %q", out)
	}
	return f
}

// Pause the uploader at the first playlist, after its segment is
// committed but before the next one can be listed.
type firstPlaylist struct {
	Storage
	once          sync.Once
	ready, resume chan struct{}
}

func (s *firstPlaylist) Put(ctx context.Context, key string, body []byte, typ string) error {
	if strings.HasSuffix(key, "/"+playlistName) {
		s.once.Do(func() {
			close(s.ready)
			select {
			case <-s.resume:
			case <-ctx.Done():
			}
		})
	}
	return s.Storage.Put(ctx, key, body, typ)
}

func TestRecordToBucket(t *testing.T) {
	// Give FFmpeg the same 15 seconds of input without pacing it by the
	// runner's clock. Its -t still has to cut the recording at seven seconds.
	ts := channelTS(t, 15)
	const duration = 7 * time.Second
	start := time.Now().Truncate(time.Second)
	var opens atomic.Int32
	now := func() time.Time {
		if opens.Load() > 0 {
			return start.Add(duration)
		}
		return start
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		opens.Add(1)
		w.Header().Set("Content-Type", "video/mp2t")
		w.Write(ts)
	}))
	t.Cleanup(srv.Close)
	gate := &firstPlaylist{ready: make(chan struct{}), resume: make(chan struct{})}
	e := newEnvAt(t, srv.URL, false, now, func(o *Options) { gate.Storage = o.Storage; o.Storage = gate })
	resume := sync.OnceFunc(func() { close(gate.resume) })
	defer resume()
	got := schedule(t, e, duration)
	select {
	case <-gate.ready:
	case <-time.After(time.Minute):
		t.Fatal("no first playlist")
	}
	e.waitState(t, got.ID, func(s source.RecordingState) bool { return s == source.RecordingActive }, 5*time.Second)
	body, live, err := e.rec.For("iptv").Playlist(context.Background(), got.ID, time.Hour, nil)
	if err != nil || !live || strings.Contains(body, "#EXT-X-ENDLIST") || !strings.Contains(body, "EVENT") || !strings.Contains(body, "#EXTINF:") {
		t.Fatalf("a recording being written: live %v, %v\n%s", live, err, body)
	}
	resume()
	x := e.waitState(t, got.ID, source.RecordingState.Ended, 20*time.Second)
	// The final bucket playlist is written after the database state changes.
	e.shutdown()
	if x.State != source.RecordingCompleted || x.Bytes == 0 {
		t.Fatalf("finished %+v", x)
	}
	if n := opens.Load(); n != 1 {
		t.Errorf("opened the channel %d times", n)
	}
	keys := e.fake.Keys()
	var segs int
	for _, k := range keys {
		if !strings.HasPrefix(k, "recordings/"+got.ID+"/") {
			t.Errorf("stray key %s", k)
		}
		if strings.HasSuffix(k, ".ts") {
			segs++
		}
	}
	if segs < 3 {
		t.Fatalf("segments %v", keys)
	}
	mirror := string(e.fake.Object("recordings/" + got.ID + "/index.m3u8"))
	if !strings.Contains(mirror, "#EXT-X-ENDLIST") || !strings.Contains(mirror, "\nr1-000000.ts\n") {
		t.Errorf("bucket playlist:\n%s", mirror)
	}
	body, live, err = e.rec.For("iptv").Playlist(context.Background(), got.ID, time.Hour, nil)
	if err != nil || live || !strings.Contains(body, "#EXT-X-ENDLIST") || !strings.Contains(body, "X-Amz-Signature=") {
		t.Fatalf("device playlist (live %v, %v):\n%s", live, err, body)
	}
	// A device plays it from the presigned URLs alone: serve the playlist
	// and let ffprobe read the segments from the bucket.
	pl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Write([]byte(body))
	}))
	defer pl.Close()
	if d := ffprobeDuration(t, pl.URL+"/index.m3u8"); d < 5 || d > 9 {
		t.Errorf("recorded %.1f s, want about 7", d)
	}
	// The server reads it through the signing client.
	stream, err := e.rec.For("iptv").OpenRecording(context.Background(), got.ID)
	if err != nil || stream.Client == nil || stream.Container != "hls" {
		t.Fatalf("open %+v %v", stream, err)
	}
	resp, err := stream.Client.Get(stream.URL)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("server read %v %v", resp, err)
	}
	resp.Body.Close()
	// Deleting takes the objects with it.
	if err := e.rec.For("iptv").DeleteRecording(context.Background(), got.ID); err != nil {
		t.Fatal(err)
	}
	if k := e.fake.Keys(); len(k) != 0 {
		t.Errorf("left after delete: %v", k)
	}
	if list, _ := e.rec.For("iptv").Recordings(context.Background()); len(list) != 0 {
		t.Errorf("still listed: %+v", list)
	}
	if err := e.rec.For("iptv").DeleteRecording(context.Background(), got.ID); err != source.ErrNotFound {
		t.Errorf("second delete: %v", err)
	}
	if _, err := e.rec.For("other").OpenRecording(context.Background(), got.ID); err != source.ErrNotFound {
		t.Errorf("another source's open: %v", err)
	}
}

// TestFencedAfterTakeover: a recording whose server lost the lead without
// noticing (another server took over) writes nothing more once the
// lease's term has moved on: no segment, no state, no final playlist.
func TestFencedAfterTakeover(t *testing.T) {
	if !storetest.Postgres() {
		t.Skip("needs " + storetest.Env)
	}
	ts := channelTS(t, 30)
	srv, _ := paced(t, ts, 30, 0)
	var c *store.Cluster
	e := newEnv(t, srv.URL, false, func(o *Options) {
		c = store.NewCluster(o.Store, slog.New(slog.DiscardHandler))
		c.Heartbeat = 200 * time.Millisecond
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { c.Run(ctx); close(done) }()
		t.Cleanup(func() { cancel(); <-done })
		deadline := time.Now().Add(10 * time.Second)
		for !c.Leading() {
			if time.Now().After(deadline) {
				t.Fatal("never led")
			}
			time.Sleep(20 * time.Millisecond)
		}
		o.Term = c.Term
	})
	got := schedule(t, e, 20*time.Second)
	e.waitState(t, got.ID, func(s source.RecordingState) bool { return s == source.RecordingActive }, 5*time.Second)
	segments := func() int {
		var n int
		if err := e.st.R.QueryRow(`SELECT COUNT(*) FROM native_segments WHERE recording_id = ?`, got.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	deadline := time.Now().Add(10 * time.Second)
	for segments() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no segment recorded")
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Another server's takeover, as far as the database is concerned.
	if _, err := e.st.W.Exec(`UPDATE cluster_lease SET generation = generation + 1, instance = 'other' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(15 * time.Second)
	for e.rec.running(got.ID) {
		if time.Now().After(deadline) {
			t.Fatal("still recording after another server took the lead")
		}
		time.Sleep(100 * time.Millisecond)
	}
	n := segments()
	mirror := string(e.fake.Object("recordings/" + got.ID + "/index.m3u8"))
	time.Sleep(3 * time.Second)
	if segments() != n {
		t.Error("segments listed after the takeover")
	}
	var state string
	if err := e.st.R.QueryRow(`SELECT state FROM native_recordings WHERE id = ?`, got.ID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != string(source.RecordingActive) {
		t.Errorf("state %q: the old leader settled a recording the new one runs", state)
	}
	if strings.Contains(mirror, "#EXT-X-ENDLIST") {
		t.Error("the old leader ended the recording's playlist")
	}
}

func TestStreamBreaksOff(t *testing.T) {
	ts := channelTS(t, 15)
	srv, opens := paced(t, ts, 15, 2500*time.Millisecond)
	e := newEnv(t, srv.URL, false)
	got := schedule(t, e, 8*time.Second)
	x := e.waitState(t, got.ID, source.RecordingState.Ended, 25*time.Second)
	if x.State != source.RecordingInterrupted || x.Bytes == 0 {
		t.Fatalf("finished %+v", x)
	}
	if n := opens.Load(); n < 2 {
		t.Errorf("opened %d times", n)
	}
	body, _, err := e.rec.For("iptv").Playlist(context.Background(), got.ID, time.Hour, nil)
	if err != nil || strings.Count(body, "#EXT-X-DISCONTINUITY") != 1 || !strings.Contains(body, "r2-000000.ts") {
		t.Fatalf("playlist (%v):\n%s", err, body)
	}
}

func TestRecordToDirectoryAndStop(t *testing.T) {
	// The server's own proxy, which would answer nothing, isn't FFmpeg's.
	t.Setenv("http_proxy", "http://127.0.0.1:1")
	t.Setenv("no_proxy", "")
	ts := channelTS(t, 15)
	srv, _ := paced(t, ts, 15, 0)
	e := newEnv(t, srv.URL, true)
	got := schedule(t, e, 30*time.Second)
	e.waitState(t, got.ID, func(s source.RecordingState) bool { return s == source.RecordingActive }, 5*time.Second)
	deadline := time.Now().Add(10 * time.Second)
	var body string
	for {
		var err error
		body, _, err = e.rec.For("iptv").Playlist(context.Background(), got.ID, time.Hour,
			func(name string) string { return "/seg/" + name })
		if err == nil && strings.Count(body, "#EXTINF") >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no segments: %v %s", err, body)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !strings.Contains(body, "\n/seg/r1-000000.ts\n") {
		t.Fatalf("a directory's playlist names the server's URLs:\n%s", body)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "recordings", got.ID, "r1-000000.ts")); err != nil {
		t.Fatal(err)
	}
	// A device's segment request is served from the directory.
	w := httptest.NewRecorder()
	e.rec.For("iptv").ServeSegment(w, httptest.NewRequest("GET", "/x", nil), got.ID, "r1-000000.ts")
	if w.Code != 200 || w.Body.Len() == 0 || w.Header().Get("Content-Type") != "video/mp2t" {
		t.Fatalf("serve segment %d %q", w.Code, w.Header())
	}
	w = httptest.NewRecorder()
	e.rec.For("iptv").ServeSegment(w, httptest.NewRequest("GET", "/x", nil), got.ID, "../../db.sqlite")
	if w.Code != 404 {
		t.Errorf("path escape answered %d", w.Code)
	}
	// Shutting down leaves it "recording"; a restart resumes it.
	e.shutdown()
	list, _ := e.rec.For("iptv").Recordings(context.Background())
	if len(list) != 1 || list[0].State != source.RecordingActive {
		t.Fatalf("after shutdown %+v", list)
	}
	rctx, cancel := context.WithCancel(context.Background())
	e.stop, e.done = cancel, make(chan struct{})
	go func() { e.rec.Run(rctx); close(e.done) }()
	time.Sleep(3 * time.Second)
	// Deleting a running recording stops it and removes its folder.
	if err := e.rec.For("iptv").DeleteRecording(context.Background(), got.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "recordings", got.ID)); !os.IsNotExist(err) {
		t.Errorf("folder left: %v", err)
	}
	e.rec.mu.Lock()
	n := len(e.rec.runs)
	e.rec.mu.Unlock()
	if n != 0 {
		t.Errorf("%d runs left", n)
	}
}

func TestMissedWhileDown(t *testing.T) {
	e := newEnv(t, "http://127.0.0.1:1/", false)
	e.shutdown()
	now := time.Now()
	if _, err := e.st.W.Exec(`INSERT INTO native_recordings (id, source_id, channel_item, start, stop, state, created_at)
		VALUES ('n-old', 'iptv', 'ch1', ?, ?, 'scheduled', ?)`, now.Add(-time.Hour).Unix(), now.Add(-time.Minute).Unix(), now.Unix()); err != nil {
		t.Fatal(err)
	}
	e.rec.startDue(context.Background(), store.Term{})
	list, _ := e.rec.For("iptv").Recordings(context.Background())
	if len(list) != 1 || list[0].State != source.RecordingFailed {
		t.Fatalf("%+v", list)
	}
}

func TestParseLengths(t *testing.T) {
	got := parseLengths([]byte("#EXTM3U\n#EXTINF:2.002000,\nhttp://127.0.0.1:1/rec/t/r1-000000.ts\n#EXTINF:1.5,\nr1-000001.ts?x\n"))
	if got["r1-000000.ts"] != 2002*time.Millisecond || got["r1-000001.ts"] != 1500*time.Millisecond {
		t.Errorf("%v", got)
	}
}

func TestDirStorageKeys(t *testing.T) {
	d, err := NewDirStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, bad := range []string{"", "/abs", "../x", "a/../../x", "a/./b", `a\b`} {
		if _, err := d.path(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, err := d.DeletePrefix(context.Background(), "recordings"); err == nil {
		t.Error("deleted without a folder prefix")
	}
}

// TestRecordToRealStore records into a real S3-compatible store when
// OBJSTORE_TEST_ENDPOINT (and _REGION, _BUCKET, _KEY, _SECRET) are set,
// e.g. a local MinIO, and plays it from presigned URLs.
func TestRecordToRealStore(t *testing.T) {
	ep := os.Getenv("OBJSTORE_TEST_ENDPOINT")
	if ep == "" {
		t.Skip("OBJSTORE_TEST_ENDPOINT not set")
	}
	ts := channelTS(t, 15)
	srv, _ := paced(t, ts, 15, 0)
	e := newEnv(t, srv.URL, false)
	c, err := objstore.New(objstore.Config{Endpoint: ep, Region: os.Getenv("OBJSTORE_TEST_REGION"),
		Bucket: os.Getenv("OBJSTORE_TEST_BUCKET"), AccessKeyID: os.Getenv("OBJSTORE_TEST_KEY"),
		SecretAccessKey: os.Getenv("OBJSTORE_TEST_SECRET"), PathStyle: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.rec.storage = NewS3Storage(c)
	got := schedule(t, e, 8*time.Second)
	x := e.waitState(t, got.ID, source.RecordingState.Ended, 25*time.Second)
	if x.State != source.RecordingCompleted {
		t.Fatalf("finished %+v", x)
	}
	body, _, err := e.rec.For("iptv").Playlist(context.Background(), got.ID, time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	pl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }))
	defer pl.Close()
	if d := ffprobeDuration(t, pl.URL+"/index.m3u8"); d < 6 || d > 10 {
		t.Errorf("recorded %.1f s", d)
	}
	if err := e.rec.For("iptv").DeleteRecording(context.Background(), got.ID); err != nil {
		t.Fatal(err)
	}
	if l, err := c.List(context.Background(), "recordings/"+got.ID+"/", ""); err != nil || len(l.Objects) != 0 {
		t.Errorf("left %+v %v", l, err)
	}
}

// A recording being deleted isn't started again, even by a launch that
// read it before the delete began, nor after a restart.
func TestDeletingIsNotRelaunched(t *testing.T) {
	e := newEnv(t, "http://127.0.0.1:1/", false)
	e.shutdown()
	got := schedule(t, e, time.Minute)
	e.rec.mu.Lock()
	e.rec.deleting[got.ID] = true
	e.rec.mu.Unlock()
	x, err := e.rec.get(context.Background(), "iptv", got.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.rec.launch(context.Background(), x, store.Term{})
	e.rec.mu.Lock()
	n := len(e.rec.runs)
	delete(e.rec.deleting, got.ID)
	e.rec.mu.Unlock()
	if n != 0 {
		t.Fatal("launched while deleting")
	}
	// The delete marks it failed first, so a restart cut short leaves
	// nothing startDue would run.
	if _, err := e.st.W.Exec(`UPDATE native_recordings SET state = 'failed', error = 'being deleted' WHERE id = ?`, got.ID); err != nil {
		t.Fatal(err)
	}
	e.rec.startDue(context.Background(), store.Term{})
	e.rec.mu.Lock()
	n = len(e.rec.runs)
	e.rec.mu.Unlock()
	if n != 0 {
		t.Fatal("a failed recording was started")
	}
	if err := e.rec.For("iptv").DeleteRecording(context.Background(), got.ID); err != nil {
		t.Fatal(err)
	}
}

// TestDeletedOnAnotherServer: a server sharing the database that deletes a
// recording this one runs marks its row and leaves it; this one stops it,
// deletes its objects, then the row.
func TestDeletedOnAnotherServer(t *testing.T) {
	ts := channelTS(t, 15)
	srv, _ := paced(t, ts, 15, 0)
	e := newEnv(t, srv.URL, true, shared) // servers share the database
	got := schedule(t, e, 30*time.Second)
	e.waitState(t, got.ID, func(s source.RecordingState) bool { return s == source.RecordingActive }, 5*time.Second)
	folder := filepath.Join(e.dir, "recordings", got.ID)
	waitFile(t, filepath.Join(folder, "r1-000000.ts"))
	// The other server, as DeleteRecording does there for a recording it
	// doesn't run.
	if _, err := e.st.W.Exec(`UPDATE native_recordings SET state = 'failed', error = 'being deleted' WHERE id = ?`, got.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := e.rec.For("iptv").Recordings(context.Background()); len(list) != 0 {
		t.Fatalf("a recording being deleted is still listed: %+v", list)
	}
	e.rec.Poke()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var n int
		e.st.R.QueryRow(`SELECT count(*) FROM native_recordings WHERE id = ?`, got.ID).Scan(&n)
		if n == 0 && !e.rec.running(got.ID) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the recording deleted elsewhere still runs or keeps its row")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Errorf("its objects were left: %v", err)
	}
}

// TestSourceRemovedKeepsFiles: with one server, removing a source (which
// takes its recording rows with it) leaves a running recording's files, as
// it always has.
func TestSourceRemovedKeepsFiles(t *testing.T) {
	ts := channelTS(t, 15)
	srv, _ := paced(t, ts, 15, 0)
	e := newEnv(t, srv.URL, true)
	got := schedule(t, e, 30*time.Second)
	e.waitState(t, got.ID, func(s source.RecordingState) bool { return s == source.RecordingActive }, 5*time.Second)
	folder := filepath.Join(e.dir, "recordings", got.ID)
	waitFile(t, filepath.Join(folder, "r1-000000.ts"))
	if _, err := e.st.W.Exec(`DELETE FROM native_recordings WHERE id = ?`, got.ID); err != nil {
		t.Fatal(err)
	}
	e.rec.Poke()
	time.Sleep(2 * time.Second)
	if _, err := os.Stat(filepath.Join(folder, "r1-000000.ts")); err != nil {
		t.Fatalf("files went with the row: %v", err)
	}
}

func waitFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never written", path)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// TestStopKeeps: stopping a recording in progress ends it at once, keeps
// its segments and a finished playlist, and settles it "stopped"; a
// recording that isn't in progress can't be stopped.
func TestStopKeeps(t *testing.T) {
	ts := channelTS(t, 15)
	srv, _ := paced(t, ts, 15, 0)
	e := newEnv(t, srv.URL, true)
	got := schedule(t, e, 30*time.Second)
	e.waitState(t, got.ID, func(s source.RecordingState) bool { return s == source.RecordingActive }, 5*time.Second)
	folder := filepath.Join(e.dir, "recordings", got.ID)
	waitFile(t, filepath.Join(folder, "r1-000000.ts"))
	if err := e.rec.For("iptv").StopRecording(context.Background(), got.ID); err != nil {
		t.Fatal(err)
	}
	if e.rec.running(got.ID) {
		t.Fatal("still running after stop")
	}
	list, _ := e.rec.For("iptv").Recordings(context.Background())
	if len(list) != 1 || list[0].State != source.RecordingStopped || list[0].Bytes == 0 {
		t.Fatalf("after stop %+v", list)
	}
	pl, err := os.ReadFile(filepath.Join(folder, playlistName))
	if err != nil || !strings.Contains(string(pl), "#EXT-X-ENDLIST") {
		t.Fatalf("playlist not finished: %v\n%s", err, pl)
	}
	if err := e.rec.For("iptv").StopRecording(context.Background(), got.ID); !errors.Is(err, source.ErrNotRecording) {
		t.Fatalf("stopping it again: %v", err)
	}
	// Nothing starts it again.
	e.rec.Poke()
	time.Sleep(time.Second)
	if e.rec.running(got.ID) {
		t.Fatal("a stopped recording was started again")
	}
}

// TestStopKeepsPartialSegment: stopping lets FFmpeg finish the segment it
// is writing, so a recording stopped before its first full segment keeps
// what it has instead of failing with nothing.
func TestStopKeepsPartialSegment(t *testing.T) {
	ts := channelTS(t, 15)
	srv, _ := paced(t, ts, 15, 0)
	e := newEnv(t, srv.URL, true, func(o *Options) { o.SegmentSeconds = 8 })
	got := schedule(t, e, 30*time.Second)
	e.waitState(t, got.ID, func(s source.RecordingState) bool { return s == source.RecordingActive }, 5*time.Second)
	folder := filepath.Join(e.dir, "recordings", got.ID)
	waitFile(t, filepath.Join(folder, "r1-000000.ts"))
	time.Sleep(time.Second)
	if err := e.rec.For("iptv").StopRecording(context.Background(), got.ID); err != nil {
		t.Fatal(err)
	}
	x := e.waitState(t, got.ID, source.RecordingState.Ended, 20*time.Second)
	if x.State != source.RecordingStopped || x.Bytes == 0 {
		t.Fatalf("stopped before a full segment: %+v", x)
	}
	segs, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, f := range segs {
		found = found || strings.HasSuffix(f.Name(), ".ts")
	}
	if !found {
		t.Fatalf("no segment flushed: %v", segs)
	}
	pl, err := os.ReadFile(filepath.Join(folder, playlistName))
	if err != nil || !strings.Contains(string(pl), "#EXT-X-ENDLIST") {
		t.Fatalf("playlist not finished: %v\n%s", err, pl)
	}
}

// TestStopHonorsContext: waiting for a run to drain gives up when the
// request's context ends; the stop stays requested.
func TestStopHonorsContext(t *testing.T) {
	e := newEnv(t, "http://127.0.0.1:1", true)
	done := make(chan struct{})
	canceled := make(chan struct{})
	rec := &recording{id: "n-x", cancel: sync.OnceFunc(func() { close(canceled) }), done: done}
	e.rec.mu.Lock()
	e.rec.runs["n-x"] = rec
	e.rec.mu.Unlock()
	t.Cleanup(func() {
		e.rec.mu.Lock()
		delete(e.rec.runs, "n-x")
		e.rec.mu.Unlock()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := e.rec.stopWithin(ctx, "n-x", source.RecordingStopped, false)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stopWithin: %v", err)
	}
	if waited := time.Since(start); waited > 2*time.Second {
		t.Errorf("stopWithin waited %v", waited)
	}
	select {
	case <-canceled:
	default:
		t.Error("the run was not asked to stop")
	}
	if !e.rec.stopping("n-x") {
		t.Error("the stop was not kept")
	}
	// Once it has drained, the wait ends clean.
	close(done)
	if err := e.rec.stopWithin(context.Background(), "n-x", source.RecordingStopped, false); err != nil {
		t.Fatalf("stopWithin after drain: %v", err)
	}
}

// TestDropDeletedDoesNotWait: another server's delete asks a draining
// recording to stop and finishes it in the background, so the recorder
// starts other due recordings meanwhile.
func TestDropDeletedDoesNotWait(t *testing.T) {
	e := newEnv(t, "http://127.0.0.1:1", true, shared)
	e.shutdown() // the delete is finished here by hand, not by Run
	got := laterRow(t, e)
	if _, err := e.st.W.Exec(`UPDATE native_recordings SET state = 'failed', error = 'being deleted' WHERE id = ?`,
		got.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	e.rec.mu.Lock()
	e.rec.runs[got.ID] = &recording{id: got.ID, cancel: func() {}, done: done, endState: source.RecordingStopped}
	e.rec.mu.Unlock()
	folder := filepath.Join(e.dir, "recordings", got.ID)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(folder, "r1-000000.ts")
	if err := os.WriteFile(part, []byte("segment"), 0o644); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	e.rec.dropDeleted(context.Background(), store.Term{})
	if waited := time.Since(start); waited > time.Second {
		t.Fatalf("dropDeleted waited %v for the run", waited)
	}
	if _, err := os.Stat(part); err != nil {
		t.Fatalf("its objects went before it stopped writing: %v", err)
	}
	// The run has now stopped; the next look finishes the delete.
	close(done)
	e.rec.mu.Lock()
	delete(e.rec.runs, got.ID)
	e.rec.mu.Unlock()
	e.rec.dropDeleted(context.Background(), store.Term{})
	deadline := time.Now().Add(5 * time.Second)
	for {
		var n int
		if err := e.st.R.QueryRow(`SELECT count(*) FROM native_recordings WHERE id = ?`, got.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the deleted recording's row was left")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Fatalf("its objects were left: %v", err)
	}
}

// TestStoppedOnAnotherServer: a stop asked of a server that doesn't run
// the recording marks its row, and the server that runs it stops it.
func TestStoppedOnAnotherServer(t *testing.T) {
	ts := channelTS(t, 15)
	srv, _ := paced(t, ts, 15, 0)
	e := newEnv(t, srv.URL, true, shared) // servers share the database
	got := schedule(t, e, 30*time.Second)
	e.waitState(t, got.ID, func(s source.RecordingState) bool { return s == source.RecordingActive }, 5*time.Second)
	waitFile(t, filepath.Join(e.dir, "recordings", got.ID, "r1-000000.ts"))
	// The other server, as StopRecording does there.
	if _, err := e.st.W.Exec(`UPDATE native_recordings SET error = ? WHERE id = ?`, stopRequested, got.ID); err != nil {
		t.Fatal(err)
	}
	e.rec.Poke()
	x := e.waitState(t, got.ID, func(s source.RecordingState) bool { return s.Ended() }, 30*time.Second)
	if x.State != source.RecordingStopped || x.Bytes == 0 {
		t.Fatalf("stopped elsewhere: %+v", x)
	}
}

// laterRow is a recording scheduled an hour out, which the loop leaves alone.
func laterRow(t *testing.T, e *env) source.Recording {
	t.Helper()
	at := time.Now().Add(time.Hour)
	got, err := e.rec.For("iptv").Schedule(context.Background(), source.RecordRequest{ChannelID: "ch1", Start: at,
		Stop: at.Add(time.Hour), Programme: source.Programme{EPGID: "ch1.epg", Title: "News", Start: at}})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// A recording settled while a delete is under way (a stop draining on
// another server) stays marked for the delete.
func TestFinishLeavesADelete(t *testing.T) {
	e := newEnv(t, "http://127.0.0.1:1", true)
	got := laterRow(t, e)
	if _, err := e.st.W.Exec(`UPDATE native_recordings SET state = 'failed', error = 'being deleted' WHERE id = ?`, got.ID); err != nil {
		t.Fatal(err)
	}
	e.rec.finish(context.Background(), store.Term{}, got.ID, source.RecordingStopped, "")
	var state, why string
	if err := e.st.R.QueryRow(`SELECT state, error FROM native_recordings WHERE id = ?`, got.ID).Scan(&state, &why); err != nil {
		t.Fatal(err)
	}
	if state != "failed" || why != "being deleted" {
		t.Fatalf("settled over a delete: %s %q", state, why)
	}
}

// A stop settled with nothing running it ends the stored playlist too.
func TestFinishStoppedEndsThePlaylist(t *testing.T) {
	e := newEnv(t, "http://127.0.0.1:1", true)
	got := laterRow(t, e)
	if _, err := e.st.W.Exec(`UPDATE native_recordings SET state = 'recording', bytes = 3 WHERE id = ?`, got.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.W.Exec(`INSERT INTO native_segments (recording_id, seq, name, duration_ms, bytes, discontinuity)
		VALUES (?, 0, 'r1-000000.ts', 6000, 3, 0)`, got.ID); err != nil {
		t.Fatal(err)
	}
	x, err := e.rec.get(context.Background(), "iptv", got.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.rec.finishStopped(context.Background(), store.Term{}, x)
	e.rec.cleanup(t.Context(), store.Term{})
	body, err := os.ReadFile(filepath.Join(e.dir, "recordings", got.ID, playlistName))
	if err != nil || !strings.Contains(string(body), "#EXT-X-ENDLIST") {
		t.Fatalf("playlist %q %v", body, err)
	}
	e.waitState(t, got.ID, func(s source.RecordingState) bool { return s == source.RecordingStopped }, time.Second)
}

// A launch loses to a delete marked on another server after the loop read
// the row: nothing records it and the mark stays for the delete.
func TestLaunchLosesToADelete(t *testing.T) {
	e := newEnv(t, "http://127.0.0.1:1", true)
	got := laterRow(t, e)
	x, err := e.rec.get(context.Background(), "iptv", got.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.W.Exec(`UPDATE native_recordings SET state = 'failed', error = 'being deleted' WHERE id = ?`, got.ID); err != nil {
		t.Fatal(err)
	}
	e.rec.launch(context.Background(), x, store.Term{})
	if e.rec.running(got.ID) {
		t.Fatal("launched a deleted recording")
	}
	var state string
	if err := e.st.R.QueryRow(`SELECT state FROM native_recordings WHERE id = ?`, got.ID).Scan(&state); err != nil || state != "failed" {
		t.Fatalf("state %q %v", state, err)
	}
}

// TestLaunchLosingFreesAStop: a stop that finds a recording listed as
// running while its launch loses to a delete doesn't wait forever.
func TestLaunchLosingFreesAStop(t *testing.T) {
	e := newEnv(t, "http://127.0.0.1:1", true)
	got := laterRow(t, e)
	x, err := e.rec.get(context.Background(), "iptv", got.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.W.Exec(`UPDATE native_recordings SET state = 'failed', error = 'being deleted' WHERE id = ?`, got.ID); err != nil {
		t.Fatal(err)
	}
	var done <-chan struct{}
	e.rec.launched = func(id string) { done = e.rec.stopSignal(id, source.RecordingStopped, true) }
	e.rec.launch(context.Background(), x, store.Term{})
	if done == nil {
		t.Fatal("the stop didn't find the recording listed")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a stop waits forever on a launch that lost")
	}
}

// shared has the recorder share its database with other servers.
func shared(o *Options) { o.Changed = func() {} }
