package server

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/mailarchiv/outlook-mailarchiv/internal/syncer"
)

type folderNode struct {
	GraphID     string `json:"graph_id"`
	ParentID    string `json:"parent_id"`
	DisplayName string `json:"display_name"`
	Name        string `json:"name"`
	System      bool   `json:"system"`
	Selected    bool   `json:"selected"`
	Count       int    `json:"count"`
}

// ownAccount verifies that the account belongs to the user and returns its setup state.
func (s *Server) ownAccount(w http.ResponseWriter, r *http.Request, u *user) (id int64, setupDone bool, ok bool) {
	id, valid := pathID(r, "id")
	var sd int
	if !valid || s.db.QueryRowContext(r.Context(), `SELECT setup_done FROM accounts WHERE id = ? AND user_id = ?`, id, u.ID).Scan(&sd) != nil {
		writeErr(w, 404, "Konto nicht gefunden")
		return 0, false, false
	}
	return id, sd == 1, true
}

func (s *Server) writeTree(w http.ResponseWriter, r *http.Request, id int64, setupDone bool) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT f.graph_id, f.parent_graph_id, f.display_name, f.name, f.excluded, f.selected,
		       (SELECT COUNT(*) FROM emails e WHERE e.folder_id = f.id)
		FROM folders f WHERE f.account_id = ? AND f.gone = 0 ORDER BY f.id`, id)
	if err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	defer rows.Close()
	var out []folderNode
	var nodes []syncer.Node
	for rows.Next() {
		var f folderNode
		var ex int
		var sel sql.NullInt64
		if err := rows.Scan(&f.GraphID, &f.ParentID, &f.DisplayName, &f.Name, &ex, &sel, &f.Count); err != nil {
			continue
		}
		f.System = ex == 1
		n := syncer.Node{GraphID: f.GraphID, ParentID: f.ParentID, Excluded: f.System}
		if sel.Valid {
			v := sel.Int64 == 1
			n.Selected = &v
		}
		out = append(out, f)
		nodes = append(nodes, n)
	}
	eff := syncer.Effective(nodes)
	for i := range out {
		out[i].Selected = eff[out[i].GraphID]
	}
	if out == nil {
		out = []folderNode{}
	}
	writeJSON(w, 200, map[string]any{"setup_done": setupDone, "folders": out})
}

func (s *Server) refreshTree(ctx context.Context, id int64) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return s.sync.RefreshFolders(ctx, id)
}

func (s *Server) handleAccountFolders(w http.ResponseWriter, r *http.Request, u *user) {
	id, sd, ok := s.ownAccount(w, r, u)
	if !ok {
		return
	}
	var n int
	s.db.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM folders WHERE account_id = ? AND gone = 0`, id).Scan(&n)
	if n == 0 {
		if err := s.refreshTree(r.Context(), id); err != nil {
			if errors.Is(err, syncer.ErrBusy) {
				writeErr(w, 503, err.Error())
				return
			}
			slog.Error("load folders", "err", err)
			writeErr(w, 502, "Ordner konnten nicht geladen werden: "+friendly(err))
			return
		}
	}
	s.writeTree(w, r, id, sd)
}

func (s *Server) handleRefreshFolders(w http.ResponseWriter, r *http.Request, u *user) {
	id, sd, ok := s.ownAccount(w, r, u)
	if !ok {
		return
	}
	if err := s.refreshTree(r.Context(), id); err != nil {
		if errors.Is(err, syncer.ErrBusy) {
			writeErr(w, 409, err.Error())
			return
		}
		slog.Error("refresh folders", "err", err)
		writeErr(w, 502, "Ordner konnten nicht geladen werden: "+friendly(err))
		return
	}
	s.writeTree(w, r, id, sd)
}

func friendly(err error) string {
	m := err.Error()
	if len(m) > 200 {
		m = m[:200]
	}
	return m
}

func (s *Server) handleSaveFolders(w http.ResponseWriter, r *http.Request, u *user) {
	id, _, ok := s.ownAccount(w, r, u)
	if !ok {
		return
	}
	var in struct {
		Selection map[string]bool `json:"selection"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	defer tx.Rollback()
	for gid, v := range in.Selection {
		sel := 0
		if v {
			sel = 1
		}
		// Deselecting drops the delta token so that re-selecting later does a full catch-up.
		if _, err := tx.ExecContext(r.Context(), `
			UPDATE folders SET
				sync_gen = sync_gen + CASE WHEN COALESCE(selected, -1) != ?1 THEN 1 ELSE 0 END,
				delta_link = CASE WHEN ?1 = 0 THEN '' ELSE delta_link END,
				selected = ?1
			WHERE account_id = ?2 AND graph_id = ?3 AND excluded = 0`, sel, id, gid); err != nil {
			writeErr(w, 500, "Interner Fehler")
			return
		}
	}
	if _, err := tx.ExecContext(r.Context(), `UPDATE accounts SET setup_done = 1 WHERE id = ?`, id); err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	s.sync.TriggerUser(u.ID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}
