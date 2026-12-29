package source

import (
	"strings"
	"testing"
)

func TestEntryLimit(t *testing.T) {
	const item = `{"category_ids":[1,2],"backdrop_path":["a","b"]}`
	if !JSONWithinLimit([]byte("["+strings.Repeat(item+",", 149999)+item+"]"), 500_000) {
		t.Error("rejected 150,000 titles")
	}
	if JSONWithinLimit([]byte("[[1,2,3,4,5]]"), 1) {
		t.Error("nested limit")
	}

	b := []byte(`{"one":[{"name":"a\",b[]"},[]],"two":[1,2]}`)
	if !JSONWithinLimit(b, 4) || JSONWithinLimit(b, 3) {
		t.Fatal("wrong nested entry count")
	}
}
