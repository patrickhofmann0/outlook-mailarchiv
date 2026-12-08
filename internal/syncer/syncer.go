package syncer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mailarchiv/outlook-mailarchiv/internal/db"
	"github.com/mailarchiv/outlook-mailarchiv/internal/fspath"
	"github.com/mailarchiv/outlook-mailarchiv/internal/graph"
	"github.com/mailarchiv/outlook-mailarchiv/internal/mailparse"
)

type Status struct {
	Syncing   bool   `json:"syncing"`
	Account   string `json:"account"`
	Folder    string `json:"folder"`
	New       int    `json:"new"`
	UserID    int64  `json:"-"`
	AccountID int64  `json:"-"`
}

// VisibleTo hides account, folder and counters unless the running sync belongs to userID.
func (st Status) VisibleTo(userID int64) Status {
	if st.Syncing && st.UserID != userID {
		return Status{Syncing: true}
	}
	return st
}

type Syncer struct {
	DB       *db.DB
	OAuth    *graph.OAuth
	DataDir  string
	Interval time.Duration

	http    *http.Client
	trigger chan struct{}
	runMu   sync.Mutex
	stMu    sync.Mutex
	status  Status

	reqMu    sync.Mutex
	reqAll   bool
	reqUsers map[int64]bool

	regMu sync.Mutex
	reg   map[int64]*accState

	// delMu is held exclusively while accounts are being deleted. Linking an account takes it
	// shared, so a deleted account's directory name cannot be handed to a new account while
	// the old files are still being removed.
	delMu sync.RWMutex
}

// accState coordinates jobs (sync, folder refresh) with account deletion.
type accState struct {
	mu       sync.Mutex
	cancel   context.CancelFunc
	deleting bool
}

func New(d *db.DB, o *graph.OAuth, dataDir string, interval time.Duration) *Syncer {
	return &Syncer{DB: d, OAuth: o, DataDir: dataDir, Interval: interval, http: graph.NewHTTPClient(), trigger: make(chan struct{}, 1),
		reqUsers: map[int64]bool{}, reg: map[int64]*accState{}}
}

func (s *Syncer) kick() {
	select {
	case s.trigger <- struct{}{}:
	default:
	}
}

// Trigger requests a sync of all accounts.
func (s *Syncer) Trigger() {
	s.reqMu.Lock()
	s.reqAll = true
	s.reqMu.Unlock()
	s.kick()
}

// TriggerUser requests a sync of the accounts of one user only.
func (s *Syncer) TriggerUser(userID int64) {
	s.reqMu.Lock()
	s.reqUsers[userID] = true
	s.reqMu.Unlock()
	s.kick()
}

func (s *Syncer) takeRequests() (bool, map[int64]bool) {
	s.reqMu.Lock()
	defer s.reqMu.Unlock()
	all, users := s.reqAll, s.reqUsers
	s.reqAll, s.reqUsers = false, map[int64]bool{}
	return all, users
}

func (s *Syncer) state(id int64) *accState {
	s.regMu.Lock()
	defer s.regMu.Unlock()
	st := s.reg[id]
	if st == nil {
		st = &accState{}
		s.reg[id] = st
	}
	return st
}

// beginAccount reserves an account for a job. ok is false if the account is being deleted
// or (wait == false) another job is already running for it.
func (s *Syncer) beginAccount(parent context.Context, id int64, wait bool) (context.Context, func(), bool) {
	st := s.state(id)
	s.regMu.Lock()
	if st.deleting {
		s.regMu.Unlock()
		return nil, nil, false
	}
	s.regMu.Unlock()
	if wait {
		st.mu.Lock()
	} else if !st.mu.TryLock() {
		return nil, nil, false
	}
	s.regMu.Lock()
	if st.deleting {
		s.regMu.Unlock()
		st.mu.Unlock()
		return nil, nil, false
	}
	ctx, cancel := context.WithCancel(parent)
	st.cancel = cancel
	s.regMu.Unlock()
	return ctx, func() {
		s.regMu.Lock()
		st.cancel = nil
		s.regMu.Unlock()
		cancel()
		st.mu.Unlock()
	}, true
}

// LinkGuard runs fn (creating or updating an account) while no account deletion is in progress.
func (s *Syncer) LinkGuard(fn func() error) error {
	s.delMu.RLock()
	defer s.delMu.RUnlock()
	return fn()
}

// StopAccounts blocks new jobs for the accounts, cancels running ones, waits for them to
// finish and then runs fn (e.g. the deletion). No job can touch the accounts meanwhile.
func (s *Syncer) StopAccounts(ids []int64, fn func() error) error {
	s.delMu.Lock()
	defer s.delMu.Unlock()
	states := make([]*accState, 0, len(ids))
	for _, id := range ids {
		st := s.state(id)
		s.regMu.Lock()
		st.deleting = true
		cancel := st.cancel
		s.regMu.Unlock()
		if cancel != nil {
			cancel()
		}
		states = append(states, st)
	}
	for _, st := range states {
		st.mu.Lock()
	}
	err := fn()
	for _, st := range states {
		st.mu.Unlock()
	}
	s.regMu.Lock()
	for i, st := range states {
		st.deleting = false
		if err == nil {
			delete(s.reg, ids[i]) // IDs are never reused
		}
	}
	s.regMu.Unlock()
	return err
}

func (s *Syncer) Status() Status {
	s.stMu.Lock()
	defer s.stMu.Unlock()
	return s.status
}

func (s *Syncer) setStatus(f func(*Status)) {
	s.stMu.Lock()
	f(&s.status)
	s.stMu.Unlock()
}

// recoverMoves completes interrupted file moves of all accounts. It needs no network access.
func (s *Syncer) recoverMoves(ctx context.Context) {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT account_id FROM emails WHERE move_to != ''`)
	if err != nil {
		slog.Error("recover moves", "err", err)
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		actx, end, ok := s.beginAccount(ctx, id, true)
		if !ok {
			continue
		}
		if a, err := s.loadAccount(actx, id); err == nil {
			if err := s.resumeMoves(actx, a); err != nil {
				slog.Error("recover moves", "account", a.Email, "err", err)
			}
		}
		end()
	}
}

func (s *Syncer) Run(ctx context.Context) {
	s.recoverMoves(ctx)
	t := time.NewTicker(s.Interval)
	defer t.Stop()
	first := time.After(10 * time.Second)
	for {
		select {
		case <-ctx.Done():
			return
		case <-first:
			s.syncAll(ctx, nil)
		case <-t.C:
			s.syncAll(ctx, nil)
		case <-s.trigger:
			all, users := s.takeRequests()
			if all {
				s.syncAll(ctx, nil)
			} else if len(users) > 0 {
				s.syncAll(ctx, users)
			}
		}
	}
}

type account struct {
	ID        int64
	UserID    int64
	Email     string
	Refresh   string
	SetupDone bool
	UserFS    string
	AccFS     string
}

const accountSelect = `SELECT a.id, a.user_id, a.email, a.refresh_token, a.setup_done, u.fs_name, a.fs_name FROM accounts a JOIN users u ON u.id = a.user_id`

type scanner interface{ Scan(dest ...any) error }

func scanAccount(r scanner) (account, error) {
	var a account
	var sd int
	err := r.Scan(&a.ID, &a.UserID, &a.Email, &a.Refresh, &sd, &a.UserFS, &a.AccFS)
	a.SetupDone = sd == 1
	return a, err
}

func (s *Syncer) loadAccount(ctx context.Context, id int64) (account, error) {
	return scanAccount(s.DB.QueryRowContext(ctx, accountSelect+` WHERE a.id = ?`, id))
}

func (s *Syncer) syncAll(ctx context.Context, users map[int64]bool) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.OAuth.ClientID == "" {
		return
	}
	if err := s.DB.EnsureFSNames(ctx); err != nil {
		slog.Error("sync: fs names", "err", err)
		return
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, user_id FROM accounts ORDER BY id`)
	if err != nil {
		slog.Error("sync: list accounts", "err", err)
		return
	}
	var ids []int64
	for rows.Next() {
		var id, uid int64
		if rows.Scan(&id, &uid) == nil && (users == nil || users[uid]) {
			ids = append(ids, id)
		}
	}
	rows.Close()
	s.setStatus(func(st *Status) { st.Syncing = true })
	defer s.setStatus(func(st *Status) { *st = Status{} })
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		s.syncOne(ctx, id)
	}
}

// syncOne syncs a single account; the account is (re)loaded after reservation so that a
// concurrent deletion is always noticed.
func (s *Syncer) syncOne(ctx context.Context, id int64) {
	actx, end, ok := s.beginAccount(ctx, id, true)
	if !ok {
		return
	}
	defer end()
	a, err := s.loadAccount(actx, id)
	if err != nil {
		return
	}
	s.setStatus(func(st *Status) {
		st.Account, st.AccountID, st.UserID, st.Folder, st.New = a.Email, a.ID, a.UserID, "", 0
	})
	err = s.syncAccount(actx, a)
	if actx.Err() != nil && ctx.Err() == nil {
		return // cancelled because the account is being deleted
	}
	msg := ""
	if err != nil {
		slog.Error("sync failed", "account", a.Email, "err", err)
		msg = friendlyError(err)
	}
	s.DB.ExecContext(ctx, `UPDATE accounts SET last_sync_at = ?, last_error = ? WHERE id = ?`, time.Now().Unix(), msg, a.ID)
}

func friendlyError(err error) string {
	var oe *graph.OAuthError
	if errors.As(err, &oe) && (oe.Code == "invalid_grant" || oe.Code == "interaction_required") {
		return "Anmeldung abgelaufen oder widerrufen – bitte Konto neu verknüpfen."
	}
	m := err.Error()
	if len(m) > 300 {
		m = m[:300]
	}
	return m
}

type tokenSource struct {
	s       *Syncer
	id      int64
	refresh string
	access  string
	exp     time.Time
}

func (t *tokenSource) Token(ctx context.Context) (string, error) {
	if t.access != "" && time.Until(t.exp) > 2*time.Minute {
		return t.access, nil
	}
	tok, err := t.s.OAuth.Refresh(ctx, t.refresh)
	if err != nil {
		return "", err
	}
	t.access, t.exp = tok.AccessToken, tok.Expires
	if tok.RefreshToken != t.refresh {
		t.refresh = tok.RefreshToken
		if _, err := t.s.DB.ExecContext(ctx, `UPDATE accounts SET refresh_token = ? WHERE id = ?`, t.refresh, t.id); err != nil {
			return "", err
		}
	}
	return t.access, nil
}

type folderInfo struct {
	ID          int64
	GraphID     string
	ParentID    string
	DisplayName string
	Name        string // display path, "/"-separated
	FSPath      string // sanitized directory path below the account directory
	OldFSPath   string // fs_path currently stored (files may still live there)
	Excluded    bool
	Selected    *bool
	Delta       string
	Sync        bool
	Gen         int64 // folders.sync_gen when the tree was loaded
}

var excludedWellKnown = []string{"junkemail", "deleteditems", "drafts", "outbox"}

var excludedNames = map[string]bool{
	"junk email": true, "junk-e-mail": true, "junk e-mail": true, "junkemail": true, "spam": true,
	"deleted items": true, "deleteditems": true, "gelöschte elemente": true, "gelöschte objekte": true, "papierkorb": true,
	"drafts": true, "entwürfe": true, "outbox": true, "postausgang": true,
}

// ErrBusy is returned when a sync of the account is currently running.
var ErrBusy = errors.New("Synchronisation läuft gerade, bitte in einem Moment erneut versuchen")

// RefreshFolders reloads the folder tree of an account from Microsoft Graph (no mail download).
func (s *Syncer) RefreshFolders(ctx context.Context, accountID int64) error {
	actx, end, ok := s.beginAccount(ctx, accountID, false)
	if !ok {
		return ErrBusy
	}
	defer end()
	a, err := s.loadAccount(actx, accountID)
	if err != nil {
		return err
	}
	c := graph.NewClient(s.http, &tokenSource{s: s, id: a.ID, refresh: a.Refresh})
	_, err = s.loadTree(actx, c, a)
	return err
}

// loadTree reads the folder tree from Graph and stores it. Folders are returned parent-first.
func (s *Syncer) loadTree(ctx context.Context, c *graph.Client, a account) ([]*folderInfo, error) {
	excludedIDs := map[string]bool{}
	for _, wk := range excludedWellKnown {
		id, err := c.WellKnownID(ctx, wk)
		if err != nil {
			return nil, err
		}
		if id != "" {
			excludedIDs[id] = true
		}
	}

	var folders []*folderInfo
	taken := map[string]map[string]bool{}
	var walkFn func(parent *folderInfo) error
	walkFn = func(parent *folderInfo) error {
		parentID, parentName, parentFS, parentExcluded := "", "", "", false
		if parent != nil {
			parentID, parentName, parentFS, parentExcluded = parent.GraphID, parent.Name, parent.FSPath, parent.Excluded
		}
		list, err := c.ListFolders(ctx, parentID)
		if err != nil {
			return err
		}
		if taken[parentID] == nil {
			taken[parentID] = map[string]bool{}
		}
		for _, f := range list {
			seg := fspath.Unique(fspath.Segment(f.DisplayName, 100), func(x string) bool { return taken[parentID][strings.ToLower(x)] })
			taken[parentID][strings.ToLower(seg)] = true
			fi := &folderInfo{GraphID: f.ID, ParentID: parentID, DisplayName: f.DisplayName, Name: f.DisplayName, FSPath: seg}
			if parent != nil {
				fi.Name = parentName + "/" + f.DisplayName
				fi.FSPath = parentFS + "/" + seg
			}
			fi.Excluded = parentExcluded || excludedIDs[f.ID] || (parentID == "" && excludedNames[strings.ToLower(f.DisplayName)])
			folders = append(folders, fi)
			if f.ChildFolderCount > 0 {
				if err := walkFn(fi); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walkFn(nil); err != nil {
		return nil, err
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE folders SET gone = 1 WHERE account_id = ?`, a.ID); err != nil {
		return nil, err
	}
	nodes := make([]Node, 0, len(folders))
	for _, f := range folders {
		ex := 0
		if f.Excluded {
			ex = 1
		}
		var sel sql.NullInt64
		err := tx.QueryRowContext(ctx, `
			INSERT INTO folders(account_id, graph_id, parent_graph_id, display_name, name, excluded, gone) VALUES (?, ?, ?, ?, ?, ?, 0)
			ON CONFLICT(account_id, graph_id) DO UPDATE SET parent_graph_id = excluded.parent_graph_id,
				display_name = excluded.display_name, name = excluded.name, excluded = excluded.excluded, gone = 0
			RETURNING id, delta_link, fs_path, selected, sync_gen`,
			a.ID, f.GraphID, f.ParentID, f.DisplayName, f.Name, ex).Scan(&f.ID, &f.Delta, &f.OldFSPath, &sel, &f.Gen)
		if err != nil {
			return nil, err
		}
		if sel.Valid {
			v := sel.Int64 == 1
			f.Selected = &v
		}
		if _, err := tx.ExecContext(ctx, `UPDATE emails SET folder_name = ? WHERE folder_id = ? AND folder_name != ?`, f.Name, f.ID, f.Name); err != nil {
			return nil, err
		}
		nodes = append(nodes, Node{GraphID: f.GraphID, ParentID: f.ParentID, Excluded: f.Excluded, Selected: f.Selected})
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	eff := Effective(nodes)
	for _, f := range folders {
		f.Sync = eff[f.GraphID]
	}
	return folders, nil
}

func (s *Syncer) syncAccount(ctx context.Context, a account) error {
	// Local recovery first: it must not depend on Microsoft Graph being reachable.
	if err := s.resumeMoves(ctx, a); err != nil {
		return err
	}
	c := graph.NewClient(s.http, &tokenSource{s: s, id: a.ID, refresh: a.Refresh})
	folders, err := s.loadTree(ctx, c, a)
	if err != nil {
		return err
	}
	if !a.SetupDone {
		return nil // waiting for the user to choose folders
	}
	if a.UserFS == "" || a.AccFS == "" {
		return fmt.Errorf("account has no directory name")
	}
	s.cleanupTmp(a)

	byGraph := make(map[string]*folderInfo, len(folders))
	for _, f := range folders {
		byGraph[f.GraphID] = f
		if f.FSPath != f.OldFSPath {
			// Persist the new path and flag all mails atomically; the actual moves are retried
			// until every file is in place, even across restarts.
			tx, err := s.DB.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			_, err1 := tx.ExecContext(ctx, `UPDATE folders SET fs_path = ? WHERE id = ?`, f.FSPath, f.ID)
			_, err2 := tx.ExecContext(ctx, `UPDATE emails SET path_dirty = 1 WHERE folder_id = ?`, f.ID)
			if err := errors.Join(err1, err2); err != nil {
				tx.Rollback()
				return err
			}
			if err := tx.Commit(); err != nil {
				return err
			}
			f.OldFSPath = f.FSPath
		}
		var dirty bool
		s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM emails WHERE folder_id = ? AND path_dirty = 1)`, f.ID).Scan(&dirty)
		if dirty {
			if err := s.reconcileFolder(ctx, a, f); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				slog.Error("moving files failed", "folder", f.Name, "err", err)
			}
		}
	}

	failed := 0
	var lastErr error
	for _, f := range folders {
		if !f.Sync {
			if f.Delta != "" {
				s.DB.ExecContext(ctx, `UPDATE folders SET delta_link = '' WHERE id = ?`, f.ID)
			}
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.setStatus(func(st *Status) { st.Folder = f.Name })
		if err := s.syncFolder(ctx, c, a, f); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Error("folder sync failed", "account", a.Email, "folder", f.Name, "err", err)
			failed++
			lastErr = err
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d Ordner fehlgeschlagen: %w", failed, lastErr)
	}
	return s.resolveMissing(ctx, c, a, byGraph)
}

// resolveMissing decides for mails that vanished from a synchronized folder whether they were
// deleted (or moved to trash/junk) or merely moved to a folder that is not synchronized.
func (s *Syncer) resolveMissing(ctx context.Context, c *graph.Client, a account, byGraph map[string]*folderInfo) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, graph_id FROM emails WHERE account_id = ? AND missing = 1`, a.ID)
	if err != nil {
		return err
	}
	type item struct {
		id int64
		g  string
	}
	var items []item
	for rows.Next() {
		var it item
		if rows.Scan(&it.id, &it.g) == nil {
			items = append(items, it)
		}
	}
	rows.Close()
	for _, it := range items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		parent, err := c.MessageParent(ctx, it.g)
		if err != nil {
			slog.Warn("cannot check moved mail", "err", err)
			continue
		}
		pf := byGraph[parent]
		switch {
		case parent == "" || (pf != nil && pf.Excluded):
			_, err = s.DB.ExecContext(ctx, `UPDATE emails SET deleted_in_source = 1, missing = 0 WHERE id = ?`, it.id)
		case pf == nil:
			_, err = s.DB.ExecContext(ctx, `UPDATE emails SET missing = 0 WHERE id = ?`, it.id)
		default:
			_, err = s.DB.ExecContext(ctx, `UPDATE emails SET folder_id = ?, folder_name = ?, missing = 0, path_dirty = 1 WHERE id = ?`, pf.ID, pf.Name, it.id)
			if err == nil {
				if rerr := s.relocateByID(ctx, a, pf.FSPath, it.id); rerr != nil {
					slog.Warn("moving file failed", "err", rerr)
				}
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Syncer) syncFolder(ctx context.Context, c *graph.Client, a account, f *folderInfo) error {
	run := time.Now().UnixNano()
	handler := func(it graph.DeltaItem) error { return s.handleItem(ctx, c, a, f, run, it) }
	link := f.Delta
	full := link == ""
	newLink, err := c.Delta(ctx, f.GraphID, link, handler)
	if err != nil && link != "" && graph.IsStatus(err, 410) {
		slog.Info("delta token expired, full resync", "folder", f.Name)
		full = true
		run = time.Now().UnixNano()
		newLink, err = c.Delta(ctx, f.GraphID, "", handler)
	}
	if err != nil {
		return err
	}
	if full {
		// A complete listing: whatever we archived for this folder but did not see was
		// removed or moved; resolveMissing decides which.
		if _, err := s.DB.ExecContext(ctx, `UPDATE emails SET missing = 1
			WHERE folder_id = ? AND seen_run != ? AND missing = 0 AND deleted_in_source = 0`, f.ID, run); err != nil {
			return err
		}
	}
	// If the user changed the selection while this run was going on (sync_gen was bumped and the
	// token reset), the new token must not be stored: re-selecting needs a full catch-up.
	_, err = s.DB.ExecContext(ctx, `UPDATE folders SET delta_link = ? WHERE id = ? AND sync_gen = ?`, newLink, f.ID, f.Gen)
	return err
}

func (s *Syncer) handleItem(ctx context.Context, c *graph.Client, a account, f *folderInfo, run int64, it graph.DeltaItem) error {
	if it.Removed != nil {
		_, err := s.DB.ExecContext(ctx, `UPDATE emails SET missing = 1 WHERE account_id = ? AND graph_id = ? AND folder_id = ?`, a.ID, it.ID, f.ID)
		return err
	}
	var id, fid int64
	err := s.DB.QueryRowContext(ctx, `SELECT id, folder_id FROM emails WHERE account_id = ? AND graph_id = ?`, a.ID, it.ID).Scan(&id, &fid)
	if err == nil {
		_, err = s.DB.ExecContext(ctx, `UPDATE emails SET
				path_dirty = CASE WHEN folder_id != ?1 THEN 1 ELSE path_dirty END,
				folder_id = ?1, folder_name = ?2, missing = 0, deleted_in_source = 0, seen_run = ?3
			WHERE id = ?4`, f.ID, f.Name, run, id)
		if err == nil && fid != f.ID {
			if rerr := s.relocateByID(ctx, a, f.FSPath, id); rerr != nil {
				slog.Warn("moving file failed", "err", rerr)
			}
		}
		return err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	mctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	err = s.downloadAndIndex(mctx, c, a, f, run, it)
	if graph.IsStatus(err, 404) {
		return nil
	}
	if err == nil {
		s.setStatus(func(st *Status) { st.New++ })
	}
	return err
}

func (s *Syncer) downloadAndIndex(ctx context.Context, c *graph.Client, a account, f *folderInfo, run int64, it graph.DeltaItem) error {
	accDir := filepath.Join(s.emlRoot(), a.UserFS, a.AccFS)
	if err := os.MkdirAll(accDir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(accDir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	size, err := c.Download(ctx, it.ID, tmp)
	if err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Seek(0, 0); err != nil {
		tmp.Close()
		return err
	}
	m, perr := mailparse.Parse(tmp, mailparse.Options{})
	tmp.Close()
	if perr != nil {
		slog.Warn("parse failed", "graph_id", it.ID, "err", perr)
		m = &mailparse.Message{}
	}
	date := m.Date
	if date.IsZero() {
		if t, err := time.Parse(time.RFC3339, it.ReceivedDateTime); err == nil {
			date = t
		} else {
			date = time.Now()
		}
	}
	rel := desiredRel(a, f.FSPath, date.Unix(), m.Subject, it.ID, 8)
	final, err := s.abs(rel)
	if err != nil {
		return err
	}
	if _, err := os.Stat(final); err == nil {
		rel = desiredRel(a, f.FSPath, date.Unix(), m.Subject, it.ID, 16)
		if final, err = s.abs(rel); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmpName, final); err != nil {
		return err
	}

	names := make([]string, 0, len(m.Attachments))
	for _, at := range m.Attachments {
		names = append(names, at.Name)
	}
	attNames := strings.Join(names, "\n")
	hasAtt := 0
	for _, at := range m.Attachments {
		if !at.Inline || at.ContentID == "" {
			hasAtt = 1
		}
	}
	sender := strings.TrimSpace(m.FromName + " " + m.FromAddr)

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		os.Remove(final)
		return err
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO emails(account_id, graph_id, folder_id, folder_name, from_name, from_addr, to_addrs, subject, date, size, has_attachments, attachment_names, eml_path, seen_run)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING id`,
		a.ID, it.ID, f.ID, f.Name, m.FromName, m.FromAddr, m.To, m.Subject, date.Unix(), size, hasAtt, attNames, rel, run).Scan(&id)
	if err != nil {
		os.Remove(final)
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO emails_fts(rowid, subject, sender, recipients, body, attachments) VALUES (?,?,?,?,?,?)`,
		id, m.Subject, sender, m.To+" "+m.Cc, m.Text, attNames); err != nil {
		os.Remove(final)
		return err
	}
	if err := tx.Commit(); err != nil {
		os.Remove(final)
		return err
	}
	return nil
}
