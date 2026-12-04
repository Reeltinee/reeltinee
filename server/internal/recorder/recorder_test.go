package recorder

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/objstore"
	"github.com/reeltinee/reeltinee/internal/objstore/objstoretest"
	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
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

func newEnv(t *testing.T, url string, dir bool) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"))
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
	r, err := New(Options{Store: st, Storage: storage, Prefix: "recordings/", FFmpeg: "ffmpeg", Open: open, SegmentSeconds: 2})
	if err != nil {
		t.Fatal(err)
	}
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
	now := time.Now()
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

func TestRecordToBucket(t *testing.T) {
	ts := channelTS(t, 15)
	srv, opens := paced(t, ts, 15, 0)
	e := newEnv(t, srv.URL, false)
	got := schedule(t, e, 7*time.Second)
	// It records, and plays while it does.
	e.waitState(t, got.ID, func(s source.RecordingState) bool { return s == source.RecordingActive }, 5*time.Second)
	deadline := time.Now().Add(6 * time.Second)
	for {
		body, live, err := e.rec.For("iptv").Playlist(context.Background(), got.ID, time.Hour, nil)
		if err == nil {
			if !live || strings.Contains(body, "#EXT-X-ENDLIST") || !strings.Contains(body, "EVENT") {
				t.Fatalf("a recording being written: live %v\n%s", live, body)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no playlist while recording: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	x := e.waitState(t, got.ID, source.RecordingState.Ended, 20*time.Second)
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
	body, live, err := e.rec.For("iptv").Playlist(context.Background(), got.ID, time.Hour, nil)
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
	e.rec.startDue(context.Background())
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
	e.rec.launch(context.Background(), x)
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
	e.rec.startDue(context.Background())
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
