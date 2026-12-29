package playback

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The fixtures' sync.sh writes a digest only when every file was hashed; when
// hashing or moving fails, it fails too and the client's copy is kept.
func TestFixtureSyncKeepsTheCopyWhenAStepFails(t *testing.T) {
	script := filepath.Join("testdata", "fixtures", "sync.sh")
	if _, err := os.Stat(script); err != nil {
		t.Skip("run without its source: ", err)
	}
	real, err := exec.LookPath("sha256sum")
	if err != nil {
		t.Skip("needs sha256sum")
	}
	realMove, err := exec.LookPath("mv")
	if err != nil {
		t.Skip("needs mv")
	}
	// The tools the script uses, with sha256sum and mv as each case has them.
	tools := func(sum, move string) string {
		dir := t.TempDir()
		for _, name := range []string{"sh", "dirname", "git", "mkdir", "mktemp", "rm", "cp", "find", "printf", "wc", "sort", "cut"} {
			if path, err := exec.LookPath(name); err == nil {
				if err := os.Symlink(path, filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
		}
		for name, body := range map[string]string{"sha256sum": sum, "mv": move + "\nexec " + realMove + ` "$@"`} {
			if body == "" {
				continue
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	works := `exec ` + real + ` "$@"`
	for _, c := range []struct {
		name, sum, move string
		ok, aside       bool // aside: the old copy stays in the working directory
	}{
		{name: "works", sum: works, ok: true},
		{name: "no sha256sum"},
		{name: "hashing the files fails", sum: `[ $# -eq 0 ] || exit 1; exec ` + real},
		{name: "a file is skipped", sum: `[ $# -eq 0 ] || shift; exec ` + real + ` "$@"`},
		{name: "hashing the list fails", sum: `[ $# -gt 0 ] || exit 1; exec ` + real + ` "$@"`},
		{name: "the new copy can't move in", sum: works, move: `case $1 in */new) exit 1;; esac`},
		{name: "nor the old one back", sum: works, move: `case $1 in */new|*/old) exit 1;; esac`, aside: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			client := t.TempDir()
			old := filepath.Join(client, "a b", "fixtures", "old")
			if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(old, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", script, client, filepath.Join("a b", "fixtures"))
			cmd.Env = append(os.Environ(), "PATH="+tools(c.sum, c.move))
			out, err := cmd.CombinedOutput()
			if (err == nil) != c.ok {
				t.Fatalf("sync.sh: %v\n%s", err, out)
			}
			if c.aside {
				kept, _ := filepath.Glob(filepath.Join(client, "a b", ".fixtures.*", "old"))
				if len(kept) != 1 || !strings.Contains(string(out), kept[0]) {
					t.Fatalf("old copy in %v, said %s", kept, out)
				}
				if _, err := os.Stat(filepath.Join(kept[0], "old")); err != nil {
					t.Error(err)
				}
				return
			}
			_, oldErr := os.Stat(old)
			source, _ := os.ReadFile(filepath.Join(filepath.Dir(old), "SOURCE"))
			if (oldErr != nil) != c.ok || strings.Contains(string(source), "content sha256 ") != c.ok {
				t.Errorf("old copy: %v, SOURCE %q", oldErr, source)
			}
			if left, _ := os.ReadDir(filepath.Join(client, "a b")); len(left) != 1 {
				t.Errorf("left behind: %v", left)
			}
		})
	}
}
