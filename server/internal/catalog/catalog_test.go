package catalog

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

// fakeSource is a source whose catalog tests set per view (by the viewer's
// account; "" for a shared source).
type fakeSource struct {
	id, kind string
	identity source.Identity
	caps     []source.Capability

	mu       sync.Mutex
	catalogs map[string]source.Catalog
	err      error
	calls    int
	// block, if set, is received from before List answers.
	block chan struct{}
	// inList counts List calls in progress, and maxInList the most at once,
	// across every source sharing the counter.
	counter *concurrency
}

type concurrency struct {
	mu       sync.Mutex
	now, max int
}

func (c *concurrency) enter() {
	c.mu.Lock()
	c.now++
	c.max = max(c.max, c.now)
	c.mu.Unlock()
}

func (c *concurrency) leave() {
	c.mu.Lock()
	c.now--
	c.mu.Unlock()
}

func (f *fakeSource) ID() string                        { return f.id }
func (f *fakeSource) Kind() string                      { return f.kind }
func (f *fakeSource) Identity() source.Identity         { return f.identity }
func (f *fakeSource) Capabilities() []source.Capability { return f.caps }
func (f *fakeSource) set(account string, c source.Catalog) {
	f.mu.Lock()
	f.catalogs[account] = c
	f.mu.Unlock()
}
func (f *fakeSource) fail(err error) { f.mu.Lock(); f.err = err; f.mu.Unlock() }

func (f *fakeSource) List(ctx context.Context, v source.Viewer, kinds []source.ItemKind) (source.Catalog, error) {
	if f.counter != nil {
		f.counter.enter()
		defer f.counter.leave()
	}
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return source.Catalog{}, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return source.Catalog{}, f.err
	}
	c := f.catalogs[v.Account]
	var out source.Catalog
	for _, ct := range c.Categories {
		if slices.Contains(kinds, ct.Kind) {
			out.Categories = append(out.Categories, ct)
		}
	}
	for _, it := range c.Items {
		if slices.Contains(kinds, it.Kind) {
			out.Items = append(out.Items, it)
		}
	}
	return out, nil
}

func (f *fakeSource) Calls() int { f.mu.Lock(); defer f.mu.Unlock(); return f.calls }

// xtream is a shared IPTV-like source; jellyfin a per-user library-like one.
func xtream(id string) *fakeSource {
	return &fakeSource{id: id, kind: "xtream", identity: source.Shared,
		caps: []source.Capability{source.Live, source.Movies, source.Series, source.Play}, catalogs: map[string]source.Catalog{}}
}

func jellyfin(id string) *fakeSource {
	return &fakeSource{id: id, kind: "jellyfin", identity: source.PerUser,
		caps: []source.Capability{source.Movies, source.Series, source.Play}, catalogs: map[string]source.Catalog{}}
}

// setup opens a fresh store and catalog and registers the sources.
func setup(t testing.TB, srcs ...*fakeSource) (*Catalog, *store.Store) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, storetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for _, s := range srcs {
		addSource(t, st, s)
	}
	return New(st, nil), st
}

func addSource(t testing.TB, st *store.Store, s *fakeSource) {
	t.Helper()
	if _, err := st.W.Exec(`INSERT INTO sources (id, kind, name) VALUES (?, ?, ?)`, s.id, s.kind, s.id); err != nil {
		t.Fatal(err)
	}
}

func movie(id, title string, year int, ids ...string) source.Item {
	it := source.Item{ID: id, Kind: source.KindMovie, Title: title, Year: year}
	if len(ids) > 0 {
		it.ProviderIDs = source.ProviderIDs{}
		for i := 0; i+1 < len(ids); i += 2 {
			it.ProviderIDs[ids[i]] = ids[i+1]
		}
	}
	return it
}

func mustIndex(t testing.TB, c *Catalog, s source.Source, views ...View) {
	t.Helper()
	if err := c.Index(context.Background(), s, views); err != nil {
		t.Fatal(err)
	}
}

// listAll pages through a list and returns every entry.
func listAll(t testing.TB, c *Catalog, kind source.ItemKind, o ListOptions) []Entry {
	t.Helper()
	var all []Entry
	for range 10000 {
		p, err := c.List(context.Background(), kind, o)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, p.Items...)
		if p.Next == "" {
			return all
		}
		o.Cursor = p.Next
	}
	t.Fatal("paging never ended")
	return nil
}

func ids(es []Entry) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.Key.SourceID + "/" + e.Key.ItemID
	}
	return out
}

func shared(ids ...string) []Scope {
	out := make([]Scope, len(ids))
	for i, id := range ids {
		out[i] = Scope{SourceID: id}
	}
	return out
}

var errBoom = errors.New("boom")

func TestViewKey(t *testing.T) {
	type policy struct {
		Libraries []string `json:"libraries"`
		MaxRating string   `json:"max_rating"`
	}
	a := ViewKey(policy{[]string{"films"}, "PG-13"})
	b := ViewKey(map[string]any{"max_rating": "PG-13", "libraries": []string{"films"}})
	if a != b {
		t.Errorf("same policy, different keys: %s %s", a, b)
	}
	if c := ViewKey(policy{[]string{"films"}, "R"}); c == a {
		t.Error("different policies share a key")
	}
	if a == "" || ViewKey(nil) == "" {
		t.Error("a per-user view key is empty, like a shared source's")
	}
}
