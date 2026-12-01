package api

import (
	"reflect"
	"testing"
)

// The sizes a player offers besides Auto: those below the source, within
// the server's limit.
func TestQualities(t *testing.T) {
	for _, c := range []struct {
		tall, limit int
		want        []int
	}{
		{2160, 0, []int{1080, 720, 480}},
		{1080, 0, []int{720, 480}},
		{720, 0, []int{480}},
		{480, 0, nil},
		{2160, 720, []int{720, 480}},
	} {
		var got []int
		for _, q := range qualities(c.tall, c.limit) {
			got = append(got, q.Height)
			if q.Label == "" {
				t.Errorf("%d: no label", q.Height)
			}
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("qualities(%d, %d) = %v, want %v", c.tall, c.limit, got, c.want)
		}
	}
}
