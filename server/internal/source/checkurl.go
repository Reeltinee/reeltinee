package source

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
)

// URLPolicy says which stream URLs the server may read.
type URLPolicy struct {
	// AllowHosts are host names (or IP literals) the admin trusts even if
	// they resolve to an address CheckURL refuses, e.g. a tuner on loopback.
	// An entry "host:port" ("[::1]:port" for IPv6) trusts that port only,
	// as the playback relay's loopback address is trusted.
	AllowHosts []string
	// Resolver looks up host names; nil means net.DefaultResolver.
	Resolver interface {
		LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
	}
}

// CheckURL reports whether the server may read raw: http or https only,
// and never an address that reaches the server itself or its cloud
// (loopback, link-local, unspecified, multicast, metadata services), unless
// the host is in AllowHosts. Private LAN addresses are allowed: that's where
// tuners and media servers live.
//
// Every URL an adapter returns from Open, and anything else FFmpeg or the
// server is about to fetch on a source's say-so, goes through this.
func CheckURL(ctx context.Context, raw string, p URLPolicy) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("stream URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("stream URL: scheme %q not allowed", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("stream URL: no host")
	}
	if slices.ContainsFunc(p.AllowHosts, func(h string) bool { return allows(h, host, urlPort(u)) }) {
		return nil
	}
	var addrs []netip.Addr
	if a, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{a}
	} else {
		var r interface {
			LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
		} = net.DefaultResolver
		if p.Resolver != nil {
			r = p.Resolver
		}
		addrs, err = r.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return fmt.Errorf("stream URL: resolving %s: %w", host, err)
		}
		if len(addrs) == 0 {
			return fmt.Errorf("stream URL: %s has no addresses", host)
		}
	}
	for _, a := range addrs {
		if reason := blocked(a); reason != "" {
			return fmt.Errorf("stream URL: %s is %s", host, reason)
		}
	}
	return nil
}

// allows reports whether the AllowHosts entry trusts host at port.
func allows(entry, host, port string) bool {
	if h, p, err := net.SplitHostPort(entry); err == nil {
		return strings.EqualFold(h, host) && p == port
	}
	return strings.EqualFold(strings.Trim(entry, "[]"), host)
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

var metadataAddrs = []netip.Addr{
	netip.MustParseAddr("100.100.100.200"), // Alibaba Cloud
	netip.MustParseAddr("fd00:ec2::254"),   // AWS over IPv6
}

// EmbeddedIPv4 is the IPv4 address an IPv6 one reaches, for the forms that
// carry one: IPv4-mapped (::ffff:a.b.c.d), IPv4-compatible (::a.b.c.d),
// NAT64 (64:ff9b::/96, and 64:ff9b:1::/48 with a /96 or /48 layout) and
// 6to4 (2002::/16). Any other address is returned as it is. A NAT64
// gateway or 6to4 relay turns such an address into a connection to the
// IPv4 one, so the guards check that.
func EmbeddedIPv4(a netip.Addr) netip.Addr {
	a = a.Unmap()
	if !a.Is6() {
		return a
	}
	b := a.As16()
	v4 := func(i, j, k, l int) netip.Addr { return netip.AddrFrom4([4]byte{b[i], b[j], b[k], b[l]}) }
	zero := func(from, to int) bool {
		for _, x := range b[from:to] {
			if x != 0 {
				return false
			}
		}
		return true
	}
	switch {
	case b[0] == 0x00 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b && b[4] == 0 && b[5] == 0:
		if zero(6, 12) { // 64:ff9b::/96
			return v4(12, 13, 14, 15)
		}
	case b[0] == 0x00 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b && b[4] == 0 && b[5] == 1:
		if zero(6, 12) { // 64:ff9b:1::/96
			return v4(12, 13, 14, 15)
		}
		return v4(6, 7, 9, 10) // 64:ff9b:1::/48 (RFC 6052: bits 64-71 are zero)
	case b[0] == 0x20 && b[1] == 0x02: // 6to4
		return v4(2, 3, 4, 5)
	case zero(0, 12) && !zero(12, 14): // ::a.b.c.d, never :: or ::1
		return v4(12, 13, 14, 15)
	}
	return a
}

func blocked(a netip.Addr) string {
	a = EmbeddedIPv4(a)
	switch {
	case a.IsLoopback():
		return "a loopback address"
	case a.IsLinkLocalUnicast(), a.IsLinkLocalMulticast():
		return "a link-local address" // includes 169.254.169.254
	case a.IsUnspecified():
		return "an unspecified address"
	case a.IsMulticast():
		return "a multicast address"
	case slices.Contains(metadataAddrs, a):
		return "a cloud metadata address"
	}
	return ""
}
