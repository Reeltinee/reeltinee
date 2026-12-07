// Package catalog is Reeltinee's index of every source's channels, films and
// series, kept in SQLite so lists, search and home rows never wait on a
// source.
//
// A shared source is indexed once, as view "". A per-user source is indexed
// once per view: a set of users whose whole policy on that source matches
// (ViewKey). A view is a saving, never a permission: callers decide which
// (source, view) scopes a person may read and pass them to every query, and
// item details and playback still go to the source as the person.
//
// The Indexer side (Index, Scheduler) writes; the query side (List, Get,
// Search, Categories) reads the store's read pool only.
package catalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
)

// Catalog is the index over a store.
type Catalog struct {
	st  *store.Store
	log *slog.Logger
	// now is the clock, replaceable in tests.
	now func() time.Time
	// write serializes the read-compute-write step of every index run, so
	// dedup groups are computed from the state they are written over.
	write sync.Mutex
}

// New returns the catalog over st. log may be nil.
func New(st *store.Store, log *slog.Logger) *Catalog {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Catalog{st: st, log: log, now: time.Now}
}

// View is one view of a source to index: its key and a representative
// viewer whose account the source is listed as. A shared source has the
// single view {Key: ""}.
type View struct {
	Key    string
	Viewer source.Viewer
}

// Scope is a (source, view) slice a caller may read.
type Scope struct {
	SourceID string
	ViewKey  string
}

// ItemKey names one indexed copy of an item.
type ItemKey struct {
	SourceID string
	ViewKey  string
	ItemID   string
}

// Ref is the item's API reference (views are an index detail).
func (k ItemKey) Ref() source.Ref { return source.Ref{Source: k.SourceID, Item: k.ItemID} }

// Scope is the slice the copy belongs to.
func (k ItemKey) Scope() Scope { return Scope{k.SourceID, k.ViewKey} }

// Entry is an indexed item as queries return it.
type Entry struct {
	Key ItemKey
	source.Item
	// IndexedAt is when this row was last written.
	IndexedAt time.Time
	// AlsoIn lists the other copies of this film or series in the caller's
	// scopes, in preference order.
	AlsoIn []ItemKey
}

// Access is who a query is for.
type Access struct {
	// Scopes are the (source, view) slices the caller may read; nothing
	// outside them is returned, not even in AlsoIn.
	Scopes []Scope
	// Prefer lists source kinds ("jellyfin", "xtream", ...), most preferred
	// first, to choose which copy of a film is listed. Kinds not listed come
	// after, library sources (per-user ones, and shared ones that are
	// source.Library, such as Plex) before IPTV. Nil means just that:
	// library sources over IPTV.
	Prefer []string
	// Progress are copies the person has progress in; such a copy wins over
	// every preference, for them.
	Progress []source.Ref
	// Kids, if set, is a kids profile: queries leave out the films and
	// series it forbids by age rating, and the channels outside its live
	// categories (see Restriction). Nil restricts nothing.
	Kids *Restriction
}

// Errors queries return.
var (
	// ErrNotFound: no such item in the caller's scopes.
	ErrNotFound = errors.New("catalog: not found")
	// ErrBadCursor: the cursor is malformed or was made for another sort.
	ErrBadCursor = errors.New("catalog: bad cursor")
)

// ViewKey returns the view key for a per-user source's policy: a hash of
// its canonical JSON (object keys sorted, no insignificant space), so users
// share a view exactly when their whole policies are equal. policy must
// marshal to JSON; ViewKey panics otherwise, as that is a programming error.
func ViewKey(policy any) string {
	b, err := json.Marshal(policy)
	if err != nil {
		panic("catalog.ViewKey: " + err.Error())
	}
	// Round-trip through generic values so struct field order doesn't
	// matter and numbers keep their exact text.
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		panic("catalog.ViewKey: " + err.Error())
	}
	b, err = json.Marshal(v)
	if err != nil {
		panic("catalog.ViewKey: " + err.Error())
	}
	sum := sha256.Sum256(b)
	return "v" + hex.EncodeToString(sum[:16])
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func fromUnix(s int64) time.Time {
	if s == 0 {
		return time.Time{}
	}
	return time.Unix(s, 0).UTC()
}
