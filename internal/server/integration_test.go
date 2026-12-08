package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mailarchiv/outlook-mailarchiv/internal/config"
	"github.com/mailarchiv/outlook-mailarchiv/internal/db"
	"github.com/mailarchiv/outlook-mailarchiv/internal/graph"
	"github.com/mailarchiv/outlook-mailarchiv/internal/syncer"
)

type client struct {
	t   *testing.T
	h   http.Handler
	jar *http.Cookie
}

func (c *client) do(method, path, body string) (int, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if c.jar != nil {
		req.AddCookie(c.jar)
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == cookieName && ck.Value != "" {
			c.jar = ck
		}
	}
	return rec.Code, rec.Body.String()
}

func TestEndToEnd(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{DataDir: dir, AdminPassword: "key", ClientID: "x", Authority: "consumers"}
	d, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	o := &graph.OAuth{ClientID: "x", Authority: "consumers"}
	h := New(cfg, d, o, syncer.New(d, o, dir, time.Hour))

	admin := &client{t, h, nil}
	if c, _ := admin.do("POST", "/api/setup", `{"username":"admin","password":"password1","setup_key":"wrong"}`); c != 403 {
		t.Fatalf("setup wrong key: %d", c)
	}
	if c, b := admin.do("POST", "/api/setup", `{"username":"admin","password":"password1","setup_key":"key"}`); c != 200 {
		t.Fatalf("setup: %d %s", c, b)
	}
	if c, _ := admin.do("POST", "/api/setup", `{"username":"evil","password":"password1","setup_key":"key"}`); c != 409 {
		t.Fatalf("second setup: %d", c)
	}
	if c, _ := admin.do("POST", "/api/admin/users", `{"username":"bob","password":"password2"}`); c != 201 {
		t.Fatalf("create user: %d", c)
	}
	bob := &client{t, h, nil}
	if c, _ := bob.do("POST", "/api/login", `{"username":"BOB","password":"password2"}`); c != 200 {
		t.Fatalf("login: %d", c)
	}
	if c, _ := bob.do("PUT", "/api/me/password", `{"old_password":"password2","new_password":"password3"}`); c != 200 {
		t.Fatalf("initial password change: %d", c)
	}
	if c, _ := bob.do("GET", "/api/admin/users", ""); c != 403 {
		t.Fatalf("bob admin: %d", c)
	}

	// Seed an account + mail for admin directly.
	ctx := context.Background()
	d.ExecContext(ctx, `INSERT INTO accounts(id,user_id,email,refresh_token,created_at) VALUES (1,1,'a@x','r',0)`)
	rel := "1/2023-01/abc.eml"
	os.MkdirAll(filepath.Join(dir, "eml", "1", "2023-01"), 0o755)
	os.WriteFile(filepath.Join(dir, "eml", rel), []byte("Subject: Hi\r\n\r\nBody"), 0o644)
	d.ExecContext(ctx, `INSERT INTO emails(id,account_id,graph_id,folder_name,subject,date,eml_path) VALUES (1,1,'g','Posteingang','Rechnung März',1,?)`, rel)
	d.ExecContext(ctx, `INSERT INTO emails_fts(rowid,subject,sender,recipients,body,attachments) VALUES (1,'Rechnung März','','','Zahlung der Telekommunikation','')`)

	c, b := admin.do("GET", "/api/emails?q=telekom&folder=Posteingang", "")
	var res struct {
		Total int
		Items []emailRow
	}
	json.Unmarshal([]byte(b), &res)
	if c != 200 || res.Total != 1 || !strings.Contains(res.Items[0].Snippet, "\x01") {
		t.Fatalf("search: %d %s", c, b)
	}
	if _, b := admin.do("GET", "/api/emails?q=marz", ""); !strings.Contains(b, `"total":1`) {
		t.Fatalf("diacritics: %s", b)
	}
	for _, p := range []string{"/api/emails/1", "/api/emails/1/raw", "/api/emails?q=telekom"} {
		c, b := bob.do("GET", p, "")
		if p == "/api/emails?q=telekom" {
			if c != 200 || !strings.Contains(b, `"total":0`) {
				t.Fatalf("isolation list: %s", b)
			}
		} else if c != 404 {
			t.Fatalf("isolation %s: %d", p, c)
		}
	}
	if c, _ := admin.do("GET", "/api/emails/1/raw", ""); c != 200 {
		t.Fatalf("raw: %d", c)
	}
	// folder selection API
	d.ExecContext(ctx, `INSERT INTO folders(id,account_id,graph_id,parent_graph_id,display_name,name,excluded) VALUES
		(1,1,'in','','Posteingang','Posteingang',0),(2,1,'sub','in','Sub','Posteingang/Sub',0),(3,1,'junk','','Junk','Junk',1)`)
	if c, _ := bob.do("GET", "/api/accounts/1/folders", ""); c != 404 {
		t.Fatalf("bob folders: %d", c)
	}
	if c, _ := bob.do("PUT", "/api/accounts/1/folders", `{"selection":{"in":false}}`); c != 404 {
		t.Fatalf("bob put folders: %d", c)
	}
	if _, b := admin.do("GET", "/api/accounts/1/folders", ""); !strings.Contains(b, `"graph_id":"sub","parent_id":"in","display_name":"Sub","name":"Posteingang/Sub","system":false,"selected":true`) ||
		!strings.Contains(b, `"system":true,"selected":false`) {
		t.Fatalf("tree: %s", b)
	}
	if c, b := admin.do("PUT", "/api/accounts/1/folders", `{"selection":{"in":false,"sub":true,"junk":true}}`); c != 200 {
		t.Fatalf("save: %d %s", c, b)
	}
	if _, b := admin.do("GET", "/api/accounts/1/folders", ""); !strings.Contains(b, `"graph_id":"in","parent_id":"","display_name":"Posteingang","name":"Posteingang","system":false,"selected":false`) ||
		!strings.Contains(b, `"graph_id":"sub"`) || !strings.Contains(b, `"system":true,"selected":false`) {
		t.Fatalf("tree after save: %s", b)
	}
	if c, _ := bob.do("DELETE", "/api/accounts/1", ""); c != 404 {
		t.Fatalf("bob delete: %d", c)
	}
	if c, _ := admin.do("DELETE", "/api/accounts/1", ""); c != 200 {
		t.Fatalf("delete: %d", c)
	}
	if _, err := os.Stat(filepath.Join(dir, "eml", "1")); !os.IsNotExist(err) {
		t.Fatal("eml dir not removed")
	}
	if c, b := admin.do("GET", "/api/emails?q=telekom", ""); !strings.Contains(b, `"total":0`) {
		t.Fatalf("fts cleanup: %d %s", c, b)
	}
}

func TestPasswordResetAndSessions(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{DataDir: dir, ClientID: "x", Authority: "consumers"}
	d, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	o := &graph.OAuth{ClientID: "x", Authority: "consumers"}
	h := New(cfg, d, o, syncer.New(d, o, dir, time.Hour))

	admin := &client{t, h, nil}
	admin.do("POST", "/api/setup", `{"username":"admin","password":"password1"}`)
	if c, _ := admin.do("POST", "/api/admin/users", `{"username":"bob","password":"temp-pass1"}`); c != 201 {
		t.Fatalf("create: %d", c)
	}
	// a freshly created user must choose its own password first
	bob := &client{t, h, nil}
	bob.do("POST", "/api/login", `{"username":"bob","password":"temp-pass1"}`)
	if c, b := bob.do("GET", "/api/emails", ""); c != 403 || !strings.Contains(b, "must_change_password") {
		t.Fatalf("gate: %d %s", c, b)
	}
	if c, b := bob.do("PUT", "/api/me/password", `{"old_password":"temp-pass1","new_password":"temp-pass1"}`); c != 400 {
		t.Fatalf("same password: %d %s", c, b)
	}
	// second session of the same user
	bob2 := &client{t, h, nil}
	bob2.do("POST", "/api/login", `{"username":"bob","password":"temp-pass1"}`)
	if c, b := bob.do("PUT", "/api/me/password", `{"old_password":"temp-pass1","new_password":"bobs-secret-1"}`); c != 200 {
		t.Fatalf("change: %d %s", c, b)
	}
	if c, _ := bob.do("GET", "/api/emails", ""); c != 200 {
		t.Fatalf("after change: %d", c)
	}
	if c, _ := bob2.do("GET", "/api/emails", ""); c != 401 {
		t.Fatalf("other session must be revoked: %d", c)
	}

	// admin reset: sessions revoked, forced change, visible notice, no self-reset
	if c, _ := admin.do("PUT", "/api/admin/users/1/password", `{"password":"another-pass1"}`); c != 400 {
		t.Fatalf("self reset: %d", c)
	}
	var bobID int64
	d.QueryRow(`SELECT id FROM users WHERE username = 'bob'`).Scan(&bobID)
	if c, b := admin.do("PUT", "/api/admin/users/"+strconv.FormatInt(bobID, 10)+"/password", `{"password":"admin-chose-1"}`); c != 200 {
		t.Fatalf("reset: %d %s", c, b)
	}
	if c, _ := bob.do("GET", "/api/emails", ""); c != 401 {
		t.Fatalf("session after reset: %d", c)
	}
	bob3 := &client{t, h, nil}
	if c, _ := bob3.do("POST", "/api/login", `{"username":"bob","password":"admin-chose-1"}`); c != 200 {
		t.Fatalf("login after reset: %d", c)
	}
	if _, b := bob3.do("GET", "/api/session", ""); !strings.Contains(b, `"must_change_password":true`) || strings.Contains(b, `"reset_by_admin_at":0`) {
		t.Fatalf("session info: %s", b)
	}
	if c, _ := bob3.do("GET", "/api/accounts", ""); c != 403 {
		t.Fatalf("gate after reset: %d", c)
	}
	bob3.do("PUT", "/api/me/password", `{"old_password":"admin-chose-1","new_password":"bobs-secret-2"}`)
	if _, b := bob3.do("GET", "/api/session", ""); !strings.Contains(b, `"must_change_password":false`) || strings.Contains(b, `"reset_by_admin_at":0`) {
		t.Fatalf("notice must stay visible: %s", b)
	}
}

func TestLoginCannotOutliveConcurrentPasswordChange(t *testing.T) {
	dir := t.TempDir()
	d, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.Exec(`INSERT INTO users(id, username, password_hash, created_at) VALUES (1, 'bob', 'hash-old', 0)`)
	s := &Server{db: d, cfg: &config.Config{DataDir: dir}}
	req := httptest.NewRequest("POST", "/api/login", nil)

	// the login verified the old password ...
	oldHash := "hash-old"
	// ... then the password is changed and all sessions are revoked ...
	d.Exec(`UPDATE users SET password_hash = 'hash-new' WHERE id = 1`)
	d.Exec(`DELETE FROM sessions WHERE user_id = 1`)
	// ... so the session based on the old password must not be created any more.
	rec := httptest.NewRecorder()
	if err := s.startSession(rec, req, 1, oldHash); !errors.Is(err, errPasswordChanged) {
		t.Fatalf("expected errPasswordChanged, got %v", err)
	}
	var n int
	d.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n)
	if n != 0 || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("a session was created: rows=%d cookies=%d", n, len(rec.Result().Cookies()))
	}
	// with the current hash it works
	if err := s.startSession(httptest.NewRecorder(), req, 1, "hash-new"); err != nil {
		t.Fatal(err)
	}
	d.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n)
	if n != 1 {
		t.Fatalf("sessions: %d", n)
	}
}
