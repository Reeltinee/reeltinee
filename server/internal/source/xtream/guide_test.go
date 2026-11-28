package xtream

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testGuide = `<?xml version="1.0" encoding="UTF-8"?>
<tv>
  <channel id="news.uk"><display-name>News</display-name></channel>
  <programme start="20261106100000 +0000" stop="20261106110000 +0000" channel="news.uk">
    <title>Morning</title><desc>The news.</desc><category>News</category>
  </programme>
  <programme start="20261106110000 +0000" stop="20261106120000 +0000" channel="news.uk">
    <title>Noon</title>
  </programme>
  <programme start="20261106130000 +0000" stop="20261106120000 +0000" channel="news.uk">
    <title>Backwards</title>
  </programme>
</tv>`

func TestGuide(t *testing.T) {
	var calls atomic.Int32
	var gotPath, gotUser string
	src := newTestSource(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		gotPath, gotUser = r.URL.Path, r.URL.Query().Get("username")
		// Served gzipped without saying so, as some providers do.
		var b bytes.Buffer
		gz := gzip.NewWriter(&b)
		gz.Write([]byte(testGuide))
		gz.Close()
		w.Write(b.Bytes())
	}), "")
	from := time.Date(2026, 11, 6, 10, 30, 0, 0, time.UTC)
	progs, err := src.Guide(ctx, viewer, from, from.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/xmltv.php" || gotUser != "alice" {
		t.Errorf("fetched %s as %q", gotPath, gotUser)
	}
	if len(progs) != 2 || progs[0].Title != "Morning" || progs[0].EPGID != "news.uk" || progs[1].Title != "Noon" ||
		progs[0].Description != "The news." || len(progs[0].Categories) != 1 {
		t.Fatalf("programmes %+v", progs)
	}
	// Only the window's programs are kept from the parse; the source
	// keeps no copy of its own (the API caches the guide).
	progs, err = src.Guide(ctx, viewer, from.Add(45*time.Minute), from.Add(50*time.Minute))
	if err != nil || len(progs) != 1 || progs[0].Title != "Noon" {
		t.Fatalf("%v %+v", err, progs)
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("%d fetches, want 2", n)
	}
}

func TestGuideErrorsHideCredentials(t *testing.T) {
	src := newTestSource(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("<tv><programme start=\"x\"><title>unclosed"))
	}), "")
	_, err := src.Guide(ctx, viewer, time.Now(), time.Now().Add(time.Hour))
	if err == nil {
		t.Fatal("no error for a broken guide")
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("error carries the password: %v", err)
	}
	down := newTestSource(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}), "")
	if _, err := down.Guide(ctx, viewer, time.Now(), time.Now().Add(time.Hour)); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("missing export: %v", err)
	}
}
