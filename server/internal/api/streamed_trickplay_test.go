//go:build unix

package api

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/source"
)

func TestStreamedTrickplayShape(t *testing.T) {
	s := time.Second
	wide := &playback.VideoStream{Width: 1920, Height: 800}
	for _, c := range []struct {
		d    time.Duration
		v    *playback.VideoStream
		want *source.Trickplay
	}{
		{100 * s, &playback.VideoStream{Width: 1920, Height: 1080}, &source.Trickplay{Width: 320, Height: 180, TileWidth: 5, TileHeight: 5, Count: 10, Interval: 10 * s}},
		// A two-hour film: at most streamedMaxThumbs, every whole second.
		{2 * time.Hour, wide, &source.Trickplay{Width: 320, Height: 134, TileWidth: 5, TileHeight: 5, Count: 240, Interval: 30 * s}},
		{2*time.Hour + 17*time.Minute, wide, &source.Trickplay{Width: 320, Height: 134, TileWidth: 5, TileHeight: 5, Count: 235, Interval: 35 * s}},
		{25 * s, wide, &source.Trickplay{Width: 320, Height: 134, TileWidth: 5, TileHeight: 5, Count: 3, Interval: 10 * s}},
		{0, wide, nil},
		{100 * s, nil, nil},
	} {
		got := streamedTrickplay(c.d, c.v)
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("%v %+v: %+v, want %+v", c.d, c.v, got, c.want)
		}
		if got != nil && got.Count > streamedMaxThumbs {
			t.Errorf("%v: %d thumbnails", c.d, got.Count)
		}
	}
}

// filmFixture makes a 100-second film (the fake probe's length), 640x360
// with a keyframe every 2 seconds, and returns it.
func filmFixture(t *testing.T) (ffmpeg string, film []byte) {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	out := filepath.Join(t.TempDir(), "film.mkv")
	b, err := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=640x360:rate=24",
		"-t", "100", "-c:v", "libx264", "-preset", "ultrafast", "-g", "48", out).CombinedOutput()
	if err != nil {
		t.Fatalf("making the film: %v %s", err, b)
	}
	if film, err = os.ReadFile(out); err != nil {
		t.Fatal(err)
	}
	return ffmpeg, film
}

// A streamed copy with no owned sheets to borrow gets sheets the server
// makes from the stream, a keyframe a thumbnail, on the ticket's usual
// route; the made sheet is cached by the stream, not the ticket, so the
// next play of the copy takes it from the cache. A copy that borrows an
// owned version's sheets keeps them; with the setting off there are none.
func TestStreamedMadeTrickplay(t *testing.T) {
	ffmpeg, film := filmFixture(t)
	x := newStreamedFixture(t)
	x.up.mu.Lock()
	x.up.body = film
	x.up.mu.Unlock()
	x.svc.pb.StreamedTrickplay, x.svc.pb.TrickplayCacheDir, x.svc.pb.TrickplayFFmpeg = true, t.TempDir(), ffmpeg
	_, sam := x.user("sam", false)

	tk, _ := x.ticket("recut", nil)
	st := streamedOnes(tk)
	if len(st) < 2 {
		t.Fatalf("recut: no streamed copies: %+v", tk.Versions)
	}
	play := func(item, version string) Ticket {
		t.Helper()
		w := x.do("POST", "/api/v1/playback", x.ann, map[string]any{"item": source.Ref{Source: x.lib, Item: item}.String(),
			"profile": "chrome", "version": version})
		expect(t, w, http.StatusCreated, "")
		return decode[Ticket](t, w)
	}
	made := func() int { return strings.Count(x.logs.String(), "playback: streamed copy's previews made") }
	rangeReads := func() int {
		n := 0
		for _, r := range x.up.requests() {
			if r.URL.Path == "/media/streamed-1080.mkv" && r.Header.Get("Range") != "" && r.Header.Get("Range") != "bytes=0-" {
				n++
			}
		}
		return n
	}

	// sheetChecks counts the reads of the stream's first piece a sheet's
	// making starts with (rangeOK, its "bytes=1-1" read in pieces:
	// relay_chunks.go).
	firstPiece := fmt.Sprintf("bytes=0-%d", relayChunkSize-1)
	sheetChecks := func() int {
		n := 0
		for _, r := range x.up.requests() {
			if r.URL.Path == "/media/streamed-1080.mkv" && r.Header.Get("Range") == firstPiece {
				n++
			}
		}
		return n
	}

	open := play("recut", st[1].ID)
	want := Trickplay{Width: 320, Height: 180, TileWidth: 5, TileHeight: 5, Count: 10, IntervalMs: 10_000, Sheets: 1}
	if !open.Streamed || open.Trickplay == nil || *open.Trickplay != want {
		t.Fatalf("streamed copy of recut: streamed %v, trickplay %+v", open.Streamed, open.Trickplay)
	}
	path := "/api/v1/playback/" + open.ID + "/trickplay/"
	before := rangeReads()
	w := x.do("GET", path+"0.jpg", x.ann, nil)
	expect(t, w, http.StatusOK, "")
	if ct := w.Header().Get("Content-Type"); ct != "image/jpeg" || w.Header().Get("ETag") == "" {
		t.Errorf("headers %v", w.Header())
	}
	sheet, err := jpeg.Decode(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if b := sheet.Bounds(); b.Dx() != 5*320 || b.Dy() != 5*180 {
		t.Fatalf("sheet %v, want 1600x900", b)
	}
	// Each of the ten thumbnails shows the film (testsrc2 is bright
	// almost everywhere); the cells past the last are black.
	for i := range 25 {
		r := image.Rect(i%5*320, i/5*180, i%5*320+320, i/5*180+180)
		if bright := meanLuma(sheet, r); (i < 10) != (bright > 40) {
			t.Errorf("thumbnail %d: mean brightness %.0f", i, bright)
		}
	}
	// Seeking, never reading from the start: a ranged read at least per
	// thumbnail.
	if n := rangeReads() - before; n < 10 {
		t.Errorf("%d ranged reads for ten thumbnails", n)
	}
	if made() != 1 {
		t.Fatalf("logs:\n%s", x.logs.String())
	}
	for line := range strings.Lines(x.logs.String()) {
		if strings.Contains(line, "previews made") {
			t.Log(strings.TrimSpace(line))
		}
	}

	// The second ask, and the next play's, come from the cache.
	w2 := x.do("GET", path+"0.jpg", x.ann, nil)
	expect(t, w2, http.StatusOK, "")
	if w2.Header().Get("ETag") != w.Header().Get("ETag") || !bytes.Equal(w2.Body.Bytes(), w.Body.Bytes()) {
		t.Error("the second ask got another sheet")
	}
	// Someone else's ticket, and a sheet past the last.
	expect(t, x.do("GET", path+"0.jpg", sam, nil), http.StatusGone, "ticket_gone")
	expect(t, x.do("GET", path+"1.jpg", x.ann, nil), http.StatusNotFound, "")
	expect(t, x.do("DELETE", "/api/v1/playback/"+open.ID, x.ann, nil), http.StatusNoContent, "")
	again := play("recut", st[1].ID)
	expect(t, x.do("GET", "/api/v1/playback/"+again.ID+"/trickplay/0.jpg", x.ann, nil), http.StatusOK, "")
	if made() != 1 || sheetChecks() != 1 {
		t.Errorf("made %d times, the stream checked %d times: not from the cache", made(), sheetChecks())
	}
	expect(t, x.do("DELETE", "/api/v1/playback/"+again.ID, x.ann, nil), http.StatusNoContent, "")

	// A copy as long as an owned version with sheets borrows those, as
	// before.
	tk, _ = x.ticket("single", nil)
	single := play("single", streamedOnes(tk)[1].ID)
	if b := (Trickplay{Width: 320, Height: 180, TileWidth: 4, TileHeight: 3, Count: 10, IntervalMs: 10_000, Sheets: 1}); single.Trickplay == nil || *single.Trickplay != b {
		t.Errorf("single's streamed copy: %+v", single.Trickplay)
	}
	x.do("GET", "/api/v1/playback/"+single.ID+"/trickplay/0.jpg", x.ann, nil)
	asked := false
	for _, r := range x.up.requests() {
		asked = asked || r.URL.Path == "/sheets/single/only/0.jpg"
	}
	if !asked || made() != 1 {
		t.Errorf("single's sheet: borrowed %v, made %d", asked, made())
	}
	expect(t, x.do("DELETE", "/api/v1/playback/"+single.ID, x.ann, nil), http.StatusNoContent, "")

	// Off, there are none.
	x.svc.pb.StreamedTrickplay = false
	if off := play("recut", st[1].ID); off.Trickplay != nil {
		t.Errorf("off: %+v", off.Trickplay)
	}
}

// meanLuma is the mean brightness of r in img, 0 to 255.
func meanLuma(img image.Image, r image.Rectangle) float64 {
	var sum, n float64
	for y := r.Min.Y; y < r.Max.Y; y += 4 {
		for x := r.Min.X; x < r.Max.X; x += 4 {
			cr, cg, cb, _ := img.At(x, y).RGBA()
			sum += (0.299*float64(cr) + 0.587*float64(cg) + 0.114*float64(cb)) / 257
			n++
		}
	}
	return sum / n
}

// A stream whose server ignores Range would be read from its start for
// each thumbnail: no sheet is made of it.
func TestRangeOK(t *testing.T) {
	body := bytes.Repeat([]byte("x"), 1000)
	ranged := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "film.mkv", time.Time{}, bytes.NewReader(body))
	}))
	defer ranged.Close()
	whole := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
	defer whole.Close()
	if !rangeOK(context.Background(), ranged.URL) || rangeOK(context.Background(), whole.URL) || rangeOK(context.Background(), "http://127.0.0.1:1/") {
		t.Error("rangeOK")
	}
}
