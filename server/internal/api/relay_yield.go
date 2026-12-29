package api

import (
	"context"
	"io"
	"sync/atomic"
	"time"
)

// Thumbnails wait behind a conversion.
//
// A streamed copy's seek-bar thumbnails (relay_chunks.go) and the
// conversion playing it read the same upstream over the same link, which
// can be a debrid host with a long round trip: a sheet made while the
// conversion fills its buffer slows both, the sheet several times over. So a thumbnail's piece is
// fetched only once every conversion of the same upstream URL has moved
// no bytes for relayYieldQuiet, or after relayYieldMax: the conversion,
// which a member is watching, has the link first, and a sheet fills in
// its pauses (a conversion reads ahead in bursts, then waits for the
// player). A conversion that never pauses delays each piece by
// relayYieldMax, no more, so its thumbnails are still made within their
// time (streamedThumbWait).

const (
	relayYieldQuiet = 300 * time.Millisecond
	relayYieldMax   = time.Second
	relayYieldPoll  = 25 * time.Millisecond
)

// upstreamReads is the conversions reading an upstream now: how many, and
// when the latest byte came.
type upstreamReads struct {
	n    int // under Relay.mu
	last atomic.Int64
}

// reading notes a conversion's read of the upstream key through body
// until done is called: the returned reader is body.
func (r *Relay) reading(key string, body io.Reader) (io.Reader, func()) {
	r.mu.Lock()
	u := r.reads[key]
	if u == nil {
		u = &upstreamReads{}
		r.reads[key] = u
	}
	u.n++
	u.last.Store(time.Now().UnixNano())
	r.mu.Unlock()
	done := func() {
		r.mu.Lock()
		if u.n--; u.n == 0 && r.reads[key] == u {
			delete(r.reads, key)
		}
		r.mu.Unlock()
	}
	return &notedReader{body, u}, done
}

type notedReader struct {
	io.Reader
	u *upstreamReads
}

func (n *notedReader) Read(p []byte) (int, error) {
	k, err := n.Reader.Read(p)
	if k > 0 {
		n.u.last.Store(time.Now().UnixNano())
	}
	return k, err
}

// yieldTo waits, until ctx ends, for the conversions reading the upstream
// key to pause, or for relayYieldMax. It reports how long it waited.
func (r *Relay) yieldTo(ctx context.Context, key string) time.Duration {
	began := time.Now()
	for {
		r.mu.Lock()
		u := r.reads[key]
		r.mu.Unlock()
		if u == nil || time.Since(time.Unix(0, u.last.Load())) >= relayYieldQuiet || time.Since(began) >= relayYieldMax {
			return time.Since(began)
		}
		t := time.NewTimer(relayYieldPoll)
		select {
		case <-ctx.Done():
			t.Stop()
			return time.Since(began)
		case <-t.C:
		}
	}
}
