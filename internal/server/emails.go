package server

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mailarchiv/outlook-mailarchiv/internal/mailparse"
)

const pageSize = 50

type emailRow struct {
	ID              int64  `json:"id"`
	AccountID       int64  `json:"account_id"`
	Folder          string `json:"folder"`
	FromName        string `json:"from_name"`
	FromAddr        string `json:"from_addr"`
	To              string `json:"to"`
	Subject         string `json:"subject"`
	Date            int64  `json:"date"`
	Size            int64  `json:"size"`
	HasAttachments  bool   `json:"has_attachments"`
	DeletedInSource bool   `json:"deleted_in_source"`
	Snippet         string `json:"snippet"`
}

func (s *Server) handleFolders(w http.ResponseWriter, r *http.Request, u *user) {
	q := `SELECT e.folder_name, COUNT(*) FROM emails e JOIN accounts a ON a.id = e.account_id WHERE a.user_id = ?`
	args := []any{u.ID}
	if acc, _ := strconv.ParseInt(r.URL.Query().Get("account"), 10, 64); acc > 0 {
		q += ` AND e.account_id = ?`
		args = append(args, acc)
	}
	q += ` GROUP BY e.folder_name ORDER BY e.folder_name COLLATE NOCASE`
	rows, err := s.db.QueryContext(r.Context(), q, args...)
	if err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	defer rows.Close()
	type f struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	out := []f{}
	for rows.Next() {
		var x f
		if rows.Scan(&x.Name, &x.Count) == nil {
			out = append(out, x)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleListEmails(w http.ResponseWriter, r *http.Request, u *user) {
	qp := r.URL.Query()
	where := []string{"a.user_id = ?"}
	args := []any{u.ID}
	if acc, _ := strconv.ParseInt(qp.Get("account"), 10, 64); acc > 0 {
		where = append(where, "e.account_id = ?")
		args = append(args, acc)
	}
	if f := qp.Get("folder"); f != "" {
		where = append(where, "e.folder_name = ?")
		args = append(args, f)
	}
	switch qp.Get("deleted") {
	case "hide":
		where = append(where, "e.deleted_in_source = 0")
	case "only":
		where = append(where, "e.deleted_in_source = 1")
	}
	page, _ := strconv.Atoi(qp.Get("page"))
	if page < 1 {
		page = 1
	}

	from := "emails e JOIN accounts a ON a.id = e.account_id"
	snippet := "(SELECT substr(f.body, 1, 200) FROM emails_fts f WHERE f.rowid = e.id)"
	if fts := BuildFTSQuery(qp.Get("q")); fts != "" {
		from = "emails_fts JOIN emails e ON e.id = emails_fts.rowid JOIN accounts a ON a.id = e.account_id"
		snippet = "snippet(emails_fts, 3, char(1), char(2), '…', 24)"
		where = append(where, "emails_fts MATCH ?")
		args = append(args, fts)
	}
	cond := " WHERE " + strings.Join(where, " AND ")

	var total int
	if err := s.db.QueryRowContext(r.Context(), "SELECT COUNT(*) FROM "+from+cond, args...).Scan(&total); err != nil {
		writeErr(w, 400, "Ungültige Suchanfrage")
		return
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT e.id, e.account_id, e.folder_name, e.from_name, e.from_addr, e.to_addrs,
		e.subject, e.date, e.size, e.has_attachments, e.deleted_in_source, COALESCE(`+snippet+`, '')
		FROM `+from+cond+` ORDER BY e.date DESC, e.id DESC LIMIT ? OFFSET ?`,
		append(args, pageSize, (page-1)*pageSize)...)
	if err != nil {
		writeErr(w, 400, "Ungültige Suchanfrage")
		return
	}
	defer rows.Close()
	items := []emailRow{}
	for rows.Next() {
		var e emailRow
		var ha, del int
		if err := rows.Scan(&e.ID, &e.AccountID, &e.Folder, &e.FromName, &e.FromAddr, &e.To, &e.Subject, &e.Date, &e.Size, &ha, &del, &e.Snippet); err != nil {
			continue
		}
		e.HasAttachments, e.DeletedInSource = ha == 1, del == 1
		items = append(items, e)
	}
	writeJSON(w, 200, map[string]any{"items": items, "total": total, "page": page, "page_size": pageSize})
}

type emailMeta struct {
	AccountID int64
	Folder    string
	FromName  string
	FromAddr  string
	Subject   string
	Date      int64
	Deleted   bool
	Path      string
	MoveTo    string
}

func (s *Server) loadEmail(r *http.Request, u *user) (*emailMeta, int64, bool) {
	id, ok := pathID(r, "id")
	if !ok {
		return nil, 0, false
	}
	var m emailMeta
	var del int
	err := s.db.QueryRowContext(r.Context(), `
		SELECT e.account_id, e.folder_name, e.from_name, e.from_addr, e.subject, e.date, e.deleted_in_source, e.eml_path, e.move_to
		FROM emails e JOIN accounts a ON a.id = e.account_id WHERE e.id = ? AND a.user_id = ?`, id, u.ID).
		Scan(&m.AccountID, &m.Folder, &m.FromName, &m.FromAddr, &m.Subject, &m.Date, &del, &m.Path, &m.MoveTo)
	if err != nil {
		return nil, 0, false
	}
	m.Deleted = del == 1
	return &m, id, true
}

func (s *Server) openEML(m *emailMeta) (*os.File, error) {
	root := filepath.Join(s.cfg.DataDir, "eml")
	var firstErr error
	for _, rel := range []string{m.Path, m.MoveTo} { // move_to: a move was interrupted after the rename
		if rel == "" {
			continue
		}
		p := filepath.Join(root, filepath.FromSlash(rel))
		if r, err := filepath.Rel(root, p); err != nil || strings.HasPrefix(r, "..") {
			continue
		}
		f, err := os.Open(p)
		if err == nil {
			return f, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil {
		firstErr = errors.New("invalid path")
	}
	return nil, firstErr
}

var cidRe = regexp.MustCompile(`(?i)cid:([^"'\s)>]+)`)

func (s *Server) handleGetEmail(w http.ResponseWriter, r *http.Request, u *user) {
	m, id, ok := s.loadEmail(r, u)
	if !ok {
		writeErr(w, 404, "E-Mail nicht gefunden")
		return
	}
	f, err := s.openEML(m)
	if err != nil {
		writeErr(w, 404, "Die .eml-Datei fehlt")
		return
	}
	defer f.Close()
	p, err := mailparse.Parse(f, mailparse.Options{MaxText: 4 << 20, CollectInline: true})
	if err != nil {
		writeErr(w, 500, "E-Mail konnte nicht gelesen werden")
		return
	}
	html := p.HTML
	if html != "" {
		cids := map[string]string{}
		for _, a := range p.Attachments {
			if a.ContentID != "" && a.Data != nil {
				cids[strings.ToLower(a.ContentID)] = "data:" + a.ContentType + ";base64," + base64.StdEncoding.EncodeToString(a.Data)
			}
		}
		if len(cids) > 0 {
			html = cidRe.ReplaceAllStringFunc(html, func(x string) string {
				if v, ok := cids[strings.ToLower(x[4:])]; ok {
					return v
				}
				return x
			})
		}
	}
	atts := p.Attachments
	if atts == nil {
		atts = []mailparse.Attachment{}
	}
	writeJSON(w, 200, map[string]any{
		"id": id, "account_id": m.AccountID, "folder": m.Folder, "subject": m.Subject,
		"from_name": m.FromName, "from_addr": m.FromAddr, "to": p.To, "cc": p.Cc,
		"date": m.Date, "deleted_in_source": m.Deleted,
		"text": p.Text, "html": html, "attachments": atts,
	})
}

func safeName(s, fallback string) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if len(s) > 120 {
		s = s[:120]
	}
	if s == "" {
		return fallback
	}
	return s
}

func (s *Server) handleRaw(w http.ResponseWriter, r *http.Request, u *user) {
	m, id, ok := s.loadEmail(r, u)
	if !ok {
		writeErr(w, 404, "E-Mail nicht gefunden")
		return
	}
	f, err := s.openEML(m)
	if err != nil {
		writeErr(w, 404, "Die .eml-Datei fehlt")
		return
	}
	defer f.Close()
	name := safeName(m.Subject, fmt.Sprintf("mail-%d", id)) + ".eml"
	w.Header().Set("Content-Type", "message/rfc822")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	http.ServeContent(w, r, name, time.Unix(m.Date, 0), f)
}

func (s *Server) handleAttachment(w http.ResponseWriter, r *http.Request, u *user) {
	m, _, ok := s.loadEmail(r, u)
	idx, err := strconv.Atoi(r.PathValue("index"))
	if !ok || err != nil || idx < 0 {
		writeErr(w, 404, "Anhang nicht gefunden")
		return
	}
	f, err := s.openEML(m)
	if err != nil {
		writeErr(w, 404, "Die .eml-Datei fehlt")
		return
	}
	defer f.Close()
	err = mailparse.OpenAttachment(f, idx, func(a mailparse.Attachment, body io.Reader) error {
		ct := a.ContentType
		if ct == "" || strings.HasPrefix(ct, "text/html") || strings.Contains(ct, "script") {
			ct = "application/octet-stream"
		}
		h := w.Header()
		h.Set("Content-Type", ct)
		h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": safeName(a.Name, "anhang")}))
		h.Set("Content-Security-Policy", "sandbox")
		_, err := io.Copy(w, body)
		return err
	})
	if errors.Is(err, mailparse.ErrAttachmentNotFound) {
		writeErr(w, 404, "Anhang nicht gefunden")
	}
}
