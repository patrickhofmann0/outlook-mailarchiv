package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/mailarchiv/outlook-mailarchiv/internal/config"
	"github.com/mailarchiv/outlook-mailarchiv/internal/db"
	"github.com/mailarchiv/outlook-mailarchiv/internal/graph"
	"github.com/mailarchiv/outlook-mailarchiv/internal/syncer"
)

type Server struct {
	cfg     *config.Config
	db      *db.DB
	oauth   *graph.OAuth
	sync    *syncer.Syncer
	limiter *limiter
	flows   *flowStore
	dummy   []byte

	syncMu   sync.Mutex
	lastSync map[int64]time.Time
}

type user struct {
	ID         int64  `json:"id"`
	Username   string `json:"username"`
	IsAdmin    bool   `json:"is_admin"`
	MustChange bool   `json:"must_change_password"`
	ResetAt    int64  `json:"reset_by_admin_at"`
}

type handler func(w http.ResponseWriter, r *http.Request, u *user)

func New(cfg *config.Config, d *db.DB, o *graph.OAuth, sy *syncer.Syncer) http.Handler {
	s := &Server{cfg: cfg, db: d, oauth: o, sync: sy, limiter: newLimiter(), flows: newFlowStore(), lastSync: map[int64]time.Time{}}
	s.initDummy()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })

	mux.HandleFunc("GET /api/session", s.handleSession)
	mux.HandleFunc("POST /api/setup", s.handleSetup)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	mux.HandleFunc("PUT /api/me/password", s.authPending(s.handleChangePassword))

	mux.HandleFunc("GET /api/admin/users", s.admin(s.handleListUsers))
	mux.HandleFunc("POST /api/admin/users", s.admin(s.handleCreateUser))
	mux.HandleFunc("DELETE /api/admin/users/{id}", s.admin(s.handleDeleteUser))
	mux.HandleFunc("PUT /api/admin/users/{id}/password", s.admin(s.handleResetPassword))

	mux.HandleFunc("GET /api/accounts", s.auth(s.handleListAccounts))
	mux.HandleFunc("POST /api/accounts/connect", s.auth(s.handleConnect))
	mux.HandleFunc("GET /api/connect/{flow}", s.auth(s.handleConnectStatus))
	mux.HandleFunc("DELETE /api/accounts/{id}", s.auth(s.handleDeleteAccount))
	mux.HandleFunc("GET /api/accounts/{id}/folders", s.auth(s.handleAccountFolders))
	mux.HandleFunc("POST /api/accounts/{id}/folders/refresh", s.auth(s.handleRefreshFolders))
	mux.HandleFunc("PUT /api/accounts/{id}/folders", s.auth(s.handleSaveFolders))
	mux.HandleFunc("POST /api/sync", s.auth(s.handleSyncNow))
	mux.HandleFunc("GET /api/status", s.auth(s.handleStatus))

	mux.HandleFunc("GET /api/folders", s.auth(s.handleFolders))
	mux.HandleFunc("GET /api/emails", s.auth(s.handleListEmails))
	mux.HandleFunc("GET /api/emails/{id}", s.auth(s.handleGetEmail))
	mux.HandleFunc("GET /api/emails/{id}/raw", s.auth(s.handleRaw))
	mux.HandleFunc("GET /api/emails/{id}/attachments/{index}", s.auth(s.handleAttachment))

	mux.Handle("/", staticHandler())
	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: https: http:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'")
		if len(r.URL.Path) >= 4 && r.URL.Path[:4] == "/api" {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "Ungültige Anfrage")
		return false
	}
	return true
}

func pathID(r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	return id, err == nil && id > 0
}
