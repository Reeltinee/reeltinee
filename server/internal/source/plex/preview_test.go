package plex

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// The browse preview: a show's clearLogo, studio and
// season count.
func TestDetailPreviewFields(t *testing.T) {
	s, _, srv := newTest(t)
	var m metadata
	if err := json.Unmarshal([]byte(`{"ratingKey":"201","type":"show","title":"The Wire","studio":" HBO ",
		"childCount":5,"Image":[{"type":"coverPoster","url":"/library/metadata/201/thumb/1"},
		{"type":"clearLogo","url":"/library/metadata/201/clearLogo/1730000201"}]}`), &m); err != nil {
		t.Fatal(err)
	}
	d := s.c.mapDetail(m)
	if !strings.HasPrefix(d.Logo, srv.URL+"/photo/:/transcode?") ||
		!strings.Contains(d.Logo, "url=%2Flibrary%2Fmetadata%2F201%2FclearLogo%2F1730000201") ||
		!strings.HasSuffix(d.Logo, "&format=png") || strings.Contains(d.Logo, testToken) {
		t.Errorf("logo %q", d.Logo)
	}
	if d.Network != "HBO" || d.SeasonCount != 5 || d.EndYear != 0 {
		t.Errorf("show %+v", d)
	}

	// A logo off the server is dropped; a film has no season count.
	m.Type = "movie"
	m.Image[1].URL = "https://elsewhere.example/logo.png"
	if d := s.c.mapDetail(m); d.Logo != "" || d.SeasonCount != 0 {
		t.Errorf("movie %+v", d)
	}
}

// The season count is the numbered seasons, not childCount, which counts
// Specials too.
func TestDetailSeasonCount(t *testing.T) {
	s, _, _ := newTest(t)
	d, err := s.Detail(context.Background(), viewer, "200")
	if err != nil {
		t.Fatal(err)
	}
	if d.SeasonCount != 1 || d.Network != "HBO" {
		t.Errorf("show %+v", d)
	}
}
