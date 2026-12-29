package aiostreams

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEntryLimit(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "["+strings.Repeat("0,", 100000)+"0]")
	}))
	defer s.Close()
	_, err := (&client{http: s.Client()}).fetch(t.Context(), "catalog", s.URL, s.URL, limits{requestTimeout, maxBody})
	if err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("entry limit: %v", err)
	}
}
