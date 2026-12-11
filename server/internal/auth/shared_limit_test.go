package auth

import (
	"bytes"
	"log/slog"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

// TestSharedLoginLimit: servers sharing a Postgres database spend from the
// same sign-in buckets, so a guesser can't get five tries per server; on
// SQLite (one server) the buckets stay in memory.
func TestSharedLoginLimit(t *testing.T) {
	e := newEnv(t)
	if !storetest.Postgres() {
		if e.svc.loginByUserAddr.shared != nil {
			t.Fatal("SQLite shares its buckets")
		}
		return
	}
	// A second server on the same database, at the same time.
	other, err := New(e.st, slog.New(slog.DiscardHandler), Options{Config: e.svc.cfg, Key: bytes.Repeat([]byte{7}, KeySize), Now: e.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	key := "ana\x00198.51.100.1"
	for i := range 5 {
		l := e.svc.loginByUserAddr
		if i%2 == 1 {
			l = other.loginByUserAddr
		}
		if ok, _ := l.take(key); !ok {
			t.Fatalf("attempt %d refused", i+1)
		}
	}
	if ok, wait := other.loginByUserAddr.take(key); ok || wait != time.Minute {
		t.Fatalf("6th attempt on the other server: ok=%v wait=%v", ok, wait)
	}
	e.svc.loginByUserAddr.give(key)
	if ok, _ := other.loginByUserAddr.take(key); !ok {
		t.Fatal("a token given back on one server isn't there on the other")
	}
	if e.svc.loginByUserAddr.len() != 0 {
		t.Error("shared buckets were kept in memory too")
	}
	var stored string
	if err := e.st.R.QueryRow(`SELECT key FROM rate_limits WHERE bucket = 'login_user_addr'`).Scan(&stored); err != nil || len(stored) != 32 {
		t.Fatalf("stored key %q, %v", stored, err)
	}
	// The leader's cleanup deletes buckets idle beyond sharedKeep.
	e.clock.Advance(sharedKeep + time.Minute)
	if err := e.svc.cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM rate_limits`); n != 0 {
		t.Errorf("%d idle buckets kept", n)
	}
}
