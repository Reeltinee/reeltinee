package hdhr

import (
	"testing"

	"github.com/reeltinee/reeltinee/internal/source/xmltv"
)

func TestEntryLimit(t *testing.T) {
	g := newGuideLookup(xmltv.Guide{})
	for _, id := range []string{"a", "b"} {
		g.addNumber("1", id)
		g.addName("One", id)
	}
	if g.numbers["1"] != "a" || g.names["one"] != "a" {
		t.Fatal("lost first mapping")
	}
}
