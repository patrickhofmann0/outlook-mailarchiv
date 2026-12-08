package syncer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mailarchiv/outlook-mailarchiv/internal/fspath"
)

var errTargetExists = errors.New("target file exists")

type emailRow struct {
	ID      int64
	GraphID string
	Subject string
	Date    int64
	Path    string
}

func (s *Syncer) emlRoot() string { return filepath.Join(s.DataDir, "eml") }

func (s *Syncer) abs(rel string) (string, error) {
	p := filepath.Join(s.emlRoot(), filepath.FromSlash(rel))
	r, err := filepath.Rel(s.emlRoot(), p)
	if err != nil || r == "." || strings.HasPrefix(r, "..") {
		return "", fmt.Errorf("invalid path %q", rel)
	}
	return p, nil
}

// desiredRel: <user>/<account>/<folder path>/YYYY-MM/YYYY-MM-DD_HHMM_<subject>_<hash>.eml
func desiredRel(a account, folderFS string, date int64, subject, graphID string, hashLen int) string {
	sum := sha256.Sum256([]byte(graphID))
	h := hex.EncodeToString(sum[:])[:hashLen]
	t := time.Unix(date, 0).In(time.Local)
	parts := []string{a.UserFS, a.AccFS}
	if folderFS != "" {
		parts = append(parts, strings.Split(folderFS, "/")...)
	}
	parts = append(parts, t.Format("2006-01"), fspath.FileName(t, subject, h))
	return strings.Join(parts, "/")
}

// moveFile moves an .eml file to newRel. The intended target is journaled in the database
// (move_to) before the rename, so an interrupted move is completed by resumeMoves.
func (s *Syncer) moveFile(ctx context.Context, id int64, oldRel, newRel string) error {
	oldAbs, err := s.abs(oldRel)
	if err != nil {
		return err
	}
	newAbs, err := s.abs(newRel)
	if err != nil {
		return err
	}
	if oldAbs == newAbs {
		_, err := s.DB.ExecContext(ctx, `UPDATE emails SET path_dirty = 0, move_to = '' WHERE id = ?`, id)
		return err
	}
	if _, err := os.Stat(oldAbs); os.IsNotExist(err) {
		slog.Warn("eml file missing, cannot move", "path", oldRel)
		_, err := s.DB.ExecContext(ctx, `UPDATE emails SET path_dirty = 0, move_to = '' WHERE id = ?`, id)
		return err
	}
	if _, err := os.Stat(newAbs); err == nil {
		return errTargetExists
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE emails SET move_to = ? WHERE id = ?`, newRel, id); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(newAbs), 0o755); err != nil {
		s.DB.ExecContext(ctx, `UPDATE emails SET move_to = '' WHERE id = ?`, id)
		return err
	}
	if err := os.Rename(oldAbs, newAbs); err != nil {
		s.DB.ExecContext(ctx, `UPDATE emails SET move_to = '' WHERE id = ?`, id)
		return err
	}
	return s.finishMove(ctx, id, newRel, oldAbs)
}

func (s *Syncer) finishMove(ctx context.Context, id int64, newRel, oldAbs string) error {
	if _, err := s.DB.ExecContext(ctx, `UPDATE emails SET eml_path = ?, move_to = '', path_dirty = 0 WHERE id = ?`, newRel, id); err != nil {
		return err // journal stays; resumeMoves completes it
	}
	s.pruneEmpty(filepath.Dir(oldAbs))
	return nil
}

// resumeMoves completes moves that were interrupted between the rename and the database update.
func (s *Syncer) resumeMoves(ctx context.Context, a account) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, eml_path, move_to FROM emails WHERE account_id = ? AND move_to != ''`, a.ID)
	if err != nil {
		return err
	}
	type j struct {
		id       int64
		from, to string
	}
	var todo []j
	for rows.Next() {
		var x j
		if rows.Scan(&x.id, &x.from, &x.to) == nil {
			todo = append(todo, x)
		}
	}
	rows.Close()
	for _, x := range todo {
		oldAbs, err1 := s.abs(x.from)
		newAbs, err2 := s.abs(x.to)
		if err1 != nil || err2 != nil {
			s.DB.ExecContext(ctx, `UPDATE emails SET move_to = '' WHERE id = ?`, x.id)
			continue
		}
		_, oerr := os.Stat(oldAbs)
		_, nerr := os.Stat(newAbs)
		oldExists, newExists := oerr == nil, nerr == nil
		switch {
		case newExists && !oldExists:
			if err := s.finishMove(ctx, x.id, x.to, oldAbs); err != nil {
				return err
			}
		case oldExists && !newExists:
			if err := os.MkdirAll(filepath.Dir(newAbs), 0o755); err != nil {
				return err
			}
			if err := os.Rename(oldAbs, newAbs); err != nil {
				return err
			}
			if err := s.finishMove(ctx, x.id, x.to, oldAbs); err != nil {
				return err
			}
		case oldExists && newExists:
			slog.Warn("both source and target exist, leaving mail dirty", "from", x.from, "to", x.to)
			s.DB.ExecContext(ctx, `UPDATE emails SET move_to = '', path_dirty = 1 WHERE id = ?`, x.id)
		default:
			slog.Warn("eml file lost during move", "from", x.from, "to", x.to)
			s.DB.ExecContext(ctx, `UPDATE emails SET move_to = '', path_dirty = 0 WHERE id = ?`, x.id)
		}
	}
	return nil
}

func (s *Syncer) pruneEmpty(dir string) {
	root := s.emlRoot()
	for dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)) {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

func (s *Syncer) relocate(ctx context.Context, a account, folderFS string, m emailRow) error {
	for _, hl := range []int{8, 16} {
		newRel := desiredRel(a, folderFS, m.Date, m.Subject, m.GraphID, hl)
		if newRel == m.Path {
			_, err := s.DB.ExecContext(ctx, `UPDATE emails SET path_dirty = 0 WHERE id = ? AND path_dirty = 1`, m.ID)
			return err
		}
		err := s.moveFile(ctx, m.ID, m.Path, newRel)
		if errors.Is(err, errTargetExists) {
			continue
		}
		return err
	}
	return errTargetExists
}

func (s *Syncer) relocateByID(ctx context.Context, a account, folderFS string, id int64) error {
	var m emailRow
	m.ID = id
	err := s.DB.QueryRowContext(ctx, `SELECT graph_id, subject, date, eml_path FROM emails WHERE id = ?`, id).Scan(&m.GraphID, &m.Subject, &m.Date, &m.Path)
	if err != nil {
		return err
	}
	return s.relocate(ctx, a, folderFS, m)
}

// reconcileFolder moves all flagged (path_dirty) files of a folder to the path derived from the
// current folder tree (folder renames/moves, mail moves, migration of older layouts).
// Failures of single files are logged and retried on the next run.
func (s *Syncer) reconcileFolder(ctx context.Context, a account, f *folderInfo) error {
	var last int64
	for {
		rows, err := s.DB.QueryContext(ctx, `SELECT id, graph_id, subject, date, eml_path FROM emails WHERE folder_id = ? AND path_dirty = 1 AND id > ? ORDER BY id LIMIT 500`, f.ID, last)
		if err != nil {
			return err
		}
		var batch []emailRow
		for rows.Next() {
			var m emailRow
			if err := rows.Scan(&m.ID, &m.GraphID, &m.Subject, &m.Date, &m.Path); err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, m)
		}
		rows.Close()
		if len(batch) == 0 {
			return nil
		}
		for _, m := range batch {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := s.relocate(ctx, a, f.FSPath, m); err != nil {
				slog.Warn("moving file failed, will retry", "path", m.Path, "err", err)
			}
		}
		last = batch[len(batch)-1].ID
	}
}

func (s *Syncer) cleanupTmp(a account) {
	files, _ := filepath.Glob(filepath.Join(s.emlRoot(), a.UserFS, a.AccFS, ".tmp-*"))
	for _, f := range files {
		if st, err := os.Stat(f); err == nil && time.Since(st.ModTime()) > time.Hour {
			os.Remove(f)
		}
	}
}
