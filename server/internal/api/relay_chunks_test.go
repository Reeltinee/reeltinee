package api

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// rangedFile is an upstream serving body with range support (or, with
// noRanges, always whole), noting each request's Range.
type rangedFile struct {
	srv      *httptest.Server
	body     []byte
	noRanges bool

	mu     sync.Mutex
	ranges []string
}

func newRangedFile(t *testing.T, size int, noRanges bool) *rangedFile {
	t.Helper()
	f := &rangedFile{body: make([]byte, size), noRanges: noRanges}
	for i := range f.body {
		f.body[i] = byte(i * 7 % 251)
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.ranges = append(f.ranges, r.Header.Get("Range"))
		f.mu.Unlock()
		w.Header().Set("Content-Type", "video/x-matroska")
		if f.noRanges {
			w.Write(f.body)
			return
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(f.body))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *rangedFile) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ranges...)
}

func (f *rangedFile) reset() {
	f.mu.Lock()
	f.ranges = nil
	f.mu.Unlock()
}

// fetchRange reads u with Range rg ("" for none): the status, the body
// and the Content-Range.
func fetchRange(t *testing.T, u, rg string) (int, []byte, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	if rg != "" {
		req.Header.Set("Range", rg)
	}
	resp, err := relayClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, b, resp.Header.Get("Content-Range")
}

var boundedPiece = regexp.MustCompile(`^bytes=(\d+)-(\d+)$`)

// A thumbnail token's reads reach the upstream only as bounded requests
// for whole pieces on piece boundaries, each piece once, however the
// stream is asked for; the answers are the bytes asked for.
func TestRelayChunkedReadsBoundedPieces(t *testing.T) {
	size := 5*relayChunkSize + 1234
	f := newRangedFile(t, size, false)
	r, err := NewRelay(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	st, _, revoke, err := r.addChunked("src", relayClient, source.Stream{URL: f.srv.URL + "/film.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	defer revoke()

	c := int64(relayChunkSize)
	for _, tc := range []struct {
		rg          string
		status      int
		first, last int64
	}{
		{"", http.StatusOK, 0, int64(size) - 1},
		{"bytes=0-", http.StatusPartialContent, 0, int64(size) - 1},
		{"bytes=1-1", http.StatusPartialContent, 1, 1},
		{fmt.Sprintf("bytes=%d-%d", c-10, c+10), http.StatusPartialContent, c - 10, c + 10},
		{fmt.Sprintf("bytes=%d-", 4*c+5), http.StatusPartialContent, 4*c + 5, int64(size) - 1},
		{fmt.Sprintf("bytes=%d-%d", 5*c, 9*c), http.StatusPartialContent, 5 * c, int64(size) - 1},
	} {
		status, body, cr := fetchRange(t, st.URL, tc.rg)
		if status != tc.status || !bytes.Equal(body, f.body[tc.first:tc.last+1]) {
			t.Errorf("%q: %d, %d bytes, want %d, bytes %d-%d", tc.rg, status, len(body), tc.status, tc.first, tc.last)
		}
		if want := fmt.Sprintf("bytes %d-%d/%d", tc.first, tc.last, size); tc.status == http.StatusPartialContent && cr != want {
			t.Errorf("%q: Content-Range %q, want %q", tc.rg, cr, want)
		}
	}
	if status, _, cr := fetchRange(t, st.URL, fmt.Sprintf("bytes=%d-", size)); status != http.StatusRequestedRangeNotSatisfiable ||
		cr != "bytes */"+strconv.Itoa(size) {
		t.Errorf("past the end: %d %q", status, cr)
	}

	seen := map[string]bool{}
	for _, rg := range f.asked() {
		m := boundedPiece.FindStringSubmatch(rg)
		if m == nil {
			t.Errorf("upstream asked %q, not a bounded range", rg)
			continue
		}
		first, _ := strconv.ParseInt(m[1], 10, 64)
		last, _ := strconv.ParseInt(m[2], 10, 64)
		if first%c != 0 || last != first+c-1 {
			t.Errorf("upstream asked %q, not one piece", rg)
		}
		if seen[rg] {
			t.Errorf("upstream asked %q twice", rg)
		}
		seen[rg] = true
	}
	if len(seen) != 6 { // six pieces; past the end is known from the last
		t.Errorf("upstream asked %v", f.asked())
	}
}

// A reader that stops early has pulled at most the piece it stopped in,
// however much of the stream it asked for.
func TestRelayChunkedStopsWithItsReader(t *testing.T) {
	f := newRangedFile(t, 64*relayChunkSize, false)
	r, err := NewRelay(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	st, _, revoke, err := r.addChunked("src", relayClient, source.Stream{URL: f.srv.URL + "/film.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	defer revoke()
	req, _ := http.NewRequest(http.MethodGet, st.URL, nil)
	req.Header.Set("Range", "bytes=1000-")
	resp, err := relayClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(resp.Body, make([]byte, relayChunkSize)); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	time.Sleep(100 * time.Millisecond)
	// What the relay may have written into the sockets ahead of the
	// reader is bounded by their buffers, not by the stream.
	if n := len(f.asked()); n > 2+(8<<20)/relayChunkSize {
		t.Errorf("a reader of two pieces pulled %d: %v", n, f.asked())
	}
}

// A playback token's Range reaches the upstream as FFmpeg sent it; an
// upstream that answers a thumbnail token's range with the whole stream
// is read as a playback token's is.
func TestRelayUnchunkedForwardsRange(t *testing.T) {
	f := newRangedFile(t, 3*relayChunkSize, false)
	whole := newRangedFile(t, 3*relayChunkSize, true)
	r, err := NewRelay(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	play, _, revoke, err := r.add("src", relayClient, source.Stream{URL: f.srv.URL + "/film.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	defer revoke()
	thumbs, _, revoke2, err := r.addChunked("src", relayClient, source.Stream{URL: whole.srv.URL + "/film.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	defer revoke2()
	if status, body, _ := fetchRange(t, play.URL, "bytes=1000-"); status != http.StatusPartialContent || !bytes.Equal(body, f.body[1000:]) {
		t.Errorf("playback token: %d, %d bytes", status, len(body))
	}
	if got := f.asked(); len(got) != 1 || got[0] != "bytes=1000-" {
		t.Errorf("playback token asked the upstream %v", got)
	}
	f.reset()
	for range 2 {
		if status, body, _ := fetchRange(t, thumbs.URL, "bytes=0-"); status != http.StatusOK || !bytes.Equal(body, whole.body) {
			t.Errorf("thumbnail token, upstream without ranges: %d, %d bytes", status, len(body))
		}
	}
	// The first read found the upstream ignores ranges: the second is
	// relayed as is, without a piece's request first.
	if got := whole.asked(); len(got) != 3 || got[2] != "bytes=0-" {
		t.Errorf("thumbnail token, upstream without ranges, asked %v", got)
	}
}

func TestParseByteRange(t *testing.T) {
	for _, tc := range []struct {
		in          string
		first, last int64
		ranged, ok  bool
	}{
		{"", 0, -1, false, true},
		{"bytes=0-", 0, -1, true, true},
		{"bytes=10-20", 10, 20, true, true},
		{"bytes=-500", 0, 0, false, false},
		{"bytes=0-1,5-6", 0, 0, false, false},
		{"bytes=20-10", 0, 0, false, false},
		{"items=0-1", 0, 0, false, false},
	} {
		first, last, ranged, ok := parseByteRange(tc.in)
		if first != tc.first || last != tc.last || ranged != tc.ranged || ok != tc.ok {
			t.Errorf("%q: %d %d %v %v", tc.in, first, last, ranged, ok)
		}
	}
}
