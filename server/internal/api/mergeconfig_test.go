package api

import (
	"reflect"
	"testing"
)

func TestMergeConfig(t *testing.T) {
	prev := map[string]any{
		"url":        "http://u:pw@tv.example/get.php",
		"password":   "s3cret",
		"user_agent": "VLC",
		"epg_url":    "http://tv.example/xmltv",
		"opts":       map[string]any{"a": 1.0, "token": "t0k"},
	}
	cases := []struct {
		name    string
		next    map[string]any
		want    map[string]any
		carried bool
	}{
		{"a setting left out is kept", map[string]any{"user_agent": "Kodi"},
			map[string]any{"url": prev["url"], "password": "s3cret", "user_agent": "Kodi", "epg_url": prev["epg_url"],
				"opts": prev["opts"]}, true},
		{"null removes", map[string]any{"user_agent": nil, "epg_url": nil, "password": nil, "opts": nil, "url": "http://other.example/"},
			map[string]any{"url": "http://other.example/"}, false},
		{"redacted keeps, nested too", map[string]any{"url": "http://tv.example/get.php", "password": Redacted,
			"opts": map[string]any{"a": 2.0, "token": Redacted, "b": true}},
			map[string]any{"url": "http://tv.example/get.php", "password": "s3cret", "user_agent": "VLC", "epg_url": prev["epg_url"],
				"opts": map[string]any{"a": 2.0, "token": "t0k", "b": true}}, true},
		{"an empty secret is cleared", map[string]any{"password": "", "opts": map[string]any{"token": ""}, "url": "http://tv.example/x"},
			map[string]any{"url": "http://tv.example/x", "password": "", "user_agent": "VLC", "epg_url": prev["epg_url"],
				"opts": map[string]any{"a": 1.0, "token": ""}}, false},
	}
	for _, c := range cases {
		got, carried := mergeConfig(prev, c.next)
		if !reflect.DeepEqual(got, c.want) || carried != c.carried {
			t.Errorf("%s:\n got %v, carried %v\nwant %v, carried %v", c.name, got, carried, c.want, c.carried)
		}
	}
}
