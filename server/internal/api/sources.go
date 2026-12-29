package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Source is a source as admins see it. Config is the adapter's settings
// with secrets redacted (see Redacted); SecretsSet names the secrets that
// have a value.
type Source struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"`
	Name       string         `json:"name"`
	Enabled    bool           `json:"enabled"`
	Position   int            `json:"position"`
	Config     map[string]any `json:"config"`
	SecretsSet []string       `json:"secrets_set"`
	AllowHosts []string       `json:"allow_hosts"`
	// EnvSet says, for each setting naming an environment variable
	// (AIOStreams's manifest_url_env), whether it is set now; see
	// envSet.
	EnvSet    map[string]bool `json:"env_set,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	// Status is set for an enabled source: loaded, or why not.
	Status *SourceStatus `json:"status,omitempty"`
}

// SourceStatus says whether an enabled source is in use.
type SourceStatus struct {
	Loaded bool `json:"loaded"`
	// Error is why the settings didn't build.
	Error string `json:"error,omitempty"`
	// Identity is "shared" or "per_user"; Capabilities what it declares.
	Identity     string   `json:"identity,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
}

// SourceList is GET /api/v1/admin/sources.
type SourceList struct {
	Sources []Source `json:"sources"`
}

// CreateSourceRequest is POST /api/v1/admin/sources.
type CreateSourceRequest struct {
	Kind    string          `json:"kind"`
	Name    string          `json:"name"`
	Enabled *bool           `json:"enabled"`
	Config  json.RawMessage `json:"config"`
	// Position defaults to after every other source.
	Position   *int     `json:"position"`
	AllowHosts []string `json:"allow_hosts"`
}

// UpdateSourceRequest is PATCH /api/v1/admin/sources/{id}; absent fields
// are left alone. Config replaces the settings as a whole, except that
// secrets left out or sent as Redacted keep their stored values.
type UpdateSourceRequest struct {
	Name       *string         `json:"name"`
	Enabled    *bool           `json:"enabled"`
	Position   *int            `json:"position"`
	Config     json.RawMessage `json:"config"`
	AllowHosts *[]string       `json:"allow_hosts"`
}

// ReorderRequest is PUT /api/v1/admin/sources/order: every source's ID,
// in the new order.
type ReorderRequest struct {
	IDs []string `json:"ids"`
}

// SourceKinds is GET /api/v1/admin/source-kinds.
type SourceKinds struct {
	Kinds []string `json:"kinds"`
}

func (s *Service) sourceKinds(w http.ResponseWriter, r *http.Request) {
	httpapi.JSON(w, http.StatusOK, SourceKinds{Kinds: source.Kinds()})
}

func (s *Service) sourceJSON(r sourceRow) Source {
	cfg, set := redactConfig(r.Config)
	if set == nil {
		set = []string{}
	}
	hosts := r.AllowHosts
	if hosts == nil {
		hosts = []string{}
	}
	out := Source{
		ID: r.ID, Kind: r.Kind, Name: r.Name, Enabled: r.Enabled, Position: r.Position,
		Config: cfg, SecretsSet: set, AllowHosts: hosts, EnvSet: envSet(r.Config),
		CreatedAt: time.Unix(r.CreatedAt, 0).UTC(), UpdatedAt: time.Unix(r.UpdatedAt, 0).UTC(),
	}
	if r.Enabled {
		st := &SourceStatus{}
		if l := s.reg.get(r.ID); l != nil {
			st.Loaded = true
			st.Identity = "shared"
			if l.src.Identity() == source.PerUser {
				st.Identity = "per_user"
			}
			for _, c := range l.src.Capabilities() {
				st.Capabilities = append(st.Capabilities, string(c))
			}
		} else {
			st.Error = s.reg.loadError(r.ID)
			if st.Error == "" {
				st.Error = "not loaded"
			}
		}
		out.Status = st
	}
	return out
}

func (s *Service) loadSource(ctx context.Context, sourceID string) (sourceRow, error) {
	return scanSource(s.st.R.QueryRowContext(ctx, `SELECT `+sourceCols+` FROM sources WHERE id = ?`, sourceID))
}

// sourceFor reads the {id} source; on failure it has answered.
func (s *Service) sourceFor(w http.ResponseWriter, r *http.Request) (sourceRow, bool) {
	row, err := s.loadSource(r.Context(), r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		notFound(w)
		return row, false
	}
	if err != nil {
		s.internalError(w, r, err)
		return row, false
	}
	return row, true
}

func (s *Service) listSources(w http.ResponseWriter, r *http.Request) {
	rows, err := s.st.R.QueryContext(r.Context(), `SELECT `+sourceCols+` FROM sources ORDER BY position, name, id`)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer rows.Close()
	out := SourceList{Sources: []Source{}}
	for rows.Next() {
		row, err := scanSource(rows)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		out.Sources = append(out.Sources, s.sourceJSON(row))
	}
	if err := rows.Err(); err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, out)
}

func (s *Service) getSource(w http.ResponseWriter, r *http.Request) {
	if row, ok := s.sourceFor(w, r); ok {
		httpapi.JSON(w, http.StatusOK, s.sourceJSON(row))
	}
}

func validName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 100 || !utf8.ValidString(name) || strings.ContainsFunc(name, isControl) {
		return "", &userError{"name must be 1 to 100 characters, no control characters"}
	}
	return name, nil
}

func isControl(r rune) bool { return r < ' ' || r == 0x7f }

// cleanHosts validates an allow_hosts list. An entry is a host name or IP
// address, optionally with a port: "tuner.lan", "tuner.lan:5004",
// "[fd00::1]:8096". It returns them normalized: lower case, an IPv6
// address bracketed only when it has a port.
func cleanHosts(in []string) ([]string, error) {
	if len(in) > 20 {
		return nil, &userError{"allow_hosts: at most 20 hosts"}
	}
	bad := &userError{"allow_hosts: each entry is a host name or IP address, optionally with :port, nothing else"}
	out := []string{}
	for _, e := range in {
		e = strings.ToLower(strings.TrimSpace(e))
		host, port := e, ""
		if h, p, err := net.SplitHostPort(e); err == nil {
			host, port = h, p
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != p {
				return nil, bad
			}
		} else if strings.HasPrefix(e, "[") && strings.HasSuffix(e, "]") {
			host = e[1 : len(e)-1]
		} else if strings.Count(e, ":") == 1 {
			// "host:" or "host:x": a malformed port.
			return nil, bad
		}
		if strings.Contains(host, ":") {
			if _, err := netip.ParseAddr(host); err != nil {
				return nil, bad
			}
		}
		if host == "" || len(host) > 253 || strings.ContainsAny(host, "/?#@[] \t") || strings.ContainsFunc(host, isControl) {
			return nil, bad
		}
		norm := host
		if port != "" {
			norm = net.JoinHostPort(host, port)
		}
		if !slices.Contains(out, norm) {
			out = append(out, norm)
		}
	}
	return out, nil
}

// buildConfig checks a config for kind: its URLs pass the source's guard
// and the adapter accepts it. It returns the stored form.
func (s *Service) buildConfig(ctx context.Context, kind, sourceID, name string, cfg map[string]any, hosts []string) (string, error) {
	if err := checkEnvOnly(kind, cfg); err != nil {
		return "", err
	}
	if hasRedacted(cfg) {
		return "", &userError{"config holds the redacted placeholder " + Redacted + " where no value is stored; send the real value"}
	}
	enc, err := encodeConfig(cfg)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := checkConfigURLs(ctx, cfg, sourceGuard(s.res, hosts)); err != nil {
		return "", err
	}
	if _, _, err := s.build(kind, sourceID, name, enc, hosts); err != nil {
		return "", &userError{"config: " + redactText(err.Error())}
	}
	return enc, nil
}

func (s *Service) createSource(w http.ResponseWriter, r *http.Request) {
	var req CreateSourceRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	if !slices.Contains(source.Kinds(), req.Kind) {
		badRequest(w, "kind must be one of %s", strings.Join(source.Kinds(), ", "))
		return
	}
	name, err := validName(req.Name)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	hosts, err := cleanHosts(req.AllowHosts)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	raw := []byte(req.Config)
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	cfg, err := decodeObject(raw)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	sid := id.New()
	enc, err := s.buildConfig(ctx, req.Kind, sid, name, cfg, hosts)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	enabled := req.Enabled == nil || *req.Enabled
	now := time.Now().Unix()
	err = s.st.Tx(ctx, func(tx *sql.Tx) error {
		pos := 0
		if req.Position != nil {
			pos = *req.Position
		} else if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(position) + 1, 0) FROM sources`).Scan(&pos); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO sources (id, kind, name, enabled, position, config, allow_hosts, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, sid, req.Kind, name, enabled, pos, enc, mustJSON(hosts), now, now)
		return err
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.changed(ctx, sid, enabled)
	row, err := s.loadSource(ctx, sid)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, s.sourceJSON(row))
}

// errSourceChanged is an update that lost a race with another.
var errSourceChanged = errors.New("the source changed; reload and try again")

func (s *Service) updateSource(w http.ResponseWriter, r *http.Request) {
	var req UpdateSourceRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	var sent map[string]any
	if len(req.Config) > 0 {
		var err error
		if sent, err = decodeObject(req.Config); err != nil {
			s.writeErr(w, r, err)
			return
		}
	}
	var name string
	if req.Name != nil {
		n, err := validName(*req.Name)
		if err != nil {
			s.writeErr(w, r, err)
			return
		}
		name = n
	}
	var hosts []string
	if req.AllowHosts != nil {
		h, err := cleanHosts(*req.AllowHosts)
		if err != nil {
			s.writeErr(w, r, err)
			return
		}
		hosts = h
	}
	// Optimistic concurrency: read the row, merge and check outside any
	// transaction (checking URLs may wait on DNS, and the write connection
	// is shared by the whole server), then write only if the row is still
	// the version read. A concurrent update makes this one a 409, never a
	// silently lost change.
	row, ok := s.sourceFor(w, r)
	if !ok {
		return
	}
	if req.Name == nil {
		name = row.Name
	}
	if req.AllowHosts == nil {
		hosts = row.AllowHosts
	}
	enc := row.Config
	if sent != nil || req.Name != nil || req.AllowHosts != nil {
		prev, err := decodeObject([]byte(row.Config))
		if err != nil {
			prev = map[string]any{}
		}
		next, carried := prev, true
		if sent != nil {
			next, carried = mergeConfig(prev, sent)
		}
		if err := checkCarry(prev, next, row.AllowHosts, hosts, carried); err != nil {
			s.writeErr(w, r, err)
			return
		}
		// Check again even when only the hosts changed: a URL allowed
		// only through a removed host must not stay.
		if enc, err = s.buildConfig(ctx, row.Kind, row.ID, name, next, hosts); err != nil {
			s.writeErr(w, r, err)
			return
		}
	}
	enabled := row.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	pos := row.Position
	if req.Position != nil {
		pos = *req.Position
	}
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE sources SET name = ?, enabled = ?, position = ?, config = ?, allow_hosts = ?,
 updated_at = ?, version = version + 1 WHERE id = ? AND version = ?`, name, enabled, pos, enc, mustJSON(hosts), time.Now().Unix(), row.ID, row.Version)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 0 {
			return err
		}
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM sources WHERE id=?`, row.ID).Scan(&exists); err != nil {
			return err
		}
		return errSourceChanged
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		notFound(w)
		return
	case errors.Is(err, errSourceChanged):
		httpapi.Error(w, http.StatusConflict, "conflict", err.Error())
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	if enabled != row.Enabled || enc != row.Config || name != row.Name || !slices.Equal(hosts, row.AllowHosts) {
		s.changed(ctx, row.ID, enabled)
	} else if pos != row.Position {
		s.reload(ctx)
	}
	s.getSource(w, r)
}

func (s *Service) deleteSource(w http.ResponseWriter, r *http.Request) {
	row, ok := s.sourceFor(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	// Delete the source and take it out of every policy at once, so no
	// policy names a source that doesn't exist (which would also make
	// that policy fail validation when next saved).
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		// Hold off new native jobs between collecting their IDs and the
		// cascade. SQLite already serializes writers.
		if s.st.Postgres {
			var id string
			if err := tx.QueryRowContext(ctx, `SELECT id FROM sources WHERE id = ? FOR UPDATE`, row.ID).Scan(&id); err != nil {
				return err
			}
		}
		if err := s.sourceRecordings(ctx, tx, row.ID); err != nil {
			return err
		}
		// What is left was never recorded, or its delete is under way.
		if _, err := tx.ExecContext(ctx, `INSERT INTO recording_cleanup (id)
            SELECT id FROM native_recordings WHERE source_id = ? ON CONFLICT (id) DO NOTHING`, row.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sources WHERE id = ?`, row.ID); err != nil {
			return err
		}
		// col is the policy column, qualified: settings.value would
		// otherwise be shadowed by json_each's own value column.
		strip := func(table, col string) string {
			if s.st.Postgres {
				return fmt.Sprintf(`UPDATE %[1]s SET %[2]s = CAST(jsonb_set(CAST(%[1]s.%[2]s AS jsonb), '{sources}',
					COALESCE((SELECT jsonb_agg(j.e ORDER BY j.o) FROM jsonb_array_elements(CAST(%[1]s.%[2]s AS jsonb) -> 'sources') WITH ORDINALITY AS j(e, o)
						WHERE j.e #>> '{}' IS DISTINCT FROM ?1), CAST('[]' AS jsonb))) AS text)
					WHERE jsonb_typeof(CAST(%[1]s.%[2]s AS jsonb) -> 'sources') = 'array'
					AND EXISTS (SELECT 1 FROM jsonb_array_elements_text(CASE WHEN jsonb_typeof(CAST(%[1]s.%[2]s AS jsonb) -> 'sources') = 'array'
						THEN CAST(%[1]s.%[2]s AS jsonb) -> 'sources' ELSE CAST('[]' AS jsonb) END) AS j(v) WHERE j.v = ?1)`, table, col)
			}
			return fmt.Sprintf(`UPDATE %[1]s SET %[2]s = json_set(%[1]s.%[2]s, '$.sources',
				json((SELECT json_group_array(j.value) FROM json_each(%[1]s.%[2]s, '$.sources') AS j WHERE j.value <> ?1)))
				WHERE json_type(%[1]s.%[2]s, '$.sources') = 'array'
				AND EXISTS (SELECT 1 FROM json_each(%[1]s.%[2]s, '$.sources') AS j WHERE j.value = ?1)`, table, col)
		}
		if _, err := tx.ExecContext(ctx, strip("groups", "policy"), row.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, strip("settings", "value")+` AND settings.key = ?2`, row.ID, defaultPolicyKey)
		return err
	})
	var kept errSourceRecordings
	if errors.As(err, &kept) {
		httpapi.Error(w, http.StatusConflict, "source_has_recordings", kept.Error())
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// A run indexing the source now finds it gone and writes nothing (see
	// catalog.ErrSourceGone); its rows went with it (ON DELETE CASCADE),
	// and Drop clears anything else the catalog keeps for it.
	if err := s.cat.Drop(ctx, row.ID); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.reload(ctx)
	w.WriteHeader(http.StatusNoContent)
}

// errSourceRecordings refuses to remove a source that still has recordings
// made by Reeltinee: they can't be played without it, and removing the
// source must not delete them unasked.
type errSourceRecordings struct {
	count, active int
	bytes         int64
}

func (e errSourceRecordings) Error() string {
	what := "1 recording"
	if e.count != 1 {
		what = fmt.Sprintf("%d recordings", e.count)
	}
	what += fmt.Sprintf(" (%.1f GB)", float64(e.bytes)/1e9)
	if e.active > 0 {
		what += fmt.Sprintf(", %d in progress", e.active)
	}
	return "Reeltinee still has " + what + " from this source. Delete them under Recordings first, with the source turned on; or turn the source off to keep them."
}

// sourceRecordings is errSourceRecordings if the source has any. On
// Postgres it holds the rows, so none starts recording before the source
// is gone.
func (s *Service) sourceRecordings(ctx context.Context, tx *sql.Tx, sourceID string) error {
	q := `SELECT state, bytes, error FROM native_recordings WHERE source_id = ?`
	if s.st.Postgres {
		q += ` ORDER BY id FOR UPDATE`
	}
	rows, err := tx.QueryContext(ctx, q, sourceID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var kept errSourceRecordings
	for rows.Next() {
		var state, why string
		var bytes int64
		if err := rows.Scan(&state, &bytes, &why); err != nil {
			return err
		}
		switch source.RecordingState(state) {
		case source.RecordingScheduled:
			continue
		case source.RecordingFailed:
			if bytes == 0 || why == "being deleted" {
				continue
			}
		case source.RecordingActive:
			kept.active++
		}
		kept.count++
		kept.bytes += bytes
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if kept.count > 0 {
		return kept
	}
	return nil
}

func (s *Service) enableSource(on bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		row, ok := s.sourceFor(w, r)
		if !ok {
			return
		}
		ctx := r.Context()
		if row.Enabled != on {
			if _, err := s.st.W.ExecContext(ctx, `UPDATE sources SET enabled = ?, updated_at = ?, version = version + 1 WHERE id = ?`,
				on, time.Now().Unix(), row.ID); err != nil {
				s.internalError(w, r, err)
				return
			}
			s.changed(ctx, row.ID, on)
		}
		s.getSource(w, r)
	}
}

// changed reloads the sources after an admin change to one, and drops a
// disabled source's index or queues an enabled one for indexing.
func (s *Service) changed(ctx context.Context, sourceID string, enabled bool) {
	s.reload(ctx)
	if !enabled {
		if err := s.cat.Drop(context.WithoutCancel(ctx), sourceID); err != nil {
			s.log.Warn("dropping a disabled source's index", "source", sourceID, "err", err)
		}
		return
	}
	if s.reg.get(sourceID) != nil {
		s.triggerIndex(sourceID)
	}
}

// reload loads the sources after an admin's change, here and on the
// other servers sharing the database.
func (s *Service) reload(ctx context.Context) {
	if err := s.Reload(context.WithoutCancel(ctx)); err != nil {
		s.log.Error("reloading sources", "err", err)
	}
	s.cluster.Wake(wakeConfig, configSources)
}

func (s *Service) reorderSources(w http.ResponseWriter, r *http.Request) {
	var req ReorderRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	err := s.st.Tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sources`).Scan(&n); err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, sid := range req.IDs {
			seen[sid] = true
		}
		if len(seen) != len(req.IDs) || len(req.IDs) != n {
			return &userError{"ids must list every source exactly once"}
		}
		for i, sid := range req.IDs {
			res, err := tx.ExecContext(ctx, `UPDATE sources SET position = ?, version = version + 1 WHERE id = ?`, i, sid)
			if err != nil {
				return err
			}
			if k, _ := res.RowsAffected(); k != 1 {
				return &userError{"ids must list every source exactly once"}
			}
		}
		return nil
	})
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	s.reload(ctx)
	s.listSources(w, r)
}

func (s *Service) refreshSource(w http.ResponseWriter, r *http.Request) {
	row, ok := s.sourceFor(w, r)
	if !ok {
		return
	}
	if !row.Enabled || s.reg.get(row.ID) == nil {
		httpapi.Error(w, http.StatusConflict, "not_loaded", "the source is disabled or its settings don't load")
		return
	}
	s.triggerIndex(row.ID)
	w.WriteHeader(http.StatusAccepted)
}

// Run is one index run of a source, as admins see it. View is "" for a
// shared source and an opaque key per account for a per-user one.
type Run struct {
	View     string    `json:"view"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	OK       bool      `json:"ok"`
	Error    string    `json:"error,omitempty"`
	Items    int       `json:"items"`
	Changed  int       `json:"changed"`
}

// RunList is GET /api/v1/admin/sources/{id}/runs.
type RunList struct {
	Runs []Run `json:"runs"`
}

func (s *Service) sourceRuns(w http.ResponseWriter, r *http.Request) {
	row, ok := s.sourceFor(w, r)
	if !ok {
		return
	}
	runs, err := s.cat.Runs(r.Context(), row.ID, 50)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := RunList{Runs: []Run{}}
	for _, x := range runs {
		out.Runs = append(out.Runs, Run{
			View: x.ViewKey, Started: x.Started, Finished: x.Finished, OK: x.Error == "",
			// The catalog stores errors redacted already; again, in case.
			Error: redactText(x.Error), Items: x.Items, Changed: x.Changed,
		})
	}
	httpapi.JSON(w, http.StatusOK, out)
}
