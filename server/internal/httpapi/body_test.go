package httpapi

import (
	"bufio"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A body sent a byte at a time can't hold a handler (and its connection)
// past BodyTimeout: no sign-in is needed to send one to POST /auth/login.
func TestDecodeJSONBodyDeadline(t *testing.T) {
	old := BodyTimeout
	BodyTimeout = 200 * time.Millisecond
	t.Cleanup(func() { BodyTimeout = old })
	api := newServer(t) // through the server's own middleware (its writers' Unwrap)
	api.HandleFunc("POST /api/v1/x", func(w http.ResponseWriter, r *http.Request) {
		var v map[string]any
		if DecodeJSON(w, r, &v) {
			w.WriteHeader(http.StatusNoContent)
		}
	})
	srv := httptest.NewServer(api)
	defer srv.Close()
	c, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("POST /api/v1/x HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{")); err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatalf("no answer to a stalled body: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status %d", resp.StatusCode)
	}
}
