// Package ratings keeps review-site scores (IMDb, Rotten Tomatoes critic
// and audience, TMDb) for the films and series in the catalog, fetched
// from MDBList (https://mdblist.com) by their IMDb or TMDb IDs.
//
// MDBList's free API key allows 1,000 requests a day, so scores are kept
// in the database (external_ratings) for weeks and fetched in the
// background, one title per request, newest titles first, within a daily
// budget below that limit. A title someone opens is fetched ahead of the
// rest (Want). Without an API key nothing is fetched and nothing breaks:
// items show the scores their source gives, if any.
//
// The key travels only in the request URL to MDBList, which is never
// logged: errors name the operation, not the URL.
package ratings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
)

const (
	// DefaultBase is MDBList's API.
	DefaultBase = "https://api.mdblist.com"
	// DefaultBudget is how many requests a day Reeltinee makes: the free
	// tier allows 1,000, and the rest is left for retries and slack.
	DefaultBudget = 900
	// keepFor is how long fetched scores are used before being asked
	// for again; keepEmpty is the same for a title MDBList knows but has
	// no scores for yet (a new film's arrive later).
	keepFor   = 30 * 24 * time.Hour
	keepEmpty = 7 * 24 * time.Hour
	// pace is the pause between two background requests: a whole day's
	// budget takes under an hour, far inside MDBList's 5-minute limit.
	pace = 3 * time.Second
	// replan is how often the catalog is read again for titles to fetch
	// once the queue is empty.
	replan = time.Hour
	// retryAfter is the pause after a failed request.
	retryAfter = 10 * time.Minute
	// maxBody caps one answer; a title's is a few kilobytes.
	maxBody = 1 << 20
	// requestTimeout bounds each request.
	requestTimeout = 20 * time.Second
	// maxLookup bounds the keys one Lookup reads.
	maxLookup = 1000
)

// Key names a title at a metadata provider: an IMDb ID, or a TMDb ID with
// whether it is a movie or a show (TMDb numbers them separately).
type Key struct {
	Provider string // "imdb" or "tmdb"
	Type     string // "movie" or "show"
	ID       string
}

// String is the key's form in external_ratings: "imdb:tt0111161",
// "tmdb:movie:278".
func (k Key) String() string {
	if k.Provider == "imdb" {
		return "imdb:" + k.ID
	}
	return k.Provider + ":" + k.Type + ":" + k.ID
}

// KeyFor is the key to look up an item's scores by: its IMDb ID if it has
// a valid one, else its TMDb ID. Only films and series have one.
func KeyFor(kind source.ItemKind, ids source.ProviderIDs) (Key, bool) {
	var typ string
	switch kind {
	case source.KindMovie:
		typ = "movie"
	case source.KindSeries:
		typ = "show"
	default:
		return Key{}, false
	}
	if id := strings.ToLower(strings.TrimSpace(ids["imdb"])); validIMDb(id) {
		return Key{"imdb", typ, id}, true
	}
	if id := strings.TrimLeft(strings.TrimSpace(ids["tmdb"]), "0"); validTMDb(id) {
		return Key{"tmdb", typ, id}, true
	}
	return Key{}, false
}

// validIMDb checks an IMDb title ID: "tt" and 5 to 10 digits.
func validIMDb(id string) bool {
	d, ok := strings.CutPrefix(id, "tt")
	return ok && len(d) >= 5 && len(d) <= 10 && digits(d)
}

// validTMDb checks a TMDb ID: 1 to 10 digits, no leading zero.
func validTMDb(id string) bool { return id != "" && len(id) <= 10 && digits(id) }

func digits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// Options configure a Service.
type Options struct {
	// APIKey is the MDBList API key; empty and nothing is fetched.
	APIKey string
	// Base is MDBList's API; DefaultBase if empty.
	Base string
	// Budget is the requests a day (UTC); DefaultBudget if 0.
	Budget int
	// HTTP is the client; a plain one with a timeout if nil.
	HTTP *http.Client
}

// Service fetches and keeps scores.
type Service struct {
	st     *store.Store
	log    *slog.Logger
	key    string
	base   string
	budget int
	http   *http.Client
	now    func() time.Time
	// pace and replan are the constants, shorter in tests.
	pace, replan time.Duration

	// want takes keys someone asked for, ahead of the background queue.
	want chan Key

	mu sync.Mutex
	// day is the UTC day used counts requests for.
	day  string
	used int
	// pausedUntil stops requests after MDBList refused one.
	pausedUntil time.Time
}

// New makes the service. It is safe to use without an API key: Lookup
// still reads scores kept earlier, and nothing is fetched.
func New(st *store.Store, log *slog.Logger, opts Options) *Service {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s := &Service{
		st: st, log: log, key: strings.TrimSpace(opts.APIKey), base: strings.TrimRight(opts.Base, "/"),
		budget: opts.Budget, http: opts.HTTP, now: time.Now, pace: pace, replan: replan,
		want: make(chan Key, 64),
	}
	if s.base == "" {
		s.base = DefaultBase
	}
	if s.budget <= 0 {
		s.budget = DefaultBudget
	}
	if s.http == nil {
		s.http = &http.Client{Timeout: requestTimeout}
	}
	return s
}

// Enabled reports whether scores are fetched (an API key is set).
func (s *Service) Enabled() bool { return s != nil && s.key != "" }

// Lookup returns the kept scores for keys, by Key.String(); a title with
// none kept, or none known, is absent.
func (s *Service) Lookup(ctx context.Context, keys []Key) (map[string]source.Ratings, error) {
	if s == nil || len(keys) == 0 {
		return nil, nil
	}
	names := make([]string, 0, min(len(keys), maxLookup))
	seen := map[string]bool{}
	for _, k := range keys {
		if n := k.String(); !seen[n] && len(names) < maxLookup {
			seen[n] = true
			names = append(names, n)
		}
	}
	b, _ := json.Marshal(names)
	rows, err := s.st.R.QueryContext(ctx, `SELECT key, ratings FROM external_ratings
		WHERE key IN (SELECT value FROM json_each(?)) AND ratings IS NOT NULL`, string(b))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]source.Ratings{}
	for rows.Next() {
		var k, raw string
		if err := rows.Scan(&k, &raw); err != nil {
			return nil, err
		}
		if r := decodeStored(raw); !r.IsZero() {
			out[k] = r
		}
	}
	return out, rows.Err()
}

// Want asks for keys to be fetched soon if they have no fresh scores: a
// title someone has opened. It never blocks; a full queue drops them, and
// the background pass reaches them later.
func (s *Service) Want(keys ...Key) {
	if !s.Enabled() {
		return
	}
	for _, k := range keys {
		select {
		case s.want <- k:
		default:
			return
		}
	}
}

// Run fetches scores in the background until ctx ends. Without an API key
// it returns at once.
func (s *Service) Run(ctx context.Context) {
	if !s.Enabled() {
		return
	}
	s.log.Info("ratings: fetching scores from MDBList", "budget_per_day", s.budget)
	// Count today's requests from the table again: another server sharing
	// the database may have fetched since this one last ran.
	s.mu.Lock()
	s.day = ""
	s.mu.Unlock()
	var queue []Key
	var planned time.Time
	for ctx.Err() == nil {
		if wait := s.blocked(); wait > 0 {
			if !sleep(ctx, wait) {
				return
			}
			continue
		}
		var k Key
		select {
		case k = <-s.want:
		default:
			if len(queue) == 0 && s.now().Sub(planned) >= s.replan {
				var err error
				if queue, err = s.plan(ctx); err != nil && ctx.Err() == nil {
					s.log.Warn("ratings: reading the catalog failed", "err", err)
				}
				planned = s.now()
			}
			if len(queue) == 0 {
				t := time.NewTimer(s.replan)
				select {
				case <-ctx.Done():
					t.Stop()
					return
				case k = <-s.want:
					t.Stop()
				case <-t.C:
					continue
				}
			} else {
				k, queue = queue[0], queue[1:]
			}
		}
		if fresh, err := s.fresh(ctx, k); err != nil || fresh {
			continue
		}
		if err := s.Fetch(ctx, k); err != nil && ctx.Err() == nil {
			s.log.Warn("ratings: MDBList request failed", "key", k.String(), "err", err)
		}
		if !sleep(ctx, s.pace) {
			return
		}
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// blocked is how long to wait before the next request: until a pause
// ends, or until the next UTC day once today's budget is spent.
func (s *Service) blocked() time.Duration {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.Before(s.pausedUntil) {
		return s.pausedUntil.Sub(now)
	}
	s.rollDay(now)
	if s.used >= s.budget {
		return nextDay(now).Sub(now)
	}
	return 0
}

// rollDay starts a new day's count; the first count of a run reads the
// requests already made today from the table, so a restart doesn't
// spend the budget twice. The caller holds s.mu.
func (s *Service) rollDay(now time.Time) {
	day := now.UTC().Format(time.DateOnly)
	if s.day == day {
		return
	}
	first := s.day == ""
	s.day, s.used = day, 0
	if first {
		start := now.UTC().Truncate(24 * time.Hour).Unix()
		s.st.R.QueryRow(`SELECT COUNT(*) FROM external_ratings WHERE fetched_at >= ?`, start).Scan(&s.used)
	}
}

func nextDay(now time.Time) time.Time { return now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour) }

// spend counts one request against today's budget.
func (s *Service) spend() {
	s.mu.Lock()
	s.rollDay(s.now())
	s.used++
	s.mu.Unlock()
}

// pause stops requests until t.
func (s *Service) pause(t time.Time) {
	s.mu.Lock()
	if t.After(s.pausedUntil) {
		s.pausedUntil = t
	}
	s.mu.Unlock()
}

// fresh reports whether k has scores, or a known miss, young enough to
// keep.
func (s *Service) fresh(ctx context.Context, k Key) (bool, error) {
	var raw sql.NullString
	var at int64
	err := s.st.R.QueryRowContext(ctx, `SELECT ratings, fetched_at FROM external_ratings WHERE key = ?`, k.String()).Scan(&raw, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return s.now().Sub(time.Unix(at, 0)) < keepTime(raw), nil
}

// keepTime is how long a row is kept before being fetched again.
func keepTime(raw sql.NullString) time.Duration {
	if raw.Valid && decodeStored(raw.String).IsZero() {
		return keepEmpty
	}
	return keepFor
}

// plan lists the catalog's films and series whose scores are missing or
// old, newest added first.
func (s *Service) plan(ctx context.Context) ([]Key, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT kind, imdb, tmdb, MAX(added) AS a FROM catalog_items
		WHERE kind IN ('movie', 'series') AND (imdb <> '' OR tmdb <> '')
		GROUP BY kind, imdb, tmdb ORDER BY a DESC`)
	if err != nil {
		return nil, err
	}
	var keys []Key
	seen := map[string]bool{}
	for rows.Next() {
		var kind, imdb, tmdb string
		var added int64
		if err := rows.Scan(&kind, &imdb, &tmdb, &added); err != nil {
			rows.Close()
			return nil, err
		}
		k, ok := KeyFor(source.ItemKind(kind), source.ProviderIDs{"imdb": imdb, "tmdb": tmdb})
		if ok && !seen[k.String()] {
			seen[k.String()] = true
			keys = append(keys, k)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	kept, err := s.keptRows(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := keys[:0]
	for _, k := range keys {
		r, ok := kept[k.String()]
		if !ok || now.Sub(time.Unix(r.at, 0)) >= keepTime(r.raw) {
			out = append(out, k)
		}
	}
	return out, nil
}

type keptRow struct {
	raw sql.NullString
	at  int64
}

func (s *Service) keptRows(ctx context.Context) (map[string]keptRow, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT key, ratings, fetched_at FROM external_ratings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]keptRow{}
	for rows.Next() {
		var k string
		var r keptRow
		if err := rows.Scan(&k, &r.raw, &r.at); err != nil {
			return nil, err
		}
		out[k] = r
	}
	return out, rows.Err()
}

// errRefused is MDBList refusing a request (limit reached, key rejected).
var errRefused = errors.New("refused")

// Fetch asks MDBList for k's scores and keeps the answer. It counts
// against the day's budget whatever the outcome.
func (s *Service) Fetch(ctx context.Context, k Key) error {
	if !s.Enabled() {
		return errors.New("ratings: no MDBList API key")
	}
	s.spend()
	r, found, err := s.get(ctx, k)
	if err != nil {
		return err
	}
	var stored any // NULL: MDBList doesn't know the title
	if found {
		stored = encodeStored(r)
	}
	_, err = s.st.W.ExecContext(ctx, `INSERT INTO external_ratings (key, ratings, fetched_at) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET ratings = excluded.ratings, fetched_at = excluded.fetched_at`,
		k.String(), stored, s.now().Unix())
	return err
}

// mediaInfo is MDBList's Get Media Info answer, as far as Reeltinee reads it.
type mediaInfo struct {
	Ratings []struct {
		Source string          `json:"source"`
		Value  json.RawMessage `json:"value"`
		Score  json.RawMessage `json:"score"`
	} `json:"ratings"`
	Error string `json:"error"`
}

// get makes one Get Media Info request: GET /{provider}/{type}/{id}.
// found is false when MDBList doesn't know the title.
func (s *Service) get(ctx context.Context, k Key) (r source.Ratings, found bool, err error) {
	op := "mdblist GET /" + k.Provider + "/" + k.Type + "/" + k.ID // for errors: no key
	u := s.base + "/" + k.Provider + "/" + k.Type + "/" + url.PathEscape(k.ID) + "?" + url.Values{"apikey": {s.key}}.Encode()
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return r, false, fmt.Errorf("%s: bad request", op)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.http.Do(req)
	if err != nil {
		// *url.Error repeats the URL, which holds the key.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		s.pause(s.now().Add(retryAfter))
		return r, false, fmt.Errorf("%s: %w", op, err)
	}
	defer resp.Body.Close()
	now := s.now()
	switch st := resp.StatusCode; {
	case st == http.StatusOK:
	case st == http.StatusNotFound:
		return r, false, nil
	case st == http.StatusTooManyRequests:
		until := now.Add(retryAfter)
		if n, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && n > 0 {
			until = now.Add(time.Duration(n) * time.Second)
		}
		if n, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil && time.Unix(n, 0).After(until) {
			until = time.Unix(n, 0)
		}
		s.pause(until)
		return r, false, fmt.Errorf("%s: HTTP 429, paused until %s: %w", op, until.UTC().Format(time.RFC3339), errRefused)
	case st == http.StatusUnauthorized || st == http.StatusForbidden:
		// A wrong or blocked key: try again tomorrow rather than spend
		// the day's budget on refusals.
		s.pause(nextDay(now))
		return r, false, fmt.Errorf("%s: HTTP %d, the API key was refused: %w", op, st, errRefused)
	case st == http.StatusBadRequest:
		// An ID MDBList can't read: nothing to ask again.
		return r, false, nil
	default:
		s.pause(now.Add(retryAfter))
		return r, false, fmt.Errorf("%s: HTTP %d", op, st)
	}
	if rem, err := strconv.Atoi(resp.Header.Get("X-RateLimit-Remaining")); err == nil && rem <= 0 {
		until := nextDay(now)
		if n, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil && n > now.Unix() {
			until = time.Unix(n, 0)
		}
		s.pause(until)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return r, false, fmt.Errorf("%s: reading the answer: %w", op, err)
	}
	if len(b) > maxBody {
		return r, false, fmt.Errorf("%s: answer over %d bytes", op, maxBody)
	}
	var mi mediaInfo
	if err := json.Unmarshal(b, &mi); err != nil {
		return r, false, fmt.Errorf("%s: decoding the answer: %w", op, err)
	}
	if mi.Error != "" && len(mi.Ratings) == 0 {
		return r, false, nil
	}
	return parse(mi), true, nil
}

// parse reads the scores Reeltinee shows from MDBList's ratings: "imdb" (out
// of 10), "tmdb" (out of 100 or 10), "tomatoes" (the Tomatometer) and
// "popcorn" (the Rotten Tomatoes audience score), each a value with a
// 0-100 score beside it.
func parse(mi mediaInfo) source.Ratings {
	var r source.Ratings
	for _, x := range mi.Ratings {
		v, hasV := number(x.Value)
		sc, hasS := number(x.Score)
		switch strings.ToLower(x.Source) {
		case "imdb":
			switch {
			case hasV && v > 0 && v <= 10:
				r.IMDb = round1(v)
			case hasS && sc > 0 && sc <= 100:
				r.IMDb = round1(sc / 10)
			}
		case "tmdb":
			switch {
			case hasV && v > 10 && v <= 100:
				r.TMDb = round1(v / 10)
			case hasV && v > 0 && v <= 10:
				r.TMDb = round1(v)
			case hasS && sc > 0 && sc <= 100:
				r.TMDb = round1(sc / 10)
			}
		case "tomatoes":
			r.RTCritic = percent(v, hasV, sc, hasS)
		case "popcorn":
			r.RTAudience = percent(v, hasV, sc, hasS)
		}
	}
	return r
}

func percent(v float64, hasV bool, sc float64, hasS bool) int {
	switch {
	case hasV && v > 0 && v <= 100:
		return int(math.Round(v))
	case hasS && sc > 0 && sc <= 100:
		return int(math.Round(sc))
	}
	return 0
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }

// number reads a JSON number, or a number in a string; null and anything
// else are not one.
func number(raw json.RawMessage) (float64, bool) {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if s == "" || s == "null" {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// stored is the external_ratings.ratings JSON, as catalog_items.ratings.
type stored struct {
	IMDb       float64 `json:"imdb,omitempty"`
	RTCritic   int     `json:"rt_critic,omitempty"`
	RTAudience int     `json:"rt_audience,omitempty"`
	TMDb       float64 `json:"tmdb,omitempty"`
}

func encodeStored(r source.Ratings) string {
	b, _ := json.Marshal(stored{r.IMDb, r.RTCritic, r.RTAudience, r.TMDb})
	return string(b)
}

func decodeStored(raw string) source.Ratings {
	var st stored
	if json.Unmarshal([]byte(raw), &st) != nil {
		return source.Ratings{}
	}
	return source.Ratings{IMDb: st.IMDb, RTCritic: st.RTCritic, RTAudience: st.RTAudience, TMDb: st.TMDb}
}
