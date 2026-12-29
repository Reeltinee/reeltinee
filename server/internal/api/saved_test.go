//go:build unix

package api

import (
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/recorder"
	"github.com/reeltinee/reeltinee/internal/source"
)

func TestSavedRecordingPosition(t *testing.T) {
	dir, err := recorder.NewDirStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := newFixtureWith(t, 0, mp4Probe, func(o *Options) { o.DVRStorage = dir })
	uid, tok := f.user("root", true)
	src := f.playSource(tok, "m3u", "tv")
	f.exec("INSERT INTO native_recordings(id,source_id,channel_item,start,stop,state,bytes,duration_ms,created_at) VALUES ('n-one',?,'one',1,101,'completed',100,100000,1)", src)
	if err := f.svc.insertRec(t.Context(), recRow{ID: "one", SourceID: src, UpstreamID: "n-one", ChannelItem: "one", UserID: uid, State: source.RecordingCompleted, Bytes: 100}); err != nil {
		t.Fatal(err)
	}
	ref := source.Ref{Source: src, Item: source.RecordingItem("n-one")}
	tk := f.play(tok, ref, "chrome")
	if f.svc.plays.get(tk.ID).native == nil {
		t.Fatal("expected storage playback")
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, tok, map[string]any{"position_ms": 30000}), 204, "")
	p, err := f.svc.watch.Get(t.Context(), uid, ref)
	if err != nil || p.At != 30*time.Second {
		t.Fatalf("saved %+v: %v", p, err)
	}
}

func TestSavedLiveProfile(t *testing.T) {
	f := newFixture(t, 0)
	uid, tok := f.user("root", true)
	src := f.playSource(tok, "fakeplay", "tv")
	pid, _ := f.profileOf(uid)
	f.svc.profiles = true
	tk := f.play(f.profileSession(uid, pid), source.Ref{Source: src, Item: "live-1"}, remuxProfile)
	f.svc.recheck(t.Context(), true)
	if f.svc.plays.get(tk.ID) == nil {
		t.Fatal("ended before limits changed")
	}
	f.exec("UPDATE profiles SET kind='kids', kids_limits='{}' WHERE id=?", pid)
	f.svc.recheck(t.Context(), true)
	if f.svc.plays.get(tk.ID) != nil {
		t.Error("still playing after limits changed")
	}
	a, err := f.svc.accessForProfile(t.Context(), uid, "", true)
	if err != nil || len(a.sources) != 0 {
		t.Fatalf("missing profile: %+v %v", a, err)
	}
}

func TestSavedRetryOnStop(t *testing.T) {
	f := newFixture(t, 0)
	uid, tok := f.user("root", true)
	ref := source.Ref{Source: f.playSource(tok, "fakeplay", "films"), Item: "m1"}
	tk := f.play(tok, ref, "chrome")
	pt := f.svc.plays.get(tk.ID)
	// A missing foreign key makes the first write fail.
	pt.profileID = "missing"
	expect(t, f.do("POST", "/api/v1/playback/"+tk.ID+"/progress", tok, map[string]any{"position_ms": 30000}), 204, "")
	pt.profileID = uid
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, tok, nil), 204, "")
	p, err := f.svc.watch.Get(t.Context(), uid, ref)
	if err != nil || p.At != 30*time.Second {
		t.Fatalf("saved %+v: %v", p, err)
	}
}

func TestSavedPausedStop(t *testing.T) {
	f := newFixture(t, 0)
	uid, tok := f.user("root", true)
	ref := source.Ref{Source: f.playSource(tok, "fakeplay", "films"), Item: "m1"}
	tk := f.play(tok, ref, "chrome")
	path := "/api/v1/playback/" + tk.ID
	pos := map[string]any{"position_ms": 30000, "paused": true}
	expect(t, f.do("POST", path+"/progress", tok, pos), 204, "")
	if err := f.svc.watch.Put(t.Context(), uid, ref, source.Position{Played: true}); err != nil {
		t.Fatal(err)
	}
	expect(t, f.do("DELETE", path, tok, map[string]any{"position_ms": 30000}), 204, "")
	if p, err := f.svc.watch.Get(t.Context(), uid, ref); err != nil || !p.Played {
		t.Fatalf("paused stop overwrote completion: %+v %v", p, err)
	}
}
