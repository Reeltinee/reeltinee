package api

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/source"
)

// What a streamed copy's sheet pulls from its upstream, measured as
// production does (bytes received per sheet): REELTINEE_TRICKPLAY_FILM
// names a film (REELTINEE_TRICKPLAY_FILM_SECONDS its length), served with
// ranges; 25 thumbnails spread over it are made through the relay's
// pieces, two at a time, as makeSheet makes them. With
// REELTINEE_TRICKPLAY_BUSY=1 a conversion reads the same film from its
// start at 40 Mbit/s meanwhile, in bursts with pauses, as a remux filling
// its buffer does (=fast: as fast as it can, in the same bursts). REELTINEE_TRICKPLAY_LINK_MBPS shares that many Mbit/s
// among all the upstream's answers, as one link to a debrid host does.
func TestMeasureStreamedSheet(t *testing.T) {
	film := os.Getenv("REELTINEE_TRICKPLAY_FILM")
	if film == "" {
		t.Skip("REELTINEE_TRICKPLAY_FILM names a film to measure")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	secs, _ := strconv.Atoi(os.Getenv("REELTINEE_TRICKPLAY_FILM_SECONDS"))
	if secs <= 0 {
		t.Fatal("REELTINEE_TRICKPLAY_FILM_SECONDS is the film's length")
	}
	var ranged, whole atomic.Int64
	var link *linkLimit
	if mbps, _ := strconv.Atoi(os.Getenv("REELTINEE_TRICKPLAY_LINK_MBPS")); mbps > 0 {
		link = &linkLimit{bytesPerSec: float64(mbps) * 1e6 / 8, next: time.Now()}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	up := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := &whole
		if r.Header.Get("Range") != "" {
			n = &ranged
		}
		http.ServeFile(measuredWriter{w, n, link}, r, film)
	})}
	go up.Serve(ln)
	t.Cleanup(func() { up.Close() })
	u := "http://" + ln.Addr().String() + "/film.mkv"

	relay, err := NewRelay(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { relay.Close() })
	mgr, err := playback.NewManager(playback.Config{FFmpeg: ffmpeg, WorkDir: t.TempDir(), Policy: relay.Policy()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mgr.Close(context.Background()) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	busy := os.Getenv("REELTINEE_TRICKPLAY_BUSY")
	if busy == "1" || busy == "fast" {
		conv, _, revoke, err := relay.add("src", relayClient, source.Stream{URL: u})
		if err != nil {
			t.Fatal(err)
		}
		defer revoke()
		go func() {
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, conv.URL, nil)
			resp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}}).Do(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			// 40 Mbit/s (or as fast as it can) for 2 s, then a 1 s
			// pause, over and over.
			buf := make([]byte, 50000)
			for ctx.Err() == nil {
				burst := time.Now()
				for time.Since(burst) < 2*time.Second && ctx.Err() == nil {
					if _, err := io.ReadFull(resp.Body, buf); err != nil {
						return
					}
					if busy == "1" {
						time.Sleep(10 * time.Millisecond)
					}
				}
				time.Sleep(time.Second)
			}
		}()
		time.Sleep(500 * time.Millisecond)
	}

	relayed, token, revoke, err := relay.addChunked("src", relayClient, source.Stream{URL: u})
	if err != nil {
		t.Fatal(err)
	}
	defer revoke()
	const n = 25
	ranged.Store(0)
	began := time.Now()
	slots := make(chan struct{}, streamedThumbSlots)
	var wg sync.WaitGroup
	var failed atomic.Int32
	for i := range n {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			at := time.Duration(i*secs) * time.Second / n
			tctx, cancel := context.WithTimeout(ctx, streamedThumbWait)
			defer cancel()
			if _, err := mgr.Thumbnail(tctx, ffmpeg, relayed, at, 320, 180, token); err != nil {
				failed.Add(1)
				t.Logf("thumbnail at %v: %v", at, err)
			}
		}()
	}
	wg.Wait()
	took := time.Since(began)
	cancel()
	t.Logf("a sheet of %d thumbnails (%d failed) pulled %.1f MiB (%.2f MiB each) in %v; a conversion read %.1f MiB meanwhile",
		n, failed.Load(), float64(ranged.Load())/(1<<20), float64(ranged.Load())/n/(1<<20), took.Round(10*time.Millisecond),
		float64(whole.Load())/(1<<20))
}

type measuredWriter struct {
	http.ResponseWriter
	n    *atomic.Int64
	link *linkLimit
}

func (w measuredWriter) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		q := p[:min(len(p), 16<<10)]
		w.link.take(len(q))
		k, err := w.ResponseWriter.Write(q)
		w.n.Add(int64(k))
		total += k
		if err != nil {
			return total, err
		}
		p = p[k:]
	}
	return total, nil
}

// linkLimit is a link's bandwidth, shared by every answer in turn.
type linkLimit struct {
	mu          sync.Mutex
	bytesPerSec float64
	next        time.Time
}

func (l *linkLimit) take(n int) {
	if l == nil {
		return
	}
	l.mu.Lock()
	now := time.Now()
	if l.next.Before(now) {
		l.next = now
	}
	at := l.next
	l.next = l.next.Add(time.Duration(float64(n) / l.bytesPerSec * float64(time.Second)))
	l.mu.Unlock()
	time.Sleep(time.Until(at))
}
