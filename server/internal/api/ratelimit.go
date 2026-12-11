package api

import (
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
)

// userLimiter is a token bucket per user: burst at once, then one more
// every every. It forgets buckets that have refilled, so it holds about
// one per user active within burst*every.
type userLimiter struct {
	burst float64
	every time.Duration
	now   func() time.Time

	mu      sync.Mutex
	buckets map[string]*userBucket
	swept   time.Time
}

type userBucket struct {
	tokens float64
	last   time.Time
}

func newUserLimiter(burst int, every time.Duration) *userLimiter {
	return &userLimiter{burst: float64(burst), every: every, now: time.Now, buckets: map[string]*userBucket{}}
}

// take spends one of user's tokens; with none left it returns false and
// how long until one is back.
func (l *userLimiter) take(user string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	full := time.Duration(l.burst * float64(l.every))
	if now.Sub(l.swept) > full {
		for k, b := range l.buckets {
			if now.Sub(b.last) >= full {
				delete(l.buckets, k)
			}
		}
		l.swept = now
	}
	b := l.buckets[user]
	if b == nil {
		b = &userBucket{tokens: l.burst, last: now}
		l.buckets[user] = b
	}
	b.tokens = min(l.burst, b.tokens+float64(now.Sub(b.last))/float64(l.every))
	b.last = now
	if b.tokens < 1 {
		return false, time.Duration((1 - b.tokens) * float64(l.every))
	}
	b.tokens--
	return true, 0
}

// Player telemetry (player-reports, -fallbacks, -plays) is a few posts per
// play: a user gets a burst of telemetryBurst, then one per telemetryEvery,
// across the three, so no account can flood the logs or churn the reports
// directory. Players ignore the 429.
const (
	// searchBurst and searchEvery limit each user's searches: each asks
	// every source that searches live (sourcesearch.go). Generous for
	// search as you type.
	searchBurst    = 60
	searchEvery    = time.Second
	telemetryBurst = 30
	telemetryEvery = 20 * time.Second
)

// Play starts (POST /playback) are a probe and often an FFmpeg run each.
// Concurrency has its own limits (admit.go); this bounds the rate, so a
// script starting and stopping plays in a loop can't keep the server
// probing and converting. A person zapping channels stays far inside it.
const (
	playStartBurst = 60
	playStartEvery = time.Second
	// keepBurst and keepEvery bound a user's requests to keep titles:
	// each one asks Seerr for a download.
	keepBurst = 10
	keepEvery = 30 * time.Second
)

// limited serves h within l's limit for the signed-in user, else 429.
func limited(l *userLimiter, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ok, wait := l.take(currentUser(r).ID); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
			httpapi.Error(w, http.StatusTooManyRequests, "rate_limited", "too many requests; try again shortly")
			return
		}
		h(w, r)
	}
}
