package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Previews of streamed copies.
//
// A streamed copy (streamed.go) has no trickplay of its own: AIOStreams
// makes none, and it borrows an owned version's only when the two are as
// long (streamedTrickplayVersion). Without one, the ticket describes
// sheets the server makes itself (Playback.StreamedTrickplay), in the
// same shape as a source's, so players show them as they do Jellyfin's.
// A sheet is made when a player first asks for it, never ahead: one
// FFmpeg per thumbnail seeks the stream to the thumbnail's time and
// decodes the one keyframe there (playback.Manager.Thumbnail), through
// the relay, which reads the stream in bounded pieces kept for the
// sheet's other thumbnails (relay_chunks.go). No more than streamedThumbSlots of them
// run at once in the whole server, each for at most streamedThumbWait; a
// thumbnail that fails is left black rather than failing its sheet.
//
// A finished sheet is kept on disk (Playback.TrickplayCacheDir, an image
// cache of its own: least recently used out past its size cap), named by
// the streamed version's ID, which names the same file at every ticket,
// so the next play of the copy, by anyone, takes it from there. Requests
// for a sheet being made wait for it rather than making it again.

const (
	// streamedThumbWidth is a thumbnail's width; its height keeps the
	// picture's shape.
	streamedThumbWidth = 320
	// streamedTiles is a sheet's thumbnails across and down: a small
	// sheet is ready sooner, as each is made when first asked for.
	streamedTiles = 5
	// streamedMaxThumbs bounds a stream's thumbnails, one every
	// streamedMinInterval at least.
	streamedMaxThumbs   = 240
	streamedMinInterval = 10 * time.Second
	// streamedThumbSlots is how many thumbnail FFmpegs run at once, in
	// the whole server; streamedThumbWait bounds each.
	streamedThumbSlots = 2
	streamedThumbWait  = 20 * time.Second
	// streamedSheetQuality is the sheets' JPEG quality.
	streamedSheetQuality = 80
)

// streamedTrickplay describes the sheets of a stream d long whose video is
// v, by Jellyfin's rules: thumbnail i is at i times the interval. Nil when
// either is unknown.
func streamedTrickplay(d time.Duration, v *playback.VideoStream) *source.Trickplay {
	if d <= 0 || v == nil {
		return nil
	}
	aspect := v.DisplayAspect()
	if !(aspect >= 0.25 && aspect <= 4) {
		aspect = 16.0 / 9
	}
	height := max(2, int(math.Round(streamedThumbWidth/aspect/2))*2)
	interval := max(streamedMinInterval, (d+streamedMaxThumbs-1)/streamedMaxThumbs)
	interval = (interval + time.Second - 1) / time.Second * time.Second
	return &source.Trickplay{Width: streamedThumbWidth, Height: height, TileWidth: streamedTiles, TileHeight: streamedTiles,
		Count: int((d + interval - 1) / interval), Interval: interval}
}

// streamThumbs is what a ticket's own sheets are made from: the stream as
// the source opened it, read through the relay with the source's client,
// and key, the stream's ID that names its sheets in the cache.
type streamThumbs struct {
	srcID  string
	client *http.Client
	stream source.Stream
	key    string
}

// streamedThumbsFor is the sheets a ticket playing streamed copy sv,
// opened as stream from src, describes when it has none of its own:
// nil when the server makes none (the setting is off, or the stream
// is one that can only be read from its start).
func (s *Service) streamedThumbsFor(sv *streamedVersion, src visible, stream source.Stream, media playback.MediaInfo) (*source.Trickplay, *streamThumbs) {
	if s.pb == nil || !s.pb.StreamedTrickplay || s.pb.Manager == nil || s.pb.Relay == nil || sv == nil ||
		stream.Live || stream.Sequential {
		return nil, nil
	}
	tp := streamedTrickplay(media.Duration, media.Video)
	if tp == nil {
		return nil, nil
	}
	client := src.net.streams()
	if stream.Client != nil {
		client = stream.Client
	}
	return tp, &streamThumbs{srcID: src.id, client: client, stream: stream, key: sv.id}
}

// thumbSheets is the server's made sheets: the cache, the FFmpeg slots and
// the sheets being made.
type thumbSheets struct {
	once  sync.Once
	cache *imageCache
	slots chan struct{}

	mu      sync.Mutex
	flights map[string]*sheetFlight
}

type sheetFlight struct {
	done chan struct{}
	img  *cachedImage
	err  error
}

// sheets opens the cache the first time it is needed.
func (s *Service) sheets() *thumbSheets {
	x := &s.thumbs
	x.once.Do(func() {
		x.slots = make(chan struct{}, streamedThumbSlots)
		x.flights = map[string]*sheetFlight{}
		if s.pb == nil || s.pb.TrickplayCacheDir == "" {
			return
		}
		var err error
		if x.cache, err = openImageCache(s.pb.TrickplayCacheDir, s.pb.TrickplayCacheBytes); err != nil {
			// Sheets are still made, each as it is asked for.
			s.log.Warn("trickplay cache unavailable", "dir", s.pb.TrickplayCacheDir, "err", err)
		}
	})
	return x
}

// load makes the sheet key with build, or waits for the making of it
// already under way, until ctx ends. The making runs on bg (the first
// asker's ticket), not ctx: a player that stops waiting still finds it
// made, cached, at its next ask.
func (x *thumbSheets) load(ctx, bg context.Context, key string, build func(context.Context) (*cachedImage, error)) (*cachedImage, error) {
	x.mu.Lock()
	f := x.flights[key]
	if f == nil {
		f = &sheetFlight{done: make(chan struct{})}
		x.flights[key] = f
		go func() {
			f.img, f.err = build(bg)
			x.mu.Lock()
			delete(x.flights, key)
			x.mu.Unlock()
			close(f.done)
		}()
	}
	x.mu.Unlock()
	select {
	case <-f.done:
		return f.img, f.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// sheetKey names sheet index of the stream key, as tp describes it, in the
// cache.
func sheetKey(key string, tp source.Trickplay, index int) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "streamed-trickplay\x00%s\x00%dx%d/%dx%d/%d/%d/%d", key, tp.Width, tp.Height,
		tp.TileWidth, tp.TileHeight, tp.Interval.Milliseconds(), tp.Count, index))
	return hex.EncodeToString(sum[:])
}

// streamedSheet serves sheet index of a ticket whose sheets the server
// makes (t.thumbs), from the cache or made now.
func (s *Service) streamedSheet(w http.ResponseWriter, r *http.Request, t *ticket, index int) {
	x := s.sheets()
	key := sheetKey(t.thumbs.key, *t.trickplay, index)
	img, ok := x.cache.get(key)
	if !ok {
		var err error
		// Twice: a sheet another ticket of the stream was making stops
		// when that ticket ends.
		for range 2 {
			img, err = x.load(r.Context(), t.ctx, key, func(ctx context.Context) (*cachedImage, error) {
				return s.makeSheet(ctx, t, key, index)
			})
			if !errors.Is(err, context.Canceled) || r.Context().Err() != nil || t.ctx.Err() != nil {
				break
			}
		}
		if err != nil {
			if r.Context().Err() == nil {
				s.log.Info("playback: streamed copy's previews not made", "ticket", t.id, "sheet", index, "err", redactText(err.Error()))
				httpapi.Error(w, http.StatusBadGateway, "trickplay_unavailable", "the previews couldn't be made")
			}
			return
		}
	}
	t.touch()
	writeImage(w, r, img)
}

// makeSheet makes sheet index of t's stream and keeps it under key, unless
// a thumbnail of it failed (it is made again at the next ask).
func (s *Service) makeSheet(ctx context.Context, t *ticket, key string, index int) (*cachedImage, error) {
	x := s.sheets()
	tp, th := *t.trickplay, t.thumbs
	relayed, token, revoke, err := s.pb.Relay.addChunked(th.srcID, th.client, th.stream)
	if err != nil {
		return nil, err
	}
	defer revoke()
	if th.stream.Container != "hls" && !rangeOK(ctx, relayed.URL) {
		return nil, errors.New("the stream doesn't answer range requests")
	}
	began := time.Now()
	per := tp.TileWidth * tp.TileHeight
	first := index * per
	n := min(per, tp.Count-first)
	sheet := image.NewRGBA(image.Rect(0, 0, tp.TileWidth*tp.Width, tp.TileHeight*tp.Height))
	for i := 3; i < len(sheet.Pix); i += 4 {
		sheet.Pix[i] = 0xff
	}
	var wg sync.WaitGroup
	var made, failed atomic.Int32
	var lastErr atomic.Value
	for i := range n {
		slot := false
		select {
		case x.slots <- struct{}{}:
			slot = true
		case <-ctx.Done():
		}
		if !slot {
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-x.slots }()
			at := time.Duration(first+i) * tp.Interval
			tctx, cancel := context.WithTimeout(ctx, streamedThumbWait)
			px, err := s.pb.Manager.Thumbnail(tctx, s.pb.TrickplayFFmpeg, relayed, at, tp.Width, tp.Height, token)
			cancel()
			if err != nil {
				failed.Add(1)
				lastErr.Store(err.Error())
				return
			}
			cell := i
			x0, y0 := cell%tp.TileWidth*tp.Width, cell/tp.TileWidth*tp.Height
			for y := range tp.Height {
				row := sheet.Pix[sheet.PixOffset(x0, y0+y):]
				src := px[y*tp.Width*3 : (y+1)*tp.Width*3]
				for xx := range tp.Width {
					copy(row[xx*4:xx*4+3], src[xx*3:xx*3+3])
				}
			}
			made.Add(1)
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if made.Load() == 0 {
		why, _ := lastErr.Load().(string)
		return nil, fmt.Errorf("no thumbnail of %d: %s", n, why)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, sheet, &jpeg.Options{Quality: streamedSheetQuality}); err != nil {
		return nil, err
	}
	img := newCachedImage(buf.Bytes(), "image/jpeg")
	attrs := []any{"ticket", t.id, "sheet", index, "thumbnails", made.Load(), "took", time.Since(began).Round(time.Millisecond), "bytes", buf.Len()}
	if failed.Load() > 0 {
		why, _ := lastErr.Load().(string)
		s.log.Info("playback: streamed copy's previews made, some black", append(attrs, "failed", failed.Load(),
			"err", redactText(why))...)
		return img, nil
	}
	s.log.Info("playback: streamed copy's previews made", attrs...)
	if err := x.cache.put(key, img); err != nil {
		s.log.Warn("trickplay sheet not cached", "err", err)
	}
	return img, nil
}

// relayClient asks the relay, on loopback, never through a proxy.
var relayClient = &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 15 * time.Second}

// rangeOK reports whether the stream at u, a relay URL, answers a range
// request with that range (206). Without, each thumbnail's FFmpeg would
// read the stream from its start up to its time: no sheet is made of it.
func rangeOK(ctx context.Context, u string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Range", "bytes=1-1")
	resp, err := relayClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusPartialContent
}
