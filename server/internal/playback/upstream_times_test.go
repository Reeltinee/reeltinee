package playback

import (
	"reflect"
	"testing"
	"time"
)

// The probe logs each step a channel's read reached as the time since the
// one before, and stops at the first it never reached.
func TestUpstreamTimesAttrs(t *testing.T) {
	began := time.Unix(1000, 0)
	at := func(ms int) time.Time { return began.Add(time.Duration(ms) * time.Millisecond) }
	u := UpstreamTimes{Asked: at(300), Answered: at(350), FirstByte: at(2350), Joined: at(2400), JoinFound: true}
	want := []any{"to_request", "300ms", "to_answer", "50ms", "to_first_byte", "2s", "to_join", "50ms", "join_found", true}
	if got := u.attrs(began); !reflect.DeepEqual(got, want) {
		t.Fatalf("attrs %v, want %v", got, want)
	}
	u = UpstreamTimes{Asked: at(300), Answered: at(350)}
	want = []any{"to_request", "300ms", "to_answer", "50ms"}
	if got := u.attrs(began); !reflect.DeepEqual(got, want) {
		t.Fatalf("attrs %v, want %v", got, want)
	}
}
