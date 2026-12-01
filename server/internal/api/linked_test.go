package api

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// fakeLinked is a per-user source whose accounts are linked to OIDC
// identities, as Jellyfin's are through its SSO plugin.
type fakeLinked struct{ *fake }

var (
	linksMu sync.Mutex
	links   = map[string]string{} // issuer + "\x00" + subject → account
)

func (f *fakeLinked) LinkedAccount(_ context.Context, issuer, subject string) (string, error) {
	linksMu.Lock()
	defer linksMu.Unlock()
	if a, ok := links[issuer+"\x00"+subject]; ok {
		return a, nil
	}
	return "", source.ErrNotFound
}

func init() {
	source.Register("fakelinked", func(c source.Config) (source.Source, error) {
		s, err := newFake(c, "fakelinked", source.PerUser)
		if err != nil {
			return nil, err
		}
		return &fakeLinked{s.(*fake)}, nil
	})
}

// A first OIDC sign-in is given the account linked to the identity, never one another user holds, and never over an
// account the user already has.
func TestBindLinkedAccounts(t *testing.T) {
	e := newEnv(t)
	_, root := e.user("root", true)
	j := e.source(root, "fakelinked", "J", map[string]any{"url": "http://192.0.2.1/j"})
	const iss = "https://id.example.test"
	linksMu.Lock()
	links[iss+"\x00sub-new"] = "jf-new"
	links[iss+"\x00sub-thief"] = "jf-new"
	links[iss+"\x00sub-had"] = "jf-other"
	linksMu.Unlock()

	accounts := func() map[string]string {
		w := e.do("GET", "/api/v1/admin/sources/"+j+"/accounts", root, nil)
		expect(t, w, http.StatusOK, "")
		out := map[string]string{}
		for _, a := range decode[AccountList](t, w).Accounts {
			out[a.Username] = a.AccountID
		}
		return out
	}
	ctx := context.Background()
	newID, _ := e.user("newmember", false)
	thiefID, _ := e.user("thief", false)
	hadID, _ := e.user("had", false)
	nobodyID, _ := e.user("nobody", false)
	expect(t, e.do("PUT", "/api/v1/admin/sources/"+j+"/accounts/"+hadID, root, map[string]any{"account_id": "jf-mine"}), http.StatusOK, "")

	e.svc.BindLinkedAccounts(ctx, newID, iss, "sub-new")
	e.svc.BindLinkedAccounts(ctx, thiefID, iss, "sub-thief")
	e.svc.BindLinkedAccounts(ctx, hadID, iss, "sub-had")
	e.svc.BindLinkedAccounts(ctx, nobodyID, iss, "sub-unknown")
	e.svc.BindLinkedAccounts(ctx, nobodyID, "https://other.example.test", "sub-new")

	got := accounts()
	want := map[string]string{"newmember": "jf-new", "had": "jf-mine"}
	if len(got) != len(want) || got["newmember"] != want["newmember"] || got["had"] != want["had"] {
		t.Errorf("accounts %v, want %v", got, want)
	}
	// A second sign-in changes nothing.
	e.svc.BindLinkedAccounts(ctx, newID, iss, "sub-new")
	if got := accounts(); got["newmember"] != "jf-new" || len(got) != 2 {
		t.Errorf("after a second sign-in %v", got)
	}
}
