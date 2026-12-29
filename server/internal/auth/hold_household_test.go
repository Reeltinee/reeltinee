package auth

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

// TestSignInsWaitForAHouseholdMerge: while a household merge holds the
// household and ends its sign-ins (internal/api mergeHouseholds), approving
// a pairing, collecting an approved one and switching profiles wait, and
// then make no sign-in of the one that ended.
func TestSignInsWaitForAHouseholdMerge(t *testing.T) {
	if !storetest.Postgres() {
		t.Skip("needs " + storetest.Env)
	}
	start := func(e *env) PairStartResponse {
		return decode[PairStartResponse](t, e.do(req{method: "POST", path: "/api/v1/auth/pair/start",
			body: PairStartRequest{DeviceName: "TV", DeviceKind: "tv"}}))
	}
	approve := func(h *household, p PairStartResponse) req {
		return req{method: "POST", path: "/api/v1/auth/pair/approve", bearer: h.phone.AccessToken,
			body: map[string]string{"code": p.Code, "grant": GrantHousehold}}
	}
	for name, prepare := range map[string]func(*household) req{
		"approve": func(h *household) req { return approve(h, start(h.e)) },
		"collect": func(h *household) req {
			p := start(h.e)
			expect(t, h.e.do(approve(h, p)), 200, "")
			return req{method: "POST", path: "/api/v1/auth/pair/poll", body: PairPollRequest{p.DeviceSecret}}
		},
		"switch": func(h *household) req {
			return req{method: "POST", path: "/api/v1/profiles/switch", bearer: h.phone.AccessToken,
				body: map[string]string{"profile_id": h.alex}}
		},
		"confirm": func(h *household) req {
			return confirmReq(h.prepare(h.phone.AccessToken, h.alex, nil).SwitchToken)
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHousehold(t)
			ask := prepare(h)
			tx, err := h.e.replica().st.W.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			var hh string
			if err := tx.QueryRow(`SELECT id FROM households WHERE id = ? FOR UPDATE`, h.id).Scan(&hh); err != nil {
				t.Fatal(err)
			}
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- h.e.do(ask) }()
			select {
			case w := <-done:
				t.Fatalf("it didn't wait: %d %s", w.Code, errorOf(w))
			case <-time.After(300 * time.Millisecond):
			}
			for _, q := range []string{`DELETE FROM pairings WHERE status <> 'pending' AND user_id = ?`, `DELETE FROM sessions WHERE user_id = ?`} {
				if _, err := tx.Exec(q, h.login); err != nil {
					t.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if w := <-done; w.Code < 400 {
				t.Errorf("it went through: %d %s", w.Code, errorOf(w))
			}
			var left int
			if err := h.e.st.R.QueryRow(`SELECT (SELECT count(*) FROM sessions WHERE user_id = ?) + (SELECT count(*) FROM pairings WHERE status = 'approved')`,
				h.login).Scan(&left); err != nil {
				t.Fatal(err)
			}
			if left != 0 {
				t.Errorf("%d sign-ins outlived the merge", left)
			}
		})
	}
}
