package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestGuideURLChangedMidFetch: a fetch still reading a guide's old address
// when an admin changes it doesn't install the old guide as fresh; the new
// address is fetched next time guides are due.
func TestGuideURLChangedMidFetch(t *testing.T) {
	e, admin, _, _ := lineupEnv(t)
	ctx := context.Background()
	now := time.Now().Truncate(time.Hour)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-time.After(20 * time.Second):
			t.Error("old address never released")
		}
		w.Write([]byte(xmltvAt(now)))
	}))
	defer old.Close()
	var newHits atomic.Int32
	cur := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		newHits.Add(1)
		w.Write([]byte(xmltvAt(now)))
	}))
	defer cur.Close()
	e.dns.set("guide.test", "127.0.0.1")
	w := e.do("POST", "/api/v1/admin/guide-sources", admin, map[string]any{"name": "Alt",
		"url": "http://guide.test:" + port(t, old.URL) + "/old.xml", "allow_hosts": []string{"guide.test"}})
	expect(t, w, http.StatusCreated, "")
	alt := decode[GuideSource](t, w)

	e.svc.fetchDueGuides(ctx)
	select {
	case <-entered:
	case <-time.After(20 * time.Second):
		t.Fatal("old address never fetched")
	}
	expect(t, e.do("PATCH", "/api/v1/admin/guide-sources/"+alt.ID, admin, map[string]any{
		"url": "http://guide.test:" + port(t, cur.URL) + "/new.xml", "allow_hosts": []string{"guide.test"}}), http.StatusOK, "")
	close(release)
	settle(e)

	e.svc.fetchDueGuides(ctx)
	settle(e)
	if n := newHits.Load(); n != 1 {
		t.Fatalf("new address fetched %d times, want 1: the old address's guide was kept as fresh", n)
	}
}
