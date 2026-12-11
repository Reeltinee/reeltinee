package api

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"sync"
	"testing"
	"time"

	_ "github.com/reeltinee/reeltinee/internal/source/hdhr"
)

// flakyResolver answers from m, failing every lookup while down.
type flakyResolver struct {
	mu   sync.Mutex
	m    map[string]netip.Addr
	down bool
}

func (r *flakyResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.down {
		return nil, errors.New("dns down")
	}
	if a, ok := r.m[host]; ok {
		return []netip.Addr{a}, nil
	}
	return nil, errors.New("no such host")
}

func buildM3U(t *testing.T, res Resolver, url string) *sourceNet {
	t.Helper()
	_, n, err := (&Service{res: res}).build("m3u", "s1", "s1", `{"url":"`+url+`"}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// A public provider's own reads can't be pointed into the LAN: not by a
// redirect, nor by a URL its playlist names (an M3U's url-tvg guide,
// fetched with the same client). A source on the LAN reaches its own
// address and port, and nothing else private.
func TestSourceOwnReadsPrivateOnlyWhereSourcePoints(t *testing.T) {
	res := &flakyResolver{m: map[string]netip.Addr{
		"provider.example": netip.MustParseAddr("8.8.8.8"),
		"lan.example":      netip.MustParseAddr("192.168.1.10"),
	}}
	ctx := context.Background()
	lan := netip.MustParseAddr("192.168.1.20")
	own := netip.MustParseAddr("192.168.1.10")

	pub := buildM3U(t, res, "http://provider.example/list.m3u")
	if err := pub.guard.checkAddr(ctx, lan, "80"); err == nil {
		t.Error("public source: a private address was allowed")
	}
	first, _ := http.NewRequest(http.MethodGet, "http://provider.example/list.m3u", nil)
	req, _ := http.NewRequest(http.MethodGet, "http://192.168.1.20/admin", nil)
	if err := pub.guard.checkRedirect(req, []*http.Request{first}); err == nil {
		t.Error("public source: a redirect into the LAN was allowed")
	}
	if _, err := pub.guard.client().Get("http://192.168.1.20:1/epg.xml"); err == nil {
		t.Error("public source: dialled a private address")
	}

	priv := buildM3U(t, res, "http://lan.example:9191/list.m3u")
	if err := priv.guard.checkAddr(ctx, own, "9191"); err != nil {
		t.Errorf("LAN source, its own address and port: %v", err)
	}
	for _, c := range []struct {
		a    netip.Addr
		port string
	}{{lan, "9191"}, {lan, "80"}, {own, "22"}, {own, "80"}} {
		if err := priv.guard.checkAddr(ctx, c.a, c.port); err == nil {
			t.Errorf("LAN source reached %s:%s", c.a, c.port)
		}
	}
	first, _ = http.NewRequest(http.MethodGet, "http://lan.example:9191/list.m3u", nil)
	req, _ = http.NewRequest(http.MethodGet, "http://192.168.1.20:8080/admin", nil)
	if err := priv.guard.checkRedirect(req, []*http.Request{first}); err == nil {
		t.Error("LAN source: a redirect to another LAN host was allowed")
	}
	if g, _ := priv.images(); g.checkAddr(ctx, lan, "80") == nil {
		t.Error("LAN source images: another LAN host allowed")
	}
	if err := priv.streams().CheckRedirect(req, []*http.Request{first}); err == nil {
		t.Error("LAN source streams: a redirect to another LAN host was allowed")
	}
	// Loopback stays refused for everyone.
	if err := priv.guard.checkAddr(ctx, netip.MustParseAddr("127.0.0.1"), "9191"); err == nil {
		t.Error("LAN source: loopback allowed")
	}
}

// allow_hosts reaches a private host the URL settings don't name (a
// tuner's CDN), at any port for the source's own reads and streams.
func TestAllowHostsAddsPrivateHost(t *testing.T) {
	res := &flakyResolver{m: map[string]netip.Addr{
		"lan.example": netip.MustParseAddr("192.168.1.10"),
		"cdn.lan":     netip.MustParseAddr("192.168.1.30"),
	}}
	_, n, err := (&Service{res: res}).build("m3u", "s1", "s1", `{"url":"http://lan.example/list.m3u"}`, []string{"cdn.lan"})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.guard.checkURL(context.Background(), "http://cdn.lan:8000/seg.ts", true); err != nil {
		t.Errorf("own reads: %v", err)
	}
	first, _ := http.NewRequest(http.MethodGet, "http://lan.example/live.m3u8", nil)
	req, _ := http.NewRequest(http.MethodGet, "http://cdn.lan:8000/seg.ts", nil)
	if err := n.streams().CheckRedirect(req, []*http.Request{first}); err != nil {
		t.Errorf("streams: %v", err)
	}
}

// An HDHomeRun device is reached at its stream port as well as its URL's.
func TestHDHRStreamPortApproved(t *testing.T) {
	res := &flakyResolver{m: map[string]netip.Addr{}}
	_, n, err := (&Service{res: res}).build("hdhr", "h1", "h1", `{"url":"http://192.168.1.40"}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	dev := netip.MustParseAddr("192.168.1.40")
	for _, port := range []string{"80", "5004"} {
		if err := n.guard.checkAddr(ctx, dev, port); err != nil {
			t.Errorf("port %s: %v", port, err)
		}
	}
	if err := n.guard.checkAddr(ctx, dev, "8080"); err == nil {
		t.Error("another port allowed")
	}
}

// A lookup that failed isn't remembered: once DNS is back, a LAN source
// reaches its server again without being rebuilt.
func TestPrivateApprovalRetriesFailedLookup(t *testing.T) {
	res := &flakyResolver{m: map[string]netip.Addr{"lan.example": netip.MustParseAddr("192.168.1.10")}, down: true}
	n := buildM3U(t, res, "http://lan.example/list.m3u")
	own := netip.MustParseAddr("192.168.1.10")
	if n.privateOK(own, "80") {
		t.Fatal("approved with DNS down")
	}
	res.mu.Lock()
	res.down = false
	res.mu.Unlock()
	if !n.privateOK(own, "80") {
		t.Error("still not approved once DNS answered")
	}
	if g, _ := n.images(); g.checkAddr(context.Background(), own, "80") != nil {
		t.Error("images: the source's own server refused")
	}
}

// An AIOStreams source's manifest URL is in an environment variable, not
// its settings; the address it names is approved once it is set.
func TestPrivateApprovalCountsEnvEndpoint(t *testing.T) {
	res := &flakyResolver{m: map[string]netip.Addr{"addon.lan": netip.MustParseAddr("10.1.2.3")}}
	t.Setenv("REELTINEE_AIOSTREAMS_PRIVTEST", "")
	_, n, err := (&Service{res: res}).build("aiostreams", "a1", "a1", `{"manifest_url_env":"REELTINEE_AIOSTREAMS_PRIVTEST"}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	addon := netip.MustParseAddr("10.1.2.3")
	if n.privateOK(addon, "3000") {
		t.Fatal("approved with no manifest URL")
	}
	t.Setenv("REELTINEE_AIOSTREAMS_PRIVTEST", "http://addon.lan:3000/secret/manifest.json")
	n.privMu.Lock()
	n.privAt = time.Time{} // as if the minute had passed
	n.privMu.Unlock()
	if !n.privateOK(addon, "3000") {
		t.Error("an addon on the LAN isn't approved")
	}
}

// An IPv6 address that reaches a private IPv4 one (NAT64, 6to4) is private.
func TestIsPrivateEmbeddedIPv4(t *testing.T) {
	for _, a := range []string{"64:ff9b::c0a8:101", "2002:a00:1::1", "::ffff:10.1.2.3", "64:ff9b::6440:1"} {
		if !isPrivate(netip.MustParseAddr(a)) {
			t.Errorf("%s not private", a)
		}
	}
	if isPrivate(netip.MustParseAddr("64:ff9b::cb00:7107")) {
		t.Error("NAT64 to a public address private")
	}
}
