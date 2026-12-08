package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/mailarchiv/outlook-mailarchiv/internal/graph"
)

type flow struct {
	UserID    int64
	Status    string // pending | done | error
	Err       string
	Email     string
	AccountID int64
	Created   time.Time
}

type flowStore struct {
	mu sync.Mutex
	m  map[string]*flow
}

func newFlowStore() *flowStore { return &flowStore{m: map[string]*flow{}} }

func (s *Server) handleListAccounts(w http.ResponseWriter, r *http.Request, u *user) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT a.id, a.email, a.display_name, a.created_at, a.last_sync_at, a.last_error, a.setup_done,
		       (SELECT COUNT(*) FROM emails e WHERE e.account_id = a.id)
		FROM accounts a WHERE a.user_id = ? ORDER BY a.email`, u.ID)
	if err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	defer rows.Close()
	type acc struct {
		ID          int64  `json:"id"`
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
		CreatedAt   int64  `json:"created_at"`
		LastSyncAt  int64  `json:"last_sync_at"`
		LastError   string `json:"last_error"`
		SetupDone   bool   `json:"setup_done"`
		EmailCount  int    `json:"email_count"`
	}
	out := []acc{}
	for rows.Next() {
		var a acc
		var sd int
		if err := rows.Scan(&a.ID, &a.Email, &a.DisplayName, &a.CreatedAt, &a.LastSyncAt, &a.LastError, &sd, &a.EmailCount); err == nil {
			a.SetupDone = sd == 1
			out = append(out, a)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request, u *user) {
	if s.cfg.ClientID == "" {
		writeErr(w, 400, "CLIENT_ID ist nicht konfiguriert (siehe README)")
		return
	}
	dc, err := s.oauth.StartDeviceCode(r.Context())
	if err != nil {
		slog.Error("device code", "err", err)
		writeErr(w, 502, "Microsoft-Anmeldung konnte nicht gestartet werden: "+err.Error())
		return
	}
	b := make([]byte, 16)
	rand.Read(b)
	id := hex.EncodeToString(b)
	f := &flow{UserID: u.ID, Status: "pending", Created: time.Now()}

	s.flows.mu.Lock()
	pending := 0
	for k, v := range s.flows.m {
		if time.Since(v.Created) > 30*time.Minute {
			delete(s.flows.m, k)
		} else if v.UserID == u.ID && v.Status == "pending" {
			pending++
		}
	}
	if pending >= 3 {
		s.flows.mu.Unlock()
		writeErr(w, 429, "Zu viele offene Anmeldungen")
		return
	}
	s.flows.m[id] = f
	s.flows.mu.Unlock()

	go s.runFlow(f, dc, u.ID)

	writeJSON(w, 200, map[string]any{
		"flow_id":          id,
		"user_code":        dc.UserCode,
		"verification_uri": dc.VerificationURI,
		"expires_in":       dc.ExpiresIn,
	})
}

func (s *Server) runFlow(f *flow, dc *graph.DeviceCode, userID int64) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(dc.ExpiresIn+30)*time.Second)
	defer cancel()
	finish := func(status, errMsg, email string, accID int64) {
		s.flows.mu.Lock()
		f.Status, f.Err, f.Email, f.AccountID = status, errMsg, email, accID
		s.flows.mu.Unlock()
	}
	tok, err := s.oauth.PollDeviceCode(ctx, dc)
	if err != nil {
		finish("error", err.Error(), "", 0)
		return
	}
	c := graph.NewClient(graph.NewHTTPClient(), graph.StaticToken(tok.AccessToken))
	email, name, err := c.Me(ctx)
	if err != nil {
		finish("error", "Profil konnte nicht gelesen werden: "+err.Error(), "", 0)
		return
	}
	var accID int64
	err = s.sync.LinkGuard(func() error {
		err := s.db.QueryRowContext(ctx, `
			INSERT INTO accounts(user_id, email, display_name, refresh_token, created_at, setup_done) VALUES (?,?,?,?,?,0)
			ON CONFLICT(user_id, email) DO UPDATE SET refresh_token = excluded.refresh_token, display_name = excluded.display_name, last_error = ''
			RETURNING id`,
			userID, email, name, tok.RefreshToken, time.Now().Unix()).Scan(&accID)
		if err != nil {
			return err
		}
		return s.db.EnsureFSNames(ctx)
	})
	if err != nil {
		finish("error", "Konto konnte nicht gespeichert werden", "", 0)
		return
	}
	finish("done", "", email, accID)
}

func (s *Server) handleConnectStatus(w http.ResponseWriter, r *http.Request, u *user) {
	s.flows.mu.Lock()
	f := s.flows.m[r.PathValue("flow")]
	var out map[string]any
	if f != nil && f.UserID == u.ID {
		out = map[string]any{"status": f.Status, "error": f.Err, "email": f.Email, "account_id": f.AccountID}
	}
	s.flows.mu.Unlock()
	if out == nil {
		writeErr(w, 404, "Unbekannter Vorgang")
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleDeleteAccount(w http.ResponseWriter, r *http.Request, u *user) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, 400, "Ungültige ID")
		return
	}
	var owner int64
	if err := s.db.QueryRowContext(r.Context(), `SELECT user_id FROM accounts WHERE id = ?`, id).Scan(&owner); err != nil || owner != u.ID {
		writeErr(w, 404, "Konto nicht gefunden")
		return
	}
	err := s.sync.StopAccounts([]int64{id}, func() error { return s.db.DeleteAccount(r.Context(), id, s.cfg.DataDir) })
	if err != nil {
		writeErr(w, 500, "Löschen fehlgeschlagen")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

const syncCooldown = 30 * time.Second

// handleSyncNow starts a sync of the caller's own accounts (rate limited per user).
func (s *Server) handleSyncNow(w http.ResponseWriter, r *http.Request, u *user) {
	s.syncMu.Lock()
	last := s.lastSync[u.ID]
	if time.Since(last) < syncCooldown {
		s.syncMu.Unlock()
		writeErr(w, 429, "Bitte warte einen Moment, bevor du erneut synchronisierst")
		return
	}
	s.lastSync[u.ID] = time.Now()
	s.syncMu.Unlock()
	s.sync.TriggerUser(u.ID)
	writeJSON(w, 202, map[string]bool{"ok": true})
}

// handleStatus reveals details (account, folder, counters) only for the caller's own accounts.
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request, u *user) {
	writeJSON(w, 200, s.sync.Status().VisibleTo(u.ID))
}
