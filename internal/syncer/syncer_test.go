package syncer

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mailarchiv/outlook-mailarchiv/internal/db"
)

func b(v bool) *bool { return &v }

func TestEffective(t *testing.T) {
	nodes := []Node{
		{GraphID: "inbox"},
		{GraphID: "inbox/a", ParentID: "inbox"},
		{GraphID: "inbox/b", ParentID: "inbox", Selected: b(false)},
		{GraphID: "inbox/b/c", ParentID: "inbox/b"},
		{GraphID: "inbox/b/d", ParentID: "inbox/b", Selected: b(true)},
		{GraphID: "junk", Excluded: true, Selected: b(true)},
		{GraphID: "archive", Selected: b(false)},
		{GraphID: "archive/x", ParentID: "archive"},
	}
	want := map[string]bool{
		"inbox": true, "inbox/a": true, "inbox/b": false, "inbox/b/c": false, "inbox/b/d": true,
		"junk": false, "archive": false, "archive/x": false,
	}
	got := Effective(nodes)
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %v want %v", k, got[k], v)
		}
	}
}

func TestReconcile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	d, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.ExecContext(ctx, `INSERT INTO users(id, username, password_hash, created_at) VALUES (1, 'Patrick', 'x', 0)`)
	d.ExecContext(ctx, `INSERT INTO accounts(id, user_id, email, refresh_token, created_at) VALUES (1, 1, 'max@outlook.de', 'r', 0)`)
	if err := d.EnsureFSNames(ctx); err != nil {
		t.Fatal(err)
	}
	d.ExecContext(ctx, `INSERT INTO folders(id, account_id, graph_id, name, fs_path) VALUES (1, 1, 'f1', 'Posteingang', '')`)

	// legacy layout
	legacy := "1/2024-11/abc.eml"
	os.MkdirAll(filepath.Join(dir, "eml", "1", "2024-11"), 0o755)
	os.WriteFile(filepath.Join(dir, "eml", legacy), []byte("Subject: x\r\n\r\nbody"), 0o644)
	ts := time.Date(2024, 11, 3, 14, 32, 0, 0, time.Local).Unix()
	d.ExecContext(ctx, `INSERT INTO emails(id, account_id, graph_id, folder_id, folder_name, subject, date, eml_path) VALUES (1, 1, 'gid-1', 1, 'Posteingang', 'Rechnung: November', ?, ?)`, ts, legacy)

	s := New(d, nil, dir, time.Hour)
	a, err := s.loadAccount(ctx, 1)
	if err != nil || a.UserFS != "Patrick" || a.AccFS != "max@outlook.de" {
		t.Fatalf("account: %+v %v", a, err)
	}

	d.ExecContext(ctx, `UPDATE emails SET path_dirty = 1`) // as set by the legacy migration
	f := &folderInfo{ID: 1, GraphID: "f1", FSPath: "Posteingang/Rechnungen"}
	if err := s.reconcileFolder(ctx, a, f); err != nil {
		t.Fatal(err)
	}
	var p string
	d.QueryRow(`SELECT eml_path FROM emails WHERE id = 1`).Scan(&p)
	wantPrefix := "Patrick/max@outlook.de/Posteingang/Rechnungen/2024-11/2024-11-03_1432_Rechnung_ November_"
	if len(p) < len(wantPrefix) || p[:len(wantPrefix)] != wantPrefix {
		t.Fatalf("path: %q", p)
	}
	if _, err := os.Stat(filepath.Join(dir, "eml", filepath.FromSlash(p))); err != nil {
		t.Fatal("file not moved:", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "eml", "1")); !os.IsNotExist(err) {
		t.Fatal("legacy dir not pruned")
	}

	// folder renamed in Outlook (the sync flags all mails of the folder)
	d.ExecContext(ctx, `UPDATE emails SET path_dirty = 1 WHERE folder_id = 1`)
	f.FSPath = "Posteingang/Belege"
	if err := s.reconcileFolder(ctx, a, f); err != nil {
		t.Fatal(err)
	}
	d.QueryRow(`SELECT eml_path FROM emails WHERE id = 1`).Scan(&p)
	if _, err := os.Stat(filepath.Join(dir, "eml", filepath.FromSlash(p))); err != nil || !contains(p, "/Belege/") {
		t.Fatalf("rename: %q %v", p, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "eml", "Patrick", "max@outlook.de", "Posteingang", "Rechnungen")); !os.IsNotExist(err) {
		t.Fatal("old folder dir not pruned")
	}

	// mail moved into another folder
	f2 := &folderInfo{ID: 2, FSPath: "Archiv"}
	if err := s.relocateByID(ctx, a, f2.FSPath, 1); err != nil {
		t.Fatal(err)
	}
	d.QueryRow(`SELECT eml_path FROM emails WHERE id = 1`).Scan(&p)
	if _, err := os.Stat(filepath.Join(dir, "eml", filepath.FromSlash(p))); err != nil || !contains(p, "/Archiv/2024-11/") {
		t.Fatalf("move: %q %v", p, err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
