package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Review: a streamed copy's ticket was rechecked only
// against the owned item's source, so removing the AIOStreams source its
// media came through left the ticket playing.
func TestStreamedCopyRecheckedAgainstItsOwnSource(t *testing.T) {
	x := newStreamedFixture(t)
	ref := source.Ref{Source: x.lib, Item: "martian"}
	body := map[string]any{"item": ref.String(), "start_ms": 0, "profile": "chrome"}
	w := x.do("POST", "/api/v1/playback", x.ann, body)
	expect(t, w, http.StatusCreated, "")
	body["version"] = streamedOnes(decode[Ticket](t, w))[0].ID
	w = x.do("POST", "/api/v1/playback", x.ann, body)
	expect(t, w, http.StatusCreated, "")
	tk := decode[Ticket](t, w)
	if !tk.Streamed {
		t.Fatalf("not a streamed copy: %+v", tk)
	}
	x.svc.recheck(context.Background(), true)
	if x.svc.plays.get(tk.ID) == nil {
		t.Fatal("recheck ended a ticket whose sources are all still there")
	}
	expect(t, x.do("DELETE", "/api/v1/admin/sources/"+x.aio, x.root, nil), http.StatusNoContent, "")
	x.svc.recheck(context.Background(), true)
	if x.svc.plays.get(tk.ID) != nil {
		t.Error("streamed-copy ticket kept after its AIOStreams source was removed")
	}
}
