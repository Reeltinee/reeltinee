package api

import (
	"context"
	"strings"
	"testing"
)

// TestConfigWokenReloads: what another server sharing the database
// changed (as configWoken hears it, from a wake or the minute's re-read)
// is in force here too: a source renamed or disabled, the playback
// settings, and a reload that finds nothing changed says nothing.
func TestConfigWokenReloads(t *testing.T) {
	e := newEnvWith(t, func(o *Options) { o.Playback = &Playback{MaxTranscodes: 4, MaxSessions: 16, MaxPerUser: 3} })
	_, admin := e.user("root", true)
	src := e.source(admin, "fakeguide", "antenna", map[string]any{"url": "http://192.0.2.1"})
	if l := e.svc.reg.get(src); l == nil || l.name != "antenna" {
		t.Fatalf("loaded %+v", l)
	}

	// Another server renames the source and changes the settings.
	e.exec(`UPDATE sources SET name = 'aerial', version = version + 1 WHERE id = ?`, src)
	e.exec(`INSERT INTO settings (key, value) VALUES ('playback', '{"max_sessions":5}')
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`)
	e.svc.configWoken(context.Background(), configSettings)
	if got := e.svc.pb.Limits().MaxSessions; got != 5 {
		t.Errorf("max sessions %d after the settings wake, want 5", got)
	}
	if l := e.svc.reg.get(src); l.name != "antenna" {
		t.Error("the settings wake reloaded the sources")
	}
	e.svc.configWoken(context.Background(), configSources)
	if l := e.svc.reg.get(src); l == nil || l.name != "aerial" {
		t.Fatalf("after the sources wake %+v", l)
	}
	if !strings.Contains(e.logs.String(), "playback settings changed on another server") {
		t.Error("the settings another server changed weren't logged")
	}

	// Nothing changed: nothing logged again.
	before := strings.Count(e.logs.String(), "changed on another server")
	e.svc.configWoken(context.Background(), "")
	if n := strings.Count(e.logs.String(), "changed on another server"); n != before {
		t.Errorf("a re-read with nothing changed logged %d more", n-before)
	}

	// Disabled there: gone here.
	e.exec(`UPDATE sources SET enabled = 0 WHERE id = ?`, src)
	e.svc.configWoken(context.Background(), "")
	if e.svc.reg.get(src) != nil {
		t.Error("a source disabled on another server still loaded")
	}
}
