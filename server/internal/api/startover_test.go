//go:build unix

package api

import (
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Start over: the program on now, on an archived channel,
// plays from its start from the archive, asked for up to now.
func TestStartOver(t *testing.T) {
	f := newFixture(t, 0)
	_, admin := f.user("root", true)
	_, ann := f.user("ann", false)

	now := time.Now().Truncate(time.Second)
	onStart, onStop := now.Add(-30*time.Minute), now.Add(30*time.Minute)
	xs := newXtreamServer(t, `<?xml version="1.0"?><tv>`+
		xmltvProgramme("one.uk", "Earlier", now.Add(-90*time.Minute), onStart)+
		xmltvProgramme("one.uk", "Now", onStart, onStop)+
		xmltvProgramme("one.uk", "Later", onStop, onStop.Add(time.Hour))+
		xmltvProgramme("two.uk", "Fresh", now.Add(-time.Minute), now.Add(time.Hour))+
		`</tv>`)
	w := f.do("POST", "/api/v1/admin/sources", admin, map[string]any{"kind": "xtream", "name": "iptv",
		"config":      map[string]any{"url": xs.URL, "username": xtreamUser, "password": xtreamPass},
		"allow_hosts": []string{strings.TrimPrefix(xs.URL, "http://")}})
	expect(t, w, http.StatusCreated, "")
	src := decode[Source](t, w).ID
	f.index()
	defer f.svc.guides.fetchWG.Wait()
	archived := source.Ref{Source: src, Item: "live:42"}
	liveOnly := source.Ref{Source: src, Item: "live:43"}

	// The guide marks the program on now and those to come on the archived
	// channel only: start_over, not catchup.
	q := url.Values{"from": {now.Add(-2 * time.Hour).Format(time.RFC3339)}, "to": {now.Add(2 * time.Hour).Format(time.RFC3339)}}
	g := decode[Guide](t, f.do("GET", "/api/v1/guide?"+q.Encode(), ann, nil))
	if len(g.Channels) != 2 {
		t.Fatalf("guide %+v", g)
	}
	for _, c := range g.Channels {
		for _, p := range c.Programmes {
			want := c.Channel.Ref == archived.String() && p.Title != "Earlier"
			if p.StartOver != want || (p.Title == "Now" && p.Catchup) {
				t.Errorf("%s %q: start_over %v catchup %v", c.Channel.Ref, p.Title, p.StartOver, p.Catchup)
			}
		}
	}
	nn := decode[NowNext](t, f.do("GET", "/api/v1/channels/"+url.PathEscape(archived.String())+"/now", ann, nil))
	if nn.Now == nil || nn.Now.Title != "Now" || !nn.Now.StartOver || nn.Next == nil || !nn.Next.StartOver {
		t.Errorf("now and next %+v", nn)
	}

	play := func(c map[string]any, extra ...any) *httptest.ResponseRecorder {
		t.Helper()
		body := map[string]any{"item": archived.String(), "profile": remuxProfile, "catchup": c}
		for i := 0; i+1 < len(extra); i += 2 {
			body[extra[i].(string)] = extra[i+1]
		}
		return f.do("POST", "/api/v1/playback", ann, body)
	}
	so := map[string]any{"start": onStart, "start_over": true}

	// Without start_over the program still on is refused as before.
	expect(t, play(map[string]any{"start": onStart}), http.StatusConflict, "not_ended")

	// The run starts at the program's start, give or take where the
	// archive's first segment falls (start_offset_ms up to a couple of
	// seconds, as for any catch-up opened part way into a minute).
	before := time.Now()
	w = play(so)
	expect(t, w, http.StatusCreated, "")
	tk := decode[Ticket](t, w)
	after := time.Now()
	aired := func(at time.Time) int64 { return (at.Sub(onStart) - startOverLag).Milliseconds() }
	if tk.Live || !tk.StartOver || tk.DurationMs != time.Hour.Milliseconds() || tk.StartOffsetMs < 0 || tk.StartOffsetMs > 2000 ||
		tk.Programme == nil || !tk.Programme.StartOver || !tk.Programme.Catchup ||
		tk.AiredMs < aired(before)-1000 || tk.AiredMs > aired(after)+1000 {
		t.Fatalf("ticket %+v (aired %d..%d)", tk, aired(before), aired(after))
	}
	// The archive is asked for from the program's minute up to now's
	// minute, rounded up: not to the program's end.
	from := onStart.Truncate(time.Minute)
	minutes := func(at time.Time) string {
		return strconv.Itoa(int(math.Ceil(archiveUntil(at).Sub(from).Minutes())))
	}
	ups := f.relayUpstreams()
	if len(ups) != 1 || !(strings.Contains(ups[0], "/"+minutes(before)+"/") || strings.Contains(ups[0], "/"+minutes(after)+"/")) {
		t.Errorf("relay reads %v, want %s minutes", ups, minutes(before))
	}

	// A seek past what has aired is 409 not_aired; one within it reopens
	// the archive there.
	seek := func(at time.Duration) *httptest.ResponseRecorder {
		return f.do("POST", "/api/v1/playback/"+tk.ID+"/seek", ann, map[string]any{"position_ms": at.Milliseconds()})
	}
	expect(t, seek(29*time.Minute+45*time.Second), http.StatusConflict, "not_aired")
	w = seek(20 * time.Minute)
	expect(t, w, http.StatusOK, "")
	if s := decode[SeekResult](t, w); !s.Restarted {
		t.Errorf("seek %+v", s)
	}
	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")

	// A start just short of the edge begins a minute or two before it
	// (startOverAt); one past it is not_aired.
	w = play(so, "start_ms", (28*time.Minute + 50*time.Second).Milliseconds())
	expect(t, w, http.StatusCreated, "")
	tk = decode[Ticket](t, w)
	if edge := aired(time.Now()) - time.Minute.Milliseconds(); tk.StartOffsetMs > edge+time.Second.Milliseconds() || tk.StartOffsetMs < edge-2*time.Minute.Milliseconds() {
		t.Errorf("start offset %d near the edge %d", tk.StartOffsetMs, edge)
	}

	expect(t, f.do("DELETE", "/api/v1/playback/"+tk.ID, ann, nil), http.StatusNoContent, "")
	expect(t, play(so, "start_ms", (29*time.Minute+30*time.Second).Milliseconds()), http.StatusConflict, "not_aired")

	// A channel without an archive has nothing to start over (a program
	// that only just started is TestStartOverOK's).
	fresh := map[string]any{"item": liveOnly.String(), "profile": remuxProfile,
		"catchup": map[string]any{"start": now.Add(-time.Minute), "start_over": true}}
	expect(t, f.do("POST", "/api/v1/playback", ann, fresh), http.StatusNotFound, "not_found")
	if len(f.svc.plays.all()) != 0 {
		t.Errorf("tickets left: %d", len(f.svc.plays.all()))
	}
}

func TestStartOverOK(t *testing.T) {
	now := time.Date(2026, 12, 8, 20, 0, 0, 0, time.UTC)
	p := func(startAgo, stopIn time.Duration) source.Programme {
		return source.Programme{Start: now.Add(-startAgo), Stop: now.Add(stopIn), Title: "x"}
	}
	for _, c := range []struct {
		name string
		days int
		p    source.Programme
		want bool
	}{
		{"on now", 1, p(30*time.Minute, 30*time.Minute), true},
		{"just started", 1, p(time.Minute, time.Hour), false},
		{"not started", 1, p(-time.Minute, time.Hour), false},
		{"at the minimum", 1, p(startOverMinAired, time.Hour), true},
		{"ended", 1, p(2*time.Hour, -time.Hour), false},
		{"no archive", 0, p(30*time.Minute, 30*time.Minute), false},
		{"older than the archive", 1, p(25*time.Hour, time.Hour), false},
		{"placeholder", 1, source.Programme{Start: now.Add(-time.Hour), Stop: now.Add(time.Hour), Placeholder: true}, false},
	} {
		if got := startOverOK(c.days, c.p, now); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
		// The guide's flag is the same without the time aired, and for a
		// program still to come.
		on := c.want || c.name == "just started" || c.name == "not started"
		if got := startOverOn(c.days, c.p, now); got != on {
			t.Errorf("%s: on %v", c.name, got)
		}
	}
	prog := p(30*time.Minute, 30*time.Minute)
	if got := airedOf(prog, now); got != 30*time.Minute-startOverLag {
		t.Errorf("aired %s", got)
	}
	if got := airedOf(p(time.Minute, time.Hour), now); got != 0 {
		t.Errorf("aired before the lag %s", got)
	}
	if got := airedOf(p(2*time.Hour, -time.Hour), now); got != time.Hour {
		t.Errorf("aired of an ended program %s", got)
	}
	if got := archiveUntil(now.Add(10 * time.Second)); !got.Equal(now.Add(time.Minute)) {
		t.Errorf("until %s", got)
	}
	if got := archiveUntil(now); !got.Equal(now) {
		t.Errorf("until on the minute %s", got)
	}
	// From the minute of the position to until, at least a minute.
	wall, n, skip := archiveFrom(prog, 10*time.Minute+5*time.Second, now)
	if !wall.Equal(now.Add(-20*time.Minute+5*time.Second)) || n != 20*time.Minute || skip != 5*time.Second {
		t.Errorf("archiveFrom %s %s %s", wall, n, skip)
	}
	if _, n, _ := archiveFrom(prog, 30*time.Minute, now); n != time.Minute {
		t.Errorf("archiveFrom at the edge asks %s", n)
	}
	if _, n, _ := archiveFrom(prog, 0, time.Time{}); n != time.Hour {
		t.Errorf("archiveFrom without until asks %s", n)
	}
}

// TestStartOverAt: a program started over begins a minute short of the
// edge at most, and always at a whole minute of the channel's clock,
// never before the program.
func TestStartOverAt(t *testing.T) {
	start := time.Date(2026, 12, 9, 23, 0, 30, 0, time.UTC) // a program 30 s past the hour
	for _, tc := range []struct{ at, aired, want time.Duration }{
		{0, 10 * time.Minute, 0},
		{5*time.Minute + 10*time.Second, 10 * time.Minute, 4*time.Minute + 30*time.Second},
		{48*time.Minute + 57*time.Second, 48*time.Minute + 57*time.Second, 47*time.Minute + 30*time.Second},
		{20 * time.Second, 50 * time.Second, 0},
	} {
		got := startOverAt(start, tc.at, tc.aired)
		if got != tc.want {
			t.Errorf("start %s, aired %s: %s, want %s", tc.at, tc.aired, got, tc.want)
		}
		if wall := start.Add(got); got > 0 && !wall.Equal(wall.Truncate(time.Minute)) {
			t.Errorf("start %s: %s isn't a whole minute", tc.at, wall)
		}
	}
}
