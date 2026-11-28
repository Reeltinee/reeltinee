//go:build unix

package playback

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func copyDecision() Decision {
	return Decision{Method: Remux, Video: VideoPlan{Action: Copy, Codec: "mpeg2video"},
		Audio: AudioPlan{Index: 1, Action: Copy, Codec: "ac3"}, Reasons: []string{"copied for the Reeltinee engine"}}
}

func TestCopyArgs(t *testing.T) {
	j := Job{Stream: testStream(), Media: liveMedia(), Decision: copyDecision(), Run: 2, SegmentDuration: 4 * time.Second}
	j.Media.Container = "mpegts"
	args, err := CopyArgs(j)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range [][]string{
		{"-map", "0:0"}, {"-map", "0:1"}, {"-c", "copy"}, {"-hls_playlist_type", "event"}, {"-hls_list_size", "0"},
		{"-hls_segment_type", "mpegts"}, {"-hls_segment_filename", "r2_raw0_%06d.ts"}, {"-hls_time", "4"},
	} {
		if !hasSeq(args, want...) {
			t.Errorf("no %q in %q", want, args)
		}
	}
	if args[len(args)-1] != "r2_raw0.m3u8" || slices.Contains(args, "-ss") || slices.Contains(args, "-hls_fmp4_init_filename") {
		t.Errorf("args %q", args)
	}
	// A seekable source is seeked; an archive is read from its start.
	j.Start = 90 * time.Second
	args, _ = CopyArgs(j)
	if i, k := slices.Index(args, "-ss"), slices.Index(args, "-i"); i < 0 || i > k || !slices.Contains(args, "-noaccurate_seek") {
		t.Errorf("seek: %q", args)
	}
	j.Unseekable = true
	args, _ = CopyArgs(j)
	if i, k := slices.Index(args, "-ss"), slices.Index(args, "-i"); i < k {
		t.Errorf("an archive seeked: %q", args)
	}
	j.Live = true
	if _, err := CopyArgs(j); err == nil {
		t.Error("a live copy run")
	}
}

// A copy session copies the source into MPEG-TS segments, served as its
// raw ingest: no master, no conversion slot.
func TestCopySession(t *testing.T) {
	checkGoroutines(t)
	tm := rawManager(t, `FAKE_PROBE_JSON={"streams":[{"codec_name":"mpeg2video"}]}`)
	tm.SetMaxTranscodes(1)
	busy, err := tm.Start(context.Background(), request(t, "bob", transcodeDecision(t)))
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Stop()
	req := request(t, "ann", copyDecision())
	req.Media = liveMedia()
	req.Media.Duration = time.Hour
	req.Copy = true
	s, err := tm.Start(context.Background(), req)
	if err != nil {
		t.Fatalf("a copy at conversion capacity: %v", err)
	}
	defer s.Stop()
	raw := fakeLines(t, tm.fake, "raw_args")
	if len(raw) != 1 || !strings.Contains(raw[0], "event") {
		t.Fatalf("copy run args %q", raw)
	}
	w := rawGet(t, func(w http.ResponseWriter, r *http.Request) {
		tm.ServeRaw(w, r, s.ID(), RawPlaylist, func(n string) string { return n + "?sig=x" })
	})
	seg := regexp.MustCompile(`(?m)^(r1_raw0_[0-9]{6}\.ts)\?sig=x$`).FindStringSubmatch(w.Body.String())
	if w.Code != http.StatusOK || seg == nil {
		t.Fatalf("raw playlist: %d\n%s", w.Code, w.Body)
	}
	if w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRaw(w, r, s.ID(), seg[1], nil) }); w.Code != http.StatusOK ||
		w.Header().Get("Content-Type") != "video/mp2t" {
		t.Errorf("segment: %d", w.Code)
	}
	if w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServeRawProbe(w, r, s.ID(), "streams") }); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), "mpeg2video") {
		t.Errorf("probe: %d %s", w.Code, w.Body)
	}
	if w := rawGet(t, func(w http.ResponseWriter, r *http.Request) { tm.ServePlaylist(w, r, s.ID(), MasterPlaylist, nil) }); w.Code != http.StatusNotFound {
		t.Errorf("a copy session's master: %d", w.Code)
	}
	if err := s.EnableRaw(); err != ErrNotLive {
		t.Errorf("EnableRaw: %v", err)
	}

	// Only a remux that isn't live is copied.
	bad := req
	bad.Decision = transcodeDecision(t)
	if _, err := tm.Start(context.Background(), bad); err == nil {
		t.Error("a copy session of a transcode")
	}
}
