package auth

import (
	"container/list"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// limiter is a set of token buckets, one per key (a username, an address).
// Each attempt takes a token; a bucket refills at one token per every.
//
// It holds at most max buckets: past that, the least recently used is
// forgotten, so memory stays bounded and every call is O(1). Run's timer
// calls sweep to drop buckets that have refilled.
type limiter struct {
	burst float64
	every time.Duration
	max   int
	now   func() time.Time

	mu      sync.Mutex
	buckets map[string]*list.Element // of *bucket
	lru     list.List                // front: most recently used

	// shared, when set, keeps the buckets in the database's rate_limits
	// under name, so servers sharing a Postgres database spend from the
	// same ones. If the database fails, the buckets in memory answer, and
	// warn hears why.
	shared *sql.DB
	name   string
	warn   func(error)
	// hashKey keys the HMAC that stands for a bucket's key in the table.
	hashKey []byte
}

type bucket struct {
	key    string
	tokens float64
	last   time.Time
}

// limiterMax bounds each limiter's buckets (about 100 bytes each).
const limiterMax = 50_000

func newLimiter(burst int, every time.Duration, now func() time.Time) *limiter {
	return &limiter{burst: float64(burst), every: every, max: limiterMax, now: now, buckets: map[string]*list.Element{}}
}

// share keeps l's buckets in db's rate_limits, as name, each key stored as
// its HMAC under hashKey.
func (l *limiter) share(db *sql.DB, name string, hashKey []byte, warn func(error)) *limiter {
	l.shared, l.name, l.hashKey, l.warn = db, name, hashKey, warn
	return l
}

// take spends a token for key. If none is left it returns false and how
// long until one is.
func (l *limiter) take(key string) (bool, time.Duration) {
	if l.shared != nil {
		ok, wait, err := l.sharedChange(key, -1)
		if err == nil {
			return ok, wait
		}
		l.warn(err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.fill(key, l.now())
	if b.tokens < 1 {
		return false, time.Duration((1 - b.tokens) * float64(l.every))
	}
	b.tokens--
	return true, 0
}

// give returns a token taken for an attempt that turned out legitimate.
func (l *limiter) give(key string) {
	if l.shared != nil {
		_, _, err := l.sharedChange(key, 1)
		if err == nil {
			return
		}
		l.warn(err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.fill(key, l.now())
	b.tokens = math.Min(l.burst, b.tokens+1)
}

func (l *limiter) fill(key string, now time.Time) *bucket {
	if e, ok := l.buckets[key]; ok {
		l.lru.MoveToFront(e)
		b := e.Value.(*bucket)
		if d := now.Sub(b.last); d > 0 {
			b.tokens = math.Min(l.burst, b.tokens+float64(d)/float64(l.every))
			b.last = now
		}
		return b
	}
	if l.lru.Len() >= l.max {
		oldest := l.lru.Back()
		l.lru.Remove(oldest)
		delete(l.buckets, oldest.Value.(*bucket).key)
	}
	b := &bucket{key: key, tokens: l.burst, last: now}
	l.buckets[key] = l.lru.PushFront(b)
	return b
}

// sharedTimeout bounds a shared bucket's round trip.
const sharedTimeout = 2 * time.Second

// sharedChange takes a token from key's shared bucket (delta -1), if it has
// one, or gives one back (+1), in one transaction holding the bucket's row.
// The row's key is an HMAC under the server key, so the table holds no
// username or address, nor anything to guess one from.
func (l *limiter) sharedChange(key string, delta float64) (bool, time.Duration, error) {
	ok, wait, err := l.sharedChangeOnce(key, delta)
	if errors.Is(err, sql.ErrNoRows) {
		// The cleanup deleted the bucket between our insert and read.
		ok, wait, err = l.sharedChangeOnce(key, delta)
	}
	return ok, wait, err
}

func (l *limiter) sharedChangeOnce(key string, delta float64) (bool, time.Duration, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sharedTimeout)
	defer cancel()
	mac := hmac.New(sha256.New, l.hashKey)
	mac.Write([]byte(key))
	k := hex.EncodeToString(mac.Sum(nil)[:16])
	now := l.now().UnixMilli()
	tx, err := l.shared.BeginTx(ctx, nil)
	if err != nil {
		return false, 0, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO rate_limits (bucket, key, tokens, at_ms) VALUES (?, ?, ?, ?)
		ON CONFLICT (bucket, key) DO NOTHING`, l.name, k, l.burst, now); err != nil {
		return false, 0, err
	}
	var tokens float64
	var at int64
	if err := tx.QueryRowContext(ctx, `SELECT tokens, at_ms FROM rate_limits WHERE bucket = ? AND key = ? FOR UPDATE`,
		l.name, k).Scan(&tokens, &at); err != nil {
		return false, 0, err
	}
	if d := now - at; d > 0 {
		tokens = math.Min(l.burst, tokens+float64(d)/float64(l.every.Milliseconds()))
		at = now
	}
	ok := true
	var wait time.Duration
	switch {
	case delta > 0:
		tokens = math.Min(l.burst, tokens+delta)
	case tokens < 1:
		ok, wait = false, time.Duration((1-tokens)*float64(l.every))
	default:
		tokens += delta
	}
	if _, err := tx.ExecContext(ctx, `UPDATE rate_limits SET tokens = ?, at_ms = ? WHERE bucket = ? AND key = ?`,
		tokens, at, l.name, k); err != nil {
		return false, 0, err
	}
	return ok, wait, tx.Commit()
}

// sharedKeep is how long a shared bucket outlives its last use: longer
// than any limiter's refill from empty (50 tokens at 72 s each, an hour),
// so one deleted would have refilled anyway.
const sharedKeep = 2 * time.Hour

// sweep forgets buckets that have refilled, which behave like new ones.
func (l *limiter) sweep() {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for e := l.lru.Back(); e != nil; {
		prev := e.Prev()
		b := e.Value.(*bucket)
		if b.tokens+float64(now.Sub(b.last))/float64(l.every) >= l.burst {
			l.lru.Remove(e)
			delete(l.buckets, b.key)
		}
		e = prev
	}
}

func (l *limiter) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lru.Len()
}

// addrKey is the rate-limit key for a client address: the address itself
// for IPv4, its /64 for IPv6, since one household or host gets a whole /64.
func addrKey(addr string) string {
	a, err := netip.ParseAddr(addr)
	if err != nil || a.Is4() {
		return addr
	}
	return netip.PrefixFrom(a, 64).Masked().String()
}

// clientAddr is the address a request came from: the connection's peer, or,
// when that peer is a trusted proxy, the nearest untrusted address in
// X-Forwarded-For.
func clientAddr(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	isTrusted := func(a netip.Addr) bool {
		a = a.Unmap()
		for _, p := range trusted {
			if p.Contains(a) {
				return true
			}
		}
		return false
	}
	addr := peer.Unmap()
	if !isTrusted(addr) {
		return addr.String()
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		addr = a.Unmap()
		if !isTrusted(addr) {
			break
		}
	}
	return addr.String()
}
