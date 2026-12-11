package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Outbound requests.
//
// Everything the server fetches on a source's say-so goes through a guard:
// the source's own reads (its API, playlist, guide) through a client built
// per source, and images through a stricter one (see images.go). A guard
// checks a URL before it is requested, checks each redirect, and checks the
// address it actually connects to, so a name that resolves somewhere
// harmless when an admin saves the source and to loopback later is still
// refused. Saving a source checks its URLs with the same guard.
//
// A source's allow_hosts entries are "host" or "host:port". Such a host is
// trusted by name: it may be loopback or anything else CheckURL refuses.
// For the source's own reads an entry without a port allows every port;
// for images see imageGuard.

// allowEntry is one allow_hosts entry; port "" allows any port.
type allowEntry struct{ host, port string }

// parseAllow reads stored allow_hosts entries (as cleanHosts writes them).
func parseAllow(entries []string) []allowEntry {
	var out []allowEntry
	for _, e := range entries {
		if h, p, err := net.SplitHostPort(e); err == nil {
			out = append(out, allowEntry{strings.ToLower(h), p})
		} else {
			out = append(out, allowEntry{strings.ToLower(strings.Trim(e, "[]")), ""})
		}
	}
	return out
}

// allowHostNames are the entries' host names, for source.URLPolicy (which
// adapters pass to CheckURL; the port is enforced when the guard dials).
func allowHostNames(entries []allowEntry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, e.host)
	}
	return out
}

func urlPort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

// guard is what a client may reach.
type guard struct {
	res   Resolver
	allow []allowEntry
	// allowPrivate lets it reach private (RFC 1918, ULA, CGNAT) addresses;
	// privateOK, if set, lets it reach the private address and port it
	// approves (one a source's own URL settings point at).
	allowPrivate bool
	privateOK    func(a netip.Addr, port string) bool
	// strict: allow applies to a request's first hop only, and a request
	// to an allowed host may not be redirected off it (images).
	strict       bool
	maxRedirects int
	// ownHeaders: a redirect to another origin (scheme, host and port)
	// than the first request's carries none of its headers but
	// redirectHeaders (a source's token header is for its own server
	// alone).
	ownHeaders bool
}

// redirectHeaders are the headers a redirect to another origin keeps.
var redirectHeaders = []string{"User-Agent", "Range", "If-Range"}

// hopKey is a request context value, an *atomic.Bool set once the request
// has been redirected, for a strict guard's dial.
type hopKey struct{}

func (g *guard) allowed(host, port string) bool {
	host = strings.ToLower(strings.Trim(host, "[]"))
	for _, e := range g.allow {
		if e.host == host && (e.port == "" || e.port == port) {
			return true
		}
	}
	return false
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

func isPrivate(a netip.Addr) bool {
	a = source.EmbeddedIPv4(a)
	return a.IsPrivate() || cgnat.Contains(a)
}

// checkAddr says why the guard won't connect to a at port.
func (g *guard) checkAddr(ctx context.Context, a netip.Addr, port string) error {
	a = a.Unmap()
	if err := source.CheckURL(ctx, "http://"+net.JoinHostPort(a.String(), "80")+"/", source.URLPolicy{}); err != nil {
		return err
	}
	if isPrivate(a) && !g.allowPrivate && (g.privateOK == nil || !g.privateOK(a, port)) {
		return fmt.Errorf("%s is a private address", net.JoinHostPort(a.String(), port))
	}
	return nil
}

func (g *guard) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if a, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return []netip.Addr{a}, nil
	}
	addrs, err := g.res.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, fmt.Errorf("resolving %s: %w", host, err)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("%s has no addresses", host)
	}
	return addrs, nil
}

// checkURL checks a URL about to be requested; redirected says it is a
// redirect's target.
func (g *guard) checkURL(ctx context.Context, raw string, redirected bool) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("not a URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("scheme %q not allowed", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("no host")
	}
	if (!g.strict || !redirected) && g.allowed(host, urlPort(u)) {
		return nil
	}
	addrs, err := g.resolve(ctx, host)
	if err != nil {
		return err
	}
	for _, a := range addrs {
		if err := g.checkAddr(ctx, a, urlPort(u)); err != nil {
			return fmt.Errorf("%s: %w", host, err)
		}
	}
	return nil
}

// dial connects to the first of addr's addresses the guard allows.
func (g *guard) dial(d *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		hop, _ := ctx.Value(hopKey{}).(*atomic.Bool)
		redirected := hop != nil && hop.Load()
		trusted := (!g.strict || !redirected) && g.allowed(host, port)
		addrs, err := g.resolve(ctx, host)
		if err != nil {
			return nil, err
		}
		var last error
		for _, a := range addrs {
			if !trusted {
				if err := g.checkAddr(ctx, a, port); err != nil {
					last = fmt.Errorf("refusing to connect to %s: %w", host, err)
					continue
				}
			}
			c, err := d.DialContext(ctx, network, net.JoinHostPort(a.Unmap().String(), port))
			if err == nil {
				return c, nil
			}
			last = err
		}
		return nil, last
	}
}

func (g *guard) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > g.maxRedirects {
		return fmt.Errorf("stopped after %d redirects", g.maxRedirects)
	}
	if hop, _ := req.Context().Value(hopKey{}).(*atomic.Bool); hop != nil {
		hop.Store(true)
	}
	if g.strict {
		first := via[0].URL
		if g.allowed(first.Hostname(), urlPort(first)) && !strings.EqualFold(first.Hostname(), req.URL.Hostname()) {
			return errors.New("redirect off an allow-listed host")
		}
	}
	if err := g.checkURL(req.Context(), req.URL.String(), true); err != nil {
		return err
	}
	// The client has copied the first request's headers onto req, less
	// only Authorization, Cookie and the like when the host changes.
	if g.ownHeaders && !sameOrigin(req.URL, via[0].URL) {
		kept := http.Header{}
		for _, k := range redirectHeaders {
			if vs := req.Header.Values(k); len(vs) > 0 {
				kept[k] = vs
			}
		}
		req.Header = kept
	}
	return nil
}

// client is an HTTP client held to the guard. Like
// source.DefaultHTTPClient it has no overall timeout, as streams are long;
// it never uses a proxy, so the address checked is the one connected to.
func (g *guard) client() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.DialContext = g.dial(&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second})
	t.ResponseHeaderTimeout = 30 * time.Second
	return &http.Client{Transport: t, CheckRedirect: g.checkRedirect}
}

// sourceGuard is what a source's own reads may reach: anything CheckURL
// allows (private LAN addresses included, where tuners and media servers
// live) and its allow_hosts, through at most 5 redirects. A redirect to
// another origin drops the source's headers (Emby's X-Emby-Token is its
// API key), as streams do.
func sourceGuard(res Resolver, allowHosts []string) *guard {
	return &guard{res: res, allow: parseAllow(allowHosts), allowPrivate: true, maxRedirects: 5, ownHeaders: true}
}
