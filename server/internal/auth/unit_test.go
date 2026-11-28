package auth

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/argon2"
)

// pythonHash is the Python server's _hash_password("hunter22", salt).
const pythonHash = "0123456789abcdef0123456789abcdef:3aece93f8b3aab1f42dff76d8278f383bcb063fa3041d924053a4843fb7a3f5e"

func TestPasswordHash(t *testing.T) {
	ctx := context.Background()
	h := mustHash(t, "correct horse")
	if !strings.HasPrefix(h, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Fatalf("hash %q", h)
	}
	if h == mustHash(t, "correct horse") {
		t.Error("same hash twice: no salt")
	}
	for _, tc := range []struct {
		name, password, hash string
		ok, rehash, err      bool
	}{
		{"right", "correct horse", h, true, false, false},
		{"wrong", "correct horsE", h, false, false, false},
		{"empty", "", h, false, false, false},
		{"too long", strings.Repeat("a", maxPasswordLen+1), h, false, false, false},
		{"python right", "hunter22", pythonHash, true, true, false},
		{"python wrong", "hunter23", pythonHash, false, false, false},
		{"python short digest", "hunter22", "abc:00ff", false, false, true},
		{"garbage", "x", "plaintext", false, false, true},
		{"argon bad params", "x", "$argon2id$v=19$m=0,t=1,p=1$c2FsdHNhbHQ$" + strings.Repeat("A", 43), false, false, true},
		{"argon wrong version", "x", strings.Replace(h, "v=19", "v=16", 1), false, false, true},
		{"argon truncated", "x", h[:30], false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ok, rehash, err := VerifyPassword(ctx, tc.password, tc.hash)
			if ok != tc.ok || rehash != tc.rehash || (err != nil) != tc.err {
				t.Errorf("ok=%v rehash=%v err=%v", ok, rehash, err)
			}
		})
	}
}

func TestPasswordRehashOnNewParams(t *testing.T) {
	h := mustHash(t, "pw")
	old := passwordParams
	passwordParams = argonParams{memory: 128, time: 1, threads: 1}
	defer func() { passwordParams = old }()
	ok, rehash, err := VerifyPassword(context.Background(), "pw", h)
	if !ok || !rehash || err != nil {
		t.Errorf("ok=%v rehash=%v err=%v", ok, rehash, err)
	}
}

func TestKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.key")
	k1, err := LoadOrCreateKey(path)
	if err != nil || len(k1) != KeySize {
		t.Fatalf("%x %v", k1, err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v %v", fi.Mode(), err)
	}
	k2, err := LoadOrCreateKey(path)
	if err != nil || !bytes.Equal(k1, k2) {
		t.Fatalf("reloaded key differs: %v", err)
	}
	os.WriteFile(path, []byte("short"), 0o600)
	if _, err := LoadOrCreateKey(path); err == nil {
		t.Error("malformed key accepted")
	}
}

func TestSeal(t *testing.T) {
	k, err := deriveKeys(bytes.Repeat([]byte{1}, KeySize))
	if err != nil {
		t.Fatal(err)
	}
	s := k.seal("provider-refresh", "ctx a")
	if strings.Contains(s, "provider-refresh") {
		t.Fatal("sealed value shows the plaintext")
	}
	if got, err := k.open(s, "ctx a"); err != nil || got != "provider-refresh" {
		t.Errorf("open: %q %v", got, err)
	}
	if _, err := k.open(s, "ctx b"); err == nil {
		t.Error("opened under another context")
	}
	other, _ := deriveKeys(bytes.Repeat([]byte{2}, KeySize))
	if _, err := other.open(s, "ctx a"); err == nil {
		t.Error("opened with another key")
	}
	if _, err := deriveKeys([]byte("short")); err == nil {
		t.Error("short key accepted")
	}
}

func TestLimiter(t *testing.T) {
	c := newClock()
	l := newLimiter(3, time.Minute, c.Now)
	for i := range 3 {
		if ok, _ := l.take("a"); !ok {
			t.Fatalf("attempt %d refused", i+1)
		}
	}
	ok, wait := l.take("a")
	if ok || wait != time.Minute {
		t.Fatalf("4th: ok=%v wait=%v", ok, wait)
	}
	if ok, _ := l.take("b"); !ok {
		t.Error("other key refused")
	}
	c.Advance(30 * time.Second)
	if ok, wait := l.take("a"); ok || wait != 30*time.Second {
		t.Errorf("half refilled: ok=%v wait=%v", ok, wait)
	}
	c.Advance(30 * time.Second)
	if ok, _ := l.take("a"); !ok {
		t.Error("refilled token refused")
	}
	l.give("a")
	if ok, _ := l.take("a"); !ok {
		t.Error("returned token refused")
	}
	c.Advance(time.Hour)
	l.sweep()
	if n := l.len(); n != 0 {
		t.Errorf("%d idle buckets kept", n)
	}
}

func TestClientAddr(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("fd00::/8")}
	for _, tc := range []struct {
		name, remote, xff, want string
	}{
		{"direct", "203.0.113.5:1", "", "203.0.113.5"},
		{"untrusted peer ignores header", "203.0.113.5:1", "198.51.100.1", "203.0.113.5"},
		{"trusted proxy", "10.1.2.3:1", "198.51.100.1", "198.51.100.1"},
		{"spoofed left entry", "10.1.2.3:1", "6.6.6.6, 198.51.100.1", "198.51.100.1"},
		{"two trusted hops", "10.1.2.3:1", "198.51.100.1, 10.9.9.9", "198.51.100.1"},
		{"all trusted", "10.1.2.3:1", "10.9.9.9", "10.9.9.9"},
		{"garbage header", "10.1.2.3:1", "nonsense", "10.1.2.3"},
		{"mapped v4", "[::ffff:10.1.2.3]:1", "198.51.100.1", "198.51.100.1"},
		{"v6 proxy", "[fd00::1]:1", "2001:db8::1", "2001:db8::1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = tc.remote
			if tc.xff != "" {
				r.Header.Set("X-Forwarded-For", tc.xff)
			}
			if got := clientAddr(r, trusted); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestCleanReturn(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"/", "/"},
		{"/movies?x=1", "/movies?x=1"},
		{"/movies/", "/movies/"},
		{"/a/../movies", "/movies"},
		{"/a/..//evil.example", "/evil.example"}, // a path here, not a host
		{"", ""},
		{"movies", ""},
		{"//evil.example", ""},
		{"/\\evil.example", ""},
		{"/./\\evil.example", ""},    // reviewed: http.Redirect made this /\evil.example
		{"/a/../\\evil.example", ""}, // likewise
		{"/%5cevil.example", ""},
		{"/%5Cevil.example", ""},
		{"/\tevil", ""},
		{"/%09/evil.example", ""},
		{"/x\x7f", ""},
		{"https://evil.example", ""},
		{"/" + strings.Repeat("a", 600), ""},
	} {
		got, ok := cleanReturn(tc.in)
		if ok != (tc.want != "") || got != tc.want {
			t.Errorf("%q: %q %v, want %q", tc.in, got, ok, tc.want)
		}
	}
}

func TestPairingCodes(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		c := newCode()
		if len(c) != 9 || c[4] != '-' {
			t.Fatalf("code %q", c)
		}
		n := normalizeCode(c)
		if n == "" || seen[n] {
			t.Fatalf("code %q normalized %q (seen %v)", c, n, seen[n])
		}
		seen[n] = true
	}
	for in, want := range map[string]string{
		"abcd-efgh":  "ABCDEFGH",
		" ABCD EFGH": "ABCDEFGH",
		"ABCDEFG":    "",
		"ABCD-EFG0":  "", // 0 isn't in the alphabet
		"ABCD-EFGI":  "",
	} {
		if got := normalizeCode(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestUsernames(t *testing.T) {
	for in, want := range map[string]string{
		"ana":         "ana",
		"Ana.Smith":   "ana.smith",
		"ana smith!":  "anasmith",
		"-.ana.-":     "ana",
		"ünïcode":     "",
		"anä":         "",
		"<script>":    "script",
		"":            "",
		"a@b.example": "ab.example",
	} {
		if got := usernameFrom(in); got != want {
			t.Errorf("usernameFrom(%q) = %q, want %q", in, got, want)
		}
	}
	for name, want := range map[string]bool{
		"ana": true, "Ana": true, "a.b_c-d": true, "": false, "a b": false, "ü": false, "a@b": false,
		strings.Repeat("a", 64): true, strings.Repeat("a", 65): false,
	} {
		if got := ValidUsername(name); got != want {
			t.Errorf("ValidUsername(%q) = %v", name, got)
		}
	}
}

func mustHash(t *testing.T, pw string) string {
	t.Helper()
	h, err := HashPassword(context.Background(), pw)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// Review: buckets for ever-new keys grew without bound.
func TestLimiterBounded(t *testing.T) {
	c := newClock()
	l := newLimiter(2, time.Minute, c.Now)
	l.max = 3
	l.take("a")
	l.take("a")
	for _, k := range []string{"b", "c", "d"} {
		l.take(k)
	}
	if n := l.len(); n != 3 {
		t.Fatalf("%d buckets", n)
	}
	// "a", least recently used, was forgotten: it starts afresh.
	if ok, _ := l.take("a"); !ok {
		t.Error("evicted key still limited")
	}
	// "c", used since, was kept.
	l.take("c")
	if ok, _ := l.take("c"); ok {
		t.Error("kept key not limited")
	}
}

// Review: IPv6 clients pick a new address per attempt from their /64.
func TestAddrKey(t *testing.T) {
	for in, want := range map[string]string{
		"198.51.100.7":              "198.51.100.7",
		"2001:db8:1:2:aaaa::1":      "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff:ffff::9": "2001:db8:1:2::/64",
		"2001:db8:1:3::1":           "2001:db8:1:3::/64",
		"not-an-address":            "not-an-address",
	} {
		if got := addrKey(in); got != want {
			t.Errorf("addrKey(%q) = %q, want %q", in, got, want)
		}
	}
}

// Review: waiters for an Argon2 slot queued without limit or deadline.
func TestPasswordBusy(t *testing.T) {
	oldWait, oldMax := hashWait, maxHashWaiters
	defer func() { hashWait, maxHashWaiters = oldWait, oldMax }()
	// Hold every slot.
	for range cap(hashSlots) {
		hashSlots <- struct{}{}
	}
	defer func() {
		for range cap(hashSlots) {
			<-hashSlots
		}
	}()
	ctx := context.Background()
	hashWait = 20 * time.Millisecond
	if _, err := HashPassword(ctx, "pw"); !errors.Is(err, ErrBusy) {
		t.Errorf("after the wait: %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	hashWait = time.Minute
	if _, err := HashPassword(cctx, "pw"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	maxHashWaiters = 0
	start := time.Now()
	if _, _, err := VerifyPassword(ctx, "pw", mustHashUnlimited(t)); !errors.Is(err, ErrBusy) || time.Since(start) > time.Second {
		t.Errorf("too many waiters: %v after %v", err, time.Since(start))
	}
	if n := hashWaiters.Load(); n != 0 {
		t.Errorf("%d waiters left counted", n)
	}
}

// mustHashUnlimited is a valid hash made without a slot.
func mustHashUnlimited(t *testing.T) string {
	p := passwordParams
	salt := make([]byte, saltLen)
	return encodeArgon(p, salt, argon2.IDKey([]byte("pw"), salt, p.time, p.memory, p.threads, keyLen))
}
