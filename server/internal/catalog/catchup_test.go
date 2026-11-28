package catalog

import (
	"context"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// A channel's archive length is indexed and read back, and a change to it
// alone rewrites the row.
func TestCatchupDaysIndexed(t *testing.T) {
	x := xtream("x")
	c, _ := setup(t, x)
	ctx := context.Background()
	x.set("", source.Catalog{Items: []source.Item{
		{ID: "c1", Kind: source.KindChannel, Title: "Archived", CatchupDays: 3},
		{ID: "c2", Kind: source.KindChannel, Title: "Live only"},
	}})
	mustIndex(t, c, x, View{})
	get := func(id string) Entry {
		t.Helper()
		e, err := c.Get(ctx, Access{Scopes: shared("x")}, ItemKey{SourceID: "x", ItemID: id})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	if d1, d2 := get("c1").CatchupDays, get("c2").CatchupDays; d1 != 3 || d2 != 0 {
		t.Errorf("catchup days %d, %d", d1, d2)
	}
	x.set("", source.Catalog{Items: []source.Item{
		{ID: "c1", Kind: source.KindChannel, Title: "Archived", CatchupDays: 7},
		{ID: "c2", Kind: source.KindChannel, Title: "Live only"},
	}})
	mustIndex(t, c, x, View{})
	if d := get("c1").CatchupDays; d != 7 {
		t.Errorf("catchup days after a change %d", d)
	}
	// The archive length is part of the row hash.
	r := buildRows(Scope{SourceID: "x"}, []source.Item{{ID: "c2", Kind: source.KindChannel, Title: "Live only"}},
		[]source.ItemKind{source.KindChannel}, 0)[0]
	withDays := *r
	withDays.catchup = 1
	if r.contentHash() == withDays.contentHash() {
		t.Error("the archive length isn't in the row hash")
	}
}
