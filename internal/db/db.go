package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mailarchiv/outlook-mailarchiv/internal/fspath"
	_ "modernc.org/sqlite"
)

type DB struct{ *sql.DB }

var tableOrder = []string{"users", "sessions", "accounts", "folders", "emails"}

// Tables whose IDs must never be reused (AUTOINCREMENT), so that a stale job can never
// write into a row that was created later under a recycled ID.
var autoIncTables = []string{"users", "accounts", "folders", "emails"}

var tableDDL = map[string]string{
	"users": `CREATE TABLE IF NOT EXISTS {{T}} (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  username TEXT NOT NULL UNIQUE COLLATE NOCASE,
  password_hash TEXT NOT NULL,
  is_admin INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  fs_name TEXT NOT NULL DEFAULT '',
  must_change_password INTEGER NOT NULL DEFAULT 0,
  reset_by_admin_at INTEGER NOT NULL DEFAULT 0
)`,
	"sessions": `CREATE TABLE IF NOT EXISTS {{T}} (
  token_hash TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  expires_at INTEGER NOT NULL
)`,
	"accounts": `CREATE TABLE IF NOT EXISTS {{T}} (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  email TEXT NOT NULL,
  display_name TEXT NOT NULL DEFAULT '',
  refresh_token TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  last_sync_at INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',
  fs_name TEXT NOT NULL DEFAULT '',
  setup_done INTEGER NOT NULL DEFAULT 1,
  UNIQUE(user_id, email)
)`,
	"folders": `CREATE TABLE IF NOT EXISTS {{T}} (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  graph_id TEXT NOT NULL,
  parent_graph_id TEXT NOT NULL DEFAULT '',
  display_name TEXT NOT NULL DEFAULT '',
  name TEXT NOT NULL,
  fs_path TEXT NOT NULL DEFAULT '',
  excluded INTEGER NOT NULL DEFAULT 0,
  selected INTEGER,
  gone INTEGER NOT NULL DEFAULT 0,
  sync_gen INTEGER NOT NULL DEFAULT 0,
  delta_link TEXT NOT NULL DEFAULT '',
  UNIQUE(account_id, graph_id)
)`,
	"emails": `CREATE TABLE IF NOT EXISTS {{T}} (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  graph_id TEXT NOT NULL,
  folder_id INTEGER NOT NULL DEFAULT 0,
  folder_name TEXT NOT NULL DEFAULT '',
  from_name TEXT NOT NULL DEFAULT '',
  from_addr TEXT NOT NULL DEFAULT '',
  to_addrs TEXT NOT NULL DEFAULT '',
  subject TEXT NOT NULL DEFAULT '',
  date INTEGER NOT NULL DEFAULT 0,
  size INTEGER NOT NULL DEFAULT 0,
  has_attachments INTEGER NOT NULL DEFAULT 0,
  attachment_names TEXT NOT NULL DEFAULT '',
  eml_path TEXT NOT NULL,
  missing INTEGER NOT NULL DEFAULT 0,
  deleted_in_source INTEGER NOT NULL DEFAULT 0,
  path_dirty INTEGER NOT NULL DEFAULT 0,
  move_to TEXT NOT NULL DEFAULT '',
  seen_run INTEGER NOT NULL DEFAULT 0,
  UNIQUE(account_id, graph_id)
)`,
}

var indexDDL = []string{
	`CREATE INDEX IF NOT EXISTS idx_emails_folder ON emails(folder_id)`,
	`CREATE INDEX IF NOT EXISTS idx_emails_acc_date ON emails(account_id, date DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_emails_foldername ON emails(folder_name)`,
	`CREATE INDEX IF NOT EXISTS idx_emails_missing ON emails(account_id) WHERE missing = 1`,
	`CREATE INDEX IF NOT EXISTS idx_emails_dirty ON emails(folder_id) WHERE path_dirty = 1`,
	`CREATE INDEX IF NOT EXISTS idx_emails_journal ON emails(account_id) WHERE move_to != ''`,
}

const ftsDDL = `CREATE VIRTUAL TABLE IF NOT EXISTS emails_fts USING fts5(
  subject, sender, recipients, body, attachments,
  tokenize = 'unicode61 remove_diacritics 2',
  prefix = '2 3'
)`

// columns added after the first release; applied to older databases.
var addedColumns = []struct{ table, column, def string }{
	{"users", "fs_name", "TEXT NOT NULL DEFAULT ''"},
	{"accounts", "fs_name", "TEXT NOT NULL DEFAULT ''"},
	{"accounts", "setup_done", "INTEGER NOT NULL DEFAULT 1"},
	{"folders", "parent_graph_id", "TEXT NOT NULL DEFAULT ''"},
	{"folders", "display_name", "TEXT NOT NULL DEFAULT ''"},
	{"folders", "fs_path", "TEXT NOT NULL DEFAULT ''"},
	{"folders", "selected", "INTEGER"},
	{"folders", "gone", "INTEGER NOT NULL DEFAULT 0"},
	{"folders", "sync_gen", "INTEGER NOT NULL DEFAULT 0"},
	{"users", "must_change_password", "INTEGER NOT NULL DEFAULT 0"},
	{"users", "reset_by_admin_at", "INTEGER NOT NULL DEFAULT 0"},
	{"emails", "path_dirty", "INTEGER NOT NULL DEFAULT 0"},
	{"emails", "move_to", "TEXT NOT NULL DEFAULT ''"},
	{"emails", "seen_run", "INTEGER NOT NULL DEFAULT 0"},
}

func Open(dataDir string) (*DB, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dataDir, "archive.db")
	dsn := "file:" + path + "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)" +
		"&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_pragma=cache_size(-2000)" +
		"&_pragma=mmap_size(0)&_pragma=temp_store(1)"
	sdb, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	sdb.SetMaxOpenConns(4)
	sdb.SetMaxIdleConns(2)
	d := &DB{sdb}
	ctx := context.Background()
	for _, t := range tableOrder {
		if _, err := sdb.Exec(strings.ReplaceAll(tableDDL[t], "{{T}}", t)); err != nil {
			return nil, fmt.Errorf("schema %s: %w", t, err)
		}
	}
	if err := d.migrate(); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if err := d.migrateAutoincrement(ctx); err != nil {
		return nil, fmt.Errorf("migrate autoincrement: %w", err)
	}
	for _, ddl := range append([]string{ftsDDL}, indexDDL...) {
		if _, err := sdb.Exec(ddl); err != nil {
			return nil, fmt.Errorf("schema: %w", err)
		}
	}
	if err := d.EnsureFSNames(ctx); err != nil {
		return nil, fmt.Errorf("fs names: %w", err)
	}
	if err := d.markLegacyPaths(ctx); err != nil {
		return nil, fmt.Errorf("legacy paths: %w", err)
	}
	return d, nil
}

// migrateAutoincrement rebuilds tables created before IDs became non-reusable.
func (d *DB) migrateAutoincrement(ctx context.Context) error {
	var todo []string
	for _, t := range autoIncTables {
		var ddl string
		if err := d.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?`, t).Scan(&ddl); err != nil {
			return err
		}
		if !strings.Contains(strings.ToUpper(ddl), "AUTOINCREMENT") {
			todo = append(todo, t)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	conn, err := d.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	defer conn.ExecContext(context.Background(), `PRAGMA foreign_keys = ON`)
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cols := func(t string) ([]string, error) {
		rows, err := tx.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, t)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err != nil {
				return nil, err
			}
			out = append(out, n)
		}
		return out, nil
	}
	for _, t := range todo {
		nt := t + "__new"
		if _, err := tx.ExecContext(ctx, strings.ReplaceAll(tableDDL[t], "{{T}}", nt)); err != nil {
			return err
		}
		oldCols, err := cols(t)
		if err != nil {
			return err
		}
		newCols, err := cols(nt)
		if err != nil {
			return err
		}
		have := map[string]bool{}
		for _, c := range newCols {
			have[c] = true
		}
		var common []string
		for _, c := range oldCols {
			if have[c] {
				common = append(common, c)
			}
		}
		list := strings.Join(common, ", ")
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s(%s) SELECT %s FROM %s`, nt, list, list, t)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DROP TABLE `+t); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`ALTER TABLE %s RENAME TO %s`, nt, t)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// markLegacyPaths flags mails whose file is not stored below <user>/<account>/ so that the
// next sync moves them into the current layout.
func (d *DB) markLegacyPaths(ctx context.Context) error {
	var v int
	if err := d.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v >= 1 {
		return nil
	}
	_, err := d.ExecContext(ctx, `
		UPDATE emails SET path_dirty = 1 WHERE path_dirty = 0 AND NOT EXISTS (
			SELECT 1 FROM accounts a JOIN users u ON u.id = a.user_id
			WHERE a.id = emails.account_id AND u.fs_name != '' AND a.fs_name != ''
			  AND substr(emails.eml_path, 1, length(u.fs_name) + length(a.fs_name) + 2) = u.fs_name || '/' || a.fs_name || '/')`)
	if err != nil {
		return err
	}
	_, err = d.ExecContext(ctx, `PRAGMA user_version = 1`)
	return err
}

func (d *DB) migrate() error {
	for _, c := range addedColumns {
		rows, err := d.Query(`SELECT name FROM pragma_table_info(?)`, c.table)
		if err != nil {
			return err
		}
		found := false
		for rows.Next() {
			var n string
			if rows.Scan(&n) == nil && n == c.column {
				found = true
			}
		}
		rows.Close()
		if !found {
			if _, err := d.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, c.table, c.column, c.def)); err != nil {
				return err
			}
		}
	}
	return nil
}

// EnsureFSNames assigns unique, filesystem-safe directory names to users and accounts.
func (d *DB) EnsureFSNames(ctx context.Context) error {
	type row struct {
		id   int64
		user int64
		name string
	}
	uniq := func(base string, taken map[string]bool) string {
		n := fspath.Unique(base, func(c string) bool { return taken[strings.ToLower(c)] })
		taken[strings.ToLower(n)] = true
		return n
	}

	rows, err := d.QueryContext(ctx, `SELECT id, username, fs_name FROM users`)
	if err != nil {
		return err
	}
	taken := map[string]bool{}
	var todo []row
	for rows.Next() {
		var r row
		var fs string
		if err := rows.Scan(&r.id, &r.name, &fs); err != nil {
			rows.Close()
			return err
		}
		if fs == "" {
			todo = append(todo, r)
		} else {
			taken[strings.ToLower(fs)] = true
		}
	}
	rows.Close()
	for _, r := range todo {
		base := fspath.Segment(r.name, 64)
		if isDigits(base) {
			base = "u_" + base // never collide with legacy eml/<account-id> directories
		}
		if _, err := d.ExecContext(ctx, `UPDATE users SET fs_name = ? WHERE id = ?`, uniq(base, taken), r.id); err != nil {
			return err
		}
	}

	rows, err = d.QueryContext(ctx, `SELECT id, user_id, email, fs_name FROM accounts`)
	if err != nil {
		return err
	}
	byUser := map[int64]map[string]bool{}
	todo = nil
	for rows.Next() {
		var r row
		var fs string
		if err := rows.Scan(&r.id, &r.user, &r.name, &fs); err != nil {
			rows.Close()
			return err
		}
		if byUser[r.user] == nil {
			byUser[r.user] = map[string]bool{}
		}
		if fs == "" {
			todo = append(todo, r)
		} else {
			byUser[r.user][strings.ToLower(fs)] = true
		}
	}
	rows.Close()
	for _, r := range todo {
		if byUser[r.user] == nil {
			byUser[r.user] = map[string]bool{}
		}
		if _, err := d.ExecContext(ctx, `UPDATE accounts SET fs_name = ? WHERE id = ?`, uniq(fspath.Segment(r.name, 100), byUser[r.user]), r.id); err != nil {
			return err
		}
	}
	return nil
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// removeEmlFile deletes a stored mail below root (ignores paths that would escape it) and prunes empty parents.
func removeEmlFile(root, rel string) {
	if rel == "" {
		return
	}
	p := filepath.Join(root, filepath.FromSlash(rel))
	if r, err := filepath.Rel(root, p); err != nil || r == "." || strings.HasPrefix(r, "..") {
		return
	}
	if os.Remove(p) != nil {
		return
	}
	for dir := filepath.Dir(p); dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil {
			return
		}
	}
}

// DeleteAccount removes an account, its search index entries and its .eml files.
func (d *DB) DeleteAccount(ctx context.Context, id int64, dataDir string) error {
	var userFS, accFS string
	err := d.QueryRowContext(ctx, `SELECT u.fs_name, a.fs_name FROM accounts a JOIN users u ON u.id = a.user_id WHERE a.id = ?`, id).Scan(&userFS, &accFS)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	root := filepath.Join(dataDir, "eml")
	// Files outside <user>/<account>/ (older layouts) are removed individually by their stored
	// path; never by directory name, which could belong to another user.
	// A purely numeric user directory may predate the "u_" prefix and can coincide with a legacy
	// eml/<account-id> directory: there, files are removed one by one and directories are never
	// deleted recursively.
	prefix := ""
	if userFS != "" && accFS != "" {
		prefix = userFS + "/" + accFS + "/"
	}
	recursive := prefix != "" && !isDigits(userFS)
	rows, err := d.QueryContext(ctx, `SELECT eml_path, move_to FROM emails WHERE account_id = ?`, id)
	if err != nil {
		return err
	}
	var stray []string
	for rows.Next() {
		var p, m string
		if rows.Scan(&p, &m) != nil {
			continue
		}
		for _, x := range []string{p, m} {
			if x != "" && (!recursive || !strings.HasPrefix(x, prefix)) {
				stray = append(stray, x)
			}
		}
	}
	rows.Close()

	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM emails_fts WHERE rowid IN (SELECT id FROM emails WHERE account_id = ?)`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM accounts WHERE id = ?`, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, p := range stray {
		removeEmlFile(root, p)
	}
	if prefix == "" {
		return nil
	}
	accDir := filepath.Join(root, userFS, accFS)
	if recursive {
		return os.RemoveAll(accDir)
	}
	if tmp, _ := filepath.Glob(filepath.Join(accDir, ".tmp-*")); len(tmp) > 0 {
		for _, f := range tmp {
			os.Remove(f)
		}
	}
	pruneEmpty(root, accDir)
	return nil
}

// pruneEmpty removes dir and its parents (up to, excluding, root) as long as they are empty.
func pruneEmpty(root, dir string) {
	for dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)) {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

// DeleteUser removes a user including all of their accounts and mails.
func (d *DB) DeleteUser(ctx context.Context, id int64, dataDir string) error {
	var userFS string
	d.QueryRowContext(ctx, `SELECT fs_name FROM users WHERE id = ?`, id).Scan(&userFS)
	rows, err := d.QueryContext(ctx, `SELECT id FROM accounts WHERE user_id = ?`, id)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var a int64
		if err := rows.Scan(&a); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, a)
	}
	rows.Close()
	for _, a := range ids {
		if err := d.DeleteAccount(ctx, a, dataDir); err != nil {
			return err
		}
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id); err != nil {
		return err
	}
	if userFS == "" {
		return nil
	}
	root := filepath.Join(dataDir, "eml")
	if isDigits(userFS) {
		pruneEmpty(root, filepath.Join(root, userFS)) // may be shared with a legacy account directory
		return nil
	}
	return os.RemoveAll(filepath.Join(root, userFS))
}
