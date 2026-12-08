package db

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAutoincrementMigration(t *testing.T) {
	dir := t.TempDir()
	raw, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "archive.db"))
	if err != nil {
		t.Fatal(err)
	}
	// old layout: no AUTOINCREMENT, columns added later are missing
	raw.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT NOT NULL UNIQUE COLLATE NOCASE, password_hash TEXT NOT NULL, is_admin INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL)`)
	raw.Exec(`CREATE TABLE accounts (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, email TEXT NOT NULL, display_name TEXT NOT NULL DEFAULT '', refresh_token TEXT NOT NULL, created_at INTEGER NOT NULL, last_sync_at INTEGER NOT NULL DEFAULT 0, last_error TEXT NOT NULL DEFAULT '', UNIQUE(user_id, email))`)
	raw.Exec(`CREATE TABLE folders (id INTEGER PRIMARY KEY, account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE, graph_id TEXT NOT NULL, name TEXT NOT NULL, excluded INTEGER NOT NULL DEFAULT 0, delta_link TEXT NOT NULL DEFAULT '', UNIQUE(account_id, graph_id))`)
	raw.Exec(`CREATE TABLE emails (id INTEGER PRIMARY KEY, account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE, graph_id TEXT NOT NULL, folder_id INTEGER NOT NULL DEFAULT 0, folder_name TEXT NOT NULL DEFAULT '', eml_path TEXT NOT NULL, UNIQUE(account_id, graph_id))`)
	raw.Exec(`INSERT INTO users(id, username, password_hash, created_at) VALUES (1, 'admin', 'x', 0)`)
	raw.Exec(`INSERT INTO accounts(id, user_id, email, refresh_token, created_at) VALUES (1, 1, 'a@x', 'r', 0), (2, 1, 'b@x', 'r', 0)`)
	raw.Exec(`INSERT INTO folders(id, account_id, graph_id, name) VALUES (1, 2, 'f', 'Inbox')`)
	raw.Exec(`INSERT INTO emails(id, account_id, graph_id, folder_id, folder_name, eml_path) VALUES (1, 2, 'g', 1, 'Inbox', '2/2024-01/x.eml')`)
	raw.Close()

	d, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ctx := context.Background()
	for _, tbl := range autoIncTables {
		var ddl string
		d.QueryRow(`SELECT sql FROM sqlite_master WHERE name = ?`, tbl).Scan(&ddl)
		if !strings.Contains(ddl, "AUTOINCREMENT") {
			t.Errorf("%s not migrated", tbl)
		}
	}
	var n int
	d.QueryRow(`SELECT COUNT(*) FROM emails WHERE account_id = 2 AND folder_id = 1`).Scan(&n)
	if n != 1 {
		t.Fatal("data lost")
	}
	var dirty int
	d.QueryRow(`SELECT path_dirty FROM emails WHERE id = 1`).Scan(&dirty)
	if dirty != 1 {
		t.Error("legacy mail not marked dirty")
	}
	// highest ID must not be reused after deletion
	if err := d.DeleteAccount(ctx, 2, dir); err != nil {
		t.Fatal(err)
	}
	res, err := d.Exec(`INSERT INTO accounts(user_id, email, refresh_token, created_at) VALUES (1, 'c@x', 'r', 0)`)
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := res.LastInsertId(); id <= 2 {
		t.Fatalf("account id reused: %d", id)
	}
	if _, err := d.Exec(`INSERT INTO emails(account_id, graph_id, eml_path) VALUES (1, 'z', 'p')`); err != nil {
		t.Fatalf("foreign keys broken after migration: %v", err)
	}
}

func TestDeleteAccountKeepsOtherUsersNumericDir(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	d, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	// user "5" and another user whose first account gets ID 5
	d.Exec(`INSERT INTO users(username, password_hash, created_at) VALUES ('5', 'x', 0), ('bob', 'x', 0)`)
	for i := 1; i <= 4; i++ {
		d.Exec(`INSERT INTO accounts(user_id, email, refresh_token, created_at) VALUES (2, ?, 'r', 0)`, string(rune('a'+i))+"@x")
	}
	d.Exec(`INSERT INTO accounts(user_id, email, refresh_token, created_at) VALUES (2, 'five@x', 'r', 0)`)
	if err := d.EnsureFSNames(ctx); err != nil {
		t.Fatal(err)
	}
	var fs string
	d.QueryRow(`SELECT fs_name FROM users WHERE username = '5'`).Scan(&fs)
	if fs == "5" {
		t.Fatalf("numeric user directory name must be prefixed, got %q", fs)
	}
	// victim's files
	victim := filepath.Join(dir, "eml", fs, "x@y", "Posteingang")
	os.MkdirAll(victim, 0o755)
	os.WriteFile(filepath.Join(victim, "mail.eml"), []byte("x"), 0o644)
	// even a legacy-style directory "5" of some other origin must survive
	os.MkdirAll(filepath.Join(dir, "eml", "5"), 0o755)
	os.WriteFile(filepath.Join(dir, "eml", "5", "keep.eml"), []byte("x"), 0o644)

	var accID int64
	d.QueryRow(`SELECT id FROM accounts WHERE email = 'five@x'`).Scan(&accID)
	if accID != 5 {
		t.Fatalf("account id %d", accID)
	}
	if err := d.DeleteAccount(ctx, accID, dir); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(victim, "mail.eml"), filepath.Join(dir, "eml", "5", "keep.eml")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("deleted foreign file %s", p)
		}
	}
}

func TestDeleteAccountRemovesLegacyFilesByPath(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	d, _ := Open(dir)
	defer d.Close()
	d.Exec(`INSERT INTO users(username, password_hash, created_at) VALUES ('u', 'x', 0)`)
	d.Exec(`INSERT INTO accounts(user_id, email, refresh_token, created_at) VALUES (1, 'a@x', 'r', 0)`)
	d.EnsureFSNames(ctx)
	os.MkdirAll(filepath.Join(dir, "eml", "1", "2024-01"), 0o755)
	f := filepath.Join(dir, "eml", "1", "2024-01", "a.eml")
	os.WriteFile(f, []byte("x"), 0o644)
	d.Exec(`INSERT INTO emails(account_id, graph_id, eml_path) VALUES (1, 'g', '1/2024-01/a.eml')`)
	if err := d.DeleteAccount(ctx, 1, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "eml", "1")); !os.IsNotExist(err) {
		t.Error("legacy files not removed")
	}
}

func TestDeleteUserWithLegacyNumericDirKeepsForeignLegacyMails(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	d, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	// user "5" created by an older version: its directory name is the bare "5"
	d.Exec(`INSERT INTO users(id, username, password_hash, created_at, fs_name) VALUES (5, '5', 'x', 0, '5'), (6, 'bob', 'x', 0, 'bob')`)
	d.Exec(`INSERT INTO accounts(id, user_id, email, refresh_token, created_at, fs_name) VALUES (1, 5, 'own@x', 'r', 0, 'own@x'), (5, 6, 'bob@x', 'r', 0, 'bob@x')`)

	// legacy mail of bob's account 5 lives in eml/5/...
	legacy := filepath.Join(dir, "eml", "5", "2024-01", "bobs.eml")
	os.MkdirAll(filepath.Dir(legacy), 0o755)
	os.WriteFile(legacy, []byte("x"), 0o644)
	d.Exec(`INSERT INTO emails(account_id, graph_id, eml_path) VALUES (5, 'g', '5/2024-01/bobs.eml')`)
	// user 5's own mail in the new layout, inside the very same eml/5 directory
	own := filepath.Join(dir, "eml", "5", "own@x", "Posteingang", "2024-01", "own.eml")
	os.MkdirAll(filepath.Dir(own), 0o755)
	os.WriteFile(own, []byte("x"), 0o644)
	d.Exec(`INSERT INTO emails(account_id, graph_id, eml_path) VALUES (1, 'g', '5/own@x/Posteingang/2024-01/own.eml')`)

	if err := d.DeleteUser(ctx, 5, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatal("legacy mail of a foreign account was deleted")
	}
	if _, err := os.Stat(own); !os.IsNotExist(err) {
		t.Fatal("own mail was not removed")
	}
	if _, err := os.Stat(filepath.Join(dir, "eml", "5", "own@x")); !os.IsNotExist(err) {
		t.Fatal("own directory left behind")
	}
	// and deleting bob's account afterwards removes the legacy file and the now-empty directory
	if err := d.DeleteAccount(ctx, 5, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "eml", "5")); !os.IsNotExist(err) {
		t.Fatal("empty legacy directory not pruned")
	}
}
