//go:build unix

package playback

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"
)

// A session with Reopen asks for its source again before every run, and
// each run begins a second into the reopened copy (FFmpeg skips that
// much, past a cut's broken first frames), not at the position: the
// player seeks the rest within the playlist.
func TestReopenOnStartAndSeek(t *testing.T) {
	tm := newManager(t, "forever", nil)
	var mu sync.Mutex
	var asked []time.Duration
	req := request(t, "u1", remuxDecision(t))
	req.StartAt = 90*time.Second + 500*time.Millisecond
	req.Reopen = func(_ context.Context, at time.Duration) (time.Duration, error) {
		mu.Lock()
		asked = append(asked, at)
		mu.Unlock()
		return at % time.Minute, nil // a copy from the minute at falls in
	}
	s, err := tm.Start(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	// Skipped by reading, on the output: -ss before -i seeks the archive.
	first := fakeRuns(t, tm.fake)[0]
	if i := slices.Index(first, "-i"); slices.Contains(first[:i], "-ss") || argAfter(first[i:], "-ss") != "1" {
		t.Errorf("first run: %q", first)
	}
	if s.Info().Offset != time.Minute+time.Second {
		t.Errorf("offset %v, want a second past the minute", s.Info().Offset)
	}
	// The seek returns once the run has written past the position.
	at := 40*time.Minute + 48*time.Second
	res, err := s.Seek(context.Background(), at)
	if err != nil || !res.Restarted || res.Offset != 40*time.Minute+time.Second {
		t.Fatalf("seek %+v, %v", res, err)
	}
	if in := s.Info(); in.Offset+in.Ready < at {
		t.Errorf("seek returned with %v written from %v, short of %v", in.Ready, in.Offset, at)
	}
	if runs := fakeRuns(t, tm.fake); len(runs) != 2 || argAfter(runs[1], "-ss") != "1" {
		t.Errorf("second run: %q", runs)
	}
	// A copy that begins before the item's start: only that is skipped.
	s2req := request(t, "u2", remuxDecision(t))
	s2req.Reopen = func(context.Context, time.Duration) (time.Duration, error) { return 30 * time.Second, nil }
	s2, err := tm.Start(context.Background(), s2req)
	if err != nil {
		t.Fatal(err)
	}
	if got := argAfter(fakeRuns(t, tm.fake)[2], "-ss"); got != "30" || s2.Info().Offset != 0 {
		t.Errorf("item start mid-minute: -ss %s, offset %v", got, s2.Info().Offset)
	}
	s2.Stop()
	// Within the new run's minute, a seek needs no restart.
	if res, err := s.Seek(context.Background(), 40*time.Minute+5*time.Second); err != nil || res.Restarted ||
		res.Offset != 40*time.Minute+time.Second {
		t.Errorf("seek within the run: %+v, %v", res, err)
	}
	mu.Lock()
	if !slices.Equal(asked, []time.Duration{req.StartAt, at}) {
		t.Errorf("reopened at %v", asked)
	}
	mu.Unlock()

	// A failed reopen fails the seek, redacted, and leaves no FFmpeg.
	s.reopen = func(context.Context, time.Duration) (time.Duration, error) {
		return 0, errors.New("GET http://provider.example/timeshift/" + secretUser + "/" + secretPass + "/60/x/1.ts: refused")
	}
	if _, err := s.Seek(context.Background(), 5*time.Minute); !errors.Is(err, ErrFailed) {
		t.Fatalf("failed reopen: %v", err)
	} else {
		assertNoSecrets(t, "error", err.Error())
	}
}

// Sessions of a group count toward its limit whether live or not: a
// catch-up program holds one of the source's connections like a channel.
func TestGroupLimitCountsEverySession(t *testing.T) {
	tm := newManager(t, "forever", nil)
	ctx := context.Background()
	live, err := tm.StartLive(ctx, liveRequest(t, "ann", testMedia(), chrome), LiveOptions{Key: "k", Group: "src", MaxInGroup: 2})
	if err != nil {
		t.Fatal(err)
	}
	req := request(t, "bob", remuxDecision(t))
	req.Group, req.MaxInGroup = "src", 2
	vod, err := tm.Start(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if n := tm.GroupSessions("src"); n != 2 {
		t.Errorf("%d sessions in the group", n)
	}
	if _, err := tm.Start(ctx, req); !errors.Is(err, ErrSourceBusy) {
		t.Errorf("third stream: %v", err)
	}
	if _, err := tm.StartLive(ctx, liveRequest(t, "carol", testMedia(), chrome), LiveOptions{Key: "k2", Group: "src", MaxInGroup: 2}); !errors.Is(err, ErrSourceBusy) {
		t.Errorf("a channel past the limit: %v", err)
	}
	// Another source's, or one with no group, is not counted.
	other := request(t, "bob", remuxDecision(t))
	if _, err := tm.Start(ctx, other); err != nil {
		t.Errorf("a session of no group: %v", err)
	}
	vod.Stop()
	if _, err := tm.StartLive(ctx, liveRequest(t, "carol", testMedia(), chrome), LiveOptions{Key: "k2", Group: "src", MaxInGroup: 2}); err != nil {
		t.Errorf("after the catch-up stopped: %v", err)
	}
	live.Stop()
}

// A reopened run that fails before it reaches the position fails the
// seek: the player would otherwise wait on a playlist that never gets there.
func TestReopenedRunFailingShortOfThePosition(t *testing.T) {
	tm := newManager(t, "latefail", nil, "FAKE_SEGMENTS=3")
	req := request(t, "u1", remuxDecision(t))
	req.Reopen = func(_ context.Context, at time.Duration) (time.Duration, error) { return at % time.Minute, nil }
	s, err := tm.Start(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Seek(context.Background(), 20*time.Minute+40*time.Second); !errors.Is(err, ErrFailed) {
		t.Fatalf("seek past what the run wrote: %v", err)
	}
}

// FFmpeg ends the playlist when the muxer fails ("Malformed AAC bitstream"
// on an archive cut): a run that wrote an end and failed still fails the seek.
func TestReopenedRunFailingWithAnEndedPlaylist(t *testing.T) {
	tm := newManager(t, "endfail", nil, "FAKE_SEGMENTS=3")
	req := request(t, "u1", remuxDecision(t))
	req.Reopen = func(_ context.Context, at time.Duration) (time.Duration, error) { return at % time.Minute, nil }
	s, err := tm.Start(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Seek(context.Background(), 20*time.Minute+40*time.Second); !errors.Is(err, ErrFailed) {
		t.Fatalf("seek onto a run that failed: %v", err)
	}
}
