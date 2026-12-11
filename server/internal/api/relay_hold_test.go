package api

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// archive is an upstream that counts its requests and sends body in
// small pieces, a little at a time, as a provider's archive comes.
type archive struct {
	srv   *httptest.Server
	opens atomic.Int32
	body  []byte
}

func newArchive(t *testing.T, body []byte, contentType string) *archive {
	t.Helper()
	a := &archive{body: body}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.opens.Add(1)
		w.Header().Set("Content-Type", contentType)
		rest := a.body
		if rg := r.Header.Get("Range"); strings.HasPrefix(rg, "bytes=") && rg != "bytes=0-" {
			var from int
			if _, err := fmt.Sscanf(rg, "bytes=%d-", &from); err == nil && from < len(rest) {
				rest = rest[from:]
				w.Header().Set("Content-Range", "bytes "+strconv.Itoa(from)+"-"+strconv.Itoa(len(a.body)-1)+"/"+strconv.Itoa(len(a.body)))
				w.WriteHeader(http.StatusPartialContent)
			}
		}
		for len(rest) > 0 {
			n := min(4096, len(rest))
			if _, err := w.Write(rest[:n]); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			rest = rest[n:]
			time.Sleep(time.Millisecond)
		}
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func newHoldRelay(t *testing.T, upstream string, hold bool) (*Relay, string, string, func()) {
	t.Helper()
	r, err := NewRelay(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	st, token, revoke, err := r.add("src", http.DefaultClient, source.Stream{URL: upstream})
	if err != nil {
		t.Fatal(err)
	}
	if hold {
		r.hold(token)
	}
	return r, st.URL, token, revoke
}

// get reads at most n bytes of u (all if n < 0) with FFmpeg's Range.
func get(t *testing.T, u, rg string, n int) []byte {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("Range", rg)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var rd io.Reader = resp.Body
	if n >= 0 {
		rd = io.LimitReader(resp.Body, int64(n))
	}
	b, err := io.ReadAll(rd)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func testBody(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + i/251)
	}
	return b
}

func TestRelayHoldGivesTheProbesReadToTheNext(t *testing.T) {
	body := testBody(300 << 10)
	a := newArchive(t, body, "video/mp2t")
	_, u, _, _ := newHoldRelay(t, a.srv.URL+"/timeshift/x.ts", true)

	if got := get(t, u, "bytes=0-", 50<<10); !bytes.Equal(got, body[:50<<10]) {
		t.Fatalf("probe read %d bytes, not the archive's start", len(got))
	}
	if got := get(t, u, "bytes=0-", -1); !bytes.Equal(got, body) {
		t.Fatalf("second read: %d bytes, want the whole %d from the start", len(got), len(body))
	}
	if n := a.opens.Load(); n != 1 {
		t.Fatalf("archive opened %d times, want 1", n)
	}
	// Held once: a third read (FFmpeg restarted) opens the archive again.
	if got := get(t, u, "bytes=0-", 1000); !bytes.Equal(got, body[:1000]) {
		t.Fatal("third read: not the archive's start")
	}
	if n := a.opens.Load(); n != 2 {
		t.Fatalf("archive opened %d times after a third read, want 2", n)
	}
}

func TestRelayWithoutHoldOpensEachRead(t *testing.T) {
	body := testBody(20 << 10)
	a := newArchive(t, body, "video/mp2t")
	_, u, _, _ := newHoldRelay(t, a.srv.URL+"/x.ts", false)
	get(t, u, "bytes=0-", 1000)
	get(t, u, "bytes=0-", -1)
	if n := a.opens.Load(); n != 2 {
		t.Fatalf("archive opened %d times, want 2", n)
	}
}

func TestRelayHoldEndsAfterHoldFor(t *testing.T) {
	defer func(d time.Duration) { holdFor = d }(holdFor)
	holdFor = 30 * time.Millisecond
	body := testBody(64 << 10)
	a := newArchive(t, body, "video/mp2t")
	_, u, _, _ := newHoldRelay(t, a.srv.URL+"/x.ts", true)
	get(t, u, "bytes=0-", 1000)
	time.Sleep(150 * time.Millisecond)
	if got := get(t, u, "bytes=0-", -1); !bytes.Equal(got, body) {
		t.Fatal("read after the hold ended: not the whole archive")
	}
	if n := a.opens.Load(); n != 2 {
		t.Fatalf("archive opened %d times, want 2 (the hold gave up)", n)
	}
}

func TestRelayHoldDroppedByRetarget(t *testing.T) {
	first := newArchive(t, testBody(64<<10), "video/mp2t")
	other := []byte(strings.Repeat("seek ", 1000))
	second := newArchive(t, other, "video/mp2t")
	r, u, token, _ := newHoldRelay(t, first.srv.URL+"/x.ts", true)
	get(t, u, "bytes=0-", 1000)
	if err := r.retarget(token, source.Stream{URL: second.srv.URL + "/y.ts"}); err != nil {
		t.Fatal(err)
	}
	if got := get(t, u, "bytes=0-", -1); !bytes.Equal(got, other) {
		t.Fatal("after a retarget the read wasn't the new target's")
	}
}

func TestRelayHoldKeptByARetargetToTheSameStream(t *testing.T) {
	body := testBody(64 << 10)
	a := newArchive(t, body, "video/mp2t")
	r, u, token, _ := newHoldRelay(t, a.srv.URL+"/x.ts", true)
	get(t, u, "bytes=0-", 1000)
	// A catch-up session's first run reopens the minute it probed.
	if err := r.retarget(token, source.Stream{URL: a.srv.URL + "/x.ts"}); err != nil {
		t.Fatal(err)
	}
	if got := get(t, u, "bytes=0-", -1); !bytes.Equal(got, body) {
		t.Fatal("read after a same-stream retarget: not the whole archive")
	}
	if n := a.opens.Load(); n != 1 {
		t.Fatalf("archive opened %d times, want 1", n)
	}
}

func TestRelayHoldDroppedByRevoke(t *testing.T) {
	a := newArchive(t, testBody(64<<10), "video/mp2t")
	r, u, token, revoke := newHoldRelay(t, a.srv.URL+"/x.ts", true)
	get(t, u, "bytes=0-", 1000)
	revoke()
	r.mu.Lock()
	n := len(r.entries)
	r.mu.Unlock()
	if n != 0 {
		t.Fatal("revoke left the entry")
	}
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("revoked token %s answered %d", token[:4], resp.StatusCode)
	}
}

func TestRelayHoldLeavesRangesToTheUpstream(t *testing.T) {
	body := testBody(64 << 10)
	a := newArchive(t, body, "video/mp2t")
	_, u, _, _ := newHoldRelay(t, a.srv.URL+"/x.ts", true)
	if got := get(t, u, "bytes=1000-", -1); !bytes.Equal(got, body[1000:]) {
		t.Fatalf("ranged read: %d bytes, want %d", len(got), len(body)-1000)
	}
	// The ranged read held nothing: the first whole read is still held.
	get(t, u, "bytes=0-", 1000)
	get(t, u, "bytes=0-", -1)
	if n := a.opens.Load(); n != 2 {
		t.Fatalf("archive opened %d times, want 2", n)
	}
}

func TestRelayHoldNeverHoldsAPlaylist(t *testing.T) {
	pl := []byte("#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXTINF:4,\nhttp://cdn.example/seg1.ts\n#EXT-X-ENDLIST\n")
	a := newArchive(t, pl, "application/octet-stream")
	_, u, _, _ := newHoldRelay(t, a.srv.URL+"/timeshift/x", true)
	got := get(t, u, "bytes=0-", -1)
	if bytes.Contains(got, []byte("cdn.example/seg1.ts\n")) || !bytes.Contains(got, []byte("/relay/")) {
		t.Fatalf("playlist not rewritten:\n%s", got)
	}
}

func TestRelayHoldOverflowReadsOn(t *testing.T) {
	defer func(n int) { holdMax = n }(holdMax)
	holdMax = 8 << 10
	body := testBody(100 << 10)
	a := newArchive(t, body, "video/mp2t")
	_, u, _, _ := newHoldRelay(t, a.srv.URL+"/x.ts", true)
	// A first reader that wants more than a hold keeps gets it all.
	if got := get(t, u, "bytes=0-", -1); !bytes.Equal(got, body) {
		t.Fatalf("first read past holdMax: %d bytes, want %d", len(got), len(body))
	}
	if got := get(t, u, "bytes=0-", -1); !bytes.Equal(got, body) {
		t.Fatal("next read: not the whole archive")
	}
	if n := a.opens.Load(); n != 2 {
		t.Fatalf("archive opened %d times, want 2 (nothing held past holdMax)", n)
	}
}

// TestRelayCheckStart: checkStart opens a stream's read before anything
// reads it and reports what its start shows, and the next reader (the
// probe) still gets the whole stream from its first byte, on that one
// request.
func TestRelayCheckStart(t *testing.T) {
	ts := captureTS(t, "h264-a53-captions.ts")
	for _, tc := range []struct {
		name string
		body []byte
		want int
	}{
		{"decodable", ts, startDecodable},
		{"no parameter sets", repeatTo(withoutParamSets(t, ts), tsJoinScanFor+tsPacket), startNoParams},
		{"not MPEG-TS", testBody(50000), startUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newArchive(t, tc.body, "video/mp2t")
			r, u, token, _ := newHoldRelay(t, a.srv.URL+"/archive.ts", false)
			c := r.checkStart(context.Background(), token)
			if c.status != http.StatusOK || c.start != tc.want {
				t.Fatalf("status %d, start %d; want 200, %d", c.status, c.start, tc.want)
			}
			if c.answered <= 0 || c.firstByte < c.answered || c.decided < c.firstByte || c.read <= 0 {
				t.Errorf("timings: %+v", c)
			}
			if again := r.checkStart(context.Background(), token); again.start != tc.want {
				t.Errorf("checked again: %d", again.start)
			}
			if got := get(t, u, "bytes=0-", -1); !bytes.Equal(got, tc.body) {
				t.Errorf("the probe read %d bytes, want the whole %d", len(got), len(tc.body))
			}
			if n := a.opens.Load(); n != 1 {
				t.Errorf("%d upstream opens, want 1", n)
			}
		})
	}
}

// TestRelayCheckStartBusy: an upstream that has no connection free (503)
// is reported as it answered, and the token's reads go upstream as usual.
func TestRelayCheckStartBusy(t *testing.T) {
	var opens atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		opens.Add(1)
		http.Error(w, "No available stream slot", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	r, _, token, _ := newHoldRelay(t, srv.URL+"/archive.ts", false)
	if c := r.checkStart(context.Background(), token); c.status != http.StatusServiceUnavailable || c.start != startPending {
		t.Fatalf("got %+v", c)
	}
	r.mu.Lock()
	held := r.entries[token].hold
	r.mu.Unlock()
	if held || opens.Load() != 1 {
		t.Errorf("hold %v after a refusal, %d opens", held, opens.Load())
	}
}
