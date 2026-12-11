package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/source"
)

// loaded is an enabled source, built.
type loaded struct {
	id, kind, name string
	position       int
	src            source.Source
	net            *sourceNet
	// sig is what it was built from, so an unchanged source is kept (with
	// its caches) across reloads.
	sig string
	// gen names this build of the source: a source rebuilt gets a new
	// one, and its old build's plays end (see recheck).
	gen uint64
}

// builds numbers source builds (loaded.gen).
var builds atomic.Uint64

// sourceNet is what a source may reach (see guard.go).
type sourceNet struct {
	res    Resolver
	guard  *guard
	policy source.URLPolicy
	allow  []allowEntry
	// urls are the source's URL settings, parsed; endpoints, if set, adds
	// the URLs a source.Endpointer names.
	urls      []*url.URL
	endpoints func() []string

	privMu sync.Mutex
	privAt time.Time // when priv was worked out, zero to ask again
	priv   map[netip.AddrPort]bool

	imgOnce   sync.Once
	img       *guard
	imgClient *http.Client

	streamOnce   sync.Once
	streamClient *http.Client
}

// build makes a source from its settings, with an HTTP client held to its
// own allow_hosts. Every adapter instance is made here, so every request
// an adapter makes, and every Stream.URL it builds from what it read, went
// through the source's guard.
func (s *Service) build(kind, sourceID, name, config string, allowHosts []string) (source.Source, *sourceNet, error) {
	g := sourceGuard(s.res, allowHosts)
	n := &sourceNet{res: s.res, guard: g, allow: g.allow,
		policy: source.URLPolicy{AllowHosts: allowHostNames(g.allow), Resolver: s.res}}
	// The source's own reads reach a private address only at an address
	// and port its own URL settings point at: a public provider's
	// redirect, or a URL its playlist names (an M3U's url-tvg guide),
	// can't reach into the LAN, and a LAN source can't reach the rest of
	// it. Saving the source still allows a private URL (sources.go).
	g.allowPrivate, g.privateOK = false, n.privateOK
	if m, err := decodeObject([]byte(config)); err == nil {
		eachURL(m, func(_, raw string) {
			if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
				n.urls = append(n.urls, u)
			}
		})
	}
	src, err := source.New(kind, source.Config{
		ID: sourceID, Name: name, Settings: json.RawMessage(config), HTTP: g.client(), URLPolicy: n.policy,
	})
	if e, ok := src.(source.Endpointer); ok {
		n.endpoints = e.Endpoints
	}
	return src, n, err
}

// images is the guard and client for the source's images. They are
// stricter than its own reads: an allow_hosts entry applies to a request's
// first hop only, and only at its port, or without one at the ports the
// source's URL settings use on that host; a redirect never leaves an
// allow-listed host; and a private address is refused unless the source's
// own URL settings point at it and its port (privateOK), so a third-party
// playlist's logos can't probe the LAN. A redirect to another origin carries none of the source's image
// headers (source.ImageAuthorizer).
func (n *sourceNet) images() (*guard, *http.Client) {
	n.imgOnce.Do(func() {
		g := &guard{res: n.res, strict: true, maxRedirects: 3, ownHeaders: true}
		for _, e := range n.allow {
			if e.port != "" {
				g.allow = append(g.allow, e)
				continue
			}
			for _, u := range n.urls {
				if strings.EqualFold(u.Hostname(), e.host) {
					g.allow = append(g.allow, allowEntry{e.host, urlPort(u)})
				}
			}
		}
		g.privateOK = n.privateOK
		n.img, n.imgClient = g, g.client()
	})
	return n.img, n.imgClient
}

// privateApprovalTTL is how long the private addresses a source's URL
// settings resolve to are kept before they are looked up again.
const privateApprovalTTL = time.Minute

// privateOK says whether the source may reach the private address a at
// port: only where one of its own URL settings (or a source.Endpointer's
// endpoints) points, by address literal or by what its host resolves to,
// at that URL's port. Anything else private takes an allow_hosts entry.
func (n *sourceNet) privateOK(a netip.Addr, port string) bool {
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return false
	}
	return n.approved()[netip.AddrPortFrom(a.Unmap(), uint16(p))]
}

// approved is the set privateOK reads. It is kept for privateApprovalTTL,
// but only once every URL resolved, so a lookup that failed (DNS down at
// start-up) is tried again next time rather than cutting a LAN source off.
func (n *sourceNet) approved() map[netip.AddrPort]bool {
	n.privMu.Lock()
	defer n.privMu.Unlock()
	if n.priv != nil && !n.privAt.IsZero() && time.Since(n.privAt) < privateApprovalTTL {
		return n.priv
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	urls := n.urls
	failed := false
	if n.endpoints != nil {
		for _, raw := range n.endpoints() {
			if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
				urls = append(slices.Clip(urls), u)
			}
		}
	}
	set := map[netip.AddrPort]bool{}
	for _, u := range urls {
		p, err := strconv.ParseUint(urlPort(u), 10, 16)
		if err != nil {
			continue
		}
		addrs, err := (&guard{res: n.res}).resolve(ctx, u.Hostname())
		if err != nil {
			failed = true
			continue
		}
		for _, a := range addrs {
			if a = a.Unmap(); isPrivate(a) {
				set[netip.AddrPortFrom(a, uint16(p))] = true
			}
		}
	}
	n.priv, n.privAt = set, time.Time{}
	if !failed {
		n.privAt = time.Now()
	}
	return set
}

// streams is the client media is read with, for FFmpeg (through the
// relay) and for direct play: like the source's own reads (its
// allow_hosts on any hop, at most 5 redirects, every address checked at
// connect time, a private one only where the source's URL settings
// point), so a provider's stream URL, an HLS playlist's child URI, or a
// redirect from either, can't reach into the LAN; and a redirect to
// another origin carries none of the source's headers.
func (n *sourceNet) streams() *http.Client {
	n.streamOnce.Do(func() {
		g := &guard{res: n.res, allow: n.allow, privateOK: n.privateOK, maxRedirects: 5, ownHeaders: true}
		n.streamClient = g.client()
	})
	return n.streamClient
}

// registry holds the enabled sources that built, in position order.
type registry struct {
	s *Service

	reloading sync.Mutex // one reload at a time
	mu        sync.RWMutex
	sources   []*loaded
	byID      map[string]*loaded
	// errs are why enabled sources failed to build, for admins.
	errs map[string]string
}

// sourceRow is a row of the sources table.
type sourceRow struct {
	ID, Kind, Name string
	Enabled        bool
	Position       int
	Config         string
	AllowHosts     []string
	CreatedAt      int64
	UpdatedAt      int64
	// Version goes up by one with every update to the row (see
	// updateSource).
	Version int64
}

const sourceCols = `id, kind, name, enabled, position, config, allow_hosts, created_at, updated_at, version`

func scanSource(row interface{ Scan(...any) error }) (sourceRow, error) {
	var r sourceRow
	var hosts string
	err := row.Scan(&r.ID, &r.Kind, &r.Name, &r.Enabled, &r.Position, &r.Config, &hosts, &r.CreatedAt, &r.UpdatedAt, &r.Version)
	if err == nil {
		json.Unmarshal([]byte(hosts), &r.AllowHosts)
	}
	return r, err
}

// reload loads the enabled sources again and reports whether anything
// changed: a source added, removed, rebuilt, moved or failing anew.
func (g *registry) reload(ctx context.Context) (bool, error) {
	g.reloading.Lock()
	defer g.reloading.Unlock()
	rows, err := g.s.st.R.QueryContext(ctx, `SELECT `+sourceCols+` FROM sources WHERE enabled = 1 ORDER BY position, name, id`)
	if err != nil {
		return false, err
	}
	var all []sourceRow
	for rows.Next() {
		r, err := scanSource(rows)
		if err != nil {
			rows.Close()
			return false, err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	g.mu.RLock()
	old, oldList, oldErrs := g.byID, g.sources, g.errs
	g.mu.RUnlock()
	changed := false
	var list []*loaded
	byID := map[string]*loaded{}
	errs := map[string]string{}
	for _, r := range all {
		sig := mustJSON([]any{r.Kind, r.Name, r.Config, r.AllowHosts})
		l := old[r.ID]
		if l == nil || l.sig != sig {
			src, n, err := g.s.build(r.Kind, r.ID, r.Name, r.Config, r.AllowHosts)
			if err != nil {
				msg := redactText(err.Error())
				errs[r.ID] = msg
				if oldErrs[r.ID] != msg {
					// Said once, not at every reload.
					g.s.log.Warn("source not loaded", "source", r.ID, "kind", r.Kind, "error", msg)
					changed = true
				}
				continue
			}
			l = &loaded{id: r.ID, kind: r.Kind, name: r.Name, src: src, net: n, sig: sig, gen: builds.Add(1)}
			changed = true
		}
		// Position changes don't rebuild.
		l = &loaded{id: l.id, kind: l.kind, name: l.name, position: r.Position, src: l.src, net: l.net, sig: l.sig, gen: l.gen}
		list = append(list, l)
		byID[r.ID] = l
	}
	// Sources whose listings depend on their peers learn them before
	// they are published (a kept source again, as its peers may change).
	var kinds []string
	for _, l := range list {
		if !slices.Contains(kinds, l.kind) {
			kinds = append(kinds, l.kind)
		}
	}
	for _, l := range list {
		if p, ok := l.src.(source.PeerAware); ok {
			p.SetPeerKinds(slices.Clone(kinds))
		}
	}
	if len(list) != len(oldList) || len(errs) != len(oldErrs) {
		changed = true
	} else {
		for i, l := range list {
			if oldList[i].id != l.id || oldList[i].position != l.position {
				changed = true
			}
		}
	}
	g.mu.Lock()
	g.sources, g.byID, g.errs = list, byID, errs
	g.mu.Unlock()
	return changed, nil
}

// snapshot returns the loaded sources in position order.
func (g *registry) snapshot() []*loaded {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return slices.Clone(g.sources)
}

func (g *registry) get(id string) *loaded {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.byID[id]
}

func (g *registry) loadError(id string) string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.errs[id]
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// redactText hides the credentials in the URLs an error message quotes
// before it is logged or shown (see catalog.Redact).
func redactText(s string) string { return catalog.Redact(s) }
