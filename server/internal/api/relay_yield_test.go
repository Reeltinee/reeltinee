package api

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// A thumbnail's piece waits while a conversion of the same stream is
// reading it, for at most relayYieldMax, and not once the conversion
// pauses, nor for a conversion of another stream.
func TestRelayThumbnailsWaitBehindConversion(t *testing.T) {
	body := make([]byte, 4*relayChunkSize)
	for i := range body {
		body[i] = byte(i % 253)
	}
	pause := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
			return
		}
		// A conversion's read: a trickle until told to pause, then
		// nothing until the client goes.
		w.Header().Set("Content-Length", "1000000000")
		fl := w.(http.Flusher)
		for {
			select {
			case <-pause:
				<-r.Context().Done()
				return
			case <-r.Context().Done():
				return
			case <-time.After(20 * time.Millisecond):
				w.Write(make([]byte, 1024))
				fl.Flush()
			}
		}
	}))
	t.Cleanup(up.Close)
	r, err := NewRelay(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	conv, _, revokeConv, err := r.add("src", relayClient, source.Stream{URL: up.URL + "/film.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	defer revokeConv()
	thumbs, _, revokeThumbs, err := r.addChunked("src", relayClient, source.Stream{URL: up.URL + "/film.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	defer revokeThumbs()
	other, _, revokeOther, err := r.addChunked("src", relayClient, source.Stream{URL: up.URL + "/other.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	defer revokeOther()

	resp, err := relayClient.Get(conv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	go io.Copy(io.Discard, resp.Body)
	time.Sleep(100 * time.Millisecond)

	timed := func(u string, piece int) time.Duration {
		t.Helper()
		began := time.Now()
		_, b, _ := fetchRange(t, u, fmt.Sprintf("bytes=%d-%d", piece*relayChunkSize, piece*relayChunkSize+9))
		if !bytes.Equal(b, body[piece*relayChunkSize:piece*relayChunkSize+10]) {
			t.Errorf("piece %d: wrong bytes", piece)
		}
		return time.Since(began)
	}
	if d := timed(thumbs.URL, 0); d < relayYieldMax-100*time.Millisecond || d > relayYieldMax+time.Second {
		t.Errorf("a piece while the conversion reads took %v, want about %v", d, relayYieldMax)
	}
	if d := timed(other.URL, 1); d > relayYieldQuiet {
		t.Errorf("another stream's piece took %v", d)
	}
	close(pause)
	time.Sleep(relayYieldQuiet + 100*time.Millisecond)
	if d := timed(thumbs.URL, 2); d > relayYieldQuiet {
		t.Errorf("a piece once the conversion paused took %v", d)
	}
	resp.Body.Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		r.mu.Lock()
		n := len(r.reads)
		r.mu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d upstreams still noted as read after the conversion ended", n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
