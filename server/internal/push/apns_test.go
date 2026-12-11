package push

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const token = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef" // fake device token, hex like a real one

// fakeAPNs answers as APNs does and keeps what it was sent.
type fakeAPNs struct {
	mu      sync.Mutex
	pub     *ecdsa.PublicKey
	got     []*http.Request
	bodies  []map[string]any
	answers []struct {
		status int
		reason string
	}
}

func (f *fakeAPNs) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var b map[string]any
	json.NewDecoder(r.Body).Decode(&b)
	f.got = append(f.got, r)
	f.bodies = append(f.bodies, b)
	auth := strings.TrimPrefix(r.Header.Get("authorization"), "bearer ")
	if !verify(f.pub, auth) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"reason":"InvalidProviderToken"}`))
		return
	}
	if len(f.answers) > 0 {
		a := f.answers[0]
		f.answers = f.answers[1:]
		w.WriteHeader(a.status)
		w.Write([]byte(`{"reason":"` + a.reason + `"}`))
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (f *fakeAPNs) answer(status int, reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers = append(f.answers, struct {
		status int
		reason string
	}{status, reason})
}

func newTest(t *testing.T) (*Client, *fakeAPNs, *time.Time) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	kf := filepath.Join(t.TempDir(), "AuthKey.p8")
	if err := os.WriteFile(kf, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	f := &fakeAPNs{pub: &key.PublicKey}
	srv := httptest.NewUnstartedServer(f)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	now := time.Unix(1_800_000_000, 0)
	c, err := New(Options{KeyFile: kf, KeyID: "KEY123", TeamID: "TEAM456", Topic: "io.example.app", HTTP: srv.Client(),
		Now: func() time.Time { return now }, ProductionURL: srv.URL + "/prod", SandboxURL: srv.URL + "/sandbox"})
	if err != nil {
		t.Fatal(err)
	}
	return c, f, &now
}

func TestSend(t *testing.T) {
	c, f, now := newTest(t)
	badge := 3
	err := c.Send(context.Background(), strings.ToUpper(token), false, Message{Title: "Your recording finished", Body: "Jeopardy!",
		Badge: &badge, Thread: "recording", CollapseID: "n1", Data: map[string]string{"ref": "abc", "aps": "ignored"}})
	if err != nil {
		t.Fatal(err)
	}
	r := f.got[0]
	if r.URL.Path != "/prod/3/device/"+token || r.ProtoMajor != 2 {
		t.Errorf("sent to %s over HTTP/%d", r.URL.Path, r.ProtoMajor)
	}
	for h, want := range map[string]string{"apns-topic": "io.example.app", "apns-push-type": "alert", "apns-priority": "10", "apns-collapse-id": "n1"} {
		if got := r.Header.Get(h); got != want {
			t.Errorf("%s = %q, want %q", h, got, want)
		}
	}
	aps := f.bodies[0]["aps"].(map[string]any)
	alert := aps["alert"].(map[string]any)
	if alert["title"] != "Your recording finished" || alert["body"] != "Jeopardy!" || aps["badge"] != 3.0 || aps["thread-id"] != "recording" || f.bodies[0]["ref"] != "abc" {
		t.Errorf("payload %v", f.bodies[0])
	}

	// The provider token names the key and the team, and is reused until it ages.
	jwt := strings.TrimPrefix(r.Header.Get("authorization"), "bearer ")
	parts := strings.Split(jwt, ".")
	h, _ := base64.RawURLEncoding.DecodeString(parts[0])
	cl, _ := base64.RawURLEncoding.DecodeString(parts[1])
	if string(h) != `{"alg":"ES256","kid":"KEY123"}` || string(cl) != `{"iat":1800000000,"iss":"TEAM456"}` {
		t.Errorf("token %s %s", h, cl)
	}
	c.Send(context.Background(), token, true, Message{Title: "x"})
	if f.got[1].URL.Path != "/sandbox/3/device/"+token || f.got[1].Header.Get("authorization") != r.Header.Get("authorization") {
		t.Error("sandbox send or token reuse")
	}
	*now = now.Add(tokenAge)
	c.Send(context.Background(), token, false, Message{Title: "x"})
	if f.got[2].Header.Get("authorization") == r.Header.Get("authorization") {
		t.Error("token not renewed after tokenAge")
	}
}

func TestSendAnswers(t *testing.T) {
	c, f, _ := newTest(t)
	ctx := context.Background()
	for _, a := range []struct {
		status int
		reason string
	}{{410, "Unregistered"}, {400, "BadDeviceToken"}, {400, "DeviceTokenNotForTopic"}} {
		f.answer(a.status, a.reason)
		if err := c.Send(ctx, token, false, Message{}); !errors.Is(err, ErrGone) {
			t.Errorf("%d %s: %v", a.status, a.reason, err)
		}
	}
	f.answer(400, "PayloadTooLarge")
	if err := c.Send(ctx, token, false, Message{}); err == nil || errors.Is(err, ErrGone) || !strings.Contains(err.Error(), "PayloadTooLarge") {
		t.Errorf("other error: %v", err)
	}
	// An expired provider token is made again once.
	f.answer(403, "ExpiredProviderToken")
	n := len(f.got)
	if err := c.Send(ctx, token, false, Message{}); err != nil || len(f.got) != n+2 {
		t.Errorf("expired token retry: %v, %d sends", err, len(f.got)-n)
	}
	// A token that isn't hex is never sent.
	n = len(f.got)
	if err := c.Send(ctx, "../../x", false, Message{}); !errors.Is(err, ErrGone) || len(f.got) != n {
		t.Errorf("bad token: %v", err)
	}
}

func TestNew(t *testing.T) {
	if _, err := New(Options{KeyFile: "x"}); err == nil {
		t.Error("missing fields accepted")
	}
	bad := filepath.Join(t.TempDir(), "k.p8")
	os.WriteFile(bad, []byte("not a key"), 0o600)
	if _, err := New(Options{KeyFile: bad, KeyID: "k", TeamID: "t", Topic: "x"}); err == nil {
		t.Error("bad key accepted")
	}
}
