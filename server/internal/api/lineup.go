package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reeltinee/reeltinee/internal/catalog"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/lineup"
	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/store"
)

// Channel and guide management: the admin API over the lineup (package
// lineup, catalog/lineup.go). Every change is stored apart from what the
// sources send, then applied to the catalog at once (Catalog.ApplyLineup),
// so viewers see it without a re-index. Objects carry a version: a PATCH or
// DELETE that sends a stale one is a 409 conflict.

// AdminChannel is a channel as the channels page shows it.
type AdminChannel struct {
	Ref          string              `json:"ref"`
	Source       AdminChannelSource  `json:"source"`
	SourceValues AdminChannelValues  `json:"source_values"`
	Effective    AdminChannelValues  `json:"effective"`
	Edit         *AdminChannelEdit   `json:"edit,omitempty"`
	SetBy        lineup.SetBy        `json:"set_by"`
	Guide        AdminChannelGuide   `json:"guide"`
	Placeholder  int                 `json:"placeholder_min"`
	Review       string              `json:"review"` // "reviewed" or "waiting"
	Lost         bool                `json:"lost"`
	Backups      []AdminChannelBrief `json:"backups,omitempty"`
	// Now is the program on now, by the effective guide; Next, on GET of
	// one channel, the few after it.
	Now  *ProgrammeBrief  `json:"now,omitempty"`
	Next []ProgrammeBrief `json:"next,omitempty"`
}

// AdminChannelSource is the channel's source.
type AdminChannelSource struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// AdminChannelValues are a channel's presentation fields.
type AdminChannelValues struct {
	Name   string       `json:"name"`
	Number float64      `json:"number"`
	Group  *AdminGroupR `json:"group,omitempty"`
	Image  string       `json:"image,omitempty"`
	EPGID  string       `json:"epg_id,omitempty"`
	Hidden bool         `json:"hidden"`
}

// AdminGroupR names a group: a source group (ref is the category ref) or
// a custom group (custom true, ref is its ID).
type AdminGroupR struct {
	Ref    string `json:"ref"`
	Name   string `json:"name"`
	Custom bool   `json:"custom,omitempty"`
}

// AdminChannelEdit is what an admin set on a channel.
type AdminChannelEdit struct {
	Name        *string   `json:"name,omitempty"`
	Number      *float64  `json:"number,omitempty"`
	Group       *string   `json:"group,omitempty"`
	Image       *string   `json:"image,omitempty"`
	Hidden      *bool     `json:"hidden,omitempty"`
	GuideMode   *string   `json:"guide_mode,omitempty"`
	GuideID     *string   `json:"guide_id,omitempty"`
	GuideChan   *string   `json:"guide_channel,omitempty"`
	OffsetMin   *int      `json:"offset_min,omitempty"`
	Placeholder *int      `json:"placeholder_min,omitempty"`
	Version     int       `json:"version"`
	UpdatedAt   time.Time `json:"updated_at"`
	UpdatedBy   string    `json:"updated_by,omitempty"`
}

// AdminChannelGuide is where a channel's programs come from.
type AdminChannelGuide struct {
	GuideID   string `json:"guide_id,omitempty"` // "" for the source's own guide
	GuideName string `json:"guide_name,omitempty"`
	ChannelID string `json:"channel_id,omitempty"`
	Method    string `json:"method"`
	OffsetMin int    `json:"offset_min"`
	// Icon is the matched guide channel's logo, on GET of one channel,
	// for the edit page's "Use the guide's".
	Icon string `json:"icon,omitempty"`
}

// AdminChannelBrief names another channel.
type AdminChannelBrief struct {
	Ref    string `json:"ref"`
	Name   string `json:"name"`
	Source string `json:"source"`
}

// AdminChannelList is GET /api/v1/admin/channels.
type AdminChannelList struct {
	Channels []AdminChannel `json:"channels"`
	Counts   map[string]int `json:"counts"`
	Total    int            `json:"total"` // channels the filter matches
	Next     string         `json:"next,omitempty"`
}

// channelStates are the channels page's quick filters.
var channelStates = []string{"shown", "hidden", "no_guide", "placeholder", "edited", "review", "lost"}

type lineupCtx struct {
	st      *catalog.LineupState
	sources map[string]AdminChannelSource
	groups  map[string]lineup.Group
	guides  map[string]string // name by ID
	edits   map[lineup.Key]AdminChannelEdit
	lost    map[lineup.Key]bool
	srcCats map[[2]string]string // source group names by (source, category)
	backups map[lineup.Key][]lineup.Key
	names   map[lineup.Key]string
}

func (s *Service) loadLineup(ctx context.Context, edit func(*lineup.Config)) (*lineupCtx, error) {
	st, err := s.cat.LineupWith(ctx, edit)
	if err != nil {
		return nil, err
	}
	lc := &lineupCtx{st: st, sources: map[string]AdminChannelSource{}, groups: map[string]lineup.Group{},
		guides: map[string]string{}, edits: map[lineup.Key]AdminChannelEdit{}, lost: map[lineup.Key]bool{},
		srcCats: map[[2]string]string{}, backups: map[lineup.Key][]lineup.Key{}, names: map[lineup.Key]string{}}
	for _, g := range st.Config.Groups {
		lc.groups[g.ID] = g
	}
	rows, err := s.st.R.QueryContext(ctx, `SELECT id, name, kind FROM sources`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var a AdminChannelSource
		if err := rows.Scan(&a.ID, &a.Name, &a.Kind); err != nil {
			rows.Close()
			return nil, err
		}
		lc.sources[a.ID] = a
	}
	rows.Close()
	rows, err = s.st.R.QueryContext(ctx, `SELECT id, name FROM guide_sources`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var gid, name string
		if err := rows.Scan(&gid, &name); err != nil {
			rows.Close()
			return nil, err
		}
		lc.guides[gid] = name
	}
	rows.Close()
	rows, err = s.st.R.QueryContext(ctx, `SELECT e.source_id, e.item_id, e.name, e.number, e.group_id, e.image, e.hidden,
			e.guide_mode, e.guide_id, e.guide_channel, e.offset_min, e.placeholder, e.version, e.updated_at,
			COALESCE(u.username, ''), e.lost_at IS NOT NULL
		FROM channel_edits e LEFT JOIN users u ON u.id = e.updated_by`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k lineup.Key
		var e AdminChannelEdit
		var name, group, image, mode, gid, gch sql.NullString
		var num sql.NullFloat64
		var hidden sql.NullBool
		var off, ph sql.NullInt64
		var at int64
		var lost bool
		if err := rows.Scan(&k.SourceID, &k.ItemID, &name, &num, &group, &image, &hidden, &mode, &gid, &gch, &off, &ph,
			&e.Version, &at, &e.UpdatedBy, &lost); err != nil {
			rows.Close()
			return nil, err
		}
		e.Name, e.Number, e.Group, e.Image, e.Hidden = nullStr(name), nullFloat(num), nullStr(group), nullStr(image), nullBool(hidden)
		e.GuideMode, e.GuideID, e.GuideChan, e.OffsetMin, e.Placeholder = nullStr(mode), nullStr(gid), nullStr(gch), nullInt(off), nullInt(ph)
		e.UpdatedAt = time.Unix(at, 0).UTC()
		lc.edits[k] = e
		lc.lost[k] = lost
	}
	rows.Close()
	rows, err = s.st.R.QueryContext(ctx, `SELECT DISTINCT source_id, category_id, name FROM catalog_channel_groups`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var src, cat, name string
		if err := rows.Scan(&src, &cat, &name); err != nil {
			rows.Close()
			return nil, err
		}
		lc.srcCats[[2]string{src, cat}] = name
	}
	rows.Close()
	rows, err = s.st.R.QueryContext(ctx, `SELECT source_id, item_id, backup_source_id, backup_item_id FROM channel_backups ORDER BY position`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k, b lineup.Key
		if err := rows.Scan(&k.SourceID, &k.ItemID, &b.SourceID, &b.ItemID); err != nil {
			rows.Close()
			return nil, err
		}
		lc.backups[k] = append(lc.backups[k], b)
	}
	rows.Close()
	for _, c := range st.Channels {
		lc.names[c.Source.Key] = c.Result.Title
	}
	return lc, rows.Err()
}

func nullStr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	return &v.String
}

func nullFloat(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	return &v.Float64
}

func nullBool(v sql.NullBool) *bool {
	if !v.Valid {
		return nil
	}
	return &v.Bool
}

func nullInt(v sql.NullInt64) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int64)
	return &n
}

func (lc *lineupCtx) groupRef(src, cat string) *AdminGroupR {
	if cat == "" {
		return nil
	}
	if gid, ok := lineup.GroupFromCategory(cat); ok {
		return &AdminGroupR{Ref: gid, Name: lc.groups[gid].Name, Custom: true}
	}
	return &AdminGroupR{Ref: source.Ref{Source: src, Item: cat}.String(), Name: lc.srcCats[[2]string{src, cat}]}
}

func (s *Service) adminChannel(lc *lineupCtx, c catalog.LineupChannel) AdminChannel {
	k := c.Source.Key
	r := c.Result
	out := AdminChannel{
		Ref:    source.Ref{Source: k.SourceID, Item: k.ItemID}.String(),
		Source: lc.sources[k.SourceID],
		SourceValues: AdminChannelValues{Name: c.Source.Title, Number: c.Source.Number,
			Group: lc.groupRef(k.SourceID, c.Source.Category), Image: s.img.path(k.SourceID, c.Source.Image), EPGID: c.Source.EPGID},
		Effective: AdminChannelValues{Name: r.Title, Number: r.Number, Group: lc.groupRef(k.SourceID, r.Category),
			Image: s.img.path(k.SourceID, r.Image), Hidden: r.Hidden},
		SetBy:       r.SetBy,
		Guide:       AdminChannelGuide{GuideID: r.GuideID, GuideName: lc.guides[r.GuideID], ChannelID: r.GuideChannel, Method: r.GuideMethod, OffsetMin: r.OffsetMin},
		Placeholder: r.PlaceholderMin,
		Review:      "reviewed",
		Lost:        lc.lost[k],
	}
	if r.Waiting {
		out.Review = "waiting"
	}
	if e, ok := lc.edits[k]; ok {
		out.Edit = &e
	}
	for _, b := range lc.backups[k] {
		out.Backups = append(out.Backups, AdminChannelBrief{Ref: source.Ref{Source: b.SourceID, Item: b.ItemID}.String(),
			Name: lc.names[b], Source: lc.sources[b.SourceID].Name})
	}
	return out
}

// channelFilter is GET /admin/channels' query, also a bulk change's filter.
type channelFilter struct {
	Q      string `json:"q,omitempty"`
	Source string `json:"source,omitempty"`
	Group  string `json:"group,omitempty"` // a source group ref or a custom group ID
	State  string `json:"state,omitempty"`
}

func (f channelFilter) validate() error {
	if f.State != "" && !slices.Contains(channelStates, f.State) {
		return &userError{"state is one of " + strings.Join(channelStates, ", ")}
	}
	return nil
}

func (lc *lineupCtx) state(c catalog.LineupChannel, state string) bool {
	r := c.Result
	switch state {
	case "shown":
		return !r.Hidden
	case "hidden":
		return r.Hidden
	case "no_guide":
		return (r.GuideMethod == "none" || r.GuideChannel == "") && r.PlaceholderMin == 0
	case "placeholder":
		return r.PlaceholderMin > 0 && (r.GuideMethod == "none" || r.GuideChannel == "")
	case "edited":
		return c.Edited
	case "review":
		return r.Waiting
	case "lost":
		return false // lost edits have no channel; see lostEdits
	}
	return true
}

func (lc *lineupCtx) matches(c catalog.LineupChannel, f channelFilter) bool {
	if f.Source != "" && c.Source.SourceID != f.Source {
		return false
	}
	if f.Group != "" {
		if ref, err := source.ParseRef(f.Group); err == nil && ref.Source == c.Source.SourceID {
			if c.Source.Category != ref.Item {
				return false
			}
		} else if c.Result.Group != f.Group {
			return false
		}
	}
	if f.State != "" && !lc.state(c, f.State) {
		return false
	}
	if q := strings.ToLower(strings.TrimSpace(f.Q)); q != "" {
		hay := strings.ToLower(c.Result.Title + "\x00" + c.Source.Title + "\x00" + c.Source.EPGID + "\x00" +
			strconv.FormatFloat(c.Result.Number, 'f', -1, 64))
		if !strings.Contains(hay, q) {
			return false
		}
	}
	return true
}

func (s *Service) adminChannels(w http.ResponseWriter, r *http.Request) {
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	f := channelFilter{Q: q.Get("q"), Source: q.Get("source"), Group: q.Get("group"), State: q.Get("state")}
	if err := f.validate(); err != nil {
		badRequest(w, "%s", err.Error())
		return
	}
	limit, ok := limitParam(w, r, 500)
	if !ok {
		return
	}
	if limit == 0 {
		limit = 100
	}
	offset := 0
	if c := q.Get("cursor"); c != "" {
		n, err := strconv.Atoi(c)
		if err != nil || n < 0 {
			badRequest(w, "bad cursor")
			return
		}
		offset = n
	}
	sortBy := q.Get("sort")
	if sortBy != "" && sortBy != "number" && sortBy != "name" && sortBy != "source" {
		badRequest(w, "sort is number, name or source")
		return
	}
	lc, err := s.loadLineup(r.Context(), nil)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// Every state is in counts, 0 when no channel is in it.
	out := AdminChannelList{Channels: []AdminChannel{}, Counts: map[string]int{"all": 0}}
	for _, st := range channelStates {
		out.Counts[st] = 0
	}
	var hits []catalog.LineupChannel
	base := f
	base.State = ""
	for _, c := range lc.st.Channels {
		if !lc.matches(c, base) {
			continue
		}
		for _, st := range channelStates {
			if lc.state(c, st) {
				out.Counts[st]++
			}
		}
		out.Counts["all"]++
		if f.State == "" || lc.state(c, f.State) {
			hits = append(hits, c)
		}
	}
	out.Counts["lost"] = 0 // edits that lost their channel, not channels
	for _, l := range lc.lost {
		if l {
			out.Counts["lost"]++
		}
	}
	sortChannels(hits, sortBy)
	out.Total = len(hits)
	if f.State == "lost" {
		out.Total = 0
	}
	for i := offset; i < len(hits) && i < offset+limit; i++ {
		ac := s.adminChannel(lc, hits[i])
		if a != nil {
			ac.Now, _ = s.nowFor(r.Context(), a, hits[i].Source.Key, hits[i].Result.EPGID, 0)
		}
		out.Channels = append(out.Channels, ac)
	}
	if offset+limit < len(hits) {
		out.Next = strconv.Itoa(offset + limit)
	}
	httpapi.JSON(w, http.StatusOK, out)
}

func sortChannels(cs []catalog.LineupChannel, by string) {
	slices.SortStableFunc(cs, func(a, b catalog.LineupChannel) int {
		switch by {
		case "name":
			if c := strings.Compare(strings.ToLower(a.Result.Title), strings.ToLower(b.Result.Title)); c != 0 {
				return c
			}
		case "source":
			if c := strings.Compare(a.Source.SourceID, b.Source.SourceID); c != 0 {
				return c
			}
		}
		if a.Result.Hidden != b.Result.Hidden {
			if a.Result.Hidden {
				return 1
			}
			return -1
		}
		if a.Result.Number != b.Result.Number {
			if a.Result.Number < b.Result.Number {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Source.SourceID+"\x00"+a.Source.ItemID, b.Source.SourceID+"\x00"+b.Source.ItemID)
	})
}

// channelRef reads {ref} as a channel key.
func channelRef(w http.ResponseWriter, r *http.Request) (lineup.Key, bool) {
	ref, err := source.ParseRef(r.PathValue("ref"))
	if err != nil {
		notFound(w)
		return lineup.Key{}, false
	}
	return lineup.Key{SourceID: ref.Source, ItemID: ref.Item}, true
}

func (lc *lineupCtx) find(k lineup.Key) (catalog.LineupChannel, bool) {
	for _, c := range lc.st.Channels {
		if c.Source.Key == k {
			return c, true
		}
	}
	return catalog.LineupChannel{}, false
}

func (s *Service) writeAdminChannel(w http.ResponseWriter, r *http.Request, k lineup.Key) {
	lc, err := s.loadLineup(r.Context(), nil)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	c, ok := lc.find(k)
	if !ok {
		notFound(w)
		return
	}
	ac := s.adminChannel(lc, c)
	icon, err := s.matchedGuideIcon(r.Context(), c.Source.SourceID, ac.Guide)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	ac.Guide.Icon = icon
	if a, ok := s.access(w, r); ok {
		ac.Now, ac.Next = s.nowFor(r.Context(), a, c.Source.Key, c.Result.EPGID, 3)
	} else {
		return
	}
	httpapi.JSON(w, http.StatusOK, ac)
}

// matchedGuideIcon is the logo of the guide channel g names: in its guide,
// or in the source's own guide when g.GuideID is "".
func (s *Service) matchedGuideIcon(ctx context.Context, sourceID string, g AdminChannelGuide) (string, error) {
	if g.ChannelID == "" || g.Method == "none" {
		return "", nil
	}
	q := `SELECT c.guide_id, c.icon FROM guide_channels c JOIN guide_sources s ON s.id = c.guide_id
		WHERE c.channel_id = ? AND s.id = ?`
	arg := g.GuideID
	if g.GuideID == "" {
		q = `SELECT c.guide_id, c.icon FROM guide_channels c JOIN guide_sources s ON s.id = c.guide_id
			WHERE c.channel_id = ? AND s.source_id = ?`
		arg = sourceID
	}
	var gid, icon string
	err := s.st.R.QueryRowContext(ctx, q+` LIMIT 1`, g.ChannelID, arg).Scan(&gid, &icon)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return s.guideIcon(gid, icon), nil
}

func (s *Service) adminChannelGet(w http.ResponseWriter, r *http.Request) {
	if k, ok := channelRef(w, r); ok {
		s.writeAdminChannel(w, r, k)
	}
}

// editFields is a PATCH of a channel's edit: each present key sets that
// field, and null clears it (back to the rules and the source).
type editFields map[string]json.RawMessage

// editColumns maps a PATCH's fields to channel_edits' columns.
var editColumns = map[string]string{
	"name": "name", "number": "number", "group": "group_id", "image": "image", "hidden": "hidden",
	"guide_mode": "guide_mode", "guide_id": "guide_id", "guide_channel": "guide_channel",
	"offset_min": "offset_min", "placeholder_min": "placeholder",
}

// editValues validates fields into column values (nil clears).
func (s *Service) editValues(ctx context.Context, f editFields) (map[string]any, error) {
	out := map[string]any{}
	for key, raw := range f {
		if key == "version" {
			continue
		}
		col, ok := editColumns[key]
		if !ok {
			return nil, &userError{"unknown field " + key}
		}
		if string(raw) == "null" {
			out[col] = nil
			continue
		}
		switch key {
		case "name", "guide_channel":
			var v string
			if json.Unmarshal(raw, &v) != nil {
				return nil, &userError{key + " is a string"}
			}
			v = strings.TrimSpace(v)
			if v == "" || utf8.RuneCountInString(v) > lineup.MaxName || strings.ContainsFunc(v, isControl) {
				return nil, &userError{key + " is 1 to 200 characters, no control characters"}
			}
			out[col] = v
		case "number":
			var v float64
			if json.Unmarshal(raw, &v) != nil || v < 0 || v > 1e6 || math.IsNaN(v) {
				return nil, &userError{"number is 0 to 1000000"}
			}
			out[col] = v
		case "group":
			var v string
			if json.Unmarshal(raw, &v) != nil {
				return nil, &userError{"group is a custom group's ID"}
			}
			var kind string
			if err := s.st.R.QueryRowContext(ctx, `SELECT kind FROM channel_groups WHERE id = ?`, v).Scan(&kind); err != nil || kind != "group" {
				return nil, &userError{"no such custom group"}
			}
			out[col] = v
		case "image":
			var v string
			if json.Unmarshal(raw, &v) != nil {
				return nil, &userError{"image is a URL"}
			}
			u, err := url.Parse(strings.TrimSpace(v))
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(v) > 2048 {
				return nil, &userError{"image is an http or https URL"}
			}
			out[col] = u.String()
		case "hidden":
			var v bool
			if json.Unmarshal(raw, &v) != nil {
				return nil, &userError{"hidden is true or false"}
			}
			out[col] = b2i(v)
		case "guide_mode":
			var v string
			json.Unmarshal(raw, &v)
			if v != lineup.GuideAuto && v != lineup.GuideOwn && v != lineup.GuideManual && v != lineup.GuideNone {
				return nil, &userError{"guide_mode is auto, own, manual or none"}
			}
			out[col] = v
		case "guide_id":
			var v string
			json.Unmarshal(raw, &v)
			var n int
			s.st.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM guide_sources WHERE id = ?`, v).Scan(&n)
			if n == 0 {
				return nil, &userError{"no such guide"}
			}
			out[col] = v
		case "offset_min":
			var v int
			if json.Unmarshal(raw, &v) != nil || v < -lineup.MaxOffsetMin || v > lineup.MaxOffsetMin {
				return nil, &userError{"offset_min is -720 to 720"}
			}
			out[col] = v
		case "placeholder_min":
			var v int
			if json.Unmarshal(raw, &v) != nil || !lineup.ValidPlaceholder(v) {
				return nil, &userError{"placeholder_min is 0, 30, 60, 120 or 180"}
			}
			out[col] = v
		}
	}
	if m, ok := out["guide_mode"]; ok && m == lineup.GuideManual {
		if out["guide_id"] == nil || out["guide_channel"] == nil {
			return nil, &userError{"a manual guide choice needs guide_id and guide_channel"}
		}
	}
	return out, nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// errConflict is a stale version.
var errConflict = errors.New("conflict")

func conflict(w http.ResponseWriter) {
	httpapi.Error(w, http.StatusConflict, "conflict", "this was changed since you loaded it; reload and try again")
}

// saveEdit lays vals over k's edit in tx, creating it if need be, and
// deletes an edit left with no field set. version, if non-zero, must match.
func saveEdit(ctx context.Context, tx *sql.Tx, k lineup.Key, vals map[string]any, version int, by string, at int64) error {
	var cur int
	var title, cat, epg string
	err := tx.QueryRowContext(ctx, `SELECT version FROM channel_edits WHERE source_id = ? AND item_id = ?`, k.SourceID, k.ItemID).Scan(&cur)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if version != 0 {
			return errConflict
		}
		tx.QueryRowContext(ctx, `SELECT title, category, epg_id FROM catalog_channel_src WHERE source_id = ? AND item_id = ? LIMIT 1`,
			k.SourceID, k.ItemID).Scan(&title, &cat, &epg)
		if _, err := tx.ExecContext(ctx, `INSERT INTO channel_edits (source_id, item_id, seen_title, seen_category, seen_epg_id, version, updated_at, updated_by)
			VALUES (?, ?, ?, ?, ?, 0, ?, ?)`, k.SourceID, k.ItemID, title, cat, epg, at, nullIfEmpty(by)); err != nil {
			return err
		}
	case err != nil:
		return err
	case version != 0 && version != cur:
		return errConflict
	}
	sets := []string{"version = version + 1", "updated_at = ?", "updated_by = ?"}
	args := []any{at, nullIfEmpty(by)}
	cols := make([]string, 0, len(vals))
	for c := range vals {
		cols = append(cols, c)
	}
	slices.Sort(cols)
	for _, c := range cols {
		sets = append(sets, c+" = ?")
		args = append(args, vals[c])
	}
	args = append(args, k.SourceID, k.ItemID)
	if _, err := tx.ExecContext(ctx, `UPDATE channel_edits SET `+strings.Join(sets, ", ")+` WHERE source_id = ? AND item_id = ?`, args...); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM channel_edits WHERE source_id = ? AND item_id = ? AND name IS NULL AND number IS NULL
		AND group_id IS NULL AND image IS NULL AND hidden IS NULL AND guide_mode IS NULL AND guide_id IS NULL
		AND guide_channel IS NULL AND offset_min IS NULL AND placeholder IS NULL`, k.SourceID, k.ItemID)
	return err
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// applyLineup applies the stored lineup to the catalog and has plays on
// channels that are now hidden checked again.
func (s *Service) applyLineup(ctx context.Context) error {
	if _, err := s.cat.ApplyLineup(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	s.lineupApplied()
	s.Recheck()
	return nil
}

func (s *Service) channelExists(ctx context.Context, k lineup.Key) bool {
	var n int
	s.st.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM catalog_channel_src WHERE source_id = ? AND item_id = ?`, k.SourceID, k.ItemID).Scan(&n)
	if n == 0 {
		s.st.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM channel_edits WHERE source_id = ? AND item_id = ?`, k.SourceID, k.ItemID).Scan(&n)
	}
	return n > 0
}

func (s *Service) adminChannelPatch(w http.ResponseWriter, r *http.Request) {
	k, ok := channelRef(w, r)
	if !ok {
		return
	}
	var f editFields
	if !httpapi.DecodeJSON(w, r, &f) {
		return
	}
	if !s.channelExists(r.Context(), k) {
		notFound(w)
		return
	}
	vals, err := s.editValues(r.Context(), f)
	if err != nil {
		badRequest(w, "%s", err.Error())
		return
	}
	version := 0
	if raw, ok := f["version"]; ok {
		json.Unmarshal(raw, &version)
	}
	by := userID(r)
	err = s.st.Tx(r.Context(), func(tx *sql.Tx) error {
		return saveEdit(r.Context(), tx, k, vals, version, by, time.Now().Unix())
	})
	if errors.Is(err, errConflict) {
		conflict(w)
		return
	}
	if err == nil {
		err = s.applyLineup(r.Context())
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.writeAdminChannel(w, r, k)
}

func (s *Service) adminChannelUndo(w http.ResponseWriter, r *http.Request) {
	k, ok := channelRef(w, r)
	if !ok {
		return
	}
	q := `DELETE FROM channel_edits WHERE source_id = ? AND item_id = ?`
	args := []any{k.SourceID, k.ItemID}
	if v := r.URL.Query().Get("version"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			badRequest(w, "version is a number")
			return
		}
		q += ` AND version = ?`
		args = append(args, n)
	}
	res, err := s.st.W.ExecContext(r.Context(), q, args...)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 && r.URL.Query().Get("version") != "" {
		conflict(w)
		return
	}
	if err := s.applyLineup(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// BulkRequest is POST /admin/channels/bulk: a selection (refs) or every
// channel a filter matches, and one change.
type BulkRequest struct {
	Refs       []string       `json:"refs,omitempty"`
	Filter     *channelFilter `json:"filter,omitempty"`
	Set        editFields     `json:"set,omitempty"`
	NumberFrom *float64       `json:"number_from,omitempty"`
	Review     string         `json:"review,omitempty"` // "shown" or "hidden"
	Undo       bool           `json:"undo,omitempty"`
}

// BulkResult is a bulk change's answer.
type BulkResult struct {
	Changed int `json:"changed"`
}

const maxBulk = 50_000

func (s *Service) adminChannelsBulk(w http.ResponseWriter, r *http.Request) {
	var req BulkRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	actions := 0
	for _, set := range []bool{len(req.Set) > 0, req.NumberFrom != nil, req.Review != "", req.Undo} {
		if set {
			actions++
		}
	}
	if actions != 1 || (len(req.Refs) > 0) == (req.Filter != nil) {
		badRequest(w, "give refs or a filter, and one of set, number_from, review or undo")
		return
	}
	if req.Review != "" && req.Review != "shown" && req.Review != "hidden" {
		badRequest(w, "review is shown or hidden")
		return
	}
	if req.NumberFrom != nil && (*req.NumberFrom < 0 || *req.NumberFrom > 1e6) {
		badRequest(w, "number_from is 0 to 1000000")
		return
	}
	var vals map[string]any
	if len(req.Set) > 0 {
		var err error
		if vals, err = s.editValues(r.Context(), req.Set); err != nil {
			badRequest(w, "%s", err.Error())
			return
		}
	}
	lc, err := s.loadLineup(r.Context(), nil)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var keys []lineup.Key
	var chans []catalog.LineupChannel
	if req.Filter != nil {
		if err := req.Filter.validate(); err != nil {
			badRequest(w, "%s", err.Error())
			return
		}
		for _, c := range lc.st.Channels {
			if lc.matches(c, *req.Filter) {
				chans = append(chans, c)
			}
		}
	} else {
		for _, ref := range req.Refs {
			p, err := source.ParseRef(ref)
			if err != nil {
				badRequest(w, "bad ref %q", ref)
				return
			}
			if c, ok := lc.find(lineup.Key{SourceID: p.Source, ItemID: p.Item}); ok {
				chans = append(chans, c)
			}
		}
	}
	if len(chans) > maxBulk {
		badRequest(w, "at most %d channels at once", maxBulk)
		return
	}
	sortChannels(chans, "number")
	for _, c := range chans {
		keys = append(keys, c.Source.Key)
	}
	by, at := userID(r), time.Now().Unix()
	err = s.st.Tx(r.Context(), func(tx *sql.Tx) error {
		for i, k := range keys {
			switch {
			case req.Undo:
				if _, err := tx.ExecContext(r.Context(), `DELETE FROM channel_edits WHERE source_id = ? AND item_id = ?`, k.SourceID, k.ItemID); err != nil {
					return err
				}
			case req.Review != "":
				if _, err := tx.ExecContext(r.Context(), `UPDATE channel_review SET reviewed_at = ? WHERE source_id = ? AND item_id = ?`, at, k.SourceID, k.ItemID); err != nil {
					return err
				}
				if err := saveEdit(r.Context(), tx, k, map[string]any{"hidden": b2i(req.Review == "hidden")}, 0, by, at); err != nil {
					return err
				}
			case req.NumberFrom != nil:
				if err := saveEdit(r.Context(), tx, k, map[string]any{"number": *req.NumberFrom + float64(i)}, 0, by, at); err != nil {
					return err
				}
			default:
				if err := saveEdit(r.Context(), tx, k, vals, 0, by, at); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err == nil {
		err = s.applyLineup(r.Context())
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, BulkResult{Changed: len(keys)})
}

// MoveEditRequest is POST /admin/channels/{ref}/move-edit.
type MoveEditRequest struct {
	To string `json:"to"`
}

// adminMoveEdit moves a lost edit to the channel that replaced it, and
// with it people's favorites, view counts and hidden-channel choices.
func (s *Service) adminMoveEdit(w http.ResponseWriter, r *http.Request) {
	k, ok := channelRef(w, r)
	if !ok {
		return
	}
	var req MoveEditRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	to, err := source.ParseRef(req.To)
	if err != nil {
		badRequest(w, "to is a channel ref")
		return
	}
	dst := lineup.Key{SourceID: to.Source, ItemID: to.Item}
	if dst == k || !s.channelExists(r.Context(), dst) {
		badRequest(w, "to is another channel")
		return
	}
	err = s.st.Tx(r.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), `UPDATE OR REPLACE channel_edits SET source_id = ?, item_id = ?, lost_at = NULL,
			version = version + 1 WHERE source_id = ? AND item_id = ?`, dst.SourceID, dst.ItemID, k.SourceID, k.ItemID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return sql.ErrNoRows
		}
		return movePeoplesChannel(r.Context(), tx, k, dst)
	})
	if errors.Is(err, sql.ErrNoRows) {
		notFound(w)
		return
	}
	if err == nil {
		err = s.applyLineup(r.Context())
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.writeAdminChannel(w, r, dst)
}

// movePeoplesChannel moves what people keep by channel from one ref to
// another: favorites, view counts, list memberships and backups.
func movePeoplesChannel(ctx context.Context, tx *sql.Tx, from, to lineup.Key) error {
	for _, q := range []string{
		`UPDATE OR IGNORE favorites SET source_id = ?, item_id = ? WHERE source_id = ? AND item_id = ?`,
		`UPDATE OR IGNORE live_views SET source_id = ?, item_id = ? WHERE source_id = ? AND item_id = ?`,
		`UPDATE OR IGNORE channel_list_items SET source_id = ?, item_id = ? WHERE source_id = ? AND item_id = ?`,
		`UPDATE OR IGNORE channel_backups SET source_id = ?, item_id = ? WHERE source_id = ? AND item_id = ?`,
		`UPDATE OR IGNORE channel_backups SET backup_source_id = ?, backup_item_id = ? WHERE backup_source_id = ? AND backup_item_id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, to.SourceID, to.ItemID, from.SourceID, from.ItemID); err != nil && !strings.Contains(err.Error(), "no such table") {
			return err
		}
	}
	return nil
}

// LostEdit is an edit whose channel vanished, with candidates to move it to.
type LostEdit struct {
	Ref        string              `json:"ref"`
	Source     AdminChannelSource  `json:"source"`
	SeenName   string              `json:"seen_name"`
	LostAt     time.Time           `json:"lost_at"`
	Candidates []AdminChannelBrief `json:"candidates"`
}

// LostEditList is GET /admin/channels/lost.
type LostEditList struct {
	Edits []LostEdit `json:"edits"`
}

func (s *Service) adminLostEdits(w http.ResponseWriter, r *http.Request) {
	lc, err := s.loadLineup(r.Context(), nil)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	edits, err := s.lostEdits(r.Context(), lc)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, LostEditList{Edits: edits})
}

func (s *Service) lostEdits(ctx context.Context, lc *lineupCtx) ([]LostEdit, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT source_id, item_id, seen_title, seen_category, lost_at FROM channel_edits
		WHERE lost_at IS NOT NULL ORDER BY lost_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LostEdit{}
	for rows.Next() {
		var k lineup.Key
		var title, cat string
		var at int64
		if err := rows.Scan(&k.SourceID, &k.ItemID, &title, &cat, &at); err != nil {
			return nil, err
		}
		le := LostEdit{Ref: source.Ref{Source: k.SourceID, Item: k.ItemID}.String(), Source: lc.sources[k.SourceID],
			SeenName: title, LostAt: time.Unix(at, 0).UTC(), Candidates: []AdminChannelBrief{}}
		norm := lineup.NormName(title)
		for _, c := range lc.st.Channels {
			if c.Source.SourceID != k.SourceID || lineup.NormName(c.Source.Title) != norm {
				continue
			}
			if _, edited := lc.edits[c.Source.Key]; edited {
				continue
			}
			le.Candidates = append(le.Candidates, AdminChannelBrief{Ref: source.Ref{Source: c.Source.SourceID, Item: c.Source.ItemID}.String(),
				Name: c.Source.Title, Source: lc.sources[k.SourceID].Name})
		}
		out = append(out, le)
	}
	return out, rows.Err()
}

// ---- Rules ----

// ChannelRule is a rule as admins see it.
type ChannelRule struct {
	ID       string        `json:"id"`
	Position int           `json:"position"`
	Enabled  bool          `json:"enabled"`
	Match    lineup.Match  `json:"match"`
	Action   lineup.Action `json:"action"`
	Version  int           `json:"version"`
	Matched  int           `json:"matched"` // channels it matches now
}

// ChannelRuleList is GET /admin/channel-rules.
type ChannelRuleList struct {
	Rules []ChannelRule `json:"rules"`
}

// ChannelRuleRequest is POST /admin/channel-rules and PATCH .../{id}.
type ChannelRuleRequest struct {
	Enabled *bool          `json:"enabled"`
	Match   *lineup.Match  `json:"match"`
	Action  *lineup.Action `json:"action"`
	Version int            `json:"version"`
}

func (s *Service) rules(ctx context.Context) ([]ChannelRule, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT id, position, enabled, match, action, version FROM channel_rules ORDER BY position, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChannelRule{}
	for rows.Next() {
		var rl ChannelRule
		var m, a string
		if err := rows.Scan(&rl.ID, &rl.Position, &rl.Enabled, &m, &a, &rl.Version); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(m), &rl.Match)
		json.Unmarshal([]byte(a), &rl.Action)
		out = append(out, rl)
	}
	return out, rows.Err()
}

func (s *Service) customGroupIDs(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	rows, err := s.st.R.QueryContext(ctx, `SELECT id FROM channel_groups WHERE kind = 'group'`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		rows.Scan(&id)
		out[id] = true
	}
	return out
}

func (s *Service) adminRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.rules(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	src, err := s.cat.LineupWith(r.Context(), func(c *lineup.Config) { c.Rules = nil })
	if err == nil {
		l, _ := lineup.Compile(lineup.Config{Groups: src.Config.Groups})
		for i := range rules {
			rules[i].Matched = l.CountMatching(lineup.Rule{Match: rules[i].Match, Action: rules[i].Action, Enabled: true}, sources(src))
		}
	}
	httpapi.JSON(w, http.StatusOK, ChannelRuleList{Rules: rules})
}

func sources(st *catalog.LineupState) []lineup.Channel {
	out := make([]lineup.Channel, len(st.Channels))
	for i, c := range st.Channels {
		out[i] = c.Source
	}
	return out
}

func (s *Service) validRule(ctx context.Context, rl lineup.Rule) error {
	if err := lineup.ValidateRule(rl, s.customGroupIDs(ctx)); err != nil {
		return &userError{strings.TrimPrefix(strings.TrimPrefix(err.Error(), "lineup: bad rule: "), "lineup: ")}
	}
	return nil
}

func (s *Service) adminRuleCreate(w http.ResponseWriter, r *http.Request) {
	var req ChannelRuleRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if req.Match == nil || req.Action == nil {
		badRequest(w, "a rule has match and action")
		return
	}
	rl := lineup.Rule{Enabled: req.Enabled == nil || *req.Enabled, Match: *req.Match, Action: *req.Action}
	if err := s.validRule(r.Context(), rl); err != nil {
		httpapi.Error(w, http.StatusBadRequest, badPatternCode(err), err.Error())
		return
	}
	var n int
	s.st.R.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM channel_rules`).Scan(&n)
	if n >= lineup.MaxRules {
		badRequest(w, "at most %d rules", lineup.MaxRules)
		return
	}
	rid := id.New()
	m, _ := json.Marshal(rl.Match)
	a, _ := json.Marshal(rl.Action)
	if _, err := s.st.W.ExecContext(r.Context(), `INSERT INTO channel_rules (id, position, enabled, match, action, updated_at)
		VALUES (?, (SELECT COALESCE(MAX(position), -1) + 1 FROM channel_rules), ?, ?, ?, ?)`, rid, rl.Enabled, string(m), string(a), time.Now().Unix()); err != nil {
		s.internalError(w, r, err)
		return
	}
	if err := s.applyLineup(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.writeRule(w, r, rid, http.StatusCreated)
}

func badPatternCode(err error) string {
	if strings.Contains(err.Error(), "pattern") || strings.Contains(err.Error(), "repeat") {
		return "bad_pattern"
	}
	return "bad_request"
}

func (s *Service) writeRule(w http.ResponseWriter, r *http.Request, rid string, status int) {
	rules, err := s.rules(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	for _, rl := range rules {
		if rl.ID == rid {
			httpapi.JSON(w, status, rl)
			return
		}
	}
	notFound(w)
}

func (s *Service) adminRulePatch(w http.ResponseWriter, r *http.Request) {
	rid := r.PathValue("id")
	var req ChannelRuleRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	rules, err := s.rules(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	i := slices.IndexFunc(rules, func(x ChannelRule) bool { return x.ID == rid })
	if i < 0 {
		notFound(w)
		return
	}
	cur := rules[i]
	if req.Version != 0 && req.Version != cur.Version {
		conflict(w)
		return
	}
	rl := lineup.Rule{Enabled: cur.Enabled, Match: cur.Match, Action: cur.Action}
	if req.Enabled != nil {
		rl.Enabled = *req.Enabled
	}
	if req.Match != nil {
		rl.Match = *req.Match
	}
	if req.Action != nil {
		rl.Action = *req.Action
	}
	if err := s.validRule(r.Context(), rl); err != nil {
		httpapi.Error(w, http.StatusBadRequest, badPatternCode(err), err.Error())
		return
	}
	m, _ := json.Marshal(rl.Match)
	a, _ := json.Marshal(rl.Action)
	res, err := s.st.W.ExecContext(r.Context(), `UPDATE channel_rules SET enabled = ?, match = ?, action = ?, version = version + 1,
		updated_at = ? WHERE id = ? AND version = ?`, rl.Enabled, string(m), string(a), time.Now().Unix(), rid, cur.Version)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		conflict(w)
		return
	}
	if err := s.applyLineup(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.writeRule(w, r, rid, http.StatusOK)
}

// deleteVersioned deletes a row of table by ID, checking ?version= when
// given; it answers and returns false when it couldn't.
func (s *Service) deleteVersioned(w http.ResponseWriter, r *http.Request, table string) bool {
	q := `DELETE FROM ` + table + ` WHERE id = ?`
	args := []any{r.PathValue("id")}
	if v := r.URL.Query().Get("version"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			badRequest(w, "version is a number")
			return false
		}
		q += ` AND version = ?`
		args = append(args, n)
	}
	res, err := s.st.W.ExecContext(r.Context(), q, args...)
	if err != nil {
		s.internalError(w, r, err)
		return false
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var exists int
		s.st.R.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM `+table+` WHERE id = ?`, r.PathValue("id")).Scan(&exists)
		if exists > 0 {
			conflict(w)
		} else {
			notFound(w)
		}
		return false
	}
	return true
}

func (s *Service) adminRuleDelete(w http.ResponseWriter, r *http.Request) {
	if !s.deleteVersioned(w, r, "channel_rules") {
		return
	}
	if err := s.applyLineup(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// OrderRequest is PUT .../order: every ID exactly once, in the new order.
type OrderRequest struct {
	IDs []string `json:"ids"`
}

// reorder sets table's positions from req; where narrows the rows (a SQL
// condition, or "").
func (s *Service) reorder(w http.ResponseWriter, r *http.Request, table, where string) bool {
	var req OrderRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return false
	}
	cond := ""
	if where != "" {
		cond = " WHERE " + where
	}
	rows, err := s.st.R.QueryContext(r.Context(), `SELECT id FROM `+table+cond)
	if err != nil {
		s.internalError(w, r, err)
		return false
	}
	have := map[string]bool{}
	for rows.Next() {
		var id string
		rows.Scan(&id)
		have[id] = true
	}
	rows.Close()
	seen := map[string]bool{}
	for _, id := range req.IDs {
		if !have[id] || seen[id] {
			badRequest(w, "ids must list every one exactly once")
			return false
		}
		seen[id] = true
	}
	if len(seen) != len(have) {
		badRequest(w, "ids must list every one exactly once")
		return false
	}
	err = s.st.Tx(r.Context(), func(tx *sql.Tx) error {
		for i, id := range req.IDs {
			if _, err := tx.ExecContext(r.Context(), `UPDATE `+table+` SET position = ? WHERE id = ?`, i, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.internalError(w, r, err)
		return false
	}
	return true
}

func (s *Service) adminRulesOrder(w http.ResponseWriter, r *http.Request) {
	if !s.reorder(w, r, "channel_rules", "") {
		return
	}
	if err := s.applyLineup(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.adminRules(w, r)
}

// RulePreviewRequest is POST /admin/channel-rules/preview: a rule, saved
// or not, at a position (default: last), or replacing the rule id.
type RulePreviewRequest struct {
	ID       string        `json:"id,omitempty"`
	Position *int          `json:"position,omitempty"`
	Match    lineup.Match  `json:"match"`
	Action   lineup.Action `json:"action"`
}

// RulePreview is how many channels the rule matches, and how the lineup
// would change.
type RulePreview struct {
	Channels int            `json:"channels"`
	Groups   int            `json:"groups"`
	Shown    int            `json:"shown"`  // shown with the rule
	Before   int            `json:"before"` // shown without it
	Sample   []AdminChannel `json:"sample"`
}

func (s *Service) adminRulePreview(w http.ResponseWriter, r *http.Request) {
	var req RulePreviewRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	rl := lineup.Rule{ID: "preview", Enabled: true, Match: req.Match, Action: req.Action}
	if err := s.validRule(r.Context(), rl); err != nil {
		httpapi.Error(w, http.StatusBadRequest, badPatternCode(err), err.Error())
		return
	}
	before, err := s.loadLineup(r.Context(), nil)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	after, err := s.loadLineup(r.Context(), func(c *lineup.Config) {
		rules := slices.DeleteFunc(slices.Clone(c.Rules), func(x lineup.Rule) bool { return x.ID == req.ID && req.ID != "" })
		at := len(rules)
		if req.Position != nil && *req.Position >= 0 && *req.Position < at {
			at = *req.Position
		} else if req.ID != "" {
			if i := slices.IndexFunc(c.Rules, func(x lineup.Rule) bool { return x.ID == req.ID }); i >= 0 && i <= at {
				at = i
			}
		}
		c.Rules = slices.Insert(rules, at, rl)
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := RulePreview{Sample: []AdminChannel{}}
	groups := map[string]bool{}
	for i, c := range after.st.Channels {
		if !before.st.Channels[i].Result.Hidden {
			out.Before++
		}
		if !c.Result.Hidden {
			out.Shown++
		}
		if !after.st.Lineup.RuleMatches(rl, c.Source) {
			continue
		}
		out.Channels++
		groups[c.Source.SourceID+"\x00"+c.Source.Category] = true
		if len(out.Sample) < 50 {
			out.Sample = append(out.Sample, s.adminChannel(after, c))
		}
	}
	out.Groups = len(groups)
	httpapi.JSON(w, http.StatusOK, out)
}

// ---- Groups and favorites lists ----

// ChannelGroup is a custom group or a favorites list.
type ChannelGroup struct {
	ID         string   `json:"id"`
	Kind       string   `json:"kind"` // "group" or "list"
	Name       string   `json:"name"`
	Position   int      `json:"position"`
	NumberFrom *float64 `json:"number_from"`
	Version    int      `json:"version"`
	Channels   int      `json:"channels"`
}

// ChannelGroupList is GET /admin/channel-groups.
type ChannelGroupList struct {
	Groups []ChannelGroup `json:"groups"`
}

// ChannelGroupRequest is POST /admin/channel-groups and PATCH .../{id};
// number_from null clears the range.
type ChannelGroupRequest struct {
	Kind       string          `json:"kind,omitempty"`
	Name       *string         `json:"name"`
	NumberFrom json.RawMessage `json:"number_from"`
	Version    int             `json:"version"`
}

func (s *Service) channelGroups(ctx context.Context) ([]ChannelGroup, error) {
	// A group's channels are counted in one pass over the catalog for every
	// group (counts), not a pass per group: no index leads with category, so
	// each per-group count was a full scan (40 groups over 100,000 channels
	// took 5 s).
	rows, err := s.st.R.QueryContext(ctx, `WITH counts (category, n) AS MATERIALIZED (
			SELECT category, COUNT(DISTINCT item_id || '`+"\x1f"+`' || source_id) FROM catalog_items
			WHERE kind = 'channel' AND category LIKE 'lineup:%' GROUP BY category
		)
		SELECT g.id, g.kind, g.name, g.position, g.number_from, g.version,
			CASE WHEN g.kind = 'list' THEN (SELECT COUNT(*) FROM channel_list_items l WHERE l.list_id = g.id)
			ELSE COALESCE(c.n, 0) END
		FROM channel_groups g LEFT JOIN counts c ON c.category = 'lineup:' || g.id
		ORDER BY g.kind, g.position, g.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChannelGroup{}
	for rows.Next() {
		var g ChannelGroup
		var from sql.NullFloat64
		if err := rows.Scan(&g.ID, &g.Kind, &g.Name, &g.Position, &from, &g.Version, &g.Channels); err != nil {
			return nil, err
		}
		g.NumberFrom = nullFloat(from)
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Service) adminGroups(w http.ResponseWriter, r *http.Request) {
	gs, err := s.channelGroups(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, ChannelGroupList{Groups: gs})
}

func groupName(raw *string) (string, error) {
	if raw == nil {
		return "", &userError{"name is required"}
	}
	n := strings.TrimSpace(*raw)
	if n == "" || utf8.RuneCountInString(n) > 100 || strings.ContainsFunc(n, isControl) {
		return "", &userError{"name must be 1 to 100 characters, no control characters"}
	}
	return n, nil
}

func numberFrom(raw json.RawMessage) (any, bool, error) {
	if len(raw) == 0 {
		return nil, false, nil
	}
	if string(raw) == "null" {
		return nil, true, nil
	}
	var v float64
	if json.Unmarshal(raw, &v) != nil || v < 0 || v > 1e6 {
		return nil, true, &userError{"number_from is 0 to 1000000, or null"}
	}
	return v, true, nil
}

func (s *Service) adminGroupCreate(w http.ResponseWriter, r *http.Request) {
	var req ChannelGroupRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if req.Kind == "" {
		req.Kind = "group"
	}
	if req.Kind != "group" && req.Kind != "list" {
		badRequest(w, "kind is group or list")
		return
	}
	name, err := groupName(req.Name)
	if err != nil {
		badRequest(w, "%s", err.Error())
		return
	}
	from, _, err := numberFrom(req.NumberFrom)
	if err != nil {
		badRequest(w, "%s", err.Error())
		return
	}
	var n int
	s.st.R.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM channel_groups`).Scan(&n)
	if n >= lineup.MaxGroups {
		badRequest(w, "at most %d groups and lists", lineup.MaxGroups)
		return
	}
	gid := id.New()
	_, err = s.st.W.ExecContext(r.Context(), `INSERT INTO channel_groups (id, kind, name, position, number_from, created_at)
		VALUES (?, ?, ?, (SELECT COALESCE(MAX(position), -1) + 1 FROM channel_groups WHERE kind = ?), ?, ?)`,
		gid, req.Kind, name, req.Kind, from, time.Now().Unix())
	if isUnique(err) {
		httpapi.Error(w, http.StatusConflict, "exists", "a group or list with that name exists")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.writeGroupJSON(w, r, gid, http.StatusCreated)
}

func isUnique(err error) bool { return store.IsUnique(err, "") }

func (s *Service) writeGroupJSON(w http.ResponseWriter, r *http.Request, gid string, status int) {
	gs, err := s.channelGroups(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	for _, g := range gs {
		if g.ID == gid {
			httpapi.JSON(w, status, g)
			return
		}
	}
	notFound(w)
}

func (s *Service) adminGroupPatch(w http.ResponseWriter, r *http.Request) {
	gid := r.PathValue("id")
	var req ChannelGroupRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	sets, args := []string{"version = version + 1"}, []any{}
	if req.Name != nil {
		name, err := groupName(req.Name)
		if err != nil {
			badRequest(w, "%s", err.Error())
			return
		}
		sets, args = append(sets, "name = ?"), append(args, name)
	}
	if from, set, err := numberFrom(req.NumberFrom); err != nil {
		badRequest(w, "%s", err.Error())
		return
	} else if set {
		sets, args = append(sets, "number_from = ?"), append(args, from)
	}
	q := `UPDATE channel_groups SET ` + strings.Join(sets, ", ") + ` WHERE id = ?`
	args = append(args, gid)
	if req.Version != 0 {
		q += ` AND version = ?`
		args = append(args, req.Version)
	}
	res, err := s.st.W.ExecContext(r.Context(), q, args...)
	if isUnique(err) {
		httpapi.Error(w, http.StatusConflict, "exists", "a group or list with that name exists")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var exists int
		s.st.R.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM channel_groups WHERE id = ?`, gid).Scan(&exists)
		if exists > 0 {
			conflict(w)
		} else {
			notFound(w)
		}
		return
	}
	if err := s.applyLineup(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.writeGroupJSON(w, r, gid, http.StatusOK)
}

func (s *Service) adminGroupDelete(w http.ResponseWriter, r *http.Request) {
	if !s.deleteVersioned(w, r, "channel_groups") {
		return
	}
	if err := s.applyLineup(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) adminGroupsOrder(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	if kind == "" {
		kind = "group"
	}
	if kind != "group" && kind != "list" {
		badRequest(w, "kind is group or list")
		return
	}
	if !s.reorder(w, r, "channel_groups", "kind = '"+kind+"'") {
		return
	}
	if err := s.applyLineup(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.adminGroups(w, r)
}

// ListChannel is a favorites list's channel: its own name in the list,
// if it has one, and the channel as everyone sees it.
type ListChannel struct {
	Ref     string `json:"ref"`
	Name    string `json:"name,omitempty"` // the list's own name for it
	Channel string `json:"channel"`        // the channel's name in the lineup
	Source  string `json:"source"`
	Image   string `json:"image,omitempty"`
	Hidden  bool   `json:"hidden"`
}

// ListChannels is GET and PUT /admin/channel-groups/{id}/channels.
type ListChannels struct {
	Channels []ListChannel `json:"channels"`
}

func (s *Service) listMembers(ctx context.Context, listID string) ([]ListChannel, error) {
	lc, err := s.loadLineup(ctx, nil)
	if err != nil {
		return nil, err
	}
	byKey := map[lineup.Key]catalog.LineupChannel{}
	for _, c := range lc.st.Channels {
		byKey[c.Source.Key] = c
	}
	rows, err := s.st.R.QueryContext(ctx, `SELECT source_id, item_id, COALESCE(name, '') FROM channel_list_items WHERE list_id = ? ORDER BY position`, listID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ListChannel{}
	for rows.Next() {
		var k lineup.Key
		var name string
		if err := rows.Scan(&k.SourceID, &k.ItemID, &name); err != nil {
			return nil, err
		}
		c, ok := byKey[k]
		lch := ListChannel{Ref: source.Ref{Source: k.SourceID, Item: k.ItemID}.String(), Name: name,
			Source: lc.sources[k.SourceID].Name, Hidden: !ok || c.Result.Hidden}
		if ok {
			lch.Channel = c.Result.Title
			lch.Image = s.img.path(k.SourceID, c.Result.Image)
		}
		out = append(out, lch)
	}
	return out, rows.Err()
}

func (s *Service) listKind(ctx context.Context, gid string) string {
	var kind string
	s.st.R.QueryRowContext(ctx, `SELECT kind FROM channel_groups WHERE id = ?`, gid).Scan(&kind)
	return kind
}

func (s *Service) adminListChannels(w http.ResponseWriter, r *http.Request) {
	gid := r.PathValue("id")
	if s.listKind(r.Context(), gid) != "list" {
		notFound(w)
		return
	}
	out, err := s.listMembers(r.Context(), gid)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, ListChannels{Channels: out})
}

// ListChannelsRequest replaces a favorites list's channels, in order.
type ListChannelsRequest struct {
	Channels []struct {
		Ref  string  `json:"ref"`
		Name *string `json:"name"`
	} `json:"channels"`
}

const maxListChannels = 2000

func (s *Service) adminListChannelsPut(w http.ResponseWriter, r *http.Request) {
	gid := r.PathValue("id")
	if s.listKind(r.Context(), gid) != "list" {
		notFound(w)
		return
	}
	var req ListChannelsRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if len(req.Channels) > maxListChannels {
		badRequest(w, "a list holds at most %d channels", maxListChannels)
		return
	}
	seen := map[lineup.Key]bool{}
	type item struct {
		k    lineup.Key
		name any
	}
	var items []item
	for _, c := range req.Channels {
		p, err := source.ParseRef(c.Ref)
		if err != nil {
			badRequest(w, "bad ref %q", c.Ref)
			return
		}
		k := lineup.Key{SourceID: p.Source, ItemID: p.Item}
		if seen[k] {
			badRequest(w, "a channel is in a list once")
			return
		}
		seen[k] = true
		if !s.channelExists(r.Context(), k) {
			badRequest(w, "no such channel %q", c.Ref)
			return
		}
		var name any
		if c.Name != nil && strings.TrimSpace(*c.Name) != "" {
			n := strings.TrimSpace(*c.Name)
			if utf8.RuneCountInString(n) > lineup.MaxName || strings.ContainsFunc(n, isControl) {
				badRequest(w, "a name is at most 200 characters")
				return
			}
			name = n
		}
		items = append(items, item{k, name})
	}
	err := s.st.Tx(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `DELETE FROM channel_list_items WHERE list_id = ?`, gid); err != nil {
			return err
		}
		for i, it := range items {
			if _, err := tx.ExecContext(r.Context(), `INSERT INTO channel_list_items (list_id, source_id, item_id, position, name) VALUES (?, ?, ?, ?, ?)`,
				gid, it.k.SourceID, it.k.ItemID, i, it.name); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(r.Context(), `UPDATE channel_groups SET version = version + 1 WHERE id = ?`, gid)
		return err
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.adminListChannels(w, r)
}

// SourceGroup is one source group as the rules page lists it.
type SourceGroup struct {
	Ref       string `json:"ref"`
	Source    string `json:"source"`
	Name      string `json:"name"`
	Channels  int    `json:"channels"`
	Shown     int    `json:"shown"`
	DecidedBy string `json:"decided_by"` // "default", "rule:<id>", "mixed"
}

// SourceGroupList is GET /admin/channel-groups/source.
type SourceGroupList struct {
	Groups []SourceGroup `json:"groups"`
}

func (s *Service) adminSourceGroups(w http.ResponseWriter, r *http.Request) {
	src, q := r.URL.Query().Get("source"), strings.ToLower(r.URL.Query().Get("q"))
	lc, err := s.loadLineup(r.Context(), nil)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	type acc struct {
		g     SourceGroup
		pos   int
		order int
	}
	by := map[[2]string]*acc{}
	var order [][2]string
	for _, c := range lc.st.Channels {
		if src != "" && c.Source.SourceID != src {
			continue
		}
		k := [2]string{c.Source.SourceID, c.Source.Category}
		a := by[k]
		if a == nil {
			name := c.Source.GroupName
			if name == "" {
				name = "(no group)"
			}
			a = &acc{g: SourceGroup{Ref: source.Ref{Source: k[0], Item: k[1]}.String(), Source: k[0], Name: name, DecidedBy: c.Result.SetBy.Hidden}}
			by[k] = a
			order = append(order, k)
		}
		a.g.Channels++
		if !c.Result.Hidden {
			a.g.Shown++
		}
		if a.g.DecidedBy != c.Result.SetBy.Hidden {
			a.g.DecidedBy = "mixed"
		}
	}
	out := SourceGroupList{Groups: []SourceGroup{}}
	for _, k := range order {
		g := by[k].g
		if q != "" && !strings.Contains(strings.ToLower(g.Name), q) {
			continue
		}
		out.Groups = append(out.Groups, g)
	}
	slices.SortStableFunc(out.Groups, func(a, b SourceGroup) int {
		if c := strings.Compare(a.Source, b.Source); c != 0 {
			return c
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	httpapi.JSON(w, http.StatusOK, out)
}

// ---- Per-source defaults ----

// ChannelDefaults is GET and PUT /admin/channel-defaults/{source}.
type ChannelDefaults struct {
	Unmatched string `json:"unmatched"` // "shown" or "hidden"
	HoldNew   bool   `json:"hold_new"`
	Logos     string `json:"logos"`     // "source", "guide", "guide_if_missing"
	IndexMin  *int   `json:"index_min"` // minutes between index runs; null is the default
	// RecordsSeriesVia is "dispatcharr" when this source records series
	// through Dispatcharr, so guide changes here don't reach its rules.
	RecordsSeriesVia string `json:"records_series_via,omitempty"`
}

func (s *Service) channelDefaults(ctx context.Context, src string) (ChannelDefaults, error) {
	d := ChannelDefaults{Unmatched: "shown", Logos: "source"}
	var idx sql.NullInt64
	err := s.st.R.QueryRowContext(ctx, `SELECT unmatched, hold_new, logos, index_min FROM channel_source_defaults WHERE source_id = ?`, src).
		Scan(&d.Unmatched, &d.HoldNew, &d.Logos, &idx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return d, err
	}
	d.IndexMin = nullInt(idx)
	return d, nil
}

func (s *Service) sourceExists(ctx context.Context, src string) bool {
	var n int
	s.st.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM sources WHERE id = ?`, src).Scan(&n)
	return n > 0
}

func (s *Service) adminDefaults(w http.ResponseWriter, r *http.Request) {
	src := r.PathValue("source")
	if !s.sourceExists(r.Context(), src) {
		notFound(w)
		return
	}
	d, err := s.channelDefaults(r.Context(), src)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	d.RecordsSeriesVia = s.recordsSeriesVia(src)
	httpapi.JSON(w, http.StatusOK, d)
}

func (s *Service) adminDefaultsPut(w http.ResponseWriter, r *http.Request) {
	src := r.PathValue("source")
	if !s.sourceExists(r.Context(), src) {
		notFound(w)
		return
	}
	var d ChannelDefaults
	if !httpapi.DecodeJSON(w, r, &d) {
		return
	}
	if d.Unmatched == "" {
		d.Unmatched = "shown"
	}
	if d.Logos == "" {
		d.Logos = "source"
	}
	if d.Unmatched != "shown" && d.Unmatched != "hidden" {
		badRequest(w, "unmatched is shown or hidden")
		return
	}
	if d.Logos != "source" && d.Logos != "guide" && d.Logos != "guide_if_missing" {
		badRequest(w, "logos is source, guide or guide_if_missing")
		return
	}
	if d.IndexMin != nil && (*d.IndexMin < 15 || *d.IndexMin > 10080) {
		badRequest(w, "index_min is 15 to 10080, or null")
		return
	}
	var idx any
	if d.IndexMin != nil {
		idx = *d.IndexMin
	}
	was, err := s.channelDefaults(r.Context(), src)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if _, err := s.st.W.ExecContext(r.Context(), `INSERT INTO channel_source_defaults (source_id, unmatched, hold_new, logos, index_min)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT (source_id) DO UPDATE SET unmatched = excluded.unmatched, hold_new = excluded.hold_new,
		logos = excluded.logos, index_min = excluded.index_min, version = channel_source_defaults.version + 1`, src, d.Unmatched, d.HoldNew, d.Logos, idx); err != nil {
		s.internalError(w, r, err)
		return
	}
	if !equalIntPtr(was.IndexMin, d.IndexMin) {
		// The new schedule applies now, from the source's last run.
		s.rescheduleIndex(src)
	}
	if err := s.applyLineup(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.adminDefaults(w, r)
}

func equalIntPtr(a, b *int) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

// recordsSeriesVia is "dispatcharr" when src records series through
// Dispatcharr's DVR rather than Reeltinee's own recorder.
func (s *Service) recordsSeriesVia(src string) string {
	l := s.reg.get(src)
	if l == nil || s.native != nil {
		return ""
	}
	if _, ok := l.src.(source.SeriesRecorder); ok {
		return "dispatcharr"
	}
	return ""
}

// ---- The channel-name editor ----

// NameStrip is one channel-name editor entry.
type NameStrip struct {
	ID       string `json:"id,omitempty"`
	Enabled  bool   `json:"enabled"`
	SourceID string `json:"source,omitempty"` // "" for every source
	Text     string `json:"text"`
	Place    string `json:"place"` // "prefix", "suffix", "anywhere"
}

// NameStripList is GET and PUT /admin/channel-names.
type NameStripList struct {
	Strips []NameStrip `json:"strips"`
}

// SuggestedStrips are the editor's starter list: what providers commonly
// put around names.
var SuggestedStrips = []NameStrip{
	{Text: "US|", Place: "prefix"}, {Text: "US:", Place: "prefix"}, {Text: "US -", Place: "prefix"},
	{Text: "UK|", Place: "prefix"}, {Text: "UK:", Place: "prefix"}, {Text: "CA|", Place: "prefix"},
	{Text: "HD", Place: "suffix"}, {Text: "FHD", Place: "suffix"}, {Text: "UHD", Place: "suffix"},
	{Text: "SD", Place: "suffix"}, {Text: "4K", Place: "suffix"}, {Text: "HEVC", Place: "suffix"},
	{Text: "(Backup)", Place: "anywhere"},
}

func (s *Service) nameStrips(ctx context.Context) ([]NameStrip, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT id, enabled, COALESCE(source_id, ''), text, place FROM channel_name_strip ORDER BY position, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NameStrip{}
	for rows.Next() {
		var n NameStrip
		if err := rows.Scan(&n.ID, &n.Enabled, &n.SourceID, &n.Text, &n.Place); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// NameStripsView adds the starter list and a sample of what the editor
// does to GET /admin/channel-names.
type NameStripsView struct {
	Strips    []NameStrip  `json:"strips"`
	Suggested []NameStrip  `json:"suggested"`
	Sample    []NameSample `json:"sample"`
}

// NameSample is a channel's name before and after the editor.
type NameSample struct {
	Source string `json:"source"`
	Before string `json:"before"`
	After  string `json:"after"`
}

func (s *Service) adminNames(w http.ResponseWriter, r *http.Request) {
	ns, err := s.nameStrips(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := NameStripsView{Strips: ns, Suggested: SuggestedStrips, Sample: []NameSample{}}
	if st, err := s.cat.Lineup(r.Context()); err == nil {
		for _, c := range st.Channels {
			after := st.Lineup.StripName(c.Source.SourceID, c.Source.Title)
			if after != c.Source.Title {
				out.Sample = append(out.Sample, NameSample{Source: c.Source.SourceID, Before: c.Source.Title, After: after})
				if len(out.Sample) == 20 {
					break
				}
			}
		}
	}
	httpapi.JSON(w, http.StatusOK, out)
}

func (s *Service) adminNamesPut(w http.ResponseWriter, r *http.Request) {
	var req NameStripList
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if len(req.Strips) > lineup.MaxStrips {
		badRequest(w, "at most %d entries", lineup.MaxStrips)
		return
	}
	for _, n := range req.Strips {
		if n.Text == "" || utf8.RuneCountInString(n.Text) > 100 || strings.ContainsFunc(n.Text, isControl) {
			badRequest(w, "text is 1 to 100 characters")
			return
		}
		if n.Place != "prefix" && n.Place != "suffix" && n.Place != "anywhere" {
			badRequest(w, "place is prefix, suffix or anywhere")
			return
		}
		if n.SourceID != "" && !s.sourceExists(r.Context(), n.SourceID) {
			badRequest(w, "no such source %q", n.SourceID)
			return
		}
	}
	err := s.st.Tx(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `DELETE FROM channel_name_strip`); err != nil {
			return err
		}
		for i, n := range req.Strips {
			if _, err := tx.ExecContext(r.Context(), `INSERT INTO channel_name_strip (id, position, enabled, source_id, text, place) VALUES (?, ?, ?, ?, ?, ?)`,
				id.New(), i, n.Enabled, nullIfEmpty(n.SourceID), n.Text, n.Place); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		err = s.applyLineup(r.Context())
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.adminNames(w, r)
}

// ---- Guide settings ----

func (s *Service) adminGuideSettings(w http.ResponseWriter, r *http.Request) {
	gs, err := catalog.LoadGuideSettings(r.Context(), s.st.R)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, gs)
}

func (s *Service) adminGuideSettingsPut(w http.ResponseWriter, r *http.Request) {
	var gs catalog.GuideSettings
	if !httpapi.DecodeJSON(w, r, &gs) {
		return
	}
	if !lineup.ValidPlaceholder(gs.PlaceholderMin) {
		badRequest(w, "placeholder_min is 0, 30, 60, 120 or 180")
		return
	}
	if gs.FuzzyAccept != 0 && (gs.FuzzyAccept < 70 || gs.FuzzyAccept > 100) {
		badRequest(w, "fuzzy_accept is 0 (never) or 70 to 100")
		return
	}
	if gs.Methods == nil {
		gs.Methods = catalog.DefaultMethods
	}
	seen := map[string]bool{}
	for _, m := range gs.Methods {
		if !slices.Contains(catalog.DefaultMethods, m) || seen[m] {
			badRequest(w, "methods are guide_id, name, number and fuzzy, each at most once")
			return
		}
		seen[m] = true
	}
	b, _ := json.Marshal(gs)
	if _, err := s.st.W.ExecContext(r.Context(), `INSERT INTO settings (key, value) VALUES ('guide', ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, string(b)); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.guideChanged()
	if err := s.applyLineup(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, gs)
}

// guideChanged is called when the guide's settings change; the guide
// manager hooks it.
func (s *Service) guideChanged() {
	s.gm.gen.Add(1)
	s.matchSoon()
	if s.guideHook != nil {
		s.guideHook()
	}
	s.cluster.Wake(wakeConfig, configLineup)
}

// userID is the signed-in user's ID.
func userID(r *http.Request) string {
	return currentUser(r).ID
}

// registerLineup adds the channel and guide management endpoints. Changes
// that can hide a channel go through change, so plays on it are checked
// again.
func (s *Service) registerLineup(admin, change func(string, http.HandlerFunc)) {
	admin("GET /api/v1/admin/channels", s.adminChannels)
	admin("GET /api/v1/admin/channels/lost", s.adminLostEdits)
	admin("GET /api/v1/admin/channels/duplicates", s.adminDuplicates)
	change("POST /api/v1/admin/channels/duplicates/merge", s.adminMergeDuplicates)
	change("PUT /api/v1/admin/channels/{ref}/backups", s.adminBackupsPut)
	change("POST /api/v1/admin/channels/bulk", s.adminChannelsBulk)
	admin("GET /api/v1/admin/channels/{ref}", s.adminChannelGet)
	change("PATCH /api/v1/admin/channels/{ref}", s.adminChannelPatch)
	change("DELETE /api/v1/admin/channels/{ref}/edit", s.adminChannelUndo)
	change("POST /api/v1/admin/channels/{ref}/move-edit", s.adminMoveEdit)

	admin("GET /api/v1/admin/channel-rules", s.adminRules)
	change("POST /api/v1/admin/channel-rules", s.adminRuleCreate)
	change("PUT /api/v1/admin/channel-rules/order", s.adminRulesOrder)
	admin("POST /api/v1/admin/channel-rules/preview", s.adminRulePreview)
	change("PATCH /api/v1/admin/channel-rules/{id}", s.adminRulePatch)
	change("DELETE /api/v1/admin/channel-rules/{id}", s.adminRuleDelete)

	admin("GET /api/v1/admin/channel-groups", s.adminGroups)
	admin("POST /api/v1/admin/channel-groups", s.adminGroupCreate)
	admin("PUT /api/v1/admin/channel-groups/order", s.adminGroupsOrder)
	admin("GET /api/v1/admin/channel-groups/source", s.adminSourceGroups)
	change("PATCH /api/v1/admin/channel-groups/{id}", s.adminGroupPatch)
	change("DELETE /api/v1/admin/channel-groups/{id}", s.adminGroupDelete)
	admin("GET /api/v1/admin/channel-groups/{id}/channels", s.adminListChannels)
	admin("PUT /api/v1/admin/channel-groups/{id}/channels", s.adminListChannelsPut)

	admin("GET /api/v1/admin/channel-defaults/{source}", s.adminDefaults)
	change("PUT /api/v1/admin/channel-defaults/{source}", s.adminDefaultsPut)
	admin("GET /api/v1/admin/channel-names", s.adminNames)
	admin("PUT /api/v1/admin/channel-names", s.adminNamesPut)
	admin("GET /api/v1/admin/settings/guide", s.adminGuideSettings)
	admin("PUT /api/v1/admin/settings/guide", s.adminGuideSettingsPut)

	admin("GET /api/v1/admin/guide-sources", s.adminGuideSources)
	change("POST /api/v1/admin/guide-sources", s.adminGuideSourceCreate)
	change("PUT /api/v1/admin/guide-sources/order", s.adminGuideSourcesOrder)
	change("PATCH /api/v1/admin/guide-sources/{id}", s.adminGuideSourcePatch)
	change("DELETE /api/v1/admin/guide-sources/{id}", s.adminGuideSourceDelete)
	change("POST /api/v1/admin/guide-sources/{id}/refresh", s.adminGuideSourceRefresh)
	admin("GET /api/v1/admin/guide-sources/{id}/runs", s.adminGuideRuns)
	admin("GET /api/v1/admin/guide-sources/{id}/channels", s.adminGuideChannels)
	admin("GET /api/v1/admin/channels/{ref}/guide-candidates", s.adminGuideCandidates)
	admin("GET /api/v1/admin/guide/suggestions", s.adminSuggestions)
	change("POST /api/v1/admin/guide/suggestions/accept", s.adminAcceptSuggestions)
	admin("POST /api/v1/admin/guide/suggestions/dismiss", s.adminDismissSuggestions)
	admin("GET /api/v1/admin/guide/health", s.adminGuideHealth)
	admin("GET /api/v1/admin/program-fixes", s.adminProgramFixes)
	change("PUT /api/v1/admin/program-fixes", s.adminProgramFixesPut)
}
