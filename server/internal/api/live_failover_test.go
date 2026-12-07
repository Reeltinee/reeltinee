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
