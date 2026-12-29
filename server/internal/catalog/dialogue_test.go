package catalog

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/dialogue"
	"github.com/reeltinee/reeltinee/internal/source"
)

func saveLines(t testing.TB, c *Catalog, it DialogueItem, lines ...string) {
	t.Helper()
	cues := make([]dialogue.Cue, len(lines))
	for i, l := range lines {
		cues[i] = dialogue.Cue{StartMS: int64(i+1) * 10000, EndMS: int64(i+1)*10000 + 2000, Text: l}
	}
	if err := c.SaveDialogue(context.Background(), it, DialogueResult{Status: DialogueIndexed, Index: 2, Language: "eng", Cues: cues}); err != nil {
		t.Fatal(err)
	}
}

// dialogueFixture is kidsFixture's catalog with lines for Up (PG), Heat
// (TV-MA) and an episode of Bluey (TV-Y), and a film no view holds.
func dialogueFixture(t *testing.T) (*Catalog, Access) {
	c, a := kidsFixture(t)
	film := func(id, title string) DialogueItem {
		return DialogueItem{SourceID: "jf", ItemID: id, Kind: source.KindMovie, CatalogItem: id, Title: title, Stamp: "s"}
	}
	saveLines(t, c, film("j-up", "Up"),
		"Adventure is out there!",
		"That's what she said, in a way.",
		"Squirrel!")
	saveLines(t, c, film("j-heat", "Heat"),
		"Don't let yourself get attached to anything.",
		"She said that's what it was.",
		"That’s what she said.",
		"Cut to the chase.")
	saveLines(t, c, DialogueItem{SourceID: "jf", ItemID: "b-ep1", Kind: source.KindEpisode, CatalogItem: "j-bluey",
		Title: "Magic Xylophone", SeriesTitle: "Bluey", Season: 1, Episode: 1, Stamp: "s"},
		"Bingo, it's my turn.",
		"That's what she said about the xylophone.")
	saveLines(t, c, film("j-gone", "Gone"), "That's what she said, again.")
	return c, a
}

func hitTexts(hs []DialogueHit) []string {
	out := make([]string, len(hs))
	for i, h := range hs {
		out[i] = fmt.Sprintf("%s|%s", h.ItemID, h.Text)
	}
	return out
}

func TestSearchDialogueRanking(t *testing.T) {
	ctx := context.Background()
	c, all := dialogueFixture(t)
	got, err := c.SearchDialogue(ctx, "thats what she said", all, 0)
	if err != nil {
		t.Fatal(err)
	}
	// "thats" is one word, matching none: words are matched whole.
	if len(got) != 0 {
		t.Errorf("thats: %v", hitTexts(got))
	}
	got, err = c.SearchDialogue(ctx, "That's what SHE said", all, 0)
	if err != nil {
		t.Fatal(err)
	}
	texts := hitTexts(got)
	// The phrase first (the title no view holds is left out), then every
	// word in another order.
	phrase := texts[:3]
	slices.Sort(phrase)
	want := []string{"b-ep1|That's what she said about the xylophone.", "j-heat|That’s what she said.", "j-up|That's what she said, in a way."}
	if !slices.Equal(phrase, want) || len(texts) != 4 || texts[3] != "j-heat|She said that's what it was." {
		t.Fatalf("hits %q", texts)
	}
	if !got[0].Phrase || got[3].Phrase {
		t.Errorf("phrase flags %v %v", got[0].Phrase, got[3].Phrase)
	}
	for _, h := range got {
		switch h.ItemID {
		case "j-heat":
			if h.Text == "That’s what she said." && (h.Before != "She said that's what it was." || h.After != "Cut to the chase." || h.StartMS != 30000) {
				t.Errorf("context %+v", h)
			}
		case "b-ep1":
			if h.Kind != source.KindEpisode || h.SeriesID != "j-bluey" || h.SeriesTitle != "Bluey" || h.Season != 1 || h.Episode != 1 ||
				h.Before != "Bingo, it's my turn." || h.After != "" {
				t.Errorf("episode %+v", h)
			}
		}
	}
	// Accents and case don't matter; the limit holds.
	if got, err := c.SearchDialogue(ctx, "SQUÍRREL", all, 1); err != nil || len(got) != 1 || got[0].ItemID != "j-up" {
		t.Errorf("squirrel %v %v", hitTexts(got), err)
	}
	if got, _ := c.SearchDialogue(ctx, "what she said", all, 2); len(got) != 2 {
		t.Errorf("limit: %v", hitTexts(got))
	}
}

// A kids profile can't find a line of a title it may not see, nor anyone
// a line of a title outside their scopes.
func TestSearchDialogueKids(t *testing.T) {
	ctx := context.Background()
	c, all := dialogueFixture(t)
	kid := all
	kid.Kids = &Restriction{MaxAge: 10}
	saveLines(t, c, DialogueItem{SourceID: "jf", ItemID: "b-ep2", Kind: source.KindEpisode, CatalogItem: "j-bluey", Title: "Two", ContentRating: "TV-MA", Stamp: "s"}, "Unlisted episode")
	if hits, err := c.SearchDialogue(ctx, "Unlisted episode", kid, 0); err != nil || len(hits) > 0 {
		t.Errorf("episode hits %d err %v", len(hits), err)
	}
	got, err := c.SearchDialogue(ctx, "that's what she said", kid, 0)
	if err != nil {
		t.Fatal(err)
	}
	texts := hitTexts(got)
	slices.Sort(texts)
	if !slices.Equal(texts, []string{"b-ep1|That's what she said about the xylophone.", "j-up|That's what she said, in a way."}) {
		t.Errorf("kid %q", texts)
	}
	if got, _ := c.SearchDialogue(ctx, "attached to anything", kid, 0); len(got) != 0 {
		t.Errorf("kid found Heat: %v", hitTexts(got))
	}
	// Bluey is for all ages, Up (PG) isn't.
	toddler := all
	toddler.Kids = &Restriction{MaxAge: 0}
	if got, _ := c.SearchDialogue(ctx, "that's what she said", toddler, 0); len(got) != 1 || got[0].ItemID != "b-ep1" {
		t.Errorf("toddler %v", hitTexts(got))
	}
	iptvOnly := Access{Scopes: []Scope{{"xt", ""}}}
	if got, _ := c.SearchDialogue(ctx, "squirrel", iptvOnly, 0); len(got) != 0 {
		t.Errorf("out of scope %v", hitTexts(got))
	}
}

func TestDialogueStore(t *testing.T) {
	ctx := context.Background()
	c, all := dialogueFixture(t)
	titles, lines, seen, err := c.DialogueCounts(ctx)
	if err != nil || titles != 4 || lines != 10 || seen != 4 {
		t.Fatalf("counts %d %d %d %v", titles, lines, seen, err)
	}
	// Indexing again replaces the lines; a failure keeps none and says
	// when to retry.
	up := DialogueItem{SourceID: "jf", ItemID: "j-up", Kind: source.KindMovie, CatalogItem: "j-up", Title: "Up", Stamp: "s2"}
	saveLines(t, c, up, "Squirrel? Squirrel!")
	retry := time.Unix(1900000000, 0)
	if err := c.SaveDialogue(ctx, DialogueItem{SourceID: "jf", ItemID: "j-heat", Kind: source.KindMovie, CatalogItem: "j-heat", Stamp: "s3"},
		DialogueResult{Status: DialogueFailed, Index: -1, RetryAt: retry}); err != nil {
		t.Fatal(err)
	}
	states, err := c.DialogueStates(ctx, "jf")
	if err != nil {
		t.Fatal(err)
	}
	if s := states["j-up"]; s.Stamp != "s2" || s.Status != DialogueIndexed {
		t.Errorf("up %+v", s)
	}
	if s := states["j-heat"]; s.Status != DialogueFailed || !s.RetryAt.Equal(retry) {
		t.Errorf("heat %+v", s)
	}
	if s := states["b-ep1"]; s.CatalogItem != "j-bluey" {
		t.Errorf("episode %+v", s)
	}
	if got, _ := c.SearchDialogue(ctx, "attached to anything", all, 0); len(got) != 0 {
		t.Errorf("failed item's lines kept: %v", hitTexts(got))
	}
	if got, _ := c.SearchDialogue(ctx, "squirrel squirrel", all, 0); len(got) != 1 || got[0].Before != "" {
		t.Errorf("re-indexed: %+v", got)
	}
	// Titles gone from the catalog are forgotten, lines and all.
	n, err := c.ForgetDialogue(ctx, "jf", map[string]bool{"j-up": true, "b-ep1": true})
	if err != nil || n != 2 {
		t.Fatalf("forgot %d %v", n, err)
	}
	if _, lines, seen, _ := c.DialogueCounts(ctx); lines != 3 || seen != 2 {
		t.Errorf("after forgetting: %d lines, %d items", lines, seen)
	}
	var cues int
	if err := c.st.R.QueryRow(`SELECT count(*) FROM dialogue_cues`).Scan(&cues); err != nil || cues != 3 {
		t.Errorf("cues left %d %v", cues, err)
	}
}

// A source's new ID scheme moves its dialogue rows with the rest.
func TestDialogueFollowsMovedIDs(t *testing.T) {
	ctx := context.Background()
	c, _ := dialogueFixture(t)
	tx, err := c.st.W.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	js := mustJSON([][2]string{{"b-ep1", "b-ep1-new"}, {"j-bluey", "j-bluey-new"}})
	for _, col := range movedColumns {
		if col.table != "dialogue_items" {
			continue
		}
		if _, err := moveColumn(ctx, tx, col, "jf", js); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	states, err := c.DialogueStates(ctx, "jf")
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := states["b-ep1-new"]; !ok || s.CatalogItem != "j-bluey-new" {
		t.Errorf("states %+v", states)
	}
}

// TestSearchDialogueUsesIndex: the search reads the full text index, not
// every line, on either backend.
func TestSearchDialogueUsesIndex(t *testing.T) {
	ctx := context.Background()
	c, all := dialogueFixture(t)
	for i := range 200 {
		lines := make([]string, 100)
		for j := range lines {
			lines[j] = fmt.Sprintf("Line %d of film %d, nothing to see here", j, i)
		}
		if i == 17 {
			lines[50] = "Rosebud, the sled."
		}
		saveLines(t, c, DialogueItem{SourceID: "jf", ItemID: fmt.Sprintf("bulk%d", i), Kind: source.KindMovie,
			CatalogItem: "j-up", Title: "Bulk", Stamp: "s"}, lines...)
	}
	if c.st.Postgres {
		if _, err := c.st.W.Exec(`ANALYZE`); err != nil {
			t.Fatal(err)
		}
	}
	phrase, _, err := c.dialogueQueries(ctx, dialogue.Words("rosebud sled"))
	if err != nil {
		t.Fatal(err)
	}
	plan := explain(t, c, `WITH hits (id, rank) AS MATERIALIZED (`+c.dialogueFTS()+`) SELECT count(*) FROM hits`, phrase)
	if c.st.Postgres {
		if !strings.Contains(plan, "dialogue_fts_tsv") {
			t.Errorf("Postgres plan doesn't use the GIN index:\n%s", plan)
		}
	} else if !strings.Contains(plan, "VIRTUAL TABLE INDEX") {
		t.Errorf("SQLite plan doesn't use FTS5:\n%s", plan)
	}
	got, err := c.SearchDialogue(ctx, "film 17", all, 0)
	if err != nil || len(got) != MaxDialogueHits {
		t.Errorf("film 17: %d %v", len(got), err)
	}
}

func explain(t *testing.T, c *Catalog, q, match string) string {
	t.Helper()
	prefix := "EXPLAIN QUERY PLAN "
	if c.st.Postgres {
		prefix = "EXPLAIN "
	}
	rows, err := c.st.R.Query(prefix+q, sql.Named("q", match), sql.Named("cap", dialogueCandidates))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var out string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		out += fmt.Sprintln(vals...)
	}
	return out
}
