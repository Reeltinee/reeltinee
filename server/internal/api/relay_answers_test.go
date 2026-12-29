package api

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

const namesAnother = "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXTINF:4,\nhttp://other.example/seg1.ts\n#EXT-X-ENDLIST\n"

// answer is one GET (or method) of u, with FFmpeg's Range.
func answer(t *testing.T, method, u string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, u, nil)
	req.Header.Set("Range", "bytes=0-")
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(b)
}

// Of an answer that isn't a 2xx FFmpeg gets no body and no redirect: an
// error's status, and a 502 for anything else, whichever way the token
// reads and whether the stream itself or a playlist's child answered.
func TestRelayPassesOnlyMedia(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/list.m3u8" {
			io.WriteString(w, "#EXTM3U\n#EXTINF:4,\n/x/"+r.URL.RawQuery+"\n")
			return
		}
		code := 0
		for _, c := range r.URL.Path[len("/x/"):] {
			code = code*10 + int(c-'0')
		}
		w.Header().Set("Content-Type", "video/mp2t")
		if code == http.StatusRequestedRangeNotSatisfiable {
			w.Header().Set("Content-Range", "bytes */10")
		}
		w.WriteHeader(code)
		io.WriteString(w, namesAnother)
	}))
	defer up.Close()
	r, err := NewRelay(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for code, want := range map[string]int{
		"300": 502, "301": 502, "302": 502, "303": 502, "304": 502, "305": 502, "307": 502, "308": 502, "399": 502,
		"600": 502, "999": 502, "400": 400, "404": 404, "416": 416, "429": 429, "500": 500, "503": 503, "599": 599,
	} {
		check := func(how, u string) {
			t.Helper()
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				resp, body := answer(t, method, u)
				if resp.StatusCode != want || body != "" || resp.Header.Get("Location") != "" {
					t.Errorf("%s %s, upstream %s: %d %q, want %d and no body", how, method, code, resp.StatusCode, body, want)
				}
				if code == "416" && resp.Header.Get("Content-Range") != "bytes */10" {
					t.Errorf("%s %s: 416 without its Content-Range", how, method)
				}
			}
		}
		s := source.Stream{URL: up.URL + "/x/" + code}
		plain, _, _, _ := r.add("src", http.DefaultClient, s)
		check("plain", plain.URL)
		held, token, _, _ := r.add("src", http.DefaultClient, s)
		r.hold(token)
		check("held", held.URL)
		s.Live = true
		live, _, _, _ := r.add("src", http.DefaultClient, s)
		check("live", live.URL)

		list, _, _, _ := r.add("src", http.DefaultClient, source.Stream{URL: up.URL + "/list.m3u8?" + code})
		_, body := answer(t, http.MethodGet, list.URL)
		check("child", strings.TrimSpace(body[strings.LastIndex(body, "http://"):]))
	}
	// In pieces, an upstream error is a 502 whatever it was.
	pieces, _, _, _ := r.addChunked("src", http.DefaultClient, source.Stream{URL: up.URL + "/x/302"})
	if resp, body := answer(t, http.MethodGet, pieces.URL); resp.StatusCode != 502 || body != "" {
		t.Errorf("in pieces: %d %q", resp.StatusCode, body)
	}
}

// A playlist that comes in answer to a thumbnail's bounded read is
// rewritten like any other, however it is typed.
func TestRelayChunkedPlaylistRewritten(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/named.mkv" {
			http.Redirect(w, r, "/real.m3u8", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "video/x-matroska")
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(namesAnother))
	}))
	defer up.Close()
	r, err := NewRelay(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for _, p := range []string{"/film.mkv", "/named.mkv"} {
		st, _, _, _ := r.addChunked("src", http.DefaultClient, source.Stream{URL: up.URL + p})
		_, body := answer(t, http.MethodGet, st.URL)
		if strings.Contains(body, "other.example") || !strings.Contains(body, r.base+relayPrefix) {
			t.Errorf("%s: not rewritten:\n%s", p, body)
		}
	}
}

// A request for another host, which FFmpeg sends the relay as its proxy
// (Relay.Env), is refused, even on a path the relay would answer; one for
// the relay itself, in the same form, is answered.
func TestRelayRefusesOtherHosts(t *testing.T) {
	body := testBody(1000)
	a := newArchive(t, body, "video/mp2t")
	var logs bytes.Buffer
	r, err := NewRelay(slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	st, token, _, _ := r.add("src", http.DefaultClient, source.Stream{URL: a.srv.URL + "/x.ts"})

	env := map[string]string{}
	for _, kv := range r.Env() {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	if v, ok := env["no_proxy"]; !ok || v != "" {
		t.Errorf("no_proxy %q, set %v: the server's own would apply", v, ok)
	}
	proxy, err := url.Parse(env["http_proxy"])
	if err != nil {
		t.Fatal(err)
	}
	// Go's client never proxies loopback by the environment; this one always does.
	c := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	path := strings.TrimPrefix(st.URL, r.base)
	for u, want := range map[string]int{
		st.URL:                             http.StatusOK,
		"http://other.example" + path:      http.StatusForbidden,
		"http://169.254.169.254/latest":    http.StatusForbidden,
		"http://127.0.0.1:1" + path:        http.StatusForbidden,
		a.srv.URL + "/x.ts":                http.StatusForbidden,
		r.base + relayPrefix + token + "/": http.StatusNotFound,
	} {
		resp, err := c.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != want || want == http.StatusOK && !bytes.Equal(got, body) || want == http.StatusForbidden && len(got) != 0 {
			t.Errorf("%s: %d, %d bytes, want %d", u, resp.StatusCode, len(got), want)
		}
	}
	if a.opens.Load() != 1 {
		t.Errorf("the upstream was asked %d times, want once", a.opens.Load())
	}
	r.Close()
	if s := logs.String(); !strings.Contains(s, "other.example") || strings.Contains(s, token) {
		t.Errorf("log: %s", s)
	}
}

// rebinding resolves names from m; a name in later resolves to that
// address from its second lookup on.
type rebinding struct {
	mu       sync.Mutex
	m, later map[string]string
	asked    map[string]int
}

func (r *rebinding) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked[host]++
	a := r.m[host]
	if l := r.later[host]; l != "" && r.asked[host] > 1 {
		a = l
	}
	if a == "" {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return []netip.Addr{netip.MustParseAddr(a)}, nil
}

// Through a source's own stream client, a stream on an unusual port plays,
// redirects within what the source may reach are followed, and a redirect
// or a playlist's URL to an address it may not reach is a 502, by address,
// by name, and by a name that changes between the check and the connection.
func TestRelayFollowsOnlyWhereTheSourceMay(t *testing.T) {
	media := testBody(5000)
	var inside atomic.Int32
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		inside.Add(1)
		w.Write(media)
	}))
	defer private.Close()
	_, insidePort, _ := net.SplitHostPort(private.Listener.Addr().String())

	var cdnPort string
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "video/mp2t")
		w.Write(media)
	}))
	defer cdn.Close()
	_, cdnPort, _ = net.SplitHostPort(cdn.Listener.Addr().String())

	targets := map[string]string{
		"address":  "http://127.0.0.1:" + insidePort + "/x.ts",
		"mapped":   "http://[::ffff:127.0.0.1]:" + insidePort + "/x.ts",
		"lan":      "http://192.168.1.20:" + insidePort + "/x.ts",
		"metadata": "http://169.254.169.254/latest",
		"name":     "http://inside.example:" + insidePort + "/x.ts",
		"rebound":  "http://rebound.example:" + insidePort + "/x.ts",
		"file":     "file:///etc/hostname",
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind, what, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		switch kind {
		case "to":
			w.Header().Set("Location", targets[what])
			w.WriteHeader(http.StatusFound)
		case "list":
			io.WriteString(w, "#EXTM3U\n#EXTINF:4,\n"+targets[what]+"\n")
		case "cdn", "channel.m3u8": // some providers redirect a .m3u8 to plain MPEG-TS
			http.Redirect(w, r, "http://cdn.example:"+cdnPort+"/live", http.StatusFound)
		default:
			w.Header().Set("Content-Type", "video/mp2t")
			w.Write(media)
		}
	}))
	defer up.Close()
	_, port, _ := net.SplitHostPort(up.Listener.Addr().String())

	res := &rebinding{asked: map[string]int{},
		m: map[string]string{"provider.example": "127.0.0.1", "cdn.example": "127.0.0.1",
			"inside.example": "127.0.0.1", "rebound.example": "8.8.8.8"},
		later: map[string]string{"rebound.example": "127.0.0.1"}}
	// Loopback stands in for the internet here, so the provider's and the
	// CDN's names are allow-listed; nothing else is.
	base := "http://provider.example:" + port
	_, n, err := (&Service{res: res}).build("m3u", "s1", "s1", `{"url":"`+base+`/list.m3u"}`,
		[]string{"provider.example:" + port, "cdn.example:" + cdnPort})
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewRelay(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	read := func(p string) (int, string) {
		t.Helper()
		st, _, _, err := r.add("s1", n.streams(), source.Stream{URL: base + p})
		if err != nil {
			t.Fatal(err)
		}
		resp, body := answer(t, http.MethodGet, st.URL)
		return resp.StatusCode, body
	}
	for _, p := range []string{"/x.ts", "/cdn", "/channel.m3u8"} {
		if status, body := read(p); status != http.StatusOK || body != string(media) {
			t.Errorf("%s: %d, %d bytes, want the stream", p, status, len(body))
		}
	}
	for what := range targets {
		res.mu.Lock()
		clear(res.asked)
		res.mu.Unlock()
		if status, body := read("/to/" + what); status != http.StatusBadGateway || body != "" {
			t.Errorf("redirect to %s: %d %q, want 502", what, status, body)
		}
		res.mu.Lock()
		clear(res.asked)
		if what == "rebound" {
			res.asked["rebound.example"] = 1 // a child's name is looked up once, at the connection
		}
		res.mu.Unlock()
		_, list := read("/list/" + what)
		child := strings.TrimSpace(list[strings.LastIndex(list, "http://"):])
		want := http.StatusBadGateway
		if what == "file" {
			want = http.StatusNotFound
		}
		if !strings.HasPrefix(child, r.base) {
			t.Errorf("playlist naming %s: not rewritten: %q", what, child)
		} else if resp, _ := answer(t, http.MethodGet, child); resp.StatusCode != want {
			t.Errorf("playlist naming %s: %d, want %d", what, resp.StatusCode, want)
		}
	}
	if got := inside.Load(); got != 0 {
		t.Errorf("%d requests reached the private server", got)
	}
}

// closingWriter closes a held read in the middle of its reader's write.
type closingWriter struct {
	discardResponse
	h *heldRead
}

func (w closingWriter) Write(b []byte) (int, error) {
	w.h.close()
	return len(b), nil
}

// A held read dropped (a session ended, a retarget) while its second reader
// is being written to ends there; its lock is free afterwards.
func TestRelayHeldReadClosedDuringAWrite(t *testing.T) {
	h := &heldRead{status: http.StatusOK, header: http.Header{}, cancel: func() {}, buf: testBody(1000)}
	h.cond = sync.NewCond(&h.mu)
	dropped := 0
	h.serve(closingWriter{discardResponse{h: http.Header{}}, h}, context.Background(), true, func() { dropped++ })
	if !h.mu.TryLock() {
		t.Fatal("the read's lock is still held")
	}
	h.mu.Unlock()
	if dropped != 1 {
		t.Errorf("dropped %d times, want once", dropped)
	}
}

// A stream whose .m3u8 address redirects to MPEG-TS, checked before its
// probe (checkStart), is read on that one connection.
func TestRelayHeldReadBehindAPlaylistName(t *testing.T) {
	body := testBody(20000)
	a := newArchive(t, body, "video/mp2t")
	up := httptest.NewServer(http.RedirectHandler(a.srv.URL+"/x.ts", http.StatusFound))
	defer up.Close()
	r, u, token, _ := newHoldRelay(t, up.URL+"/archive.m3u8", false)
	if c := r.checkStart(t.Context(), token); c.status != http.StatusOK {
		t.Fatalf("status %d", c.status)
	}
	if got := get(t, u, "bytes=0-", -1); !bytes.Equal(got, body) || a.opens.Load() != 1 {
		t.Errorf("read %d bytes on %d connections, want %d on one", len(got), a.opens.Load(), len(body))
	}
}
