package api

import (
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// "fakepeer" is a source that records the peer kinds the server gives it,
// standing in for Jellyfin, which drops Gelato's stubs only beside an
// AIOStreams source.
func init() {
	source.Register("fakepeer", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakepeer", source.Shared)
		if err != nil {
			return nil, err
		}
		return &fakePeer{fake: s.(*fake)}, nil
	})
}

type fakePeer struct {
	*fake
	mu    sync.Mutex
	kinds []string
	calls int
}

func (f *fakePeer) SetPeerKinds(kinds []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kinds, f.calls = kinds, f.calls+1
}

func (f *fakePeer) peers() ([]string, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := slices.Clone(f.kinds)
	slices.Sort(k)
	return k, f.calls
}

// Every reload tells a PeerAware source the kinds of the enabled sources,
// its own included, a kept source too: adding, disabling and deleting a
// peer each change what it is told.
func TestReloadTellsPeerKinds(t *testing.T) {
	e := newEnv(t)
	_, admin := e.user("root", true)
	id := e.source(admin, "fakepeer", "jf", map[string]any{"url": "http://192.0.2.1/"})
	peer := func() *fakePeer {
		t.Helper()
		l := e.svc.reg.get(id)
		if l == nil {
			t.Fatal("fakepeer not loaded")
		}
		return l.src.(*fakePeer)
	}
	p := peer()
	if k, n := p.peers(); !slices.Equal(k, []string{"fakepeer"}) || n == 0 {
		t.Fatalf("alone: %v (%d calls)", k, n)
	}

	other := e.source(admin, "fake", "aio", map[string]any{"url": "http://192.0.2.2/"})
	if peer() != p {
		t.Fatal("unchanged source rebuilt")
	}
	if k, _ := p.peers(); !slices.Equal(k, []string{"fake", "fakepeer"}) {
		t.Errorf("with a peer: %v", k)
	}

	expect(t, e.do("PATCH", "/api/v1/admin/sources/"+other, admin, map[string]any{"enabled": false}), http.StatusOK, "")
	if k, _ := p.peers(); !slices.Equal(k, []string{"fakepeer"}) {
		t.Errorf("peer disabled: %v", k)
	}

	expect(t, e.do("PATCH", "/api/v1/admin/sources/"+other, admin, map[string]any{"enabled": true}), http.StatusOK, "")
	if k, _ := p.peers(); !slices.Equal(k, []string{"fake", "fakepeer"}) {
		t.Errorf("peer enabled again: %v", k)
	}
	expect(t, e.do("DELETE", "/api/v1/admin/sources/"+other, admin, nil), http.StatusNoContent, "")
	if k, _ := p.peers(); !slices.Equal(k, []string{"fakepeer"}) {
		t.Errorf("peer deleted: %v", k)
	}
}
