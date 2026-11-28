package api

import (
	"context"
	"errors"
	"sync"
	"time"
)

// errPending: a flightCache's answer is still being fetched, past the
// caller's wait.
var errPending = errors.New("still fetching")

// flightCache keeps answers fetched from somewhere slow (a source) for a
// while, and fetches each key once at a time: callers that ask while it is
// being fetched wait for that answer. A fetch outlives the caller that
// started it, so an answer that came too late for one request is there for
// the next.
type flightCache[K comparable, V any] struct {
	mu  sync.Mutex
	m   map[K]*flight[V]
	max int
}

type flight[V any] struct {
	done  chan struct{}
	v     V
	err   error
	until time.Time
}

// get returns k's answer: kept, being fetched (waiting at most wait for
// it, else errPending), or fetched now by fetch, under fetchTimeout, and
// kept for ttl (failTTL after an error).
func (c *flightCache[K, V]) get(ctx context.Context, k K, wait, fetchTimeout, ttl, failTTL time.Duration,
	fetch func(context.Context) (V, error)) (V, error) {
	now := time.Now()
	c.mu.Lock()
	if c.m == nil {
		c.m = map[K]*flight[V]{}
	}
	f, ok := c.m[k]
	if ok {
		select {
		case <-f.done:
			if now.After(f.until) {
				ok = false
			}
		default:
		}
	}
	if !ok {
		if c.max > 0 && len(c.m) >= c.max {
			c.prune(now)
		}
		f = &flight[V]{done: make(chan struct{})}
		c.m[k] = f
		go func() {
			fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fetchTimeout)
			v, err := fetch(fctx)
			cancel()
			c.mu.Lock()
			f.v, f.err = v, err
			f.until = time.Now().Add(ttl)
			if err != nil {
				f.until = time.Now().Add(failTTL)
			}
			c.mu.Unlock()
			close(f.done)
		}()
	}
	c.mu.Unlock()
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-f.done:
		c.mu.Lock()
		defer c.mu.Unlock()
		return f.v, f.err
	case <-t.C:
	case <-ctx.Done():
	}
	var zero V
	return zero, errPending
}

// forget drops k's answer, so the next get fetches it again.
func (c *flightCache[K, V]) forget(k K) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, k)
}

// prune drops expired answers, and everything if that isn't enough. The
// caller holds c.mu.
func (c *flightCache[K, V]) prune(now time.Time) {
	for k, f := range c.m {
		select {
		case <-f.done:
			if now.After(f.until) {
				delete(c.m, k)
			}
		default:
		}
	}
	if len(c.m) >= c.max {
		clear(c.m)
	}
}
