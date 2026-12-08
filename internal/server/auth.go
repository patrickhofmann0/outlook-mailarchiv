package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	cookieName   = "session"
	sessionTTL   = 30 * 24 * time.Hour
	minPassword  = 8
	maxLoginFail = 10
)

func (s *Server) initDummy() {
	s.dummy, _ = bcrypt.GenerateFromPassword([]byte("dummy-password"), bcrypt.DefaultCost)
}

type limiter struct {
	mu sync.Mutex
	m  map[string]*attempt
}

type attempt struct {
	n     int
	reset time.Time
}

func newLimiter() *limiter { return &limiter{m: map[string]*attempt{}} }

func (l *limiter) blocked(keys ...string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	for k, a := range l.m {
		if now.After(a.reset) {
			delete(l.m, k)
		}
	}
	for _, k := range keys {
		if a := l.m[k]; a != nil && a.n >= maxLoginFail {
			return true
		}
	}
	return false
}

func (l *limiter) fail(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		a := l.m[k]
		if a == nil {
			a = &attempt{reset: time.Now().Add(15 * time.Minute)}
			l.m[k] = a
		}
		a.n++
	}
}

func (l *limiter) clear(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		delete(l.m, k)
	}
}

func clientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

func (s *Server) currentUser(r *http.Request) *user {
	c, err := r.Cookie(cookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	var u user
	var admin, must int
	err = s.db.QueryRowContext(r.Context(), `
		SELECT u.id, u.username, u.is_admin, u.must_change_password, u.reset_by_admin_at
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.expires_at > ?`, hashToken(c.Value), time.Now().Unix()).Scan(&u.ID, &u.Username, &admin, &must, &u.ResetAt)
	if err != nil {
		return nil
	}
	u.IsAdmin, u.MustChange = admin == 1, must == 1
	return &u
}

// auth requires a session and refuses users that still have to choose a new password.
func (s *Server) auth(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := s.currentUser(r)
		if u == nil {
			writeErr(w, http.StatusUnauthorized, "Nicht angemeldet")
			return
		}
		if u.MustChange {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Das Passwort muss zuerst geändert werden", "code": "must_change_password"})
			return
		}
		h(w, r, u)
	}
}

// authPending requires a session but also works while a password change is pending.
func (s *Server) authPending(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := s.currentUser(r)
		if u == nil {
			writeErr(w, http.StatusUnauthorized, "Nicht angemeldet")
			return
		}
		h(w, r, u)
	}
}

func (s *Server) admin(h handler) http.HandlerFunc {
	return s.auth(func(w http.ResponseWriter, r *http.Request, u *user) {
		if !u.IsAdmin {
			writeErr(w, http.StatusForbidden, "Nur für Administratoren")
			return
		}
		h(w, r, u)
	})
}

var errPasswordChanged = errors.New("password changed")

// startSession creates a session. If expectHash is not empty, the session is only created
// while the user's password hash still equals it (checked atomically in the same statement),
// so a login that verified an old password cannot outlive a concurrent password change/reset.
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, userID int64, expectHash string) error {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	token := base64.RawURLEncoding.EncodeToString(b)
	now := time.Now()
	s.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE expires_at < ?`, now.Unix())
	res, err := s.db.ExecContext(r.Context(), `
		INSERT INTO sessions(token_hash, user_id, expires_at)
		SELECT ?1, ?2, ?3 WHERE ?4 = '' OR EXISTS (SELECT 1 FROM users WHERE id = ?2 AND password_hash = ?4)`,
		hashToken(token), userID, now.Add(sessionTTL).Unix(), expectHash)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errPasswordChanged
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https", Expires: now.Add(sessionTTL),
	})
	return nil
}

func (s *Server) userCount(r *http.Request) (int, error) {
	var n int
	err := s.db.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	n, _ := s.userCount(r)
	writeJSON(w, 200, map[string]any{
		"user":               s.currentUser(r),
		"setup_required":     n == 0,
		"setup_key_required": s.cfg.AdminPassword != "",
		"client_id_set":      s.cfg.ClientID != "",
	})
}

func validCredentials(username, password string) string {
	if l := len(strings.TrimSpace(username)); l < 1 || l > 64 {
		return "Benutzername muss 1–64 Zeichen lang sein"
	}
	if len(password) < minPassword {
		return "Das Passwort muss mindestens 8 Zeichen lang sein"
	}
	if len(password) > 72 {
		return "Das Passwort darf höchstens 72 Zeichen lang sein"
	}
	return ""
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
		SetupKey string `json:"setup_key"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	ip := clientIP(r)
	if s.limiter.blocked("ip:" + ip) {
		writeErr(w, http.StatusTooManyRequests, "Zu viele Versuche, bitte später erneut versuchen")
		return
	}
	if s.cfg.AdminPassword != "" && subtle.ConstantTimeCompare([]byte(in.SetupKey), []byte(s.cfg.AdminPassword)) != 1 {
		s.limiter.fail("ip:" + ip)
		writeErr(w, http.StatusForbidden, "Falscher Einrichtungsschlüssel (ADMIN_PASSWORD)")
		return
	}
	if msg := validCredentials(in.Username, in.Password); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	if err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	// Atomic: only succeeds while no user exists.
	res, err := s.db.ExecContext(r.Context(), `
		INSERT INTO users(username, password_hash, is_admin, created_at)
		SELECT ?, ?, 1, ? WHERE NOT EXISTS (SELECT 1 FROM users)`, strings.TrimSpace(in.Username), string(hash), time.Now().Unix())
	if err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeErr(w, http.StatusConflict, "Die Einrichtung wurde bereits abgeschlossen")
		return
	}
	id, _ := res.LastInsertId()
	s.db.EnsureFSNames(r.Context())
	if err := s.startSession(w, r, id, ""); err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	name := strings.ToLower(strings.TrimSpace(in.Username))
	keys := []string{"ip:" + clientIP(r), "user:" + name}
	if s.limiter.blocked(keys...) {
		writeErr(w, http.StatusTooManyRequests, "Zu viele Fehlversuche, bitte später erneut versuchen")
		return
	}
	var id int64
	var hash string
	err := s.db.QueryRowContext(r.Context(), `SELECT id, password_hash FROM users WHERE username = ?`, name).Scan(&id, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		bcrypt.CompareHashAndPassword(s.dummy, []byte(in.Password))
		s.limiter.fail(keys...)
		writeErr(w, 401, "Benutzername oder Passwort falsch")
		return
	} else if err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil {
		s.limiter.fail(keys...)
		writeErr(w, 401, "Benutzername oder Passwort falsch")
		return
	}
	s.limiter.clear(keys...)
	if err := s.startSession(w, r, id, hash); err != nil {
		if errors.Is(err, errPasswordChanged) {
			writeErr(w, 401, "Das Passwort wurde soeben geändert, bitte erneut anmelden")
			return
		}
		writeErr(w, 500, "Interner Fehler")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		s.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE token_hash = ?`, hashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request, u *user) {
	var in struct {
		Old string `json:"old_password"`
		New string `json:"new_password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	var hash string
	if err := s.db.QueryRowContext(r.Context(), `SELECT password_hash FROM users WHERE id = ?`, u.ID).Scan(&hash); err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Old)) != nil {
		writeErr(w, 403, "Das aktuelle Passwort ist falsch")
		return
	}
	if msg := validCredentials("x", in.New); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	if in.New == in.Old {
		writeErr(w, 400, "Das neue Passwort muss sich vom alten unterscheiden")
		return
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(in.New), bcrypt.DefaultCost)
	if err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	defer tx.Rollback()
	current := ""
	if c, err := r.Cookie(cookieName); err == nil {
		current = hashToken(c.Value)
	}
	_, err1 := tx.ExecContext(r.Context(), `UPDATE users SET password_hash = ?, must_change_password = 0 WHERE id = ?`, string(newHash), u.ID)
	// all other sessions (e.g. a stolen one) are revoked; the current one stays valid
	_, err2 := tx.ExecContext(r.Context(), `DELETE FROM sessions WHERE user_id = ? AND token_hash != ?`, u.ID, current)
	if err := errors.Join(err1, err2); err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

type userRow struct {
	user
	AccountCount int `json:"account_count"`
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request, _ *user) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT u.id, u.username, u.is_admin, (SELECT COUNT(*) FROM accounts a WHERE a.user_id = u.id)
		FROM users u ORDER BY u.username`)
	if err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	defer rows.Close()
	out := []userRow{}
	for rows.Next() {
		var ur userRow
		var adm int
		if err := rows.Scan(&ur.ID, &ur.Username, &adm, &ur.AccountCount); err == nil {
			ur.IsAdmin = adm == 1
			out = append(out, ur)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request, _ *user) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if msg := validCredentials(in.Username, in.Password); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	if err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	_, err = s.db.ExecContext(r.Context(), `INSERT INTO users(username, password_hash, is_admin, created_at, must_change_password) VALUES (?,?,0,?,1)`,
		strings.TrimSpace(in.Username), string(hash), time.Now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			writeErr(w, 409, "Dieser Benutzername existiert bereits")
		} else {
			writeErr(w, 500, "Interner Fehler")
		}
		return
	}
	s.db.EnsureFSNames(r.Context())
	writeJSON(w, 201, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request, u *user) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, 400, "Ungültige ID")
		return
	}
	if id == u.ID {
		writeErr(w, 400, "Du kannst dich nicht selbst löschen")
		return
	}
	var ids []int64
	if rows, err := s.db.QueryContext(r.Context(), `SELECT id FROM accounts WHERE user_id = ?`, id); err == nil {
		for rows.Next() {
			var a int64
			if rows.Scan(&a) == nil {
				ids = append(ids, a)
			}
		}
		rows.Close()
	}
	err := s.sync.StopAccounts(ids, func() error { return s.db.DeleteUser(r.Context(), id, s.cfg.DataDir) })
	if err != nil {
		writeErr(w, 500, "Löschen fehlgeschlagen")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request, u *user) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, 400, "Ungültige ID")
		return
	}
	if id == u.ID {
		writeErr(w, 400, "Dein eigenes Passwort änderst du über „Passwort ändern“")
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if msg := validCredentials("x", in.Password); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	if err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(r.Context(), `UPDATE users SET password_hash = ?, must_change_password = 1, reset_by_admin_at = ? WHERE id = ?`,
		string(hash), time.Now().Unix(), id)
	if err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeErr(w, 404, "Nicht gefunden")
		return
	}
	if _, err := tx.ExecContext(r.Context(), `DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, 500, "Interner Fehler")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
