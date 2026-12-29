//go:build unix

package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/recorder"
	"github.com/reeltinee/reeltinee/internal/source"
)

// dlFixture is the Jellyfin fixture with offline copies kept in a
// directory.
type dlFixture struct {
	*jfFixture
	dir string
}

func newDLFixture(t *testing.T, maxTranscodes int, probe string, env ...string) *dlFixture {
	t.Helper()
	dir := t.TempDir()
	st, err := recorder.NewDirStorage(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := newFixtureWith(t, maxTranscodes, probe, func(o *Options) { o.DownloadStorage = st }, env...)
	return &dlFixture{jfFixture: newJFFixture(t, f), dir: dir}
}

func (x *dlFixture) list(tok string) DownloadList {
	x.t.Helper()
	w := x.do("GET", "/api/v1/downloads", tok, nil)
	expect(x.t, w, http.StatusOK, "")
	return decode[DownloadList](x.t, w)
}

func (x *dlFixture) detail(tok string, ref source.Ref) Detail {
	x.t.Helper()
	w := x.do("GET", "/api/v1/items/"+ref.String(), tok, nil)
	expect(x.t, w, http.StatusOK, "")
	return decode[Detail](x.t, w)
}

func (x *dlFixture) sync(tok string, entries ...DownloadSyncEntry) DownloadSyncResponse {
	x.t.Helper()
	w := x.do("POST", "/api/v1/downloads/sync", tok, DownloadSyncRequest{Downloads: entries})
	expect(x.t, w, http.StatusOK, "")
	return decode[DownloadSyncResponse](x.t, w)
}

// path is a URL the API gave, as a path on this server.
func dlPath(u string) string { return strings.TrimPrefix(u, "https://reeltinee.test") }

// What may be saved is the server's call: a film or episode of the
// member's own library, never a streamed (Gelato) title or an IPTV film;
// the copy is made through FFmpeg, uploaded, and served by signed URLs;
// syncs renew it, and revoke it once the member may no longer download or
// downloads are off; a deleted copy's files are swept.
func TestDownloadsLifecycle(t *testing.T) {
	x := newDLFixture(t, 0, mp4Probe, "FAKE_MODE=ok")
	ctx := context.Background()

	if d := x.detail(x.ann, x.heat); !d.Downloadable {
		t.Fatalf("library film not offered: %+v", d.Item)
	}
	if d := x.detail(x.ann, x.heat2); d.Downloadable {
		t.Fatalf("Gelato's film offered: %+v", d.Item)
	}
	expect(t, x.do("POST", "/api/v1/downloads", x.ann, map[string]any{"item": x.heat2.String()}),
		http.StatusUnprocessableEntity, "not_downloadable")
	// An IPTV-style source's film.
	iptv := x.playSource(x.root, "fakeplay", "IPTV films")
	expect(t, x.do("POST", "/api/v1/downloads", x.ann, map[string]any{"item": source.Ref{Source: iptv, Item: "m1"}.String()}),
		http.StatusUnprocessableEntity, "not_downloadable")
	expect(t, x.do("POST", "/api/v1/downloads", x.ann, map[string]any{"item": x.heat.String(), "height": 480}),
		http.StatusBadRequest, "")
	// Bob has no account on the library: he can't see the film.
	expect(t, x.do("POST", "/api/v1/downloads", x.bob, map[string]any{"item": x.heat.String()}), http.StatusNotFound, "")

	w := x.do("POST", "/api/v1/downloads", x.ann, map[string]any{"item": x.heat.String(), "height": 1080})
	expect(t, w, http.StatusCreated, "")
	dl := decode[Download](t, w)
	if dl.State != downloadQueued || dl.Title != "Heat" || dl.Kind != "movie" || dl.Height != 1080 || dl.PlaylistURL != "" {
		t.Fatalf("queued %+v", dl)
	}
	if !dl.ExpiresAt.After(time.Now().Add(29 * 24 * time.Hour)) {
		t.Errorf("expires %v", dl.ExpiresAt)
	}
	// Asking again answers the same download.
	w = x.do("POST", "/api/v1/downloads", x.ann, map[string]any{"item": x.heat.String(), "height": 1080})
	expect(t, w, http.StatusOK, "")
	if again := decode[Download](t, w); again.ID != dl.ID {
		t.Fatalf("second download %+v", again)
	}

	if !x.svc.nextDownload(ctx) {
		t.Fatal("no copy made")
	}
	l := x.list(x.ann)
	if !l.Enabled || !l.Allowed || len(l.Downloads) != 1 {
		t.Fatalf("list %+v", l)
	}
	dl = l.Downloads[0]
	if dl.State != downloadReady || dl.Progress != 1 || dl.Bytes == 0 || dl.DurationMs != 12000 || dl.PlaylistURL == "" ||
		dl.AvailableUntil == nil || dl.Height != 1080 {
		t.Fatalf("ready %+v", dl)
	}
	// The 1080p H.264 film fits the profile: remuxed, never transcoded,
	// without subtitles.
	args := fakeArgs(t, x.ffmpegDir)
	last := strings.Join(args[len(args)-1], " ")
	if !strings.Contains(last, "-c:v copy") || strings.Contains(last, "-c:s webvtt") {
		t.Errorf("ffmpeg args %s", last)
	}

	// The playlist, with no sign-in, names signed files.
	w = x.get(dlPath(dl.PlaylistURL), "", nil)
	expect(t, w, http.StatusOK, "")
	pl := w.Body.String()
	if !strings.Contains(pl, "#EXT-X-PLAYLIST-TYPE:VOD") || !strings.Contains(pl, "#EXT-X-ENDLIST") ||
		strings.Count(pl, "#EXTINF:") != 3 || !strings.Contains(pl, `#EXT-X-MAP:URI="/api/v1/downloads/`+dl.ID+"/files/") {
		t.Fatalf("playlist:\n%s", pl)
	}
	var segURL string
	for line := range strings.SplitSeq(pl, "\n") {
		if strings.HasPrefix(line, "/api/") {
			segURL = line
		}
	}
	w = x.get(segURL, "", nil)
	expect(t, w, http.StatusOK, "")
	if w.Body.Len() != 2000 {
		t.Errorf("segment %d bytes", w.Body.Len())
	}
	// A forged signature, or another file, is nothing.
	u, _ := url.Parse(segURL)
	q := u.Query()
	q.Set("sig", "AAAAAAAAAAAAAAAAAAAAAA")
	expect(t, x.get(u.Path+"?"+q.Encode(), "", nil), http.StatusNotFound, "")
	expect(t, x.get(strings.Replace(u.Path, "seg", "zzz", 1)+"?"+u.RawQuery, "", nil), http.StatusNotFound, "")
	// Another member can't see it.
	expect(t, x.do("GET", "/api/v1/downloads/"+dl.ID, x.bob, nil), http.StatusNotFound, "")
	// Refused by the OIDC provider, ann's signed URLs stop with her
	// sessions, as playback's do.
	x.exec(`UPDATE users SET oidc_revoked_at = ? WHERE id = ?`, time.Now().Unix(), x.annID)
	expect(t, x.get(segURL, "", nil), http.StatusNotFound, "")
	x.exec(`UPDATE users SET oidc_revoked_at = NULL WHERE id = ?`, x.annID)
	expect(t, x.get(segURL, "", nil), http.StatusOK, "")

	// A sync renews it and saves where ann got to.
	at := time.Now()
	pos := int64(30_000)
	sr := x.sync(x.ann, DownloadSyncEntry{ID: dl.ID, PositionMs: &pos, WatchedAt: &at}, DownloadSyncEntry{ID: "nope"})
	if len(sr.Renewed) != 1 || sr.Renewed[0].ID != dl.ID || len(sr.Revoked) != 1 || sr.Revoked[0] != (DownloadRevoked{"nope", revokedGone}) {
		t.Fatalf("sync %+v", sr)
	}

	// The admin turns ann off: no more files, and the next sync revokes it.
	expect(t, x.do("PUT", "/api/v1/admin/downloads/users/"+x.annID, x.root, map[string]any{"may_download": false}),
		http.StatusNoContent, "")
	expect(t, x.get(dlPath(dl.PlaylistURL), "", nil), http.StatusForbidden, "downloads_not_allowed")
	if sr := x.sync(x.ann, DownloadSyncEntry{ID: dl.ID}); len(sr.Revoked) != 1 || sr.Revoked[0].Reason != revokedDenied || sr.Allowed {
		t.Fatalf("sync after deny %+v", sr)
	}
	if d := x.detail(x.ann, x.heat); d.Downloadable {
		t.Error("offered to a member not allowed")
	}
	expect(t, x.do("POST", "/api/v1/downloads", x.ann, map[string]any{"item": x.heat.String()}), http.StatusForbidden,
		"downloads_not_allowed")
	w = x.do("GET", "/api/v1/admin/downloads/users", x.root, nil)
	expect(t, w, http.StatusOK, "")
	for _, u := range decode[DownloadUserList](t, w).Users {
		if (u.ID == x.annID) == u.MayDownload {
			t.Errorf("user %+v", u)
		}
	}
	expect(t, x.do("PUT", "/api/v1/admin/downloads/users/"+x.annID, x.root, map[string]any{"may_download": true}),
		http.StatusNoContent, "")

	// The server's switch: off, every copy is revoked.
	w = x.do("PUT", "/api/v1/admin/settings/downloads", x.root, map[string]any{"enabled": false})
	expect(t, w, http.StatusOK, "")
	if b := decode[DownloadSettingsBody](t, w); b.Settings.Enabled || !b.Available || b.Storage != "filesystem" || b.Downloads != 1 {
		t.Fatalf("settings %+v", b)
	}
	if sr := x.sync(x.ann, DownloadSyncEntry{ID: dl.ID}); len(sr.Revoked) != 1 || sr.Revoked[0].Reason != revokedOff || sr.Enabled {
		t.Fatalf("sync with downloads off %+v", sr)
	}
	expect(t, x.get(dlPath(dl.PlaylistURL), "", nil), http.StatusForbidden, "downloads_off")
	expect(t, x.do("PUT", "/api/v1/admin/settings/downloads", x.root, map[string]any{"max_height": 480}), http.StatusBadRequest, "")
	expect(t, x.do("PUT", "/api/v1/admin/settings/downloads", x.root, map[string]any{"enabled": nil}), http.StatusOK, "")
	if sr := x.sync(x.ann, DownloadSyncEntry{ID: dl.ID}); len(sr.Renewed) != 1 {
		t.Fatalf("sync back on %+v", sr)
	}

	// Deleted: the sweep deletes its files.
	files := func() int {
		n := 0
		filepath.WalkDir(x.dir, func(_ string, d os.DirEntry, _ error) error {
			if d != nil && !d.IsDir() {
				n++
			}
			return nil
		})
		return n
	}
	if n := files(); n != 4 {
		t.Fatalf("%d files kept, want init and 3 segments", n)
	}
	expect(t, x.do("DELETE", "/api/v1/downloads/"+dl.ID, x.ann, nil), http.StatusNoContent, "")
	x.svc.sweepDownloads(ctx)
	if n := files(); n != 0 {
		t.Errorf("%d files left after the sweep", n)
	}
	if l := x.list(x.ann); len(l.Downloads) != 0 {
		t.Errorf("list after delete %+v", l)
	}
}

// A 720p copy of the 1080p film converts the video, so it takes a
// conversion slot; a play that needs the only slot takes it back, and
// the copy waits to start over.
func TestDownloadYieldsToPlay(t *testing.T) {
	x := newDLFixture(t, 1, mp4Probe, "FAKE_MODE=forever", "FAKE_DELAY=50ms")
	ctx := context.Background()
	w := x.do("POST", "/api/v1/downloads", x.ann, map[string]any{"item": x.heat.String(), "height": 720})
	expect(t, w, http.StatusCreated, "")
	dl := decode[Download](t, w)
	rows, err := x.svc.downloadRows(ctx, `WHERE d.id = ?`, dl.ID)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	set, _ := x.svc.downloadSettings(ctx)
	done := make(chan error, 1)
	go func() { done <- x.svc.makeDownload(ctx, &rows[0], set) }()
	deadline := time.Now().Add(10 * time.Second)
	for x.list(x.ann).Downloads[0].State != downloadPreparing {
		if time.Now().After(deadline) {
			t.Fatal("copy never started")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// A second background job finds no slot.
	if b, _, ok := x.mgr.StartBackground(ctx); ok {
		b.Release()
		t.Fatal("a second background slot")
	}
	src := x.playSource(x.root, "fakeplay", "films")
	tk := x.play(x.ann, source.Ref{Source: src, Item: "m1"}, transcodeProfile)
	if tk.Method != "transcode" {
		t.Fatalf("ticket %+v", tk)
	}
	select {
	case err := <-done:
		if !errors.Is(err, playback.ErrYielded) {
			t.Fatalf("copy ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("copy kept its slot")
	}
	args := fakeArgs(t, x.ffmpegDir)
	if first := strings.Join(args[0], " "); !strings.Contains(first, "scale") && !strings.Contains(first, "720") {
		t.Errorf("copy not scaled to 720: %s", first)
	}
}

func TestRewriteDownloadPlaylist(t *testing.T) {
	pl := "#EXTM3U\n#EXT-X-MAP:URI=\"r0_init.mp4\"\n#EXTINF:6.000000,\nr0_seg000000.m4s\n#EXT-X-ENDLIST\n"
	got := rewriteDownloadPlaylist(pl, func(n string) string { return "https://x/" + n + "?s=1" })
	want := "#EXTM3U\n#EXT-X-MAP:URI=\"https://x/r0_init.mp4?s=1\"\n#EXTINF:6.000000,\nhttps://x/r0_seg000000.m4s?s=1\n#EXT-X-ENDLIST\n"
	if got != want {
		t.Errorf("got\n%s", got)
	}
	if !downloadFileListed(pl, "r0_init.mp4") || !downloadFileListed(pl, "r0_seg000000.m4s") ||
		downloadFileListed(pl, "../secret") || downloadFileListed(pl, "#EXTM3U") {
		t.Error("listed files")
	}
}

// Asking again for a ready copy keeps it; once the server no longer keeps
// its files, asking again makes it anew.
func TestDownloadAskAgain(t *testing.T) {
	x := newDLFixture(t, 0, mp4Probe, "FAKE_MODE=ok")
	ctx := context.Background()
	w := x.do("POST", "/api/v1/downloads", x.ann, map[string]any{"item": x.heat.String()})
	expect(t, w, http.StatusCreated, "")
	dl := decode[Download](t, w)
	if !x.svc.nextDownload(ctx) {
		t.Fatal("no copy made")
	}
	again := func() Download {
		t.Helper()
		w := x.do("POST", "/api/v1/downloads", x.ann, map[string]any{"item": x.heat.String()})
		expect(t, w, http.StatusOK, "")
		return decode[Download](t, w)
	}
	if d := again(); d.ID != dl.ID || d.State != downloadReady || d.PlaylistURL == "" {
		t.Fatalf("asked again while ready %+v", d)
	}
	if _, err := x.svc.st.W.ExecContext(ctx, `UPDATE download_files SET delete_at = ?`, time.Now().Add(-time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	if d := again(); d.ID != dl.ID || d.State != downloadQueued || d.PlaylistURL != "" {
		t.Fatalf("asked again once swept %+v", d)
	}
	if !x.svc.nextDownload(ctx) {
		t.Fatal("no copy made again")
	}
	if l := x.list(x.ann); len(l.Downloads) != 1 || l.Downloads[0].State != downloadReady || l.Downloads[0].PlaylistURL == "" {
		t.Fatalf("made again %+v", l)
	}
}

// TestDownloadHeightChangedWhileProbing: a copy asked for again at another
// height while the worker probed the first ask isn't made at the old one.
func TestDownloadHeightChangedWhileProbing(t *testing.T) {
	x := newDLFixture(t, 0, mp4Probe, "FAKE_MODE=ok")
	ctx := context.Background()
	w := x.do("POST", "/api/v1/downloads", x.ann, map[string]any{"item": x.heat.String(), "height": 720})
	expect(t, w, http.StatusCreated, "")
	dl := decode[Download](t, w)
	set, err := x.svc.downloadSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := x.svc.downloadRows(ctx, `WHERE d.id = ?`, dl.ID)
	if err != nil || len(rows) != 1 || rows[0].height != 720 {
		t.Fatalf("rows %+v %v", rows, err)
	}
	// The member asks again at 1080p while the worker holds the 720p row.
	w = x.do("POST", "/api/v1/downloads", x.ann, map[string]any{"item": x.heat.String(), "height": 1080})
	expect(t, w, http.StatusOK, "")
	if err := x.svc.makeDownload(ctx, &rows[0], set); err != nil {
		t.Fatal(err)
	}
	var state string
	var height int
	if err := x.svc.st.R.QueryRow(`SELECT state, height FROM downloads WHERE id = ?`, dl.ID).Scan(&state, &height); err != nil {
		t.Fatal(err)
	}
	if state != downloadQueued || height != 1080 {
		t.Fatalf("the stale run claimed the copy: %s at %d", state, height)
	}
}

func TestDownloadWorkerRecovery(t *testing.T) {
	x := newDLFixture(t, 0, mp4Probe, "FAKE_MODE=ok")
	ctx := t.Context()
	w := x.do("POST", "/api/v1/downloads", x.ann, map[string]any{"item": x.heat.String()})
	expect(t, w, 201, "")
	dl := decode[Download](t, w)
	x.exec("UPDATE downloads SET state='preparing',files_prefix='old' WHERE id=?", dl.ID)
	rows, err := x.svc.downloadRows(ctx, "WHERE d.id=?", dl.ID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("read: %v", err)
	}
	old := rows[0]
	x.exec("UPDATE downloads SET files_prefix='new' WHERE id=?", dl.ID)
	x.exec("INSERT INTO download_files(prefix,download_id,delete_at) VALUES('new',?,4000000000)", dl.ID)
	x.svc.requeueDownload(ctx, old, false, false, "")
	check := func(state string, until int64) {
		t.Helper()
		var got string
		var at int64
		if err := x.st.R.QueryRow("SELECT d.state,f.delete_at FROM downloads d JOIN download_files f ON f.download_id=d.id WHERE f.prefix='new'").Scan(&got, &at); err != nil || got != state || at != until {
			t.Fatalf("got %s %d, err %v", got, at, err)
		}
	}
	check(downloadPreparing, 4000000000)
	fail, unfail := `CREATE TRIGGER fail_reset BEFORE UPDATE ON downloads BEGIN SELECT RAISE(ABORT,'temporary failure'); END`, "DROP TRIGGER fail_reset"
	if x.st.Postgres {
		fail = `/* reeltinee:raw */ CREATE FUNCTION fail_reset() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN RAISE EXCEPTION 'temporary failure'; END $$;
			CREATE TRIGGER fail_reset BEFORE UPDATE ON downloads FOR EACH ROW EXECUTE FUNCTION fail_reset()`
		unfail += " ON downloads"
	}
	x.exec(fail)
	term := x.svc.cluster.Term()
	if x.svc.resetDownloads(ctx, term) == nil {
		t.Fatal("reset succeeded")
	}
	check(downloadPreparing, 4000000000)
	x.exec(unfail)
	if err := x.svc.resetDownloads(ctx, term); err != nil {
		t.Fatal(err)
	}
	if x.count("SELECT count(*) FROM downloads WHERE state='queued' AND files_prefix=''") != 1 || x.count("SELECT count(*) FROM download_files WHERE delete_at<4000000000") != 1 {
		t.Error("retry did not recover job and files")
	}
}

func TestOfflinePositionOrder(t *testing.T) {
	f := newFixture(t, 0)
	uid, tok := f.user("root", true)
	ref := source.Ref{Source: f.playSource(tok, "fakeplay", "films"), Item: "m1"}
	a, err := f.svc.accessForProfile(t.Context(), uid, uid, true)
	if err != nil {
		t.Fatal(err)
	}
	v := a.sources[ref.Source]
	v.localState = true
	for _, n := range []int64{10, 40, 20} {
		at := time.Unix(1000+n, 0)
		ms := n * 1000
		f.svc.syncPosition(t.Context(), a, v, ref, downloadRow{durationMs: 100000}, DownloadSyncEntry{PositionMs: &ms, WatchedAt: &at}, downloadPlays{})
	}
	if p, err := f.svc.watch.Get(t.Context(), uid, ref); err != nil || p.At != 40*time.Second {
		t.Fatalf("wrong offline position %+v %v", p, err)
	}
}

func TestOfflineHistoryUnavailable(t *testing.T) {
	x := newDLFixture(t, 0, mp4Probe)
	w := x.do("POST", "/api/v1/downloads", x.ann, map[string]any{"item": x.heat.String()})
	expect(t, w, 201, "")
	dl := decode[Download](t, w)
	at := time.Unix(1000, 0)
	ms := int64(30000)
	out := x.sync(x.ann, DownloadSyncEntry{ID: dl.ID, PositionMs: &ms, WatchedAt: &at})
	if len(out.Renewed) != 1 || len(out.Pending) != 1 || out.Pending[0] != dl.ID || len(x.jf.requests("/UserItems/"+jfHeat+"/UserData")) != 0 {
		t.Fatalf("expected renewal with pending position: %+v", out)
	}
}

func TestOfflineMissingDates(t *testing.T) {
	x := newDLFixture(t, 0, mp4Probe)
	w := x.do("POST", "/api/v1/downloads", x.ann, map[string]any{"item": x.heat.String()})
	expect(t, w, 201, "")
	dl := decode[Download](t, w)
	at := time.Unix(1000, 0)
	ms := int64(30000)
	for _, tc := range []struct {
		name            string
		state           map[string]any
		watched         *time.Time
		writes, pending int
	}{
		{"played", map[string]any{"Played": true}, &at, 0, 0},
		{"position", map[string]any{"PlaybackPositionTicks": 10000000}, &at, 0, 0},
		{"bad date", map[string]any{"LastPlayedDate": "invalid"}, &at, 0, 1},
		{"empty", map[string]any{}, &at, 1, 0},
		{"omitted", map[string]any{}, nil, 1, 0},
		{"zero", map[string]any{}, &time.Time{}, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x.jf.mu.Lock()
			x.jf.heatState = tc.state
			x.jf.mu.Unlock()
			path := "/UserItems/" + jfHeat + "/UserData"
			before := len(x.jf.requests(path))
			out := x.sync(x.ann, DownloadSyncEntry{ID: dl.ID, PositionMs: &ms, WatchedAt: tc.watched})
			writes := len(x.jf.requests(path)) - before
			if len(out.Renewed) != 1 || len(out.Pending) != tc.pending || writes != tc.writes {
				t.Errorf("renewals %d, pending %d, writes %d", len(out.Renewed), len(out.Pending), writes)
			}
		})
	}
}
