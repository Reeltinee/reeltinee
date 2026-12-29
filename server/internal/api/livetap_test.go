package api

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// liveUpstream serves ts as a live channel: no length, a piece at a time
// until the client goes, from part way into it (not at a picture with
// parameter sets). requests counts the requests; gone, those whose client
// went away.
type liveUpstream struct {
	srv      *httptest.Server
	requests atomic.Int32
	gone     atomic.Int32
}

func newLiveUpstream(t *testing.T, ts []byte, length bool) *liveUpstream {
	t.Helper()
	u := &liveUpstream{}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.requests.Add(1)
		defer func() {
			if r.Context().Err() != nil {
				u.gone.Add(1)
			}
		}()
		w.Header().Set("Content-Type", "video/mp2t")
		start := 20 * tsPacket
		if length {
			w.Header().Set("Content-Length", strconv.Itoa(len(ts)-start))
			w.Write(ts[start:])
			return
		}
		w.WriteHeader(http.StatusOK)
		for i := 0; ; i++ {
			off := start + (i*5*tsPacket)%(len(ts)-start-5*tsPacket)
			if _, err := w.Write(ts[off : off+5*tsPacket]); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(2 * time.Millisecond):
			}
		}
	}))
	t.Cleanup(u.srv.Close)
	return u
}

// readSome reads n bytes of a relay URL and hangs up.
func readSome(t *testing.T, u string, n int) []byte {
	t.Helper()
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("Range", "bytes=0-") // as FFmpeg asks
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(resp.Body, b); err != nil {
		t.Fatal(err)
	}
	return b
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A channel's probe and the reader after it share one request to the
// provider: both start at the picture with the parameter sets, the PAT
// and PMT first, and the second gets what the first already read. A third
// reader gets a request of its own, and revoking the token hangs up.
func TestRelayLiveTap(t *testing.T) {
	ts := captureTS(t, "mpeg2-a53-captions.ts")
	up := newLiveUpstream(t, ts, false)
	relay, err := NewRelay(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { relay.Close() })
	s, token, revoke, err := relay.add("src", http.DefaultClient, source.Stream{URL: up.srv.URL + "/live/1.ts", Live: true})
	if err != nil {
		t.Fatal(err)
	}
	relay.share(token)

	var j tsJoin
	j.feed(ts[20*tsPacket:])
	if !j.found {
		t.Fatal("the fixture has no picture with a sequence header after packet 20")
	}
	want := append(append([]byte(nil), j.prefix...), ts[20*tsPacket+int(j.off):][:4*tsPacket]...)

	first := readSome(t, s.URL, 200*tsPacket)
	if !bytes.Equal(first[:len(want)], want) {
		t.Fatal("the probe didn't start at the PAT, the PMT and the picture with the sequence header")
	}
	second := readSome(t, s.URL, 300*tsPacket)
	if !bytes.Equal(second[:200*tsPacket], first) {
		t.Fatal("the second reader didn't start where the first did")
	}
	if n := up.requests.Load(); n != 1 {
		t.Fatalf("%d requests to the provider for two readers, want 1", n)
	}
	waitFor(t, "the shared request to end", func() bool { return up.gone.Load() == 1 })

	readSome(t, s.URL, 10*tsPacket)
	if n := up.requests.Load(); n != 2 {
		t.Fatalf("%d requests after a third reader, want 2", n)
	}

	// A new token: the first reader still reading when it is revoked.
	s2, _, revoke2, _ := relay.add("src", http.DefaultClient, source.Stream{URL: up.srv.URL + "/live/2.ts", Live: true})
	resp, err := http.Get(s2.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	io.ReadFull(resp.Body, make([]byte, tsPacket))
	revoke2()
	waitFor(t, "revoking to hang up", func() bool { return up.gone.Load() == 3 })
	revoke()
}

// Past the hold, the reader after the probe gets a request of its own.
func TestRelayLiveTapHold(t *testing.T) {
	defer func(d time.Duration) { liveTapHold = d }(liveTapHold)
	liveTapHold = 50 * time.Millisecond
	ts := captureTS(t, "h264-a53-captions.ts")
	up := newLiveUpstream(t, ts, false)
	relay, _ := NewRelay(nil)
	t.Cleanup(func() { relay.Close() })
	s, token, revoke, _ := relay.add("src", http.DefaultClient, source.Stream{URL: up.srv.URL + "/live.ts", Live: true})
	defer revoke()
	relay.share(token)
	readSome(t, s.URL, 50*tsPacket)
	waitFor(t, "the hold to end the request", func() bool { return up.gone.Load() == 1 })
	readSome(t, s.URL, 50*tsPacket)
	if n := up.requests.Load(); n != 2 {
		t.Fatalf("%d requests, want 2", n)
	}
}

// Without share (no probe ran: the ingest read first, then started again),
// each read is the provider's own, still from a picture it can decode.
func TestRelayLiveTapNotShared(t *testing.T) {
	ts := captureTS(t, "mpeg2-a53-captions.ts")
	up := newLiveUpstream(t, ts, false)
	relay, _ := NewRelay(nil)
	t.Cleanup(func() { relay.Close() })
	s, _, revoke, _ := relay.add("src", http.DefaultClient, source.Stream{URL: up.srv.URL + "/live.ts", Live: true})
	defer revoke()
	a := readSome(t, s.URL, 20*tsPacket)
	b := readSome(t, s.URL, 20*tsPacket)
	if n := up.requests.Load(); n != 2 {
		t.Fatalf("%d requests, want 2", n)
	}
	if !bytes.Equal(a, b) || a[0] != tsSync || a[1]&0x1f != 0 || a[2] != 0 {
		t.Fatal("each read should start at the PAT, the PMT and the same picture")
	}
}

// A reader that attaches after the picture to join at was found, as on a
// busy server, still starts there: nothing is let go before it reads.
func TestLiveTapKeepsTheStartForALateReader(t *testing.T) {
	ts := captureTS(t, "mpeg2-a53-captions.ts")[20*tsPacket:]
	var j tsJoin
	j.feed(ts)
	if !j.found || len(ts) < int(j.off)+100*tsPacket {
		t.Fatal("the fixture has no picture with 100 packets after it")
	}
	want := append(append([]byte(nil), j.prefix...), ts[j.off:][:100*tsPacket]...)
	body, provider := io.Pipe()
	tap := newLiveTap(&http.Response{StatusCode: http.StatusOK, Header: http.Header{}}, body, func() {}, false, time.Now(), time.Now())
	defer tap.close()
	// The pipe stays open, so the tap then waits for more, as on a channel.
	go provider.Write(ts)
	waitFor(t, "the tap to find the picture and read past it", func() bool {
		tap.mu.Lock()
		defer tap.mu.Unlock()
		return tap.join.decided && tap.base+int64(len(tap.data)) >= tap.join.off+100*tsPacket
	})
	r, ok := tap.attach()
	if !ok {
		t.Fatal("the tap took no reader")
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := httptest.NewRecorder()
	served := make(chan struct{})
	go func() { tap.serve(ctx, w, r); close(served) }()
	waitFor(t, "the reader to catch up", func() bool {
		tap.mu.Lock()
		defer tap.mu.Unlock()
		return r.pos >= tap.join.off+100*tsPacket
	})
	cancel()
	<-served
	if got := w.Body.Bytes(); !bytes.HasPrefix(got, want) {
		t.Fatal("the late reader didn't start at the PAT, the PMT and the picture")
	}
}

// While no reader has attached, a tap, shared or not, keeps liveTapKeep and
// at most one read more: the provider waits. A reader, or the tap closing,
// lets it go on.
func TestLiveTapWaitsForItsFirstReader(t *testing.T) {
	ts := captureTS(t, "mpeg2-a53-captions.ts")[20*tsPacket:]
	for _, c := range []struct{ share, closing bool }{{false, false}, {false, true}, {true, false}, {true, true}} {
		body, provider := io.Pipe()
		tap := newLiveTap(&http.Response{StatusCode: http.StatusOK, Header: http.Header{}}, body, func() {}, c.share, time.Now(), time.Now())
		defer tap.close()
		var sent atomic.Int64
		over := make(chan struct{})
		go func() {
			for {
				n, err := provider.Write(ts)
				sent.Add(int64(n))
				if err != nil {
					break
				}
			}
			over <- struct{}{}
		}()
		waitFor(t, "the tap to fill", func() bool { return sent.Load() > liveTapKeep })
		time.Sleep(50 * time.Millisecond)
		tap.mu.Lock()
		kept := len(tap.data)
		tap.mu.Unlock()
		if kept > liveTapKeep+liveTapChunk {
			t.Fatalf("share %v: the tap keeps %d bytes with no reader, want at most %d", c.share, kept, liveTapKeep+liveTapChunk)
		}
		if !c.closing {
			r, ok := tap.attach()
			if !ok {
				t.Fatal("the tap took no reader")
			}
			ctx, cancel := context.WithCancel(context.Background())
			served := make(chan struct{})
			go func() {
				tap.serve(ctx, discardResponse{http.Header{}}, r)
				served <- struct{}{}
			}()
			was := sent.Load()
			waitFor(t, "the provider to go on once a reader is there", func() bool { return sent.Load() > was+liveTapKeep })
			cancel()
			<-served // the only reader left: that closes the tap
		} else {
			tap.close()
		}
		select {
		case <-over:
		case <-time.After(5 * time.Second):
			t.Fatal("the provider's stream wasn't let go")
		}
		tap.mu.Lock()
		if tap.data != nil {
			t.Error("a closed tap keeps data")
		}
		tap.mu.Unlock()
	}
}

type discardResponse struct{ h http.Header }

func (d discardResponse) Header() http.Header         { return d.h }
func (d discardResponse) WriteHeader(int)             {}
func (d discardResponse) Write(b []byte) (int, error) { return len(b), nil }

// A stream with no picture tsJoin can join at is handed on from its start
// after liveJoinWait, not after tsJoinScanFor bytes.
func TestRelayLiveTapNoJoin(t *testing.T) {
	null := make([]byte, 400*tsPacket)
	for i := 0; i < len(null); i += tsPacket {
		null[i], null[i+1], null[i+2], null[i+3] = tsSync, 0x1f, 0xff, 0x10
	}
	up := newLiveUpstream(t, append(make([]byte, 20*tsPacket), null...), false)
	relay, _ := NewRelay(nil)
	t.Cleanup(func() { relay.Close() })
	s, _, revoke, _ := relay.add("src", http.DefaultClient, source.Stream{URL: up.srv.URL + "/radio.ts", Live: true})
	defer revoke()
	began := time.Now()
	readSome(t, s.URL, 10*tsPacket)
	if d := time.Since(began); d < liveJoinWait-100*time.Millisecond || d > liveJoinWait+2*time.Second {
		t.Fatalf("first bytes after %v, want about %v", d, liveJoinWait)
	}
}

// Nothing is shared for a stream that isn't a channel, or a channel the
// provider answers with a length (a file, not a live stream).
func TestRelayLiveTapOnlyLive(t *testing.T) {
	ts := captureTS(t, "mpeg2-a53-captions.ts")
	for _, c := range []struct {
		name   string
		live   bool
		length bool
	}{{"not live", false, false}, {"live with a length", true, true}} {
		up := newLiveUpstream(t, ts, c.length)
		relay, _ := NewRelay(nil)
		s, _, revoke, _ := relay.add("src", http.DefaultClient, source.Stream{URL: up.srv.URL + "/x.ts", Live: c.live})
		a := readSome(t, s.URL, 10*tsPacket)
		readSome(t, s.URL, 10*tsPacket)
		if n := up.requests.Load(); n != 2 {
			t.Errorf("%s: %d requests for two readers, want 2", c.name, n)
		}
		if !bytes.Equal(a, ts[20*tsPacket:30*tsPacket]) {
			t.Errorf("%s: not handed on as it came", c.name)
		}
		revoke()
		relay.Close()
	}
}

// The tap records when its read reached each step, for the probe's log:
// the request, the provider's answer, the first bytes and the join point,
// in that order. A URL the relay didn't make has none.
func TestRelayUpstreamTimes(t *testing.T) {
	ts := captureTS(t, "mpeg2-a53-captions.ts")
	up := newLiveUpstream(t, ts, false)
	relay, err := NewRelay(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { relay.Close() })
	s, token, revoke, err := relay.add("src", http.DefaultClient, source.Stream{URL: up.srv.URL + "/live/1.ts", Live: true})
	if err != nil {
		t.Fatal(err)
	}
	defer revoke()
	if _, ok := relay.UpstreamTimes(s); ok {
		t.Fatal("times before any read")
	}
	relay.share(token)
	before := time.Now()
	readSome(t, s.URL, 50*tsPacket)
	u, ok := relay.UpstreamTimes(s)
	if !ok {
		t.Fatal("no times after a read")
	}
	steps := []time.Time{before, u.Asked, u.Answered, u.FirstByte, u.Joined}
	for i := 1; i < len(steps); i++ {
		if steps[i].IsZero() || steps[i].Before(steps[i-1]) {
			t.Fatalf("step %d at %v, the one before at %v", i, steps[i], steps[i-1])
		}
	}
	if !u.JoinFound {
		t.Fatal("the join point wasn't found")
	}
	if _, ok := relay.UpstreamTimes(source.Stream{URL: up.srv.URL + "/live/1.ts", Live: true}); ok {
		t.Fatal("times for a URL the relay didn't make")
	}
}
