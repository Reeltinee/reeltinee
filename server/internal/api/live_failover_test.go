//go:build unix

package api

import (
	"net/http"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// A channel whose source can't play it falls over to its backups, in
// order; one without backups is refused as before.
func TestLiveFailover(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	_, bob := f.user("bob", false)
	ant := f.playSource(admin, "faketuner", "antenna")
	tv := f.playSource(admin, "fakeplay", "tv")
	f.play(ann, source.Ref{Source: ant, Item: "live-1"}, remuxProfile)

	// No backups: the tuner is busy.
	busy := source.Ref{Source: ant, Item: "live-2"}
	w := f.do("POST", "/api/v1/playback", bob, map[string]any{"item": busy.String(), "profile": remuxProfile})
	expect(t, w, http.StatusServiceUnavailable, "busy")

	// A backup on another source plays instead.
	f.exec(`INSERT INTO channel_backups (source_id, item_id, position, backup_source_id, backup_item_id) VALUES (?, 'live-2', 0, ?, 'live-1')`, ant, tv)
	b := f.play(bob, busy, remuxProfile)
	tk := f.svc.plays.get(b.ID)
	if tk == nil || tk.ref != (source.Ref{Source: tv, Item: "live-1"}) || !b.Live {
		t.Fatalf("failover ticket %+v", tk)
	}
}

// A kids profile's failover skips a backup outside its live categories: the
// backup is the admin's choice, but the kids rule still decides what plays.
func TestLiveFailoverKids(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)
	kidID, kid := f.user("kid", false)
	cats := []source.Category{{ID: "k", Kind: source.KindChannel, Name: "Kids TV"}, {ID: "n", Kind: source.KindChannel, Name: "News"}}
	setCatalog("antenna", "", source.Catalog{Categories: cats, Items: []source.Item{
		{ID: "live-1", Kind: source.KindChannel, Title: "Cartoons", Number: 1, Category: "k"},
		{ID: "live-2", Kind: source.KindChannel, Title: "Cartoons 2", Number: 2, Category: "k"},
	}})
	setCatalog("tv", "", source.Catalog{Categories: cats, Items: []source.Item{
		{ID: "live-1", Kind: source.KindChannel, Title: "Late News", Number: 1, Category: "n"},
	}})
	ant := f.playSource(admin, "faketuner", "antenna")
	tv := f.playSource(admin, "fakeplay", "tv")
	f.index()
	w := f.do("POST", "/api/v1/admin/groups", admin, map[string]any{"name": "kids",
		"policy": map[string]any{"kids": map[string]any{"max_age": 10, "allow_unrated": true, "live_categories": []string{"Kids TV"}}}})
	expect(t, w, http.StatusCreated, "")
	expect(t, f.do("PUT", "/api/v1/admin/groups/"+decode[Group](t, w).ID+"/members/"+kidID, admin, nil), http.StatusOK, "")

	f.play(ann, source.Ref{Source: ant, Item: "live-1"}, remuxProfile) // the tuner is now busy
	f.exec(`INSERT INTO channel_backups (source_id, item_id, position, backup_source_id, backup_item_id) VALUES (?, 'live-2', 0, ?, 'live-1')`, ant, tv)
	busy := source.Ref{Source: ant, Item: "live-2"}
	expect(t, f.do("POST", "/api/v1/playback", kid, map[string]any{"item": busy.String(), "profile": remuxProfile}),
		http.StatusServiceUnavailable, "busy")
	// An adult still falls over to it.
	if b := f.play(admin, busy, remuxProfile); f.svc.plays.get(b.ID).ref != (source.Ref{Source: tv, Item: "live-1"}) {
		t.Fatal("no failover for an adult")
	}
}
