//go:build unix

package api

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/catalog"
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
type deletionProbe struct {
	recorder.Storage
	onDelete func()
}

func (d *deletionProbe) DeletePrefix(ctx context.Context, key string) (int, error) {
	if d.onDelete != nil {
		d.onDelete()
	}
	return d.Storage.DeletePrefix(ctx, key)
}

type nativeFixture struct {
	probe *deletionProbe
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

func newNativeFixture(t *testing.T, opts ...func(*dispatcharrtest.Server)) *nativeFixture {
	t.Helper()
	live := liveTS(t, "30")
	ffmpeg, _ := exec.LookPath("ffmpeg")
	return nativeSetup(t, ffmpeg, live, opts...)
}

// nativeSetup with no live data exercises scheduling without running a capture.
func nativeSetup(t *testing.T, ffmpeg string, live []byte, opts ...func(*dispatcharrtest.Server)) *nativeFixture {
	t.Helper()
	x := &nativeFixture{bucket: objstoretest.New(t, "recs")}
	cl, err := objstore.New(objstore.Config{Endpoint: x.bucket.Endpoint(), Region: objstoretest.Region, Bucket: "recs",
		AccessKeyID: objstoretest.Key, SecretAccessKey: objstoretest.Secret, PathStyle: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	x.probe = &deletionProbe{Storage: recorder.NewS3Storage(cl)}
	x.fixture = newFixtureWith(t, 0, mp4Probe, func(o *Options) {
		o.DVRStorage, o.DVRPrefix, o.DVRFFmpeg = x.probe, "recordings/", ffmpeg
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
	for _, o := range opts {
		o(x.d)
	}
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
	t.Cleanup(x.svc.CloseRecorder)
	if live != nil {
		ctx, cancel := context.WithCancel(context.Background())
		x.cancel, x.done = cancel, make(chan struct{})
		go func() { x.svc.RunRecorder(ctx); close(x.done) }()
		t.Cleanup(func() { cancel(); <-x.done })
	}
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

// scheduled are ann's scheduled recordings.
func (x *nativeFixture) scheduled() []Recording {
	x.t.Helper()
	return decode[RecordingList](x.t, x.do("GET", "/api/v1/recordings?state=scheduled", x.ann, nil)).Recordings
}

// entry is ref's catalog entry.
func (x *nativeFixture) entry(ref source.Ref) catalog.Entry {
	x.t.Helper()
	k := catalog.ItemKey{SourceID: ref.Source, ItemID: ref.Item}
	e, err := x.cat.Get(context.Background(), catalog.Access{Scopes: []catalog.Scope{k.Scope()}}, k)
	if err != nil {
		x.t.Fatal(err)
	}
	return e
}

// refreshGuides drops the cached guides, so the next read fetches them, as
// the guide's refresh does.
func (x *nativeFixture) refreshGuides() {
	x.svc.guides.mu.Lock()
	x.svc.guides.entries = map[catalog.Scope]*guideEntry{}
	x.svc.guides.mu.Unlock()
	x.svc.guides.fetchWG.Wait()
}

// guideMark is the recording mark on the program titled title at start on
// channel ref, in the guide's day from from.
func (x *nativeFixture) guideMark(tok string, ref source.Ref, title string, start, from time.Time) *ProgrammeRecording {
	x.t.Helper()
	q := url.Values{"from": {strconv.FormatInt(from.Unix(), 10)}, "to": {strconv.FormatInt(from.Add(24*time.Hour).Unix(), 10)}}
	// The first read starts the guide's fetch; the second waits for it.
	var g Guide
	for i := 0; i < 50; i++ {
		w := x.do("GET", "/api/v1/guide?"+q.Encode(), tok, nil)
		expect(x.t, w, http.StatusOK, "")
		g = decode[Guide](x.t, w)
		if !g.Incomplete {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, c := range g.Channels {
		if c.Channel.Ref != ref.String() {
			continue
		}
		for _, p := range c.Programmes {
			if p.Title == title && p.Start.Equal(start) {
				return p.Recording
			}
		}
		x.t.Fatalf("no %q at %v on %s: %+v", title, start, ref, c.Programmes)
	}
	x.t.Fatalf("no %s in the guide", ref)
	return nil
}

// Renumbering a channel in Dispatcharr changes its Xtream epg_channel_id
// (Dispatcharr sends the number there). A series rule follows its channel,
// not the guide ID it had: its new airings are still scheduled, the guide
// still marks them, and the channel that took the old number gets nothing.
func TestNativeSeriesAfterRenumber(t *testing.T) {
	x := newNativeFixture(t, func(d *dispatcharrtest.Server) { d.Numbered = true })
	w := x.do("POST", "/api/v1/recordings", x.ann, map[string]any{"channel": x.news.String(),
		"start": x.evening.UTC().Format(time.RFC3339), "series": "all"})
	expect(t, w, http.StatusCreated, "")
	rule := decode[ScheduleResult](t, w).Series
	if got := x.scheduled(); len(got) != 2 {
		t.Fatalf("before the renumber: %+v", got)
	}
	// News (1) moves to 5, and Flash (3) takes News's old number.
	x.d.Renumber(7, 5)
	x.d.Renumber(9, 1)
	later := x.evening.Add(6 * time.Hour)
	x.d.AddProgramme(dispatcharrtest.Programme{EPGID: "news.us", Start: later, Stop: later.Add(time.Hour), Title: "Evening",
		Subtitle: "Part 3"})
	other := later.Add(2 * time.Hour)
	x.d.AddProgramme(dispatcharrtest.Programme{EPGID: "flash.us", Start: other, Stop: other.Add(time.Hour), Title: "Evening"})
	x.index()
	x.refreshGuides()
	if e := x.entry(x.news); e.EPGID != "5" {
		t.Fatalf("News's guide ID after the renumber: %q", e.EPGID)
	}
	newMark := x.guideMark(x.ann, x.news, "Evening", later, x.evening) // and loads the new guide
	otherMark := x.guideMark(x.ann, x.flash, "Evening", other, x.evening)
	x.svc.syncDVRNow(context.Background())
	got := x.scheduled()
	if len(got) != 3 {
		t.Fatalf("after the renumber: %+v", got)
	}
	for _, r := range got {
		if r.Channel != x.news.String() || r.Series != rule.ID || r.ProgrammeStart.Equal(other) {
			t.Errorf("scheduled %+v", r)
		}
	}
	if m := newMark; m == nil || m.State != "series" || m.Series != rule.ID {
		t.Errorf("News's new airing marked %+v", m)
	}
	if m := otherMark; m != nil {
		t.Errorf("Flash, now on News's old number, marked %+v", m)
	}
	list := decode[RecordingSeriesList](t, x.do("GET", "/api/v1/recording-series", x.ann, nil)).Series
	if len(list) != 1 {
		t.Errorf("rules %+v", list)
	}
}

// A series rule whose channel the source no longer has is kept, says so,
// and schedules nothing; it records again once the channel is back.
func TestNativeSeriesChannelGone(t *testing.T) {
	x := newNativeFixture(t, func(d *dispatcharrtest.Server) { d.Numbered = true })
	w := x.do("POST", "/api/v1/recordings", x.ann, map[string]any{"channel": x.news.String(),
		"start": x.evening.UTC().Format(time.RFC3339), "series": "all"})
	expect(t, w, http.StatusCreated, "")
	// Not canceled, which would keep these airings off for good.
	x.exec("DELETE FROM recordings")
	x.exec("DELETE FROM native_recordings")
	news := x.d.DropChannel(7)
	x.index()
	x.refreshGuides()
	x.guideMark(x.ann, x.flash, "Bulletin", x.flashStart, x.flashStart) // loads the new guide
	x.svc.syncDVRNow(context.Background())
	if got := x.scheduled(); len(got) != 0 {
		t.Fatalf("scheduled with the channel gone: %+v", got)
	}
	list := decode[RecordingSeriesList](t, x.do("GET", "/api/v1/recording-series", x.ann, nil)).Series
	if len(list) != 1 || list[0].Problem != "channel_gone" {
		t.Fatalf("rules %+v", list)
	}
	x.d.AddChannel(news)
	x.index()
	x.refreshGuides()
	x.guideMark(x.ann, x.news, "Evening", x.evening, x.evening)
	x.svc.syncDVRNow(context.Background())
	if got := x.scheduled(); len(got) != 2 {
		t.Fatalf("with the channel back: %+v", got)
	}
	list = decode[RecordingSeriesList](t, x.do("GET", "/api/v1/recording-series", x.ann, nil)).Series
	if len(list) != 1 || list[0].Problem != "" {
		t.Fatalf("rules %+v", list)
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

// TestNativeSeriesQuota: a series rule's airings count against its owner's
// quota of scheduled recordings, as single recordings do.
func TestNativeSeriesQuota(t *testing.T) {
	x := newNativeFixture(t)
	expect(t, x.do("PUT", "/api/v1/admin/settings/dvr", x.root, map[string]any{"quota_recordings": 1}), http.StatusOK, "")
	w := x.do("POST", "/api/v1/recordings", x.ann, map[string]any{"channel": x.news.String(),
		"start": x.evening.UTC().Format(time.RFC3339), "series": "all"})
	expect(t, w, http.StatusCreated, "")
	x.svc.syncDVRNow(context.Background())
	// Two airings fall within the day ahead; the quota allows one.
	if list := x.scheduled(); len(list) != 1 {
		t.Fatalf("scheduled %d airings over a quota of 1", len(list))
	}
	x.svc.syncDVRNow(context.Background())
	if list := x.scheduled(); len(list) != 1 {
		t.Fatalf("a second sync scheduled %d", len(list))
	}
}

func TestNativeCancel(t *testing.T) {
	for _, whole := range []bool{false, true} {
		t.Run(map[bool]string{false: "airing", true: "series"}[whole], func(t *testing.T) {
			x := nativeSetup(t, "", nil)
			w := x.do("POST", "/api/v1/recordings", x.ann, map[string]any{"channel": x.news.String(), "start": x.evening.UTC().Format(time.RFC3339), "series": "all"})
			expect(t, w, 201, "")
			list := x.scheduled()
			if len(list) != 2 {
				t.Fatalf("scheduled %+v", list)
			}
			path := "/api/v1/recordings/" + list[0].ID
			if whole {
				path = "/api/v1/recording-series/" + list[0].Series
				// A launch beat cancellation, before the DVR mirror caught up.
				x.exec("UPDATE native_recordings SET state='recording' WHERE id=(SELECT upstream_id FROM recordings WHERE id=?)", list[1].ID)
			}
			called := false
			x.probe.onDelete = func() {
				called = true
				if !x.svc.dvr.mu.TryLock() {
					t.Error("delete holds the DVR lock")
					return
				}
				x.svc.dvr.mu.Unlock()
			}
			expect(t, x.do("DELETE", path, x.ann, nil), 204, "")
			if !whole && !called {
				t.Error("missing storage delete")
			}
			for range 2 {
				x.svc.syncDVRNow(t.Context())
			}
			if got := x.scheduled(); len(got) != 1 || got[0].ID != list[1].ID {
				t.Errorf("after sync %+v", got)
			}
			if mark := x.guideMark(x.ann, x.news, "Evening", x.evening, x.evening); mark != nil {
				t.Errorf("canceled airing marked %+v", mark)
			}
			var n int
			if err := x.st.R.QueryRow("SELECT count(*) FROM native_recordings").Scan(&n); err != nil || n != 1 {
				t.Fatalf("native jobs %d: %v", n, err)
			}
		})
	}
}

// A failed DVR insert rolls back the job too, even for a single airing.
func TestNativeScheduleRollback(t *testing.T) {
	x := nativeSetup(t, "", nil)
	rec := x.svc.recorderOf(x.svc.reg.get(x.src))
	p := source.Programme{Title: "Evening", Start: x.evening, Stop: x.evening.Add(time.Hour)}
	want := recRow{ID: newRecordingID(), SourceID: x.src, ChannelItem: x.news.Item, Start: p.Start, Stop: p.Stop, ProgStart: p.Start, ProgStop: p.Stop, UserID: "missing"}
	if err := x.svc.scheduleRec(t.Context(), rec, &want, p); err == nil || want.UpstreamID == "" {
		t.Fatalf("wanted a failed link after scheduling: %v", err)
	}
	var n int
	if err := x.st.R.QueryRow("SELECT count(*) FROM native_recordings").Scan(&n); err != nil || n != 0 {
		t.Fatalf("native jobs %d: %v", n, err)
	}
}

// Removing a source never deletes a recording: it is refused while there
// are any. What was never recorded goes, its cleanup queued.
func TestSourceRemovalKeepsRecordings(t *testing.T) {
	f := newFixture(t, 0)
	_, root := f.user("root", true)
	src := f.playSource(root, "m3u", "tv")
	add := func(id, state, why string, bytes int64) {
		f.exec(`INSERT INTO native_recordings(id,source_id,channel_item,start,stop,state,bytes,error,created_at) VALUES (?,?,'one',1,101,?,?,?,1)`,
			id, src, state, bytes, why)
	}
	add("n-done", "completed", "", 2_500_000_000)
	add("n-now", "recording", "", 0)
	add("n-later", "scheduled", "", 0)
	add("n-going", "failed", "being deleted", 100)
	path := "/api/v1/admin/sources/" + src
	refused := func(want ...string) {
		t.Helper()
		w := f.do("DELETE", path, root, nil)
		expect(t, w, 409, "source_has_recordings")
		for _, s := range want {
			if !strings.Contains(w.Body.String(), s) {
				t.Errorf("no %q in %s", s, w.Body)
			}
		}
		var rows, jobs int
		if err := f.st.R.QueryRow("SELECT (SELECT count(*) FROM native_recordings), (SELECT count(*) FROM recording_cleanup)").Scan(&rows, &jobs); err != nil || rows == 0 || jobs != 0 {
			t.Fatalf("after a refusal: %d recordings, %d cleanup jobs, %v", rows, jobs, err)
		}
	}
	refused("2 recordings (2.5 GB), 1 in progress")
	f.exec("DELETE FROM native_recordings WHERE id = 'n-done'")
	refused("1 recording (0.0 GB), 1 in progress")
	f.exec("DELETE FROM native_recordings WHERE id = 'n-now'")
	expect(t, f.do("DELETE", path, root, nil), 204, "")
	var jobs string
	if err := f.st.R.QueryRow("SELECT min(id) || ' ' || max(id) FROM recording_cleanup").Scan(&jobs); err != nil || jobs != "n-going n-later" {
		t.Fatalf("cleanup jobs %q, %v", jobs, err)
	}
}
