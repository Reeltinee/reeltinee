//go:build unix

package api

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/objstore"
	"github.com/reeltinee/reeltinee/internal/objstore/objstoretest"
	"github.com/reeltinee/reeltinee/internal/recorder"
	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/source/dispatcharr/dispatcharrtest"
)

// nativeFixture is a DVR fixture whose recordings Reeltinee's own recorder
// writes to a fake bucket, with real FFmpeg reading the fake Dispatcharr's
// paced live stream. The source keeps its Dispatcharr key, so Dispatcharr
// is its old recorder.
type nativeFixture struct {
	*fixture
	d          *dispatcharrtest.Server
	bucket     *objstoretest.Fake
	src        string
	root, ann  string
	bob        string
	flash      source.Ref // channel 9: a short program on now
	news       source.Ref
	flashStart time.Time
	evening    time.Time
	cancel     context.CancelFunc
	done       chan struct{}
}

func liveTS(t *testing.T, seconds string) []byte {
	t.Helper()
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	out := filepath.Join(t.TempDir(), "live.ts")
	b, err := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=320x180:rate=25",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", seconds, "-c:v", "mpeg2video",
		"-g", "25", "-c:a", "aac", "-f", "mpegts", out).CombinedOutput()
	if err != nil {
		t.Fatalf("making the stream: %v %s", err, b)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func newNativeFixture(t *testing.T) *nativeFixture {
	t.Helper()
	live := liveTS(t, "30")
	ffmpeg, _ := exec.LookPath("ffmpeg")
	x := &nativeFixture{bucket: objstoretest.New(t, "recs")}
	cl, err := objstore.New(objstore.Config{Endpoint: x.bucket.Endpoint(), Region: objstoretest.Region, Bucket: "recs",
		AccessKeyID: objstoretest.Key, SecretAccessKey: objstoretest.Secret, PathStyle: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	x.fixture = newFixtureWith(t, 0, mp4Probe, func(o *Options) {
		o.DVRStorage, o.DVRPrefix, o.DVRFFmpeg = recorder.NewS3Storage(cl), "recordings/", ffmpeg
	}, "FAKE_MODE=forever")
	now := time.Now()
	x.flashStart = now.Add(-time.Minute).Truncate(time.Second)
	x.evening = now.Truncate(time.Minute).Add(time.Hour)
	x.d = dispatcharrtest.New([]dispatcharrtest.Channel{
		{ID: 7, UUID: "u-7", Name: "News", Number: 1, EPGID: "news.us"},
		{ID: 9, UUID: "u-9", Name: "Flash", Number: 3, EPGID: "flash.us"},
	}, []dispatcharrtest.Programme{
		{EPGID: "flash.us", Start: x.flashStart, Stop: now.Add(14 * time.Second).Truncate(time.Second), Title: "Bulletin"},
		{EPGID: "news.us", Start: x.evening, Stop: x.evening.Add(time.Hour), Title: "Evening", Subtitle: "Part 1"},
		{EPGID: "news.us", Start: x.evening.Add(3 * time.Hour), Stop: x.evening.Add(4 * time.Hour), Title: "Evening", Subtitle: "Part 1"},
		{EPGID: "news.us", Start: x.evening.Add(25 * time.Hour), Stop: x.evening.Add(26 * time.Hour), Title: "Evening", Subtitle: "Part 2"},
	})
	x.d.Live, x.d.LiveSeconds = live, 30
	t.Cleanup(x.d.Close)
	_, x.root = x.user("root", true)
	_, x.ann = x.user("ann", false)
	_, x.bob = x.user("bob", false)
	w := x.do("POST", "/api/v1/admin/sources", x.root, map[string]any{"kind": "xtream", "name": "Dispatcharr",
		"config": map[string]any{"url": x.d.URL, "username": dispatcharrtest.User, "password": dispatcharrtest.Pass,
			"dvr_api_key": dispatcharrtest.Key}, "allow_hosts": []string{"127.0.0.1"}})
	expect(t, w, http.StatusCreated, "")
	x.src = decode[Source](t, w).ID
	x.index()
	x.flash, x.news = source.Ref{Source: x.src, Item: "live:9"}, source.Ref{Source: x.src, Item: "live:7"}
	ctx, cancel := context.WithCancel(context.Background())
	x.cancel, x.done = cancel, make(chan struct{})
	go func() { x.svc.RunRecorder(ctx); close(x.done) }()
	t.Cleanup(func() { cancel(); <-x.done })
	expect(t, x.do("PUT", "/api/v1/admin/settings/dvr", x.root, map[string]any{"padding_before_min": 0, "padding_after_min": 0}),
		http.StatusOK, "")
	return x
}

func (x *nativeFixture) waitRec(tok, id string, want func(string) bool, within time.Duration) Recording {
	x.t.Helper()
	deadline := time.Now().Add(within)
	for {
		x.svc.syncDVRNow(context.Background())
		w := x.do("GET", "/api/v1/recordings/"+id, tok, nil)
		expect(x.t, w, http.StatusOK, "")
		r := decode[Recording](x.t, w)
		if want(string(r.State)) {
			return r
		}
		if time.Now().After(deadline) {
			x.t.Fatalf("recording %s stayed %s", id, r.State)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// A recording made with Reeltinee's recorder: written to the bucket while it
// records, watched while it records and after, from presigned URLs, and
// deleted with its objects. Dispatcharr is never asked to record.
func TestNativeRecordAndPlay(t *testing.T) {
	x := newNativeFixture(t)
	w := x.do("POST", "/api/v1/recordings", x.ann, map[string]any{"channel": x.flash.String(),
		"start": x.flashStart.UTC().Format(time.RFC3339)})
	expect(t, w, http.StatusCreated, "")
	rec := *decode[ScheduleResult](t, w).Recording
	if rec.State != "scheduled" && rec.State != "recording" {
		t.Fatalf("scheduled %+v", rec)
	}
	// While it records it plays, from a growing playlist.
	got := x.waitRec(x.ann, rec.ID, func(s string) bool { return s == "recording" }, 5*time.Second)
	var tk Ticket
	// FFmpeg reads a few seconds of the channel before it writes.
	deadline := time.Now().Add(12 * time.Second)
	for {
		x.svc.syncDVRNow(context.Background())
		got = decode[Recording](t, x.do("GET", "/api/v1/recordings/"+rec.ID, x.ann, nil))
		if got.Bytes > 0 {
			w := x.do("POST", "/api/v1/playback", x.ann, map[string]any{"item": got.Item, "profile": "chrome"})
			expect(t, w, http.StatusCreated, "")
			tk = decode[Ticket](t, w)
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("nothing uploaded while recording")
		}
		time.Sleep(200 * time.Millisecond)
	}
	if tk.Method != "remux" || !strings.Contains(tk.URL, "/master.m3u8?") {
		t.Fatalf("ticket %+v", tk)
	}
	// Reloaded under one URL until the recording ends: it lasts as a
	// channel's does, not the length recorded so far plus an hour.
	if t0 := x.svc.plays.get(tk.ID); t0 == nil || time.Until(t0.urlExp()) < 11*time.Hour {
		t.Errorf("a recording in progress's URL expires too soon")
	}
	pl := x.get(tk.URL, "", nil)
	if pl.Code != 200 || !strings.Contains(pl.Body.String(), "EVENT") || strings.Contains(pl.Body.String(), "ENDLIST") ||
		!strings.Contains(pl.Body.String(), x.bucket.Endpoint()+"/recs/recordings/") || pl.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("playlist while recording %d %v:\n%s", pl.Code, pl.Header(), pl.Body.String())
	}
	got = x.waitRec(x.ann, rec.ID, func(s string) bool { return s == "completed" || s == "failed" || s == "interrupted" }, 20*time.Second)
	if got.State != "completed" || got.Bytes == 0 || got.Item == "" {
		t.Fatalf("finished %+v", got)
	}
	// Played after: a VOD playlist of presigned bucket URLs, which read.
	w = x.do("POST", "/api/v1/playback", x.ann, map[string]any{"item": got.Item, "profile": "chrome"})
	expect(t, w, http.StatusCreated, "")
	tk = decode[Ticket](t, w)
	pl = x.get(tk.URL, "", nil)
	body := pl.Body.String()
	if pl.Code != 200 || !strings.Contains(body, "#EXT-X-ENDLIST") || !strings.Contains(body, "X-Amz-Signature=") {
		t.Fatalf("playlist %d:\n%s", pl.Code, body)
	}
	var seg string
	for _, l := range strings.Split(body, "\n") {
		if strings.HasPrefix(l, "http") {
			seg = l
			break
		}
	}
	resp, err := http.Get(seg)
	if err != nil || resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "video/mp2t" {
		t.Fatalf("segment from the bucket %v %v", resp, err)
	}
	resp.Body.Close()
	// Others see it (shared) but may not delete it.
	expect(t, x.do("DELETE", "/api/v1/recordings/"+rec.ID, x.bob, nil), http.StatusForbidden, "")
	for _, r := range x.d.Requests() {
		if strings.HasPrefix(r, "POST /api/channels/recordings") {
			t.Errorf("Dispatcharr was asked to record: %s", r)
		}
	}
	if len(x.bucket.Keys()) < 3 {
		t.Fatalf("bucket %v", x.bucket.Keys())
	}
	expect(t, x.do("DELETE", "/api/v1/recordings/"+rec.ID, x.ann, nil), http.StatusNoContent, "")
	if k := x.bucket.Keys(); len(k) != 0 {
		t.Errorf("left in the bucket: %v", k)
	}
	expect(t, x.do("GET", "/api/v1/recordings/"+rec.ID, x.ann, nil), http.StatusNotFound, "")
}

// A series rule records with Reeltinee's recorder: its airings in the next
// day are scheduled from the guide, an episode once with "new" only, and a
// rule Dispatcharr held from before is removed there once.
func TestNativeSeries(t *testing.T) {
	x := newNativeFixture(t)
	w := x.do("POST", "/api/v1/recordings", x.ann, map[string]any{"channel": x.news.String(),
		"start": x.evening.UTC().Format(time.RFC3339), "series": "new"})
	expect(t, w, http.StatusCreated, "")
	x.svc.syncDVRNow(context.Background())
	list := decode[RecordingList](t, x.do("GET", "/api/v1/recordings?state=scheduled", x.ann, nil)).Recordings
	if len(list) != 1 || list[0].Title != "Evening" || !list[0].ProgrammeStart.Equal(x.evening) || list[0].Series == "" {
		t.Fatalf("series airings %+v", list)
	}
	x.svc.syncDVRNow(context.Background())
	if n := len(decode[RecordingList](t, x.do("GET", "/api/v1/recordings?state=scheduled", x.ann, nil)).Recordings); n != 1 {
		t.Errorf("a second sync scheduled again: %d", n)
	}
	var moved int
	if err := x.svc.st.R.QueryRow(`SELECT COUNT(*) FROM recording_series WHERE moved_at IS NOT NULL`).Scan(&moved); err != nil || moved != 1 {
		t.Errorf("moved %d %v", moved, err)
	}
	removed := 0
	for _, r := range x.d.Requests() {
		if strings.HasPrefix(r, "DELETE /api/channels/series-rules") {
			removed++
		}
		if strings.HasPrefix(r, "POST /api/channels/series-rules") || strings.HasPrefix(r, "POST /api/channels/recordings") {
			t.Errorf("Dispatcharr was asked to record: %s", r)
		}
	}
	if removed != 1 {
		t.Errorf("Dispatcharr's rule removed %d times", removed)
	}
}

// With Dispatcharr down, Reeltinee's own recordings still sync, and
// Dispatcharr's are kept until it answers again.
func TestNativeSyncWithDispatcharrDown(t *testing.T) {
	x := newNativeFixture(t)
	old := recRow{ID: newRecordingID(), SourceID: x.src, UpstreamID: "42", ChannelItem: "live:7", Shared: true,
		Title: "Old", ProgStart: time.Now().Add(-3 * time.Hour), ProgStop: time.Now().Add(-2 * time.Hour),
		Start: time.Now().Add(-3 * time.Hour), Stop: time.Now().Add(-2 * time.Hour), State: source.RecordingCompleted,
		FinishedAt: time.Now().Add(-2 * time.Hour), CreatedAt: time.Now()}
	if err := x.svc.insertRec(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	x.d.SetDown(true)
	w := x.do("POST", "/api/v1/recordings", x.ann, map[string]any{"channel": x.flash.String(),
		"start": x.flashStart.UTC().Format(time.RFC3339)})
	expect(t, w, http.StatusCreated, "")
	rec := *decode[ScheduleResult](t, w).Recording
	x.waitRec(x.ann, rec.ID, func(s string) bool { return s == "recording" }, 5*time.Second)
	expect(t, x.do("GET", "/api/v1/recordings/"+old.ID, x.ann, nil), http.StatusOK, "")
	// Answering again, Dispatcharr no longer has it: it is forgotten.
	x.d.SetDown(false)
	x.svc.syncDVRNow(context.Background())
	expect(t, x.do("GET", "/api/v1/recordings/"+old.ID, x.ann, nil), http.StatusNotFound, "")
	expect(t, x.do("DELETE", "/api/v1/recordings/"+rec.ID, x.ann, nil), http.StatusNoContent, "")
}
