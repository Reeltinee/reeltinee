package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/store"
	"github.com/reeltinee/reeltinee/internal/store/storetest"
)

// evalCase is a description and the ref its first action should have; ""
// for one the fixture library has nothing for (no action is right).
type evalCase struct {
	text, want string
}

var evalCases = []evalCase{
	{"that space film with the robot", "m-walle"},
	{"the little robot cleaning up the abandoned earth", "m-walle"},
	{"the one with the clownfish looking for his son", "m-nemo"},
	{"the shark movie from the seventies", "m-jaws"},
	{"guy stuck on mars growing potatoes", "m-martian"},
	{"cowboy doll jealous of a space toy", "m-toystory"},
	{"old man flies his house away with balloons", "m-up"},
	{"dreams within dreams heist movie", "m-inception"},
	{"red pill blue pill", "m-matrix"},
	{"dinosaur theme park goes wrong", "m-jurassic"},
	{"the ship that hits an iceberg, the romance one", "m-titanic"},
	{"kid goes back in time in a DeLorean", "m-bttf"},
	{"weatherman living the same day over and over", "m-groundhog"},
	{"rat who wants to cook in Paris", "m-ratatouille"},
	{"astronauts go through a wormhole to save humanity", "m-interstellar"},
	{"monster hunting the crew of a spaceship, the 1979 one", "m-alien"},
	{"two astronauts floating in space after debris hits them", "m-gravity"},
	{"the frozen kingdom with the snowman and the ice powers", "m-frozen"},
	{"anime where the parents turn into pigs", "m-spirited"},
	{"man alone on the moon base meets his clone", "m-moon"},
	{"animated film about a young robot inventor going to the big city", "m-robots"},
	{"the harbor lights episode where they go to the beach", "s-harbor/s1e2"},
	{"that hotel sitcom, the one where a food critic comes", "s-harbor/s2e2"},
	{"the hotel show episode where the power goes out in a storm", "s-harbor/s2e1"},
	{"the planet earth episode about caves", "s-planet/s1e3"},
	{"nature documentary episode with snow leopards in the mountains", "s-planet/s1e2"},
	{"star cadets, the one where they fix a robot", "s-starcadets/s1e3"},
	{`"you're gonna need a bigger boat"`, "m-jaws"},
	{`what if there is no tomorrow`, "m-groundhog"},
	{"a cooking competition show with celebrity judges", ""},
	{"the film about the boy wizard at a school of magic", ""},
}

// TestEval runs the cases against the fixture library on the assistant's
// model and on Claude Sonnet 5.5 for comparison, at low effort, and prints
// each one's pass rate and cost. It calls the Messages API, so it runs only
// with REELTINEE_ASSISTANT_EVAL=1 and REELTINEE_ANTHROPIC_API_KEY set:
//
//	REELTINEE_ASSISTANT_EVAL=1 go test ./internal/assistant -run TestEval -v -timeout 30m
func TestEval(t *testing.T) {
	if os.Getenv("REELTINEE_ASSISTANT_EVAL") != "1" {
		t.Skip("set REELTINEE_ASSISTANT_EVAL=1 and REELTINEE_ANTHROPIC_API_KEY to run the eval (it calls the API)")
	}
	key := os.Getenv("REELTINEE_ANTHROPIC_API_KEY")
	if key == "" {
		t.Fatal("REELTINEE_ANTHROPIC_API_KEY is not set")
	}
	client := NewClient(key)
	for _, model := range []string{Model, evalSonnet} {
		st, err := store.Open(context.Background(), storetest.Path(t))
		if err != nil {
			t.Fatal(err)
		}
		lib := newFixtureLibrary()
		svc := New(Options{Store: st, Log: slog.New(slog.DiscardHandler), Library: lib, Messages: client, Key: key, CapUSD: 15, Dialog: true, Model: model})
		// A member per case, so the per-member limits don't stop the run.
		svc.who = func(r *http.Request) (string, string) { return r.Header.Get("X-Eval-Case"), "" }
		pass, failed := 0, 0
		start := time.Now()
		for i, c := range evalCases {
			b, _ := json.Marshal(Request{Text: c.text})
			r := httptest.NewRequest(http.MethodPost, "/api/v1/assistant", bytes.NewReader(b))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("X-Eval-Case", "case-"+strconv.Itoa(i))
			w := httptest.NewRecorder()
			svc.Handler().ServeHTTP(w, r)
			var res Response
			json.Unmarshal(w.Body.Bytes(), &res)
			got := ""
			if len(res.Actions) > 0 {
				got = res.Actions[0].Item.Ref
			}
			if w.Code == http.StatusOK && got == c.want {
				pass++
				continue
			}
			failed++
			t.Logf("%s: %q: want %q, got %q (status %d, reply %q)", model, c.text, c.want, got, w.Code, res.Reply)
		}
		var spent, calls, in, out, cacheRead, cacheWrite int64
		if err := st.R.QueryRow(`SELECT COALESCE(SUM(spent_nano), 0), COALESCE(SUM(calls), 0), COALESCE(SUM(input_tokens), 0),
			COALESCE(SUM(output_tokens), 0), COALESCE(SUM(cache_read_tokens), 0), COALESCE(SUM(cache_write_tokens), 0) FROM assistant_spend`).
			Scan(&spent, &calls, &in, &out, &cacheRead, &cacheWrite); err != nil {
			t.Fatal(err)
		}
		st.Close()
		n := len(evalCases)
		fmt.Printf("%-20s pass %d/%d (%.0f%%)  cost $%.4f ($%.5f a request)  %d calls (%.1f a request)  tokens in %d out %d cache read %d write %d  %s\n",
			model, pass, n, 100*float64(pass)/float64(n), float64(spent)/1e9, float64(spent)/1e9/float64(n), calls,
			float64(calls)/float64(n), in, out, cacheRead, cacheWrite, time.Since(start).Round(time.Second))
	}
}
