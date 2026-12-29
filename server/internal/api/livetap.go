package api

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/playback"
)

// A live channel opened once.
//
// Starting a channel probes it (ffprobe) and then opens it again for the
// ingest FFmpeg. Each open asks the provider for the channel anew, and
// some take seconds to answer the second time. So the relay reads a live channel's stream once, into a
// liveTap, and hands what it read on to two readers in turn: the probe,
// and whoever reads next within liveTapHold of the probe leaving (the
// ingest, or a pass-through), who starts from the same place, with what
// the probe already read waiting for it, and carries on with the same
// connection. Both start at the first picture they can decode (tsJoin).
// Only a read the probe starts (Relay.share) takes a second reader; a
// third reader, one after the hold, every reader once the stream has
// ended, and an ingest started again (a live restart) get a read of their
// own, from a picture they can decode too.

// liveTapHold is how long a tap keeps its connection, after its first
// reader left, for the second one.
var liveTapHold = 10 * time.Second

// liveTapKeep bounds what a tap keeps for its second reader: past it,
// the second reader gets a request of its own. 24 MB are 16 seconds of a
// 12 Mb/s broadcast; the ingest arrives well under a second after the
// probe ends.
const liveTapKeep = 24 << 20

// liveTapChunk is the size of each read from the provider.
const liveTapChunk = 64 << 10

type liveTap struct {
	status int
	header http.Header
	body   io.ReadCloser
	cancel context.CancelFunc

	mu      sync.Mutex
	more    chan struct{} // closed and replaced whenever data, end or closed change
	data    []byte        // the stream from offset base
	base    int64
	join    tsJoin
	end     bool // the provider's stream ended
	closed  bool
	readers int // readers so far, at most two
	active  int // readers reading now
	// second: a second reader may still attach. Cleared once one did,
	// the hold ran out, or the data kept for one outgrew liveTapKeep.
	second bool
	hold   *time.Timer
	// minPos is the furthest back a reader still needs, once a second
	// reader can't attach; data before it is let go.
	minPos map[*liveTapReader]int64
	joinBy *time.Timer
	// times is when the read reached each step (for the probe's log).
	times playback.UpstreamTimes
}

// liveJoinWait bounds the wait for a picture to join a channel at
// (tsJoin): a stream whose video tsJoin doesn't find (a codec it doesn't
// know, a second program, scrambled) is handed on from its start after
// it, as before, rather than after tsJoinScanFor bytes.
const liveJoinWait = 3 * time.Second

type liveTapReader struct{ pos int64 }

// newLiveTap starts reading body, resp's; cancel ends the request. share
// lets a second reader attach after the first (the probe's). asked and
// answered are when the request arrived and the source answered it.
func newLiveTap(resp *http.Response, body io.ReadCloser, cancel context.CancelFunc, share bool,
	asked, answered time.Time) *liveTap {
	t := &liveTap{status: resp.StatusCode, header: resp.Header.Clone(), body: body, cancel: cancel,
		more: make(chan struct{}), second: share, minPos: map[*liveTapReader]int64{},
		times: playback.UpstreamTimes{Asked: asked, Answered: answered}}
	t.joinBy = time.AfterFunc(liveJoinWait, func() {
		t.mu.Lock()
		if !t.join.decided && !t.closed {
			t.join.giveUp() // no picture to join at in time: hand on what there is
			t.noteJoin()
			t.changed()
		}
		t.mu.Unlock()
	})
	go t.pump()
	return t
}

// noteJoin records when the join point was decided; under t.mu.
func (t *liveTap) noteJoin() {
	if t.join.decided && t.times.Joined.IsZero() {
		t.times.Joined, t.times.JoinFound = time.Now(), t.join.found
	}
}

// upstreamTimes is when the tap's read reached each step.
func (t *liveTap) upstreamTimes() playback.UpstreamTimes {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.times
}

// changed wakes the readers; under t.mu.
func (t *liveTap) changed() {
	close(t.more)
	t.more = make(chan struct{})
}

func (t *liveTap) pump() {
	buf := make([]byte, liveTapChunk)
	for {
		n, err := t.body.Read(buf)
		t.mu.Lock()
		if n > 0 && !t.closed {
			if t.times.FirstByte.IsZero() {
				t.times.FirstByte = time.Now()
			}
			if !t.join.decided {
				t.join.feed(buf[:n])
				t.noteJoin()
			}
			t.data = append(t.data, buf[:n]...)
			if t.second && t.readers > 0 && t.base+int64(len(t.data))-t.join.off > liveTapKeep && t.join.decided {
				t.second = false
			}
			t.trim()
			t.changed()
			// A reader that falls liveTapKeep behind (an encoder slower than
			// the channel) holds the provider back, as reading it directly
			// would, rather than the tap keeping all it hasn't read. So does
			// a first reader that hasn't attached yet, shared or not.
			for !t.closed && t.join.decided && (t.readers == 0 || (!t.second && t.active > 0)) && int64(len(t.data)) > liveTapKeep {
				more := t.more
				t.mu.Unlock()
				<-more
				t.mu.Lock()
			}
		}
		if err != nil || t.closed {
			if !t.end {
				t.end = true
				t.second = false
				t.changed()
			}
			t.mu.Unlock()
			return
		}
		t.mu.Unlock()
	}
}

// trim lets go of data no reader can need any more; under t.mu. Before the
// first reader attaches, that is nothing: the read starts ahead of it.
func (t *liveTap) trim() {
	if t.second || !t.join.decided || t.readers == 0 {
		return
	}
	need := t.base + int64(len(t.data))
	for _, p := range t.minPos {
		need = min(need, p)
	}
	if drop := need - t.base; drop > 0 {
		t.data = append(t.data[:0:0], t.data[drop:]...)
		t.base = need
	}
}

// attach adds a reader, if the tap takes one: the first, or a second
// while it may still attach.
func (t *liveTap) attach() (*liveTapReader, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.end || t.readers >= 2 || (t.readers == 1 && !t.second) {
		return nil, false
	}
	t.readers++
	t.active++
	if t.readers == 2 {
		t.second = false
	}
	if t.hold != nil {
		t.hold.Stop()
		t.hold = nil
	}
	r := &liveTapReader{pos: -1}
	t.minPos[r] = t.base
	return r, true
}

// leave ends a reader. The last one closes the tap, unless a second may
// still attach: it gets liveTapHold to.
func (t *liveTap) leave(r *liveTapReader) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.minPos, r)
	t.active--
	t.changed() // the pump may wait on this reader
	if t.active > 0 {
		t.trim()
		return
	}
	if t.second && !t.closed && !t.end {
		t.hold = time.AfterFunc(liveTapHold, func() {
			t.mu.Lock()
			if t.active == 0 {
				t.closeLocked()
			}
			t.mu.Unlock()
		})
		return
	}
	t.closeLocked()
}

// close ends the tap and its connection.
func (t *liveTap) close() {
	t.mu.Lock()
	t.closeLocked()
	t.mu.Unlock()
}

func (t *liveTap) closeLocked() {
	if t.closed {
		return
	}
	t.closed, t.second = true, false
	if t.hold != nil {
		t.hold.Stop()
		t.hold = nil
	}
	t.data = nil
	t.joinBy.Stop()
	t.cancel()
	t.body.Close()
	t.changed()
}

// serve writes the stream to w for reader r, from the join point, until
// the stream ends, the tap closes or ctx ends.
func (t *liveTap) serve(ctx context.Context, w http.ResponseWriter, r *liveTapReader) {
	defer t.leave(r)
	copyMediaHeaders(w.Header(), t.header, "video/mp2t")
	w.Header().Del("Content-Length")
	w.WriteHeader(t.status)
	flusher, _ := w.(http.Flusher)
	for {
		t.mu.Lock()
		if t.closed {
			t.mu.Unlock()
			return
		}
		if t.end && !t.join.decided {
			// Ended before a join point was found: hand on what there is.
			t.join.giveUp()
			t.noteJoin()
		}
		var out []byte
		if t.join.decided {
			if r.pos < 0 {
				out = append(out, t.join.prefix...)
				r.pos = max(t.join.off, t.base)
			}
			out = append(out, t.data[r.pos-t.base:]...)
			r.pos = t.base + int64(len(t.data))
			t.minPos[r] = r.pos
			t.trim()
			if len(out) > 0 {
				t.changed() // the pump may be waiting for room
			}
		}
		ended := t.end
		more := t.more
		t.mu.Unlock()
		if len(out) > 0 {
			if _, err := w.Write(out); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
			continue
		}
		if ended {
			return
		}
		select {
		case <-more:
		case <-ctx.Done():
			return
		}
	}
}
