package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// LegacyPrefix is the settings' prefix before the server was renamed from
// Klieg to Reeltinee. The server still reads it for a while: remove after 0.30.
const LegacyPrefix = "KLIEG_"

// Prefix is the settings' prefix.
const Prefix = "REELTINEE_"

// Legacy says what AdoptLegacyEnv did, for the startup log.
type Legacy struct {
	// Adopted are the old names whose values the new names took.
	Adopted []string
	// Ignored are the old names set alongside a new name, which wins.
	Ignored []string
}

// AdoptLegacyEnv gives every KLIEG_* variable's value to its REELTINEE_*
// name when that name is not set, so a deployment made before the rename
// keeps working unchanged. A REELTINEE_* variable wins over its old name.
// It changes the process environment, so everything that reads variables
// later (the settings, agent tokens, source credentials) sees the new names.
func AdoptLegacyEnv() Legacy {
	return adopt(os.Environ(), os.LookupEnv, os.Setenv)
}

func adopt(environ []string, lookup func(string) (string, bool), set func(string, string) error) Legacy {
	var l Legacy
	for _, kv := range environ {
		name, value, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(name, LegacyPrefix) {
			continue
		}
		renamed := Prefix + strings.TrimPrefix(name, LegacyPrefix)
		if _, ok := lookup(renamed); ok {
			l.Ignored = append(l.Ignored, name)
			continue
		}
		if set(renamed, value) == nil {
			l.Adopted = append(l.Adopted, name)
		}
	}
	sort.Strings(l.Adopted)
	sort.Strings(l.Ignored)
	return l
}

// LegacyDatabase is the database's file name before the rename.
const LegacyDatabase = "klieg.db"

// AdoptLegacyDatabase renames the data directory's klieg.db to reeltinee.db,
// with its write-ahead log and shared-memory files, when only the old one is
// there. The server must not be running on it. It reports whether it moved.
func AdoptLegacyDatabase(dataDir string) (bool, error) {
	newPath := filepath.Join(dataDir, Database)
	oldPath := filepath.Join(dataDir, LegacyDatabase)
	if _, err := os.Stat(newPath); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if _, err := os.Stat(oldPath); err != nil {
		return false, nil
	}
	// The main file goes last: until it moves, a restart finds the old one
	// again and finishes the job.
	for _, suffix := range []string{"-wal", "-shm", ""} {
		err := os.Rename(oldPath+suffix, newPath+suffix)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	return true, nil
}
