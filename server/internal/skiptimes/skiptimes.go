// Package skiptimes asks community skip-time databases where a film's or
// episode's intro, recap, credits and preview are, for titles whose media
// server has no markers of its own: IntroDB (introdb.app) and SkipDB
// (skipdb.tv). Both publish their data under the Open Database License
// (ODbL 1.0), which asks for credit wherever the data is shown (Credits).
//
// Only the server asks, by a title's IMDb ID and numbers and its runtime;
// players never call these services. Answers are kept in memory, so each
// episode is asked about once a day at most, whoever plays it.
//
// A marker is taken only where it can be trusted: SkipDB's when the
// runtime it was timed on matches the copy's (exact, or shifted by a few
// seconds) with good confidence; IntroDB's intros and recaps with good
// confidence and more than one submission, and its credits only when they
// end where the copy does. Nothing is guessed.
//
// TheIntroDB is left out on purpose: its terms forbid a server fetching
// its data on behalf of several people.
package skiptimes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Credits are the attribution lines each database's license asks for,
// shown where the markers are used (the apps' and web's About, and the
// player beside a skip button that came from one).
var Credits = map[string]string{
	IntroDB: "Contains data from IntroDB (introdb.app), available under the ODbL.",
	SkipDB:  "Contains data from SkipDB (skipdb.tv), available under the ODbL.",
}

// The databases, as Segment.Credit names them.
const (
	IntroDB = "IntroDB"
	SkipDB  = "SkipDB"
)

const (
	// hitTTL is how long an answer with markers is kept, missTTL one with
	// none (someone may time the episode soon), failTTL a failed ask.
	hitTTL  = 24 * time.Hour
	missTTL = 6 * time.Hour
	failTTL = 15 * time.Minute
	// maxEntries bounds the answers kept.
	maxEntries = 20000

	// skipDBConfidence and introDBConfidence are the least confidence a
	// marker is taken with; introDBSubmissions the fewest people who
	// timed an IntroDB marker.
	skipDBConfidence   = 0.6
	introDBConfidence  = 0.7
	introDBSubmissions = 2
	// creditsEndSlack: IntroDB's credits are taken only when they end
	// this close to the copy's end, the sign that they were timed on a
	// copy as long.
	creditsEndSlack = 10 * time.Second
	// minLength is the shortest marker worth a button.
	minLength = 5 * time.Second
)

// Query names a title: a film by its IMDb ID, or an episode by its
// series' IMDb ID and its season and episode numbers. Runtime is the
// copy's length, 0 if unknown.
type Query struct {
	IMDb            string
	Season, Episode int
	Runtime         time.Duration
}

// Movie reports whether q names a film.
func (q Query) Movie() bool { return q.Season == 0 && q.Episode == 0 }

// Valid reports whether q can be asked about: an IMDb ID of the right
// form, and both numbers for an episode.
func (q Query) Valid() bool {
	id := q.IMDb
	if len(id) < 9 || len(id) > 12 || !strings.HasPrefix(id, "tt") {
		return false
	}
	if _, err := strconv.Atoi(id[2:]); err != nil {
		return false
	}
	return q.Movie() || (q.Season > 0 && q.Episode > 0)
}

func (q Query) key() string {
	return fmt.Sprintf("%s/%d/%d/%d", q.IMDb, q.Season, q.Episode, q.Runtime/time.Second)
}

// Segment is a marker and the database it came from.
type Segment struct {
	source.Segment
	Credit string
}

// Client asks the databases and keeps their answers. The zero value is
// not usable: use New.
type Client struct {
	// IntroDBBase and SkipDBBase are the services' API roots; empty turns
	// that service off.
	IntroDBBase, SkipDBBase string
	HTTP                    *http.Client
	UserAgent               string
	Log                     *slog.Logger
	now                     func() time.Time

	mu      sync.Mutex
	entries map[string]entry
	flights map[string]*flight
	// backoff is when each service may be asked again after a 429.
	backoff map[string]time.Time
}

type entry struct {
	segs    []Segment
	expires time.Time
}

type flight struct {
	done chan struct{}
	segs []Segment
}

// New returns a Client for the public services, sending userAgent.
func New(userAgent string, log *slog.Logger) *Client {
	return &Client{
		IntroDBBase: "https://api.introdb.app",
		SkipDBBase:  "https://api.skipdb.tv",
		HTTP:        &http.Client{Timeout: 8 * time.Second},
		UserAgent:   userAgent,
		Log:         log,
	}
}

func (c *Client) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *Client) logger() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// Lookup returns q's markers, one of each kind at most, from the cache or
// the databases (SkipDB's first, IntroDB's for the kinds SkipDB lacks).
// It returns none for an invalid query, and when ctx ends first; the ask
// itself goes on for the cache.
func (c *Client) Lookup(ctx context.Context, q Query) []Segment {
	if c == nil || !q.Valid() {
		return nil
	}
	k := q.key()
	now := c.clock()
	c.mu.Lock()
	if e, ok := c.entries[k]; ok && now.Before(e.expires) {
		c.mu.Unlock()
		return e.segs
	}
	f, running := c.flights[k]
	if !running {
		f = &flight{done: make(chan struct{})}
		if c.flights == nil {
			c.flights = map[string]*flight{}
		}
		c.flights[k] = f
	}
	c.mu.Unlock()
	if !running {
		go c.fill(k, q, f)
	}
	select {
	case <-f.done:
		return f.segs
	case <-ctx.Done():
		return nil
	}
}

// fill asks the databases for q and keeps the answer under k.
func (c *Client) fill(k string, q Query, f *flight) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var (
		wg              sync.WaitGroup
		skip, intro     []Segment
		skipErr, intErr error
	)
	wg.Add(2)
	go func() { defer wg.Done(); skip, skipErr = c.askSkipDB(ctx, q) }()
	go func() { defer wg.Done(); intro, intErr = c.askIntroDB(ctx, q) }()
	wg.Wait()
	segs := merge(skip, intro)
	ttl := hitTTL
	switch {
	case len(segs) == 0 && (skipErr != nil || intErr != nil):
		ttl = failTTL
	case len(segs) == 0:
		ttl = missTTL
	}
	for _, err := range []error{skipErr, intErr} {
		if err != nil && !errors.Is(err, errOff) {
			c.logger().Info("skip times: ask failed", "title", q.IMDb, "season", q.Season, "episode", q.Episode, "err", err)
		}
	}
	now := c.clock()
	c.mu.Lock()
	if c.entries == nil {
		c.entries = map[string]entry{}
	}
	c.entries[k] = entry{segs: segs, expires: now.Add(ttl)}
	if len(c.entries) > maxEntries {
		c.pruneLocked(now)
	}
	delete(c.flights, k)
	c.mu.Unlock()
	f.segs = segs
	close(f.done)
}

// pruneLocked drops expired answers, then any until under the bound.
// Under c.mu.
func (c *Client) pruneLocked(now time.Time) {
	for k, e := range c.entries {
		if !now.Before(e.expires) {
			delete(c.entries, k)
		}
	}
	for k := range c.entries {
		if len(c.entries) <= maxEntries {
			break
		}
		delete(c.entries, k)
	}
}

// merge is skip's markers, then intro's of the kinds skip has none of.
func merge(skip, intro []Segment) []Segment {
	out := append([]Segment(nil), skip...)
	for _, s := range intro {
		have := false
		for _, o := range out {
			have = have || o.Kind == s.Kind
		}
		if !have {
			out = append(out, s)
		}
	}
	return out
}

// errOff: the service is turned off, or waiting out a 429.
var errOff = errors.New("service off")

// get fetches u's JSON into into, minding the service's backoff.
func (c *Client) get(ctx context.Context, service, u string, into any) error {
	now := c.clock()
	c.mu.Lock()
	until := c.backoff[service]
	c.mu.Unlock()
	if now.Before(until) {
		return errOff
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		wait := time.Minute
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
			wait = min(time.Duration(s)*time.Second, 6*time.Hour)
		}
		c.mu.Lock()
		if c.backoff == nil {
			c.backoff = map[string]time.Time{}
		}
		c.backoff[service] = c.clock().Add(wait)
		c.mu.Unlock()
		return fmt.Errorf("%s: rate limited for %s", service, wait)
	case resp.StatusCode == http.StatusNotFound:
		// No such title there: no markers.
		return nil
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("%s: HTTP %d", service, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(into)
}

// skipDBSegment is one of SkipDB's markers.
type skipDBSegment struct {
	StartMs    *float64 `json:"start_ms"`
	EndMs      *float64 `json:"end_ms"`
	Match      string   `json:"match"`
	Confidence float64  `json:"confidence"`
}

// askSkipDB asks SkipDB for q, with the runtime for its duration match.
func (c *Client) askSkipDB(ctx context.Context, q Query) ([]Segment, error) {
	if c.SkipDBBase == "" {
		return nil, errOff
	}
	v := url.Values{"imdb_id": {q.IMDb}}
	if !q.Movie() {
		v.Set("season", strconv.Itoa(q.Season))
		v.Set("episode", strconv.Itoa(q.Episode))
	}
	if q.Runtime > 0 {
		v.Set("duration", strconv.FormatInt(int64(q.Runtime/time.Second), 10))
	}
	var body struct {
		Segments map[string]*skipDBSegment `json:"segments"`
	}
	if err := c.get(ctx, SkipDB, strings.TrimRight(c.SkipDBBase, "/")+"/api/segments?"+v.Encode(), &body); err != nil {
		return nil, err
	}
	var out []Segment
	for name, kind := range map[string]source.SegmentKind{"intro": source.SegmentIntro, "recap": source.SegmentRecap,
		"outro": source.SegmentCredits, "preview": source.SegmentPreview} {
		s := body.Segments[name]
		if s == nil || s.StartMs == nil || s.EndMs == nil || s.Confidence < skipDBConfidence {
			continue
		}
		switch s.Match {
		case "exact", "shifted":
		case "agnostic":
			// No runtime to match on: only what sits at the start, which
			// differs least between copies.
			if kind != source.SegmentIntro && kind != source.SegmentRecap {
				continue
			}
		default:
			continue
		}
		out = appendSegment(out, kind, *s.StartMs, *s.EndMs, q.Runtime, SkipDB)
	}
	return sortSegments(out), nil
}

// introDBSegment is one of IntroDB's markers.
type introDBSegment struct {
	StartMs     *float64 `json:"start_ms"`
	EndMs       *float64 `json:"end_ms"`
	Confidence  float64  `json:"confidence"`
	Submissions int      `json:"submission_count"`
}

// askIntroDB asks IntroDB for q. It matches no runtime, so its credits
// are taken only when they end where the copy does.
func (c *Client) askIntroDB(ctx context.Context, q Query) ([]Segment, error) {
	if c.IntroDBBase == "" {
		return nil, errOff
	}
	v := url.Values{"imdb_id": {q.IMDb}}
	if q.Movie() {
		v.Set("is_movie", "true")
	} else {
		v.Set("season", strconv.Itoa(q.Season))
		v.Set("episode", strconv.Itoa(q.Episode))
	}
	var body struct {
		Intro *introDBSegment `json:"intro"`
		Recap *introDBSegment `json:"recap"`
		Outro *introDBSegment `json:"outro"`
	}
	if err := c.get(ctx, IntroDB, strings.TrimRight(c.IntroDBBase, "/")+"/segments?"+v.Encode(), &body); err != nil {
		return nil, err
	}
	var out []Segment
	for _, p := range []struct {
		s    *introDBSegment
		kind source.SegmentKind
	}{{body.Intro, source.SegmentIntro}, {body.Recap, source.SegmentRecap}, {body.Outro, source.SegmentCredits}} {
		s := p.s
		if s == nil || s.StartMs == nil || s.EndMs == nil || s.Confidence < introDBConfidence || s.Submissions < introDBSubmissions {
			continue
		}
		if p.kind == source.SegmentCredits {
			end := time.Duration(*s.EndMs) * time.Millisecond
			if q.Runtime <= 0 || end > q.Runtime+creditsEndSlack || q.Runtime-end > creditsEndSlack {
				continue
			}
		}
		out = appendSegment(out, p.kind, *s.StartMs, *s.EndMs, q.Runtime, IntroDB)
	}
	return sortSegments(out), nil
}

// appendSegment adds a marker from startMs to endMs, cut to the runtime
// (when known), if it is still minLength long.
func appendSegment(out []Segment, kind source.SegmentKind, startMs, endMs float64, runtime time.Duration, credit string) []Segment {
	start := max(time.Duration(startMs)*time.Millisecond, 0)
	end := time.Duration(endMs) * time.Millisecond
	if runtime > 0 {
		end = min(end, runtime)
	}
	if end-start < minLength {
		return out
	}
	return append(out, Segment{Segment: source.Segment{Kind: kind, Start: start, End: end}, Credit: credit})
}

func sortSegments(s []Segment) []Segment {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j].Start < s[j-1].Start; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
	return s
}
