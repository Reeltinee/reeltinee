package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAdoptLegacyEnv(t *testing.T) {
	env := map[string]string{
		"KLIEG_LISTEN":        ":9090",
		"KLIEG_DATA_DIR":      "/old",
		"REELTINEE_DATA_DIR":  "/new",
		"KLIEG_AGENT_TOKEN_A": "secret",
		"PATH":                "/bin",
		"NOT_KLIEG_SOMETHING": "x",
	}
	var environ []string
	for k, v := range env {
		environ = append(environ, k+"="+v)
	}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	set := func(k, v string) error { env[k] = v; return nil }
	l := adopt(environ, lookup, set)
	if want := []string{"KLIEG_AGENT_TOKEN_A", "KLIEG_LISTEN"}; !slices.Equal(l.Adopted, want) {
		t.Errorf("adopted %v, want %v", l.Adopted, want)
	}
	if want := []string{"KLIEG_DATA_DIR"}; !slices.Equal(l.Ignored, want) {
		t.Errorf("ignored %v, want %v", l.Ignored, want)
	}
	if env["REELTINEE_LISTEN"] != ":9090" || env["REELTINEE_DATA_DIR"] != "/new" || env["REELTINEE_AGENT_TOKEN_A"] != "secret" {
		t.Errorf("environment after adopting: %v", env)
	}
	for k := range env {
		if strings.HasPrefix(k, "REELTINEE_SOMETHING") {
			t.Errorf("adopted %s from a name that only contains the old prefix", k)
		}
	}
}

func TestAdoptLegacyDatabase(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"klieg.db", "klieg.db-wal"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	moved, err := AdoptLegacyDatabase(dir)
	if err != nil || !moved {
		t.Fatalf("AdoptLegacyDatabase = %v, %v; want true, nil", moved, err)
	}
	for f, want := range map[string]string{"reeltinee.db": "klieg.db", "reeltinee.db-wal": "klieg.db-wal"} {
		if b, err := os.ReadFile(filepath.Join(dir, f)); err != nil || string(b) != want {
			t.Errorf("%s = %q, %v; want %q", f, b, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "klieg.db")); err == nil {
		t.Error("klieg.db is still there")
	}
	// A second run, or a directory with both, leaves things alone.
	os.WriteFile(filepath.Join(dir, "klieg.db"), []byte("stale"), 0o600)
	if moved, err := AdoptLegacyDatabase(dir); err != nil || moved {
		t.Errorf("with reeltinee.db there: %v, %v; want false, nil", moved, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "reeltinee.db")); string(b) != "klieg.db" {
		t.Errorf("reeltinee.db was replaced: %q", b)
	}
	if moved, err := AdoptLegacyDatabase(t.TempDir()); err != nil || moved {
		t.Errorf("empty directory: %v, %v; want false, nil", moved, err)
	}
}
