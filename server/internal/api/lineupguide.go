package api

import (
	"bufio"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/lineup"
	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/source/xmltv"
)

// The guide manager: extra XMLTV guides, matching channels to guides,
// time offsets, placeholders and program fixes.
//
// A source's own guide is still fetched and cached per (source, view) by
// guide.go. Extra guides, added by URL, are fetched here on their own
// schedule, parsed once and held in memory by channel ID; their <channel>
// lists go into guide_channels for matching and the mapping page.
//
// The lineup (package lineup) gives each channel an effective EPG ID. When
// that is a lineup.GuideKey ("rt:..."), resolve works out its programs: the
// named guide's channel (or the source's own), shifted by the offset, or
// placeholder blocks when there is nothing. guideWithin hands every reader
// (the guide, now and next, search, catch-up, Home, the recorder, the
// agent tools) an index with those keys filled in, so none of them needs
// to know about the lineup. Program fixes are applied as each guide's
// programs are indexed.

const (
	// extraGuideMax caps an extra guide's uncompressed size.
	extraGuideMax = 256 << 20
	// maxExtraGuides caps how many guides can be added by URL.
	maxExtraGuides = 20
	// placeholderSpan is how far either side of now placeholders reach.
	placeholderSpan = guidePast
	// matchFuzzyMin is the lowest score kept as a suggestion.
	matchFuzzyMin = 70
)

type guideMgr struct {
	// loading serializes loadGuides, so a slower reload never puts an
	// older read in place of a newer one.
	loading sync.Mutex
	mu      sync.Mutex
	extra   map[string]*extraGuide // by guide ID
	own     map[string]ownGuide    // a source's own guide row, by source ID
	fixes   []compiledFix
	loaded  bool
	// gen counts changes that make derived indexes stale: an extra guide
	// fetched, fixes or offsets changed, the lineup applied.
	gen     atomic.Uint64
	derived map[catalog.Scope]*derivedIdx
	wake    chan struct{}
	// matching serializes runs of the matcher.
	matching sync.Mutex
	// fetchWG and matchWG count fetches and background matching, for tests.
	fetchWG sync.WaitGroup
	matchWG sync.WaitGroup
}

type ownGuide struct {
	id         string
	refreshMin int
	enabled    bool
}

type extraGuide struct {
	id, name, url string
	allow         []string
	refresh       time.Duration
	enabled       bool
	// Under guideMgr.mu:
	// unrecorded: fetched while another server led (see LeadGuides).
	unrecorded bool
	progs      guideIndex
	at         time.Time
	failedAt   time.Time
	failures   int
	loading    bool
	took       time.Duration
	bytes      int64
	nprog      int
	nchan      int
	lastErr    string
	reaches    time.Time
}

type derivedIdx struct {
	baseAt time.Time
	gen    uint64
	built  time.Time
	idx    guideIndex
}

// derivedTTL is how long a derived index is kept: the channels' keys can
// change with any index of the source, and placeholders move with time.
const derivedTTL = 2 * time.Minute

type compiledFix struct {
	guideID string // "" for every guide
	title   bool
	desc    bool
	find    *regexp.Regexp
	plain   string
	replace string
}

func newGuideMgr() *guideMgr {
	return &guideMgr{extra: map[string]*extraGuide{}, own: map[string]ownGuide{},
		derived: map[catalog.Scope]*derivedIdx{}, wake: make(chan struct{}, 1)}
}

// load reads the guide sources and program fixes, keeping what extra
// guides have fetched.
func (s *Service) loadGuides(ctx context.Context) error {
	m := s.gm
	m.loading.Lock()
	defer m.loading.Unlock()
	rows, err := s.st.R.QueryContext(ctx, `SELECT id, name, COALESCE(source_id, ''), COALESCE(url, ''), allow_hosts, refresh_min, enabled
		FROM guide_sources ORDER BY position, id`)
	if err != nil {
		return err
	}
	type row struct {
		id, name, src, url, allow string
		refresh                   int
		enabled                   bool
	}
	var rs []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.name, &r.src, &r.url, &r.allow, &r.refresh, &r.enabled); err != nil {
			rows.Close()
			return err
		}
		rs = append(rs, r)
	}
	rows.Close()
	fixes, err := s.loadFixes(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	keep := map[string]bool{}
	m.own = map[string]ownGuide{}
	for _, r := range rs {
		if r.src != "" {
			m.own[r.src] = ownGuide{id: r.id, refreshMin: r.refresh, enabled: r.enabled}
			continue
		}
		keep[r.id] = true
		g := m.extra[r.id]
		if g == nil {
			g = &extraGuide{id: r.id}
			m.extra[r.id] = g
		}
		var allow []string
		json.Unmarshal([]byte(r.allow), &allow)
		if g.url != r.url || !slices.Equal(g.allow, allow) {
			// A new address: what was read from the old one doesn't count.
			g.at, g.failures, g.failedAt = time.Time{}, 0, time.Time{}
		}
		g.name, g.url, g.allow, g.enabled = r.name, r.url, allow, r.enabled
		g.refresh = time.Duration(r.refresh) * time.Minute
	}
	for k := range m.extra {
		if !keep[k] {
			delete(m.extra, k)
		}
	}
	m.fixes = fixes
	m.loaded = true
	m.gen.Add(1)
	return nil
}

func (s *Service) loadFixes(ctx context.Context) ([]compiledFix, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT COALESCE(guide_id, ''), field, find, replace, regex FROM program_fixes
		WHERE enabled = 1 ORDER BY position, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []compiledFix
	for rows.Next() {
		var f compiledFix
		var field string
		var re bool
		var find string
		if err := rows.Scan(&f.guideID, &field, &find, &f.replace, &re); err != nil {
			return nil, err
		}
		f.title, f.desc = field != "description", field != "title"
		if re {
			c, err := lineup.CompilePattern(find)
			if err != nil {
				continue
			}
			f.find = c
		} else {
			f.plain = find
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (f compiledFix) apply(s string) string {
	if f.find != nil {
		return strings.TrimSpace(f.find.ReplaceAllString(s, f.replace))
	}
	return strings.TrimSpace(strings.ReplaceAll(s, f.plain, f.replace))
}

// fixesFor are the fixes that apply to a guide.
func fixesFor(all []compiledFix, guideID string) []compiledFix {
	var out []compiledFix
	for _, f := range all {
		if f.guideID == "" || f.guideID == guideID {
			out = append(out, f)
		}
	}
	return out
}

// fixProgramme applies fixes to a program, returning it unchanged when none
// changes anything.
func fixProgramme(p source.Programme, fixes []compiledFix) source.Programme {
	for _, f := range fixes {
		if f.title {
			if t := f.apply(p.Title); t != "" {
				p.Title = t
			}
		}
		if f.desc {
			p.Description = f.apply(p.Description)
		}
	}
	return p
}

// ensureOwnGuides gives every loaded source with a guide its own row in
// guide_sources, ahead of the guides added by URL.
func (s *Service) ensureOwnGuides(ctx context.Context) error {
	changed := false
	for _, l := range s.reg.snapshot() {
		if !s.leads() {
			// The leading server adds the rows; the others read them.
			break
		}
		if !source.Has(l.src, source.Guide) {
			continue
		}
		if _, ok := l.src.(source.GuideReader); !ok {
			continue
		}
		now := time.Now().Unix()
		res, err := s.st.W.ExecContext(ctx, `INSERT INTO guide_sources (id, name, position, source_id, refresh_min, created_at, updated_at)
			SELECT ?, ?, (SELECT COALESCE(MIN(position), 0) - 1 FROM guide_sources), ?, 15, ?, ?
			WHERE NOT EXISTS (SELECT 1 FROM guide_sources WHERE source_id = ?)`, id.New(), l.name, l.id, now, now, l.id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			changed = true
		}
	}
	if changed || !s.gm.isLoaded() {
		return s.loadGuides(ctx)
	}
	return nil
}

func (m *guideMgr) isLoaded() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loaded
}

// ownRefresh is how often a source's own guide is fetched again.
func (s *Service) ownRefresh(sourceID string) time.Duration {
	m := s.gm
	m.mu.Lock()
	defer m.mu.Unlock()
	if o, ok := m.own[sourceID]; ok && o.refreshMin > 0 {
		return time.Duration(o.refreshMin) * time.Minute
	}
	return guideRefresh
}

// RunGuides fetches extra guides when they are due, until ctx ends. Run it
// beside the server.
func (s *Service) RunGuides(ctx context.Context) {
	if err := s.ensureOwnGuides(ctx); err != nil {
		s.log.Warn("guide: loading guide sources failed", "err", err)
	}
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		s.fetchDueGuides(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.gm.wake:
		}
	}
}

// fetchDueGuides starts a fetch of every enabled extra guide that is due.
func (s *Service) fetchDueGuides(ctx context.Context) {
	m := s.gm
	now := time.Now()
	m.mu.Lock()
	var due []*extraGuide
	for _, g := range m.extra {
		if !g.enabled || g.loading || g.url == "" {
			continue
		}
		fresh := !g.at.IsZero() && now.Sub(g.at) < g.refresh
		if !fresh && now.Sub(g.failedAt) >= retryAfter(g.failures) {
			g.loading = true
			due = append(due, g)
		}
	}
	m.mu.Unlock()
	for _, g := range due {
		m.fetchWG.Add(1)
		go s.fetchExtra(context.WithoutCancel(ctx), g)
	}
}

// LeadGuides runs while this server leads the others sharing the database
// (store.Cluster): it gives sources their own guide rows and fetches again
// the guides it fetched while another led, which that one recorded or not,
// so their channels are recorded and matched now rather than at their next
// refresh.
func (s *Service) LeadGuides(ctx context.Context) {
	if err := s.ensureOwnGuides(ctx); err != nil && ctx.Err() == nil {
		s.log.Warn("guide: loading guide sources failed", "err", err)
	}
	m := s.gm
	m.mu.Lock()
	again := false
	for _, g := range m.extra {
		if g.unrecorded {
			g.at, again = time.Time{}, true
		}
	}
	m.mu.Unlock()
	if again {
		select {
		case m.wake <- struct{}{}:
		default:
		}
	}
	<-ctx.Done()
}

// guidesWoken acts on another server's change to the guides: one to fetch
// again (id), or the guide sources, reloaded.
func (s *Service) guidesWoken(id string) {
	if id != "" {
		s.refreshGuide(id)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.loadGuides(ctx); err != nil {
		s.log.Warn("guide: reloading guide sources another server changed", "err", err)
		return
	}
	select {
	case s.gm.wake <- struct{}{}:
	default:
	}
	if s.leads() {
		s.matchSoon()
	}
}

// refreshGuide fetches a guide now.
func (s *Service) refreshGuide(guideID string) bool {
	m := s.gm
	m.mu.Lock()
	g := m.extra[guideID]
	if g != nil {
		g.at, g.failedAt, g.failures = time.Time{}, time.Time{}, 0
	}
	m.mu.Unlock()
	if g != nil {
		select {
		case m.wake <- struct{}{}:
		default:
		}
		return true
	}
	// A source's own guide: drop its cached copies so the next read
	// fetches it again.
	for src, o := range m.ownSnapshot() {
		if o.id == guideID {
			s.guides.mu.Lock()
			for k, e := range s.guides.entries {
				if k.SourceID == src && e.loading == nil {
					e.at = time.Time{}
				}
			}
			s.guides.mu.Unlock()
			return true
		}
	}
	return false
}

func (m *guideMgr) ownSnapshot() map[string]ownGuide {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]ownGuide, len(m.own))
	for k, v := range m.own {
		out[k] = v
	}
	return out
}

// fetchCurrent reports whether g is still the guide with address url and
// allowed hosts allow, as a fetch that started with them needs to install
// what it read.
func (m *guideMgr) fetchCurrent(g *extraGuide, url string, allow []string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.currentLocked(g, url, allow)
}

// currentLocked is fetchCurrent with m.mu held.
func (m *guideMgr) currentLocked(g *extraGuide, url string, allow []string) bool {
	return m.extra[g.id] == g && g.url == url && slices.Equal(g.allow, allow)
}

// fetchExtra reads one extra guide and installs it.
func (s *Service) fetchExtra(ctx context.Context, g *extraGuide) {
	m := s.gm
	defer m.fetchWG.Done()
	ctx, cancel := context.WithTimeout(ctx, guideFetchTimeout)
	defer cancel()
	m.mu.Lock()
	url, allow := g.url, g.allow
	m.mu.Unlock()
	started := time.Now()
	gd, n, err := s.readXMLTV(ctx, url, allow)
	took := time.Since(started)
	now := time.Now()
	from, to := now.Add(-guidePast-time.Hour), now.Add(guideAhead+time.Hour)
	var idx guideIndex
	var reaches time.Time
	perChan := map[string]int{}
	lastStop := map[string]time.Time{}
	if err == nil {
		for _, p := range gd.Programmes {
			k := strings.ToLower(p.EPGID)
			perChan[k]++
			if p.Stop.After(lastStop[k]) {
				lastStop[k] = p.Stop
			}
			if p.Stop.After(reaches) {
				reaches = p.Stop
			}
		}
		idx = newGuideIndex(gd.Programmes, from, to)
		// Every server keeps the guide in memory to serve it; the leading
		// one records the fetch and the guide's channels.
		if s.leads() && m.fetchCurrent(g, url, allow) {
			if werr := s.writeGuideChannels(ctx, g.id, gd.Channels, perChan, lastStop); werr != nil {
				err = werr
			}
		}
	}
	msg := ""
	if err != nil {
		msg = catalog.Redact(err.Error())
		s.log.Warn("guide: extra guide fetch failed", "guide", g.id, "err", msg)
	}
	leads := s.leads()
	if leads {
		s.st.W.ExecContext(context.WithoutCancel(ctx), `INSERT INTO guide_runs (guide_id, started, finished, error, bytes, programs, channels)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, g.id, started.Unix(), now.Unix(), msg, n, len(gd.Programmes), len(gd.Channels))
		s.st.W.ExecContext(context.WithoutCancel(ctx), `DELETE FROM guide_runs WHERE guide_id = ? AND id NOT IN
		(SELECT id FROM guide_runs WHERE guide_id = ? ORDER BY id DESC LIMIT 20)`, g.id, g.id)
	}
	m.mu.Lock()
	g.loading = false
	if !m.currentLocked(g, url, allow) {
		// The guide's address changed (or it was removed) while this ran:
		// what the old address said doesn't count, and leaving g.at as
		// loadGuides reset it has the new address fetched when guides are
		// next due, not a whole refresh later.
		m.mu.Unlock()
		s.log.Info("guide: extra guide changed during its fetch; dropped", "guide", g.id)
		return
	}
	if err == nil {
		// Fetched but not recorded: a server that leads later fetches it
		// again to record it (LeadGuides).
		g.unrecorded = !leads
		g.progs, g.at, g.failures, g.took, g.bytes = idx, now, 0, took, n
		g.nprog, g.nchan, g.lastErr, g.reaches = len(gd.Programmes), len(gd.Channels), "", reaches
		m.gen.Add(1)
	} else {
		g.failedAt, g.lastErr = now, msg
		g.failures++
	}
	m.mu.Unlock()
	if err == nil && leads {
		s.matchSoon()
	}
}

// readXMLTV fetches and parses the XMLTV guide at rawURL through the
// sources' network guard (a private address only at the address and port
// rawURL itself points at, as for a source's own reads: its server's
// redirect can't reach into the LAN), gzip or not, capped at extraGuideMax
// uncompressed. It returns the guide and how many bytes were read.
func (s *Service) readXMLTV(ctx context.Context, rawURL string, allow []string) (xmltv.Guide, int64, error) {
	g := sourceGuard(s.res, allow)
	own := &sourceNet{res: s.res}
	if u, err := url.Parse(rawURL); err == nil && u.Hostname() != "" {
		own.urls = []*url.URL{u}
	}
	g.allowPrivate, g.privateOK = false, own.privateOK
	if err := g.checkURL(ctx, rawURL, false); err != nil {
		return xmltv.Guide{}, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return xmltv.Guide{}, 0, err
	}
	req.Header.Set("User-Agent", "Reeltinee")
	resp, err := g.client().Do(req)
	if err != nil {
		return xmltv.Guide{}, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return xmltv.Guide{}, 0, fmt.Errorf("the guide's server answered %s", resp.Status)
	}
	cr := &countingReader{r: resp.Body}
	br := bufio.NewReader(cr)
	var r io.Reader = br
	if xmltv.IsGzip(br) {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return xmltv.Guide{}, cr.n, errors.New("the guide is gzip but unreadable")
		}
		defer gz.Close()
		r = gz
	}
	o := xmltv.Around(time.Now())
	o.BaseURL = rawURL
	gd, err := xmltv.ParseWith(xmltv.NewCappedReader(r, extraGuideMax), o)
	if errors.Is(err, xmltv.ErrTooLarge) {
		return xmltv.Guide{}, cr.n, fmt.Errorf("the guide is over %d MiB", extraGuideMax>>20)
	}
	if err != nil {
		return xmltv.Guide{}, cr.n, fmt.Errorf("the guide isn't XMLTV: %w", err)
	}
	return gd, cr.n, nil
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// writeGuideChannels replaces a guide's channel list.
func (s *Service) writeGuideChannels(ctx context.Context, guideID string, chans []xmltv.Channel, progs map[string]int, last map[string]time.Time) error {
	return s.st.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM guide_channels WHERE guide_id = ?`, guideID); err != nil {
			return err
		}
		seen := map[string]bool{}
		var vals [][]any
		for _, c := range chans {
			k := strings.ToLower(c.ID)
			if seen[k] {
				continue
			}
			seen[k] = true
			names, _ := json.Marshal(c.Names)
			norm := ""
			if len(c.Names) > 0 {
				norm = lineup.NormName(c.Names[0])
			}
			lcn := ""
			if len(c.LCNs) > 0 {
				lcn = c.LCNs[0]
			}
			vals = append(vals, []any{c.ID, string(names), norm, lcn, c.Icon, progs[k], last[k].Unix()})
		}
		for i := 0; i < len(vals); i += 1000 {
			b, _ := json.Marshal(vals[i:min(i+1000, len(vals))])
			if _, err := tx.ExecContext(ctx, `INSERT INTO guide_channels (guide_id, channel_id, names, norm_name, lcn, icon, programs, last_stop)
				SELECT ?, j.value ->> 0, j.value ->> 1, j.value ->> 2, j.value ->> 3, j.value ->> 4,
					CAST(j.value ->> 5 AS BIGINT), CAST(j.value ->> 6 AS BIGINT)
				FROM json_each(?) j`, guideID, string(b)); err != nil {
				return err
			}
		}
		return nil
	})
}

// ---- Resolving lineup guide keys ----

// resolved is v's guide index with the lineup's keys filled in: base is
// the source's own (possibly nil), at when it was fetched.
func (s *Service) resolved(ctx context.Context, v visible, base guideIndex, at time.Time) guideIndex {
	m := s.gm
	gen := m.gen.Load()
	m.mu.Lock()
	d := m.derived[v.scope]
	if d != nil && d.baseAt.Equal(at) && d.gen == gen && time.Since(d.built) < derivedTTL {
		m.mu.Unlock()
		return d.idx
	}
	m.mu.Unlock()
	keys, err := s.lineupKeys(ctx, v.scope)
	if err != nil {
		return base
	}
	fixes := s.ownFixes(v.id)
	if len(keys) == 0 && len(fixes) == 0 {
		return base
	}
	idx := make(guideIndex, len(base)+len(keys))
	for k, ps := range base {
		if len(fixes) > 0 {
			fixed := make([]source.Programme, len(ps))
			for i, p := range ps {
				fixed[i] = fixProgramme(p, fixes)
			}
			ps = fixed
		}
		idx[k] = ps
	}
	now := time.Now()
	for _, key := range keys {
		idx[strings.ToLower(key)] = s.resolveKey(key, idx, now)
	}
	m.mu.Lock()
	m.derived[v.scope] = &derivedIdx{baseAt: at, gen: gen, built: now, idx: idx}
	m.mu.Unlock()
	return idx
}

// ownFixes are the program fixes for a source's own guide.
func (s *Service) ownFixes(sourceID string) []compiledFix {
	m := s.gm
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.fixes) == 0 {
		return nil
	}
	return fixesFor(m.fixes, m.own[sourceID].id)
}

// lineupKeys are the effective EPG IDs in a slice that are guide keys.
func (s *Service) lineupKeys(ctx context.Context, sc catalog.Scope) ([]string, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT DISTINCT epg_id FROM catalog_items
		WHERE source_id = ? AND view_key = ? AND kind = 'channel' AND epg_id LIKE 'rt:%'`, sc.SourceID, sc.ViewKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// resolveKey is the programs behind one effective EPG ID: own is the
// source's own guide (by lower-cased ID).
func (s *Service) resolveKey(key string, own guideIndex, now time.Time) []source.Programme {
	k, ok := lineup.ParseGuideKey(key)
	if !ok {
		return own[strings.ToLower(strings.TrimSpace(key))]
	}
	var ps []source.Programme
	if k.Channel != "" {
		if k.Guide == "" {
			ps = own[strings.ToLower(k.Channel)]
		} else {
			var fixes []compiledFix
			s.gm.mu.Lock()
			if g := s.gm.extra[k.Guide]; g != nil && g.enabled {
				ps = g.progs[strings.ToLower(k.Channel)]
				fixes = fixesFor(s.gm.fixes, k.Guide)
			}
			s.gm.mu.Unlock()
			if len(fixes) > 0 && len(ps) > 0 {
				fixed := make([]source.Programme, len(ps))
				for i, p := range ps {
					fixed[i] = fixProgramme(p, fixes)
				}
				ps = fixed
			}
		}
	}
	if k.OffsetMin != 0 && len(ps) > 0 {
		d := time.Duration(k.OffsetMin) * time.Minute
		shifted := make([]source.Programme, len(ps))
		for i, p := range ps {
			p.Start, p.Stop = p.Start.Add(d), p.Stop.Add(d)
			shifted[i] = p
		}
		ps = shifted
	}
	if len(ps) == 0 && k.PlaceholderMin > 0 {
		ps = placeholders(k.Name, time.Duration(k.PlaceholderMin)*time.Minute, now)
	}
	return ps
}

// placeholders are blocks of length d named name, aligned to the clock,
// covering the span the guide serves.
func placeholders(name string, d time.Duration, now time.Time) []source.Programme {
	from := now.Add(-placeholderSpan).Truncate(d)
	to := now.Add(guideAhead)
	out := make([]source.Programme, 0, int(to.Sub(from)/d)+1)
	for t := from; t.Before(to); t = t.Add(d) {
		out = append(out, source.Programme{Title: name, Start: t, Stop: t.Add(d), Placeholder: true})
	}
	return out
}

// ---- Matching ----

// matchSoon runs the matcher in the background, on the leading server: one
// that doesn't lead wakes it instead, so two servers never rewrite the
// matches at once.
func (s *Service) matchSoon() {
	if !s.leads() {
		s.cluster.Wake(wakeMatch, "")
		return
	}
	s.gm.matchWG.Add(1)
	go func() {
		defer s.gm.matchWG.Done()
		if err := s.runMatch(context.Background()); err != nil {
			s.log.Warn("guide: matching failed", "err", err)
		}
	}()
}

type guideChan struct {
	guide, id, norm, lcn string
	names                []string
}

// runMatch matches channels to guides and stores the result, applying the
// lineup when it changed. A channel stays on its source's own guide while
// that guide has programs for its EPG ID; otherwise the extra guides are
// tried in order, by the methods in the guide settings. Similar names are
// stored as suggestions, applied on their own only at or above the score
// the settings allow.
func (s *Service) runMatch(ctx context.Context) error {
	m := s.gm
	m.matching.Lock()
	defer m.matching.Unlock()
	if err := s.ensureOwnGuides(ctx); err != nil {
		return err
	}
	st, err := s.cat.Lineup(ctx)
	if err != nil {
		return err
	}
	gs, err := catalog.LoadGuideSettings(ctx, s.st.R)
	if err != nil {
		return err
	}
	// The extra guides' channels, in guide order.
	rows, err := s.st.R.QueryContext(ctx, `SELECT c.guide_id, c.channel_id, c.norm_name, c.lcn, c.names FROM guide_channels c
		JOIN guide_sources g ON g.id = c.guide_id WHERE g.source_id IS NULL AND g.enabled = 1 ORDER BY g.position, g.id`)
	if err != nil {
		return err
	}
	var order []string
	byGuide := map[string][]guideChan{}
	for rows.Next() {
		var c guideChan
		var names string
		if err := rows.Scan(&c.guide, &c.id, &c.norm, &c.lcn, &names); err != nil {
			rows.Close()
			return err
		}
		json.Unmarshal([]byte(names), &c.names)
		if _, ok := byGuide[c.guide]; !ok {
			order = append(order, c.guide)
		}
		byGuide[c.guide] = append(byGuide[c.guide], c)
	}
	rows.Close()
	type lookups struct{ id, name, lcn map[string]string }
	look := map[string]lookups{}
	for g, cs := range byGuide {
		l := lookups{map[string]string{}, map[string]string{}, map[string]string{}}
		for _, c := range cs {
			l.id[strings.ToLower(c.id)] = c.id
			for _, n := range append([]string{c.norm}, normAll(c.names)...) {
				if n != "" {
					if _, dup := l.name[n]; !dup {
						l.name[n] = c.id
					}
				}
			}
			if c.lcn != "" {
				l.lcn[c.lcn] = c.id
			}
		}
		look[g] = l
	}
	covered := s.ownCoverage()
	own := m.ownSnapshot()
	type match struct {
		guide, ch, method string
		score             int
	}
	// What's stored now.
	cur := map[lineup.Key]match{}
	rows, err = s.st.R.QueryContext(ctx, `SELECT source_id, item_id, COALESCE(guide_id, ''), channel_id, method, score FROM channel_guides`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var k lineup.Key
		var x match
		if err := rows.Scan(&k.SourceID, &k.ItemID, &x.guide, &x.ch, &x.method, &x.score); err != nil {
			rows.Close()
			return err
		}
		cur[k] = x
	}
	rows.Close()
	// Guide channels by name word, for similar names.
	byWord := map[string][]int{}
	var flat []guideChan
	for _, g := range order {
		for _, gc := range byGuide[g] {
			i := len(flat)
			flat = append(flat, gc)
			for _, w := range strings.Fields(gc.norm) {
				if len(w) >= 2 {
					byWord[w] = append(byWord[w], i)
				}
			}
		}
	}
	matches := map[lineup.Key]match{}
	suggest := map[lineup.Key]match{}
	for _, c := range st.Channels {
		k := c.Source.Key
		if e, ok := st.Config.Edits[k]; ok && e.GuideMode != nil && *e.GuideMode != lineup.GuideAuto {
			continue
		}
		og, hasOwn := own[k.SourceID]
		if hasOwn && og.enabled && c.Source.EPGID != "" {
			cov, known := covered[k.SourceID]
			if !known {
				// The source's own guide isn't read yet: keep what was
				// decided before.
				if x, ok := cur[k]; ok {
					matches[k] = x
				}
				continue
			}
			if cov[strings.ToLower(c.Source.EPGID)] {
				continue // the source's own guide has it
			}
		}
		if len(order) == 0 {
			continue
		}
		names := []string{lineup.NormName(c.Source.Title), lineup.NormName(c.Result.Title)}
		num := strconv.FormatFloat(c.Source.Number, 'f', -1, 64)
		found := false
		for _, method := range gs.Methods {
			for _, g := range order {
				l := look[g]
				var id string
				switch method {
				case "guide_id":
					if c.Source.EPGID != "" {
						id = l.id[strings.ToLower(c.Source.EPGID)]
					}
				case "name":
					for _, n := range names {
						if id = l.name[n]; id != "" {
							break
						}
					}
				case "number":
					if c.Source.Number > 0 {
						id = l.lcn[num]
					}
				}
				if id != "" {
					matches[k] = match{g, id, method, 100}
					found = true
					break
				}
			}
			if found {
				break
			}
		}
		if found || c.Result.Hidden || !slices.Contains(gs.Methods, "fuzzy") {
			continue
		}
		best := match{}
		tried := map[int]bool{}
		for _, n := range names {
			for _, w := range strings.Fields(n) {
				for _, i := range byWord[w] {
					if tried[i] {
						continue
					}
					tried[i] = true
					gc := flat[i]
					sc := 0
					for _, n := range names {
						sc = max(sc, lineup.Similarity(n, gc.norm))
					}
					if sc > best.score {
						best = match{gc.guide, gc.id, "fuzzy", sc}
					}
				}
			}
		}
		if best.score >= matchFuzzyMin {
			suggest[k] = best
			if gs.FuzzyAccept > 0 && best.score >= gs.FuzzyAccept {
				matches[k] = best
			}
		}
	}
	same := len(cur) == len(matches)
	for k, x := range matches {
		if cur[k] != x {
			same = false
			break
		}
	}
	if !s.leads() {
		// Leadership moved while this ran: the new leader matches.
		return nil
	}
	err = s.st.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM guide_suggestions`); err != nil {
			return err
		}
		for k, x := range suggest {
			if _, err := tx.ExecContext(ctx, `INSERT INTO guide_suggestions (source_id, item_id, guide_id, channel_id, score) VALUES (?, ?, ?, ?, ?)`,
				k.SourceID, k.ItemID, x.guide, x.ch, x.score); err != nil {
				return err
			}
		}
		if same {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM channel_guides`); err != nil {
			return err
		}
		for k, x := range matches {
			if _, err := tx.ExecContext(ctx, `INSERT INTO channel_guides (source_id, item_id, guide_id, channel_id, method, score) VALUES (?, ?, ?, ?, ?, ?)`,
				k.SourceID, k.ItemID, x.guide, x.ch, x.method, x.score); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil || same {
		return err
	}
	if _, err := s.cat.ApplyLineup(ctx); err != nil {
		return err
	}
	m.gen.Add(1)
	return nil
}

func normAll(names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, lineup.NormName(n))
	}
	return out
}

// ownCoverage is, per source whose own guide has been read, the
// lower-cased EPG IDs it has programs for.
func (s *Service) ownCoverage() map[string]map[string]bool {
	out := map[string]map[string]bool{}
	s.guides.mu.Lock()
	defer s.guides.mu.Unlock()
	for k, e := range s.guides.entries {
		if e.progs == nil {
			continue
		}
		set := out[k.SourceID]
		if set == nil {
			set = map[string]bool{}
			out[k.SourceID] = set
		}
		for id := range e.progs {
			set[id] = true
		}
	}
	return out
}

// lineupApplied is called after an admin change applied the lineup: the
// guide's derived indexes are stale, and matches may change.
func (s *Service) lineupApplied() {
	s.gm.gen.Add(1)
	s.matchSoon()
	s.cluster.Wake(wakeConfig, configLineup)
}

// ---- Admin API ----

// GuideSource is a guide as the guide sources page shows it.
type GuideSource struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Position     int        `json:"position"`
	SourceID     string     `json:"source_id,omitempty"`
	SourceName   string     `json:"source_name,omitempty"`
	URL          string     `json:"url,omitempty"`
	AllowHosts   []string   `json:"allow_hosts"`
	RefreshMin   int        `json:"refresh_min"`
	OffsetMin    int        `json:"offset_min"`
	Enabled      bool       `json:"enabled"`
	Version      int        `json:"version"`
	State        string     `json:"state"` // ok, failing, loading, off, never
	LastRead     *time.Time `json:"last_read,omitempty"`
	LastError    string     `json:"last_error,omitempty"`
	Failures     int        `json:"failures"`
	TookMS       int64      `json:"took_ms"`
	Bytes        int64      `json:"bytes"`
	Programs     int        `json:"programs"`
	Channels     int        `json:"channels"`
	ChannelsUsed int        `json:"channels_used"`
	Reaches      *time.Time `json:"reaches,omitempty"`
}

// GuideSourceList is GET /admin/guide-sources.
type GuideSourceList struct {
	Guides []GuideSource `json:"guides"`
}

// GuideSourceRequest is POST /admin/guide-sources and PATCH .../{id}.
type GuideSourceRequest struct {
	Name       *string  `json:"name"`
	URL        *string  `json:"url"`
	AllowHosts []string `json:"allow_hosts"`
	RefreshMin *int     `json:"refresh_min"`
	OffsetMin  *int     `json:"offset_min"`
	Enabled    *bool    `json:"enabled"`
	Version    int      `json:"version"`
}

func tptr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

func (s *Service) guideSources(ctx context.Context) ([]GuideSource, error) {
	if err := s.ensureOwnGuides(ctx); err != nil {
		return nil, err
	}
	rows, err := s.st.R.QueryContext(ctx, `SELECT g.id, g.name, g.position, COALESCE(g.source_id, ''), COALESCE(s.name, ''),
			COALESCE(g.url, ''), g.allow_hosts, g.refresh_min, g.offset_min, g.enabled, g.version,
			(SELECT COUNT(*) FROM guide_channels c WHERE c.guide_id = g.id)
		FROM guide_sources g LEFT JOIN sources s ON s.id = g.source_id ORDER BY g.position, g.id`)
	if err != nil {
		return nil, err
	}
	var out []GuideSource
	for rows.Next() {
		var g GuideSource
		var allow string
		if err := rows.Scan(&g.ID, &g.Name, &g.Position, &g.SourceID, &g.SourceName, &g.URL, &allow, &g.RefreshMin,
			&g.OffsetMin, &g.Enabled, &g.Version, &g.Channels); err != nil {
			rows.Close()
			return nil, err
		}
		json.Unmarshal([]byte(allow), &g.AllowHosts)
		if g.AllowHosts == nil {
			g.AllowHosts = []string{}
		}
		g.URL = redactGuideURL(g.URL)
		out = append(out, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Channels using each guide.
	used := map[string]int{}
	st, err := s.cat.Lineup(ctx)
	if err == nil {
		own := s.gm.ownSnapshot()
		for _, c := range st.Channels {
			r := c.Result
			if r.Hidden || r.GuideMethod == "none" || r.GuideChannel == "" {
				continue
			}
			if r.GuideID != "" {
				used[r.GuideID]++
			} else if o, ok := own[c.Source.SourceID]; ok {
				used[o.id]++
			}
		}
	}
	m := s.gm
	now := time.Now()
	for i := range out {
		g := &out[i]
		g.ChannelsUsed = used[g.ID]
		if g.SourceID != "" {
			s.ownStats(g)
		} else {
			m.mu.Lock()
			if x := m.extra[g.ID]; x != nil {
				g.LastRead, g.Reaches = tptr(x.at), tptr(x.reaches)
				g.Failures, g.LastError, g.TookMS, g.Bytes, g.Programs = x.failures, x.lastErr, x.took.Milliseconds(), x.bytes, x.nprog
				switch {
				case x.failures > 0:
					g.State = "failing"
				case x.loading && x.at.IsZero():
					g.State = "loading"
				case x.at.IsZero():
					g.State = "never"
				default:
					g.State = "ok"
				}
			}
			m.mu.Unlock()
			if g.State == "" {
				g.State = "never"
			}
		}
		if !g.Enabled {
			g.State = "off"
		}
		_ = now
	}
	return out, nil
}

// ownStats fills a source's own guide's state from guide.go's cache.
func (s *Service) ownStats(g *GuideSource) {
	s.guides.mu.Lock()
	defer s.guides.mu.Unlock()
	g.State = "never"
	for k, e := range s.guides.entries {
		if k.SourceID != g.SourceID {
			continue
		}
		if e.loading != nil && e.at.IsZero() {
			g.State = "loading"
		}
		if !e.at.IsZero() {
			g.LastRead = tptr(e.at)
			g.State = "ok"
			n, chans := 0, 0
			var reach time.Time
			for _, ps := range e.progs {
				n += len(ps)
				chans++
				if len(ps) > 0 && ps[len(ps)-1].Stop.After(reach) {
					reach = ps[len(ps)-1].Stop
				}
			}
			g.Programs, g.Channels, g.Reaches, g.TookMS = n, chans, tptr(reach), e.took.Milliseconds()
		}
		if e.failures > 0 {
			g.Failures = e.failures
			g.State = "failing"
		}
		break
	}
}

var guideURLCreds = regexp.MustCompile(`(://)[^/@]*@`)

// redactGuideURL hides a guide URL's credentials (user information, query
// values and credential-like path segments) as sources' are hidden.
func redactGuideURL(u string) string {
	if u == "" {
		return ""
	}
	u = guideURLCreds.ReplaceAllString(u, "${1}********@")
	if i := strings.IndexByte(u, '?'); i >= 0 {
		u = u[:i] + "?********"
	}
	scheme, after, ok := strings.Cut(u, "://")
	if !ok {
		return u
	}
	if host, path, ok := strings.Cut(after, "/"); ok {
		return scheme + "://" + host + catalog.RedactPath("/"+path, "********")
	}
	return u
}

func (s *Service) adminGuideSources(w http.ResponseWriter, r *http.Request) {
	gs, err := s.guideSources(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if gs == nil {
		gs = []GuideSource{}
	}
	httpapi.JSON(w, http.StatusOK, GuideSourceList{Guides: gs})
}

func (s *Service) writeGuideSource(w http.ResponseWriter, r *http.Request, gid string, status int) {
	gs, err := s.guideSources(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	for _, g := range gs {
		if g.ID == gid {
			httpapi.JSON(w, status, g)
			return
		}
	}
	notFound(w)
}

func (s *Service) validGuideFields(ctx context.Context, req GuideSourceRequest, own bool) error {
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if n == "" || len([]rune(n)) > 100 || strings.ContainsFunc(n, isControl) {
			return &userError{"name is 1 to 100 characters"}
		}
	}
	if req.RefreshMin != nil && (*req.RefreshMin < 15 || *req.RefreshMin > 10080) {
		return &userError{"refresh_min is 15 to 10080"}
	}
	if req.OffsetMin != nil && (*req.OffsetMin < -lineup.MaxOffsetMin || *req.OffsetMin > lineup.MaxOffsetMin) {
		return &userError{"offset_min is -720 to 720"}
	}
	if own && (req.URL != nil || req.AllowHosts != nil) {
		return &userError{"a source's own guide has no URL of its own"}
	}
	if req.URL != nil {
		u := strings.TrimSpace(*req.URL)
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") || len(u) > 4096 {
			return &userError{"url is an http or https URL"}
		}
		if err := sourceGuard(s.res, req.AllowHosts).checkURL(ctx, u, false); err != nil {
			return &userError{"url can't be used: " + redactText(err.Error())}
		}
	}
	for _, h := range req.AllowHosts {
		if h == "" || len(h) > 255 || strings.ContainsAny(h, "/ ") {
			return &userError{"allow_hosts are host names, with an optional :port"}
		}
	}
	return nil
}

func (s *Service) adminGuideSourceCreate(w http.ResponseWriter, r *http.Request) {
	var req GuideSourceRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if req.Name == nil || req.URL == nil {
		badRequest(w, "a guide has a name and a url")
		return
	}
	if err := s.validGuideFields(r.Context(), req, false); err != nil {
		badRequest(w, "%s", err.Error())
		return
	}
	var n int
	s.st.R.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM guide_sources WHERE source_id IS NULL`).Scan(&n)
	if n >= maxExtraGuides {
		badRequest(w, "at most %d guides", maxExtraGuides)
		return
	}
	allow := req.AllowHosts
	if allow == nil {
		allow = []string{}
	}
	ab, _ := json.Marshal(allow)
	refresh, offset, enabled := 360, 0, true
	if req.RefreshMin != nil {
		refresh = *req.RefreshMin
	}
	if req.OffsetMin != nil {
		offset = *req.OffsetMin
	}
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	gid, now := id.New(), time.Now().Unix()
	if _, err := s.st.W.ExecContext(r.Context(), `INSERT INTO guide_sources (id, name, position, url, allow_hosts, refresh_min, offset_min, enabled, created_at, updated_at)
		VALUES (?, ?, (SELECT COALESCE(MAX(position), -1) + 1 FROM guide_sources), ?, ?, ?, ?, ?, ?, ?)`,
		gid, strings.TrimSpace(*req.Name), strings.TrimSpace(*req.URL), string(ab), refresh, offset, enabled, now, now); err != nil {
		s.internalError(w, r, err)
		return
	}
	if err := s.guidesChanged(r.Context(), offset != 0); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.writeGuideSource(w, r, gid, http.StatusCreated)
}

// guidesChanged reloads the guide sources and wakes the fetcher; relineup
// applies the lineup again (an offset or on/off changed).
func (s *Service) guidesChanged(ctx context.Context, relineup bool) error {
	if err := s.loadGuides(ctx); err != nil {
		return err
	}
	s.cluster.Wake(wakeGuides, "")
	select {
	case s.gm.wake <- struct{}{}:
	default:
	}
	if relineup {
		if err := s.applyLineup(ctx); err != nil {
			return err
		}
	}
	s.matchSoon()
	return nil
}

func (s *Service) adminGuideSourcePatch(w http.ResponseWriter, r *http.Request) {
	gid := r.PathValue("id")
	var req GuideSourceRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	var src sql.NullString
	var version int
	var curURL sql.NullString
	err := s.st.R.QueryRowContext(r.Context(), `SELECT source_id, version, url FROM guide_sources WHERE id = ?`, gid).Scan(&src, &version, &curURL)
	if errors.Is(err, sql.ErrNoRows) {
		notFound(w)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if req.Version != 0 && req.Version != version {
		conflict(w)
		return
	}
	if req.URL != nil && redactGuideURL(curURL.String) == *req.URL {
		req.URL = nil // the redacted copy sent back: unchanged
	}
	if err := s.validGuideFields(r.Context(), req, src.Valid); err != nil {
		badRequest(w, "%s", err.Error())
		return
	}
	sets, args := []string{"version = version + 1", "updated_at = ?"}, []any{time.Now().Unix()}
	relineup := false
	if req.Name != nil {
		sets, args = append(sets, "name = ?"), append(args, strings.TrimSpace(*req.Name))
	}
	if req.URL != nil {
		sets, args = append(sets, "url = ?"), append(args, strings.TrimSpace(*req.URL))
	}
	if req.AllowHosts != nil {
		b, _ := json.Marshal(req.AllowHosts)
		sets, args = append(sets, "allow_hosts = ?"), append(args, string(b))
	}
	if req.RefreshMin != nil {
		sets, args = append(sets, "refresh_min = ?"), append(args, *req.RefreshMin)
	}
	if req.OffsetMin != nil {
		sets, args, relineup = append(sets, "offset_min = ?"), append(args, *req.OffsetMin), true
	}
	if req.Enabled != nil {
		sets, args, relineup = append(sets, "enabled = ?"), append(args, *req.Enabled), true
	}
	args = append(args, gid, version)
	res, err := s.st.W.ExecContext(r.Context(), `UPDATE guide_sources SET `+strings.Join(sets, ", ")+` WHERE id = ? AND version = ?`, args...)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		conflict(w)
		return
	}
	if err := s.guidesChanged(r.Context(), relineup); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.writeGuideSource(w, r, gid, http.StatusOK)
}

func (s *Service) adminGuideSourceDelete(w http.ResponseWriter, r *http.Request) {
	gid := r.PathValue("id")
	var src sql.NullString
	err := s.st.R.QueryRowContext(r.Context(), `SELECT source_id FROM guide_sources WHERE id = ?`, gid).Scan(&src)
	if errors.Is(err, sql.ErrNoRows) {
		notFound(w)
		return
	}
	if src.Valid {
		httpapi.Error(w, http.StatusConflict, "own_guide", "a source's own guide can be turned off, not deleted")
		return
	}
	if !s.deleteVersioned(w, r, "guide_sources") {
		return
	}
	if err := s.guidesChanged(r.Context(), true); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) adminGuideSourcesOrder(w http.ResponseWriter, r *http.Request) {
	if err := s.ensureOwnGuides(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}
	if !s.reorder(w, r, "guide_sources", "") {
		return
	}
	if err := s.guidesChanged(r.Context(), false); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.adminGuideSources(w, r)
}

func (s *Service) adminGuideSourceRefresh(w http.ResponseWriter, r *http.Request) {
	if !s.refreshGuide(r.PathValue("id")) {
		notFound(w)
		return
	}
	s.cluster.Wake(wakeGuides, r.PathValue("id"))
	w.WriteHeader(http.StatusAccepted)
}

// GuideRun is one fetch of a guide.
type GuideRun struct {
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	OK       bool      `json:"ok"`
	Error    string    `json:"error,omitempty"`
	Bytes    int64     `json:"bytes"`
	Programs int       `json:"programs"`
	Channels int       `json:"channels"`
}

// GuideRunList is GET /admin/guide-sources/{id}/runs.
type GuideRunList struct {
	Runs []GuideRun `json:"runs"`
}

func (s *Service) adminGuideRuns(w http.ResponseWriter, r *http.Request) {
	rows, err := s.st.R.QueryContext(r.Context(), `SELECT started, finished, error, bytes, programs, channels FROM guide_runs
		WHERE guide_id = ? ORDER BY id DESC LIMIT 20`, r.PathValue("id"))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer rows.Close()
	out := GuideRunList{Runs: []GuideRun{}}
	for rows.Next() {
		var g GuideRun
		var st, fin int64
		if err := rows.Scan(&st, &fin, &g.Error, &g.Bytes, &g.Programs, &g.Channels); err != nil {
			s.internalError(w, r, err)
			return
		}
		g.Started, g.Finished, g.OK = time.Unix(st, 0).UTC(), time.Unix(fin, 0).UTC(), g.Error == ""
		out.Runs = append(out.Runs, g)
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// GuideSourceChannel is one channel of a guide.
type GuideSourceChannel struct {
	ChannelID string   `json:"channel_id"`
	Names     []string `json:"names"`
	Icon      string   `json:"icon,omitempty"`
	LCN       string   `json:"lcn,omitempty"`
	Programs  int      `json:"programs"`
}

// GuideSourceChannelList is GET /admin/guide-sources/{id}/channels.
type GuideSourceChannelList struct {
	Channels []GuideSourceChannel `json:"channels"`
}

func (s *Service) adminGuideChannels(w http.ResponseWriter, r *http.Request) {
	q := "%" + strings.ToLower(r.URL.Query().Get("q")) + "%"
	limit, ok := limitParam(w, r, 500)
	if !ok {
		return
	}
	if limit == 0 {
		limit = 100
	}
	rows, err := s.st.R.QueryContext(r.Context(), `SELECT channel_id, names, icon, lcn, programs FROM guide_channels
		WHERE guide_id = ? AND (lower(channel_id) LIKE ? OR lower(names) LIKE ?) ORDER BY norm_name, channel_id LIMIT ?`,
		r.PathValue("id"), q, q, limit)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer rows.Close()
	out := GuideSourceChannelList{Channels: []GuideSourceChannel{}}
	for rows.Next() {
		var c GuideSourceChannel
		var names string
		if err := rows.Scan(&c.ChannelID, &names, &c.Icon, &c.LCN, &c.Programs); err != nil {
			s.internalError(w, r, err)
			return
		}
		json.Unmarshal([]byte(names), &c.Names)
		c.Icon = s.guideIcon(r.PathValue("id"), c.Icon)
		out.Channels = append(out.Channels, c)
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// guideIcon is the image path of a guide channel's logo. A source's own
// guide's icons go through that source's image guard; an extra guide's
// through the image proxy with no source's credentials.
func (s *Service) guideIcon(guideID, icon string) string {
	if icon == "" {
		return ""
	}
	return s.img.path(guideImageSource, icon)
}

// guideImageSource is the image namespace for extra guides' logos.
const guideImageSource = "lineup"

// ProgrammeBrief is a program as the admin pages show it.
type ProgrammeBrief struct {
	Title       string    `json:"title"`
	Start       time.Time `json:"start"`
	Stop        time.Time `json:"stop"`
	Placeholder bool      `json:"placeholder,omitempty"`
}

// GuideCandidate is a guide channel a channel could take its programs from.
type GuideCandidate struct {
	GuideID   string          `json:"guide_id"`
	GuideName string          `json:"guide_name"`
	ChannelID string          `json:"channel_id"`
	Names     []string        `json:"names"`
	Icon      string          `json:"icon,omitempty"`
	Why       []string        `json:"why"`
	Score     int             `json:"score"`
	Now       *ProgrammeBrief `json:"now,omitempty"`
}

// GuideCandidates is GET /admin/channels/{ref}/guide-candidates.
type GuideCandidates struct {
	Candidates []GuideCandidate `json:"candidates"`
}

func (s *Service) adminGuideCandidates(w http.ResponseWriter, r *http.Request) {
	k, ok := channelRef(w, r)
	if !ok {
		return
	}
	lc, err := s.loadLineup(r.Context(), nil)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	c, ok := lc.find(k)
	if !ok {
		notFound(w)
		return
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	rows, err := s.st.R.QueryContext(r.Context(), `SELECT c.guide_id, g.name, c.channel_id, c.names, c.norm_name, c.lcn, c.icon
		FROM guide_channels c JOIN guide_sources g ON g.id = c.guide_id WHERE g.enabled = 1 ORDER BY g.position`)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer rows.Close()
	names := []string{lineup.NormName(c.Source.Title), lineup.NormName(c.Result.Title)}
	num := strconv.FormatFloat(c.Source.Number, 'f', -1, 64)
	var out []GuideCandidate
	now := time.Now()
	for rows.Next() {
		var g GuideCandidate
		var rawNames, norm, lcn, icon string
		if err := rows.Scan(&g.GuideID, &g.GuideName, &g.ChannelID, &rawNames, &norm, &lcn, &icon); err != nil {
			s.internalError(w, r, err)
			return
		}
		json.Unmarshal([]byte(rawNames), &g.Names)
		g.Why = []string{}
		if c.Source.EPGID != "" && strings.EqualFold(c.Source.EPGID, g.ChannelID) {
			g.Why, g.Score = append(g.Why, "same_id"), 100
		}
		if slices.Contains(names, norm) && norm != "" {
			g.Why, g.Score = append(g.Why, "same_name"), max(g.Score, 99)
		}
		if lcn != "" && lcn == num {
			g.Why, g.Score = append(g.Why, "same_number"), max(g.Score, 90)
		}
		sim := 0
		for _, n := range names {
			sim = max(sim, lineup.Similarity(n, norm))
		}
		if len(g.Why) == 0 && sim >= 60 {
			g.Why, g.Score = append(g.Why, "similar_name"), sim
		}
		if q != "" {
			hay := strings.ToLower(g.ChannelID + " " + rawNames)
			if !strings.Contains(hay, q) {
				continue
			}
			if len(g.Why) == 0 {
				g.Why, g.Score = append(g.Why, "search"), sim
			}
		}
		if len(g.Why) == 0 {
			continue
		}
		g.Icon = s.guideIcon(g.GuideID, icon)
		out = append(out, g)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > 30 {
		out = out[:30]
	}
	for i := range out {
		key := lineup.GuideKey{Guide: out[i].GuideID, Channel: out[i].ChannelID}.String()
		if p, ok := airing(s.resolveKey(key, nil, now), now); ok {
			out[i].Now = &ProgrammeBrief{Title: p.Title, Start: p.Start, Stop: p.Stop}
		}
	}
	if out == nil {
		out = []GuideCandidate{}
	}
	httpapi.JSON(w, http.StatusOK, GuideCandidates{Candidates: out})
}

// GuideSuggestion is a similar-name match waiting for an admin.
type GuideSuggestion struct {
	Ref         string `json:"ref"`
	Name        string `json:"name"`
	Source      string `json:"source"`
	GuideID     string `json:"guide_id"`
	GuideName   string `json:"guide_name"`
	ChannelID   string `json:"channel_id"`
	ChannelName string `json:"channel_name"`
	Score       int    `json:"score"`
}

// GuideSuggestionList is GET /admin/guide/suggestions.
type GuideSuggestionList struct {
	Suggestions []GuideSuggestion `json:"suggestions"`
}

func (s *Service) guideSuggestions(ctx context.Context) ([]GuideSuggestion, error) {
	lc, err := s.loadLineup(ctx, nil)
	if err != nil {
		return nil, err
	}
	rows, err := s.st.R.QueryContext(ctx, `SELECT x.source_id, x.item_id, x.guide_id, g.name, x.channel_id, COALESCE(c.names, '[]'), x.score
		FROM guide_suggestions x JOIN guide_sources g ON g.id = x.guide_id
		LEFT JOIN guide_channels c ON c.guide_id = x.guide_id AND c.channel_id = x.channel_id
		WHERE NOT EXISTS (SELECT 1 FROM channel_guides m WHERE m.source_id = x.source_id AND m.item_id = x.item_id)
		AND NOT EXISTS (SELECT 1 FROM guide_suggestion_dismissals d WHERE d.source_id = x.source_id AND d.item_id = x.item_id
			AND d.guide_id = x.guide_id AND d.channel_id = x.channel_id)
		ORDER BY x.score DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GuideSuggestion{}
	for rows.Next() {
		var k lineup.Key
		var x GuideSuggestion
		var names string
		if err := rows.Scan(&k.SourceID, &k.ItemID, &x.GuideID, &x.GuideName, &x.ChannelID, &names, &x.Score); err != nil {
			return nil, err
		}
		var ns []string
		json.Unmarshal([]byte(names), &ns)
		x.ChannelName = x.ChannelID
		if len(ns) > 0 {
			x.ChannelName = ns[0]
		}
		x.Ref = source.Ref{Source: k.SourceID, Item: k.ItemID}.String()
		x.Name, x.Source = lc.names[k], lc.sources[k.SourceID].Name
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Service) adminSuggestions(w http.ResponseWriter, r *http.Request) {
	out, err := s.guideSuggestions(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, GuideSuggestionList{Suggestions: out})
}

// AcceptRequest is POST /admin/guide/suggestions/accept: some suggestions,
// or every one at or above a score.
type AcceptRequest struct {
	Refs     []string `json:"refs"`
	MinScore int      `json:"min_score"`
}

func (s *Service) adminAcceptSuggestions(w http.ResponseWriter, r *http.Request) {
	var req AcceptRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if (len(req.Refs) > 0) == (req.MinScore > 0) {
		badRequest(w, "give refs or min_score")
		return
	}
	all, err := s.guideSuggestions(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	want := map[string]bool{}
	for _, ref := range req.Refs {
		want[ref] = true
	}
	by, at := userID(r), time.Now().Unix()
	n := 0
	err = s.st.Tx(r.Context(), func(tx *sql.Tx) error {
		for _, x := range all {
			if !want[x.Ref] && (req.MinScore == 0 || x.Score < req.MinScore) {
				continue
			}
			p, _ := source.ParseRef(x.Ref)
			// Accepting is the admin's choice, kept as a manual mapping.
			if err := saveEdit(r.Context(), tx, lineup.Key{SourceID: p.Source, ItemID: p.Item},
				map[string]any{"guide_mode": lineup.GuideManual, "guide_id": x.GuideID, "guide_channel": x.ChannelID}, 0, by, at); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	if err == nil && n > 0 {
		err = s.applyLineup(r.Context())
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, BulkResult{Changed: n})
}

// DismissRequest is POST /admin/guide/suggestions/dismiss: the channels
// whose current suggestion an admin turned down.
type DismissRequest struct {
	Refs []string `json:"refs"`
}

// adminDismissSuggestions keeps each channel's current suggestion off the
// list across matcher runs. A different guide channel suggested for it
// later shows again.
func (s *Service) adminDismissSuggestions(w http.ResponseWriter, r *http.Request) {
	var req DismissRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if len(req.Refs) == 0 {
		badRequest(w, "give refs")
		return
	}
	all, err := s.guideSuggestions(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	want := map[string]bool{}
	for _, ref := range req.Refs {
		want[ref] = true
	}
	by, at := userID(r), time.Now().Unix()
	n := 0
	err = s.st.Tx(r.Context(), func(tx *sql.Tx) error {
		for _, x := range all {
			if !want[x.Ref] {
				continue
			}
			p, _ := source.ParseRef(x.Ref)
			if _, err := tx.ExecContext(r.Context(), `INSERT INTO guide_suggestion_dismissals (source_id, item_id, guide_id, channel_id, dismissed_by, dismissed_at)
				VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, p.Source, p.Item, x.GuideID, x.ChannelID, by, at); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, BulkResult{Changed: n})
}

// ---- Program fixes ----

// ProgramFix is one find-and-replace fix on program titles or descriptions.
type ProgramFix struct {
	ID      string `json:"id,omitempty"`
	Enabled bool   `json:"enabled"`
	GuideID string `json:"guide_id,omitempty"` // "" for every guide
	Field   string `json:"field"`              // title, description, both
	Find    string `json:"find"`
	Replace string `json:"replace"`
	Regex   bool   `json:"regex"`
}

// ProgramFixes is GET and PUT /admin/program-fixes.
type ProgramFixes struct {
	Fixes  []ProgramFix  `json:"fixes"`
	Sample []FixedSample `json:"sample,omitempty"`
}

// FixedSample is a program title before and after the fixes.
type FixedSample struct {
	Guide  string `json:"guide"`
	Before string `json:"before"`
	After  string `json:"after"`
}

const maxFixes = 200

func (s *Service) programFixes(ctx context.Context) (ProgramFixes, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT id, enabled, COALESCE(guide_id, ''), field, find, replace, regex FROM program_fixes ORDER BY position, id`)
	if err != nil {
		return ProgramFixes{}, err
	}
	defer rows.Close()
	out := ProgramFixes{Fixes: []ProgramFix{}, Sample: []FixedSample{}}
	for rows.Next() {
		var f ProgramFix
		if err := rows.Scan(&f.ID, &f.Enabled, &f.GuideID, &f.Field, &f.Find, &f.Replace, &f.Regex); err != nil {
			return out, err
		}
		out.Fixes = append(out.Fixes, f)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	out.Sample = s.fixSample(10)
	return out, nil
}

// fixSample is up to n program titles the enabled fixes change, from the
// guides held in memory (programs are kept as their guides send them;
// fixes are applied as they are read).
func (s *Service) fixSample(n int) []FixedSample {
	out := []FixedSample{}
	seen := map[string]bool{}
	try := func(guide string, idx guideIndex, fixes []compiledFix) {
		if len(fixes) == 0 {
			return
		}
		for _, ps := range idx {
			for _, p := range ps {
				if len(out) >= n {
					return
				}
				if seen[p.Title] {
					continue
				}
				seen[p.Title] = true
				if f := fixProgramme(p, fixes); f.Title != p.Title {
					out = append(out, FixedSample{Guide: guide, Before: p.Title, After: f.Title})
				}
			}
		}
	}
	m := s.gm
	m.mu.Lock()
	all := m.fixes
	type held struct {
		name string
		idx  guideIndex
		id   string
	}
	var hs []held
	for _, g := range m.extra {
		hs = append(hs, held{g.name, g.progs, g.id})
	}
	own := make(map[string]ownGuide, len(m.own))
	for k, v := range m.own {
		own[k] = v
	}
	m.mu.Unlock()
	s.guides.mu.Lock()
	for k, e := range s.guides.entries {
		if o, ok := own[k.SourceID]; ok && e.progs != nil {
			name := k.SourceID
			if l := s.reg.get(k.SourceID); l != nil {
				name = l.name
			}
			hs = append(hs, held{name, e.progs, o.id})
		}
	}
	s.guides.mu.Unlock()
	sort.Slice(hs, func(i, j int) bool { return hs[i].name < hs[j].name })
	for _, h := range hs {
		try(h.name, h.idx, fixesFor(all, h.id))
	}
	return out
}

func (s *Service) adminProgramFixes(w http.ResponseWriter, r *http.Request) {
	out, err := s.programFixes(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, out)
}

func (s *Service) adminProgramFixesPut(w http.ResponseWriter, r *http.Request) {
	var req ProgramFixes
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if len(req.Fixes) > maxFixes {
		badRequest(w, "at most %d fixes", maxFixes)
		return
	}
	for _, f := range req.Fixes {
		if f.Field != "title" && f.Field != "description" && f.Field != "both" {
			badRequest(w, "field is title, description or both")
			return
		}
		if f.Find == "" || len(f.Find) > lineup.MaxPattern || len(f.Replace) > lineup.MaxPattern {
			badRequest(w, "find is 1 to 500 bytes, replace at most 500")
			return
		}
		if f.Regex {
			if _, err := lineup.CompilePattern(f.Find); err != nil {
				httpapi.Error(w, http.StatusBadRequest, "bad_pattern", strings.TrimPrefix(err.Error(), "lineup: "))
				return
			}
		}
		if f.GuideID != "" {
			var n int
			s.st.R.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM guide_sources WHERE id = ?`, f.GuideID).Scan(&n)
			if n == 0 {
				badRequest(w, "no such guide %q", f.GuideID)
				return
			}
		}
	}
	err := s.st.Tx(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `DELETE FROM program_fixes`); err != nil {
			return err
		}
		for i, f := range req.Fixes {
			if _, err := tx.ExecContext(r.Context(), `INSERT INTO program_fixes (id, position, enabled, guide_id, field, find, replace, regex)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id.New(), i, f.Enabled, nullIfEmpty(f.GuideID), f.Field, f.Find, f.Replace, f.Regex); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if err := s.loadGuides(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.cluster.Wake(wakeGuides, "")
	s.adminProgramFixes(w, r)
}

// ---- Health ----

// GuideHealth is GET /admin/guide/health.
type GuideHealth struct {
	Counts map[string]int `json:"counts"`
	Issues []HealthIssue  `json:"issues"`
	Guides []GuideSource  `json:"guides"`
}

// HealthIssue is one thing that needs a look.
type HealthIssue struct {
	Kind    string   `json:"kind"` // guide_failing, lost_guide, lost_edit, review
	Title   string   `json:"title"`
	Detail  string   `json:"detail"`
	GuideID string   `json:"guide_id,omitempty"`
	Ref     string   `json:"ref,omitempty"`
	To      string   `json:"to,omitempty"`
	Refs    []string `json:"refs,omitempty"`
}

// healthCounts are the keys of GuideHealth.Counts, every one sent, 0 when
// nothing counts toward it.
var healthCounts = []string{"total", "shown", "sources", "with_guide", "placeholder", "no_guide", "edits", "lost", "waiting"}

func (s *Service) adminGuideHealth(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	guides, err := s.guideSources(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	lc, err := s.loadLineup(ctx, nil)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := GuideHealth{Counts: map[string]int{}, Issues: []HealthIssue{}, Guides: guides}
	for _, k := range healthCounts {
		out.Counts[k] = 0
	}
	if out.Guides == nil {
		out.Guides = []GuideSource{}
	}
	covered := s.ownCoverage()
	srcs := map[string]bool{}
	waiting := map[string]int{}
	var lostGuide []string
	var lostRefs []string
	for _, c := range lc.st.Channels {
		res := c.Result
		out.Counts["total"]++
		srcs[c.Source.SourceID] = true
		if res.Waiting {
			out.Counts["waiting"]++
			waiting[c.Source.SourceID]++
		}
		if res.Hidden {
			continue
		}
		out.Counts["shown"]++
		hasGuide := res.GuideMethod != "none" && res.GuideChannel != ""
		if hasGuide && res.GuideID == "" {
			if cov, ok := covered[c.Source.SourceID]; ok && !cov[strings.ToLower(res.GuideChannel)] {
				hasGuide = false
				lostGuide = append(lostGuide, res.Title)
				lostRefs = append(lostRefs, source.Ref{Source: c.Source.SourceID, Item: c.Source.ItemID}.String())
			}
		}
		switch {
		case hasGuide:
			out.Counts["with_guide"]++
		case res.PlaceholderMin > 0:
			out.Counts["placeholder"]++
		default:
			out.Counts["no_guide"]++
		}
	}
	out.Counts["sources"] = len(srcs)
	out.Counts["edits"] = len(lc.edits)
	for _, l := range lc.lost {
		if l {
			out.Counts["lost"]++
		}
	}
	for _, g := range guides {
		if g.State != "failing" {
			continue
		}
		detail := "Last tried: " + g.LastError + "."
		if g.LastRead != nil {
			detail += " The copy from " + g.LastRead.Format("Jan 2, 3:04 PM") + " is still used."
		}
		out.Issues = append(out.Issues, HealthIssue{Kind: "guide_failing", GuideID: g.ID,
			Title: fmt.Sprintf("%s failed %d %s", g.Name, g.Failures, plural(g.Failures, "time", "times")), Detail: detail})
	}
	if len(lostGuide) > 0 {
		names := lostGuide
		if len(names) > 5 {
			names = append(slices.Clone(names[:5]), fmt.Sprintf("and %d more", len(lostGuide)-5))
		}
		out.Issues = append(out.Issues, HealthIssue{Kind: "lost_guide", Refs: lostRefs,
			Title:  fmt.Sprintf("%d %s no programs in the guide", len(lostGuide), plural(len(lostGuide), "channel has", "channels have")),
			Detail: strings.Join(names, ", ") + ": their guide IDs aren't in their source's guide."})
	}
	if edits, err := s.lostEdits(ctx, lc); err == nil {
		for _, e := range edits {
			is := HealthIssue{Kind: "lost_edit", Ref: e.Ref, Title: "An edit lost its channel",
				Detail: fmt.Sprintf("%q (%s) is gone from its source.", e.SeenName, e.Source.Name)}
			if len(e.Candidates) == 1 {
				is.To = e.Candidates[0].Ref
				is.Detail += " A channel with the same name is there now."
			}
			out.Issues = append(out.Issues, is)
		}
	}
	for src, n := range waiting {
		out.Issues = append(out.Issues, HealthIssue{Kind: "review",
			Title:  fmt.Sprintf("%d new %s waiting for review", n, plural(n, "channel is", "channels are")),
			Detail: "New in " + lc.sources[src].Name + ", which holds new channels until an admin shows or hides them."})
	}
	httpapi.JSON(w, http.StatusOK, out)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// nowFor is a channel's program on now and next few, for the admin pages.
func (s *Service) nowFor(ctx context.Context, a *access, k lineup.Key, effective string, next int) (*ProgrammeBrief, []ProgrammeBrief) {
	v, ok := a.sources[k.SourceID]
	if !ok || effective == "" {
		return nil, nil
	}
	idx, _ := s.guideWithin(ctx, v, a.userID, 0)
	now := time.Now()
	ps := idx[strings.ToLower(strings.TrimSpace(effective))]
	if ps == nil {
		ps = s.resolveKey(effective, idx, now)
	}
	var cur *ProgrammeBrief
	var after []ProgrammeBrief
	for _, p := range ps {
		if !p.Stop.After(now) {
			continue
		}
		b := ProgrammeBrief{Title: p.Title, Start: p.Start.UTC(), Stop: p.Stop.UTC(), Placeholder: p.Placeholder}
		if cur == nil && !p.Start.After(now) {
			cur = &b
			continue
		}
		if len(after) >= next {
			break
		}
		after = append(after, b)
	}
	return cur, after
}
