package source

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"testing"
	"time"
)

type fakeResolver map[string][]string

func (f fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	ips, ok := f[host]
	if !ok {
		return nil, errors.New("no such host")
	}
	var out []netip.Addr
	for _, s := range ips {
		out = append(out, netip.MustParseAddr(s))
	}
	return out, nil
}

func TestCheckURL(t *testing.T) {
	p := URLPolicy{
		Resolver: fakeResolver{
			"provider.example": {"203.0.113.7"},
			"jellyfin.lan":     {"192.168.1.20"},
			"rebind.example":   {"203.0.113.8", "127.0.0.1"},
			"tuner.local":      {"127.0.0.1"},
		},
		AllowHosts: []string{"Tuner.local", "127.0.0.1:4100", "[::1]:4101"},
	}
	ok := []string{
		"http://provider.example/live/u/p/1.ts",
		"https://jellyfin.lan:8096/Videos/x/stream",
		"http://10.0.0.5:5004/auto/v1",
		"http://tuner.local/auto/v1",
		"http://127.0.0.1:4100/relay/x", // a host:port entry trusts that port
		"http://[::1]:4101/relay/x",
		"http://[64:ff9b::cb00:7107]/", // NAT64 to a public address
	}
	bad := []string{
		"file:///etc/passwd",
		"ftp://provider.example/x",
		"gopher://provider.example/",
		"http:///nohost",
		"http://127.0.0.1:8080/api", // ... and no other
		"http://127.0.0.1/api",
		"http://[::1]:4100/",
		"http://localhost.invalid/",
		"http://[::1]/",
		"http://[::ffff:127.0.0.1]/",
		"http://169.254.169.254/latest/meta-data/",
		"http://[fd00:ec2::254]/",
		"http://100.100.100.200/",
		"http://0.0.0.0/",
		"http://224.0.0.1/",
		"http://rebind.example/",
		// IPv4 inside IPv6: NAT64 (to the metadata address, loopback),
		// 6to4 and IPv4-compatible forms.
		"http://[64:ff9b::a9fe:a9fe]/",
		"http://[64:ff9b::7f00:1]/",
		"http://[2002:7f00:1::]/",
		"http://[::7f00:1]/",
		"http://[64:ff9b:1::a9fe:a9fe]/",
	}
	ctx := context.Background()
	for _, u := range ok {
		if err := CheckURL(ctx, u, p); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
	for _, u := range bad {
		if err := CheckURL(ctx, u, p); err == nil {
			t.Errorf("%s: allowed", u)
		}
	}
}

func TestRef(t *testing.T) {
	r := Ref{"src1", "item/with:odd chars"}
	got, err := ParseRef(r.String())
	if err != nil || got != r {
		t.Fatalf("round trip: %v %v", got, err)
	}
	for _, s := range []string{"", "!!!", Ref{"", "x"}.String(), Ref{"x", ""}.String()} {
		if _, err := ParseRef(s); err == nil {
			t.Errorf("%q parsed", s)
		}
	}
}

type fake struct{ caps []Capability }

func (fake) ID() string                   { return "f" }
func (fake) Kind() string                 { return "fake" }
func (fake) Identity() Identity           { return Shared }
func (f fake) Capabilities() []Capability { return f.caps }

func TestRegistry(t *testing.T) {
	Register("fake-test", func(c Config) (Source, error) {
		if c.HTTP == nil {
			t.Error("no default HTTP client")
		}
		return fake{caps: []Capability{Live}}, nil
	})
	s, err := New("fake-test", Config{ID: "f"})
	if err != nil {
		t.Fatal(err)
	}
	if !Has(s, Live) || Has(s, Movies) {
		t.Error("capabilities")
	}
	if _, err := New("nope", Config{}); err == nil {
		t.Error("unknown kind built")
	}
	defer func() {
		if recover() == nil {
			t.Error("duplicate Register didn't panic")
		}
	}()
	Register("fake-test", nil)
}

// A title is unreleased when its date is after now, or, with no date,
// its year is after now's.
func TestUnreleased(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		it   Item
		want bool
	}{
		{"tomorrow", Item{Released: now.AddDate(0, 0, 1)}, true},
		{"a second from now", Item{Released: now.Add(time.Second)}, true},
		{"now", Item{Released: now}, false},
		{"yesterday", Item{Released: now.AddDate(0, 0, -1)}, false},
		{"out, a year from now listed", Item{Released: now.AddDate(0, 0, -1), Year: 2027}, false},
		{"coming, this year listed", Item{Released: now.AddDate(0, 1, 0), Year: 2026}, true},
		{"next year, no date", Item{Year: 2027}, true},
		{"this year, no date", Item{Year: 2026}, false},
		{"neither", Item{}, false},
	} {
		if got := Unreleased(c.it, now); got != c.want {
			t.Errorf("%s: Unreleased = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestCompareRelease(t *testing.T) {
	d := func(m int) time.Time { return time.Date(2027, time.Month(m), 1, 0, 0, 0, 0, time.UTC) }
	items := []Item{{ID: "none"}, {ID: "y2028", Year: 2028}, {ID: "may", Released: d(5)}, {ID: "y2027", Year: 2027}, {ID: "feb", Released: d(2), Year: 2027}}
	slices.SortStableFunc(items, CompareRelease)
	var got []string
	for _, it := range items {
		got = append(got, it.ID)
	}
	if want := []string{"feb", "may", "y2027", "y2028", "none"}; !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
}

func TestEmbeddedIPv4(t *testing.T) {
	for in, want := range map[string]string{
		"64:ff9b::c0a8:101":    "192.168.1.1",
		"64:ff9b:1::a9fe:a9fe": "169.254.169.254",
		"2002:a00:1::1":        "10.0.0.1",
		"::7f00:1":             "127.0.0.1",
		"::ffff:10.0.0.1":      "10.0.0.1",
		"2001:db8::1":          "2001:db8::1",
		"::1":                  "::1",
		"10.0.0.1":             "10.0.0.1",
	} {
		if got := EmbeddedIPv4(netip.MustParseAddr(in)).String(); got != want {
			t.Errorf("EmbeddedIPv4(%s) = %s, want %s", in, got, want)
		}
	}
}
