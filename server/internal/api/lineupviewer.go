package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/lineup"
	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/source"
)

// What viewers see of the lineup beyond each source's channels: custom
// groups across sources and favorites lists as categories of their own,
// and backup channels that playback falls over to.
//
// A custom group is a category "lineup:<id>" in each source's slice (see
// catalog/lineup.go); viewers get one category for it, whatever the
// sources, with the ref lineupRef("g", id). A favorites list is a category
// with the ref lineupRef("l", id): its channels in the list's order, each
// under its name in the list, if it has one.

// lineupSource is the source part of the lineup's category refs. Source
// IDs are random, so it is never a source's.
const lineupSource = "lineup"

func lineupRef(kind, id string) string {
	return source.Ref{Source: lineupSource, Item: kind + ":" + id}.String()
}

// lineupCategories are the custom groups and favorites lists with a
// channel the caller can see, in order: groups, then lists.
func (s *Service) lineupCategories(ctx context.Context, a *access) ([]CategoryJSON, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT id, kind, name FROM channel_groups ORDER BY kind = 'list', position, name`)
	if err != nil {
		return nil, err
	}
	type grp struct{ id, kind, name string }
	var gs []grp
	for rows.Next() {
		var g grp
		if err := rows.Scan(&g.id, &g.kind, &g.name); err != nil {
			rows.Close()
			return nil, err
		}
		gs = append(gs, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(gs) == 0 {
		return nil, err
	}
	out := []CategoryJSON{}
	for _, g := range gs {
		n := 0
		if g.kind == "list" {
			es, err := s.listEntries(ctx, a, g.id)
			if err != nil {
				return nil, err
			}
			n = len(es)
		} else {
			for _, v := range a.sources {
				var c int
				s.st.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM catalog_items WHERE source_id = ? AND view_key = ? AND kind = 'channel' AND category = ?`,
					v.id, v.scope.ViewKey, lineup.GroupCategory(g.id)).Scan(&c)
				n += c
			}
		}
		if n == 0 {
			continue
		}
		kind := "g"
		if g.kind == "list" {
			kind = "l"
		}
		out = append(out, CategoryJSON{ID: lineupRef(kind, g.id), Kind: string(source.KindChannel), Name: g.name, Items: n,
			Source: SourceBrief{ID: lineupSource, Name: "Reeltinee", Kind: lineupSource}})
	}
	return out, nil
}

// listEntries are a favorites list's channels the caller can see, in the
// list's order, each titled by its name in the list, if any.
func (s *Service) listEntries(ctx context.Context, a *access, listID string) ([]catalog.Entry, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT source_id, item_id, COALESCE(name, '') FROM channel_list_items WHERE list_id = ? ORDER BY position`, listID)
	if err != nil {
		return nil, err
	}
	type member struct{ src, item, name string }
	var ms []member
	for rows.Next() {
		var m member
		if err := rows.Scan(&m.src, &m.item, &m.name); err != nil {
			rows.Close()
			return nil, err
		}
		ms = append(ms, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []catalog.Entry{}
	for _, m := range ms {
		v, ok := a.sources[m.src]
		if !ok {
			continue
		}
		e, err := s.cat.Get(ctx, a.catalog, catalog.ItemKey{SourceID: m.src, ViewKey: v.scope.ViewKey, ItemID: m.item})
		if errors.Is(err, catalog.ErrNotFound) || (err == nil && e.Kind != source.KindChannel) {
			continue // hidden, or gone from its source
		}
		if err != nil {
			return nil, err
		}
		if m.name != "" {
			e.Title = m.name
		}
		out = append(out, e)
	}
	return out, nil
}

// lineupPage is a page of a lineup category's channels: item is the
// category ref's item ("g:<id>" or "l:<id>"). ok is false for an unknown
// kind. A list comes whole, on one page.
func (s *Service) lineupPage(ctx context.Context, a *access, o catalog.ListOptions, item string) (catalog.Page, bool, error) {
	kind, gid, _ := strings.Cut(item, ":")
	switch kind {
	case "g":
		o.Category = catalog.CategoryRef{ID: lineup.GroupCategory(gid)}
		p, err := s.cat.Channels(ctx, o)
		return p, true, err
	case "l":
		if o.Cursor != "" {
			return catalog.Page{}, true, nil
		}
		es, err := s.listEntries(ctx, a, gid)
		return catalog.Page{Items: es}, true, err
	}
	return catalog.Page{}, false, nil
}

// ---- Backups and duplicates ----

// BackupsRequest is PUT /admin/channels/{ref}/backups.
type BackupsRequest struct {
	Refs []string `json:"refs"`
}

// maxBackups caps a channel's backups.
const maxBackups = 5

func (s *Service) adminBackupsPut(w http.ResponseWriter, r *http.Request) {
	k, ok := channelRef(w, r)
	if !ok {
		return
	}
	var req BackupsRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if !s.channelExists(r.Context(), k) {
		notFound(w)
		return
	}
	if len(req.Refs) > maxBackups {
		badRequest(w, "at most %d backups", maxBackups)
		return
	}
	var keys []lineup.Key
	for _, raw := range req.Refs {
		ref, err := source.ParseRef(raw)
		b := lineup.Key{SourceID: ref.Source, ItemID: ref.Item}
		if err != nil || b == k || slices.Contains(keys, b) || !s.channelExists(r.Context(), b) {
			badRequest(w, "backups are other channels, each once")
			return
		}
		keys = append(keys, b)
	}
	if err := s.st.Tx(r.Context(), func(tx *sql.Tx) error { return setBackups(r.Context(), tx, k, keys) }); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.adminChannelGet(w, r)
}

func setBackups(ctx context.Context, tx *sql.Tx, k lineup.Key, keys []lineup.Key) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM channel_backups WHERE source_id = ? AND item_id = ?`, k.SourceID, k.ItemID); err != nil {
		return err
	}
	for i, b := range keys {
		if _, err := tx.ExecContext(ctx, `INSERT INTO channel_backups (source_id, item_id, position, backup_source_id, backup_item_id) VALUES (?, ?, ?, ?, ?)`,
			k.SourceID, k.ItemID, i, b.SourceID, b.ItemID); err != nil {
			return err
		}
	}
	return nil
}

// DuplicateGroup is channels with the same name, as viewers see them.
type DuplicateGroup struct {
	Name     string             `json:"name"`
	Channels []DuplicateChannel `json:"channels"`
}

// DuplicateChannel is one of a DuplicateGroup.
type DuplicateChannel struct {
	AdminChannelBrief
	Number  float64  `json:"number"`
	Hidden  bool     `json:"hidden"`
	Backups []string `json:"backups"`
}

// DuplicateList is GET /admin/channels/duplicates.
type DuplicateList struct {
	Groups []DuplicateGroup `json:"groups"`
}

func (s *Service) adminDuplicates(w http.ResponseWriter, r *http.Request) {
	lc, err := s.loadLineup(r.Context(), nil)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	byName := map[string][]catalog.LineupChannel{}
	var order []string
	for _, c := range lc.st.Channels {
		if lc.lost[c.Source.Key] {
			continue
		}
		n := lineup.NormName(c.Result.Title)
		if n == "" {
			continue
		}
		if _, ok := byName[n]; !ok {
			order = append(order, n)
		}
		byName[n] = append(byName[n], c)
	}
	out := DuplicateList{Groups: []DuplicateGroup{}}
	for _, n := range order {
		cs := byName[n]
		if len(cs) < 2 {
			continue
		}
		g := DuplicateGroup{Name: cs[0].Result.Title}
		for _, c := range cs {
			k := c.Source.Key
			d := DuplicateChannel{AdminChannelBrief: AdminChannelBrief{Ref: source.Ref{Source: k.SourceID, Item: k.ItemID}.String(),
				Name: c.Result.Title, Source: lc.sources[k.SourceID].Name}, Number: c.Result.Number, Hidden: c.Result.Hidden, Backups: []string{}}
			for _, b := range lc.backups[k] {
				d.Backups = append(d.Backups, source.Ref{Source: b.SourceID, Item: b.ItemID}.String())
			}
			g.Channels = append(g.Channels, d)
		}
		out.Groups = append(out.Groups, g)
	}
	slices.SortStableFunc(out.Groups, func(a, b DuplicateGroup) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	httpapi.JSON(w, http.StatusOK, out)
}

// MergeRequest is POST /admin/channels/duplicates/merge: keep one
// channel, hide the others and make them its backups, in order.
type MergeRequest struct {
	Keep   string   `json:"keep"`
	Others []string `json:"others"`
}

func (s *Service) adminMergeDuplicates(w http.ResponseWriter, r *http.Request) {
	var req MergeRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	kr, err := source.ParseRef(req.Keep)
	keep := lineup.Key{SourceID: kr.Source, ItemID: kr.Item}
	if err != nil || len(req.Others) == 0 || len(req.Others) > maxBackups || !s.channelExists(r.Context(), keep) {
		badRequest(w, "keep is a channel, others 1 to %d other channels", maxBackups)
		return
	}
	var others []lineup.Key
	for _, raw := range req.Others {
		ref, err := source.ParseRef(raw)
		o := lineup.Key{SourceID: ref.Source, ItemID: ref.Item}
		if err != nil || o == keep || slices.Contains(others, o) || !s.channelExists(r.Context(), o) {
			badRequest(w, "others are other channels, each once")
			return
		}
		others = append(others, o)
	}
	by, at := userID(r), time.Now().Unix()
	err = s.st.Tx(r.Context(), func(tx *sql.Tx) error {
		if err := saveEdit(r.Context(), tx, keep, map[string]any{"hidden": 0}, 0, by, at); err != nil {
			return err
		}
		for _, o := range others {
			if err := saveEdit(r.Context(), tx, o, map[string]any{"hidden": 1}, 0, by, at); err != nil {
				return err
			}
		}
		return setBackups(r.Context(), tx, keep, others)
	})
	if err == nil {
		err = s.applyLineup(r.Context())
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, BulkResult{Changed: len(others) + 1})
}

// ---- Failover ----

type liveBackup struct {
	ref source.Ref
	v   visible
}

// liveBackups are ref's backup channels the caller's access reaches, in
// order. A backup is often hidden (a duplicate merged into ref): an
// admin chose it, so it plays all the same, but for a kids profile only
// within its live categories (kidsChannelOK), as any channel.
func (s *Service) liveBackups(ctx context.Context, a *access, ref source.Ref) []liveBackup {
	rows, err := s.st.R.QueryContext(ctx, `SELECT backup_source_id, backup_item_id FROM channel_backups
		WHERE source_id = ? AND item_id = ? ORDER BY position`, ref.Source, ref.Item)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []liveBackup
	for rows.Next() {
		var b source.Ref
		if rows.Scan(&b.Source, &b.Item) != nil {
			return out
		}
		if v, ok := a.sources[b.Source]; ok && source.Has(v.src, source.Play) {
			out = append(out, liveBackup{b, v})
		}
	}
	if rows.Err() != nil || !a.restricted() {
		return out
	}
	rows.Close() // kidsChannelOK reads the store too
	return slices.DeleteFunc(out, func(b liveBackup) bool { return !s.kidsChannelOK(ctx, a, b.ref.Source, b.ref.Item) })
}

// failsOver reports whether a channel's failed start should try its
// backups: the source gave no stream, couldn't be read, or has no free
// tuner.
func failsOver(err error) bool {
	if errors.Is(err, playback.ErrSourceBusy) {
		return true
	}
	var ce *channelError
	return errors.As(err, &ce) && (ce.channel || ce.code == "source_unavailable")
}
