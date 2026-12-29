package xtream

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEntryLimit(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "["+strings.Repeat("0,", 500000)+"0]")
	}))
	defer s.Close()
	_, _, err := (&Xtream{http: s.Client()}).get(t.Context(), s.URL)
	if err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("entry limit: %v", err)
	}
}
