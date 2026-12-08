package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mailarchiv/outlook-mailarchiv/internal/db"
	"github.com/mailarchiv/outlook-mailarchiv/internal/graph"
)

func setup(t *testing.T) (*Syncer, account, string, *db.DB) {
	t.Helper()
	dir := t.TempDir()
	d, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	ctx := context.Background()
	d.ExecContext(ctx, `INSERT INTO users(id, username, password_hash, created_at) VALUES (1, 'patrick', 'x', 0)`)
	d.ExecContext(ctx, `INSERT INTO accounts(id, user_id, email, refresh_token, created_at) VALUES (1, 1, 'max@outlook.de', 'r', 0)`)
	d.EnsureFSNames(ctx)
	d.ExecContext(ctx, `INSERT INTO folders(id, account_id, graph_id, name, fs_path) VALUES (1, 1, 'f1', 'Posteingang', 'Posteingang')`)
	s := New(d, nil, dir, time.Hour)
	a, err := s.loadAccount(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	return s, a, dir, d
}

func put(t *testing.T, dir, rel string) {
	t.Helper()
	p := filepath.Join(dir, "eml", filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte("Subject: x\r\n\r\nbody"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func exists(dir, rel string) bool {
	_, err := os.Stat(filepath.Join(dir, "eml", filepath.FromSlash(rel)))
	return err == nil
}

func addMail(d *db.DB, id int64, graphID, path, moveTo string, dirty int) {
	d.Exec(`INSERT INTO emails(id, account_id, graph_id, folder_id, folder_name, subject, date, eml_path, move_to, path_dirty)
		VALUES (?, 1, ?, 1, 'Posteingang', 'Hallo', 1700000000, ?, ?, ?)`, id, graphID, path, moveTo, dirty)
}

func TestResumeMoveAfterRenameBeforeDBUpdate(t *testing.T) {
	s, a, dir, d := setup(t)
	put(t, dir, "new/a.eml") // renamed, but the DB still points to the old path
	addMail(d, 1, "g1", "old/a.eml", "new/a.eml", 1)
	if err := s.resumeMoves(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	var p, j string
	var dirty int
	d.QueryRow(`SELECT eml_path, move_to, path_dirty FROM emails WHERE id = 1`).Scan(&p, &j, &dirty)
	if p != "new/a.eml" || j != "" || dirty != 0 {
		t.Fatalf("got %q %q %d", p, j, dirty)
	}
}

func TestResumeMoveBeforeRename(t *testing.T) {
	s, a, dir, d := setup(t)
	put(t, dir, "old/b.eml") // journaled, but the process died before the rename
	addMail(d, 1, "g1", "old/b.eml", "new/b.eml", 1)
	if err := s.resumeMoves(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	var p string
	d.QueryRow(`SELECT eml_path FROM emails WHERE id = 1`).Scan(&p)
	if p != "new/b.eml" || !exists(dir, "new/b.eml") || exists(dir, "old/b.eml") {
		t.Fatalf("path %q", p)
	}
}

func TestFailedMoveIsRetried(t *testing.T) {
	s, a, dir, d := setup(t)
	ts := time.Date(2024, 11, 3, 14, 32, 0, 0, time.Local).Unix()
	d.Exec(`INSERT INTO emails(id, account_id, graph_id, folder_id, folder_name, subject, date, eml_path, path_dirty) VALUES (1, 1, 'g1', 1, 'Archiv', 'Test', ?, 'old/c.eml', 1)`, ts)
	put(t, dir, "old/c.eml")
	// a regular file blocks the target directory -> move fails
	blocker := filepath.Join(dir, "eml", "patrick", "max@outlook.de", "Archiv")
	os.MkdirAll(filepath.Dir(blocker), 0o755)
	os.WriteFile(blocker, []byte("x"), 0o644)

	f := &folderInfo{ID: 1, FSPath: "Archiv"}
	s.reconcileFolder(context.Background(), a, f) // failure is logged, not fatal
	var p string
	var dirty int
	d.QueryRow(`SELECT eml_path, path_dirty FROM emails WHERE id = 1`).Scan(&p, &dirty)
	if p != "old/c.eml" || dirty != 1 || !exists(dir, "old/c.eml") {
		t.Fatalf("after failure: %q dirty=%d", p, dirty)
	}
	os.Remove(blocker)
	s.reconcileFolder(context.Background(), a, f)
	d.QueryRow(`SELECT eml_path, path_dirty FROM emails WHERE id = 1`).Scan(&p, &dirty)
	if dirty != 0 || !exists(dir, p) || exists(dir, "old/c.eml") {
		t.Fatalf("after retry: %q dirty=%d", p, dirty)
	}
}

func TestFullResyncMarksVanishedMails(t *testing.T) {
	s, a, dir, d := setup(t)
	put(t, dir, "p/m1.eml")
	put(t, dir, "p/m2.eml")
	addMail(d, 1, "m1", "p/m1.eml", "", 0)
	addMail(d, 2, "m2", "p/m2.eml", "", 0)

	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/me/mailFolders/f1/messages/delta", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("old") == "1" {
			w.WriteHeader(http.StatusGone) // delta token expired
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"value": []map[string]any{
				{"id": "m1", "parentFolderId": "f1"},
				{"id": "m3", "parentFolderId": "f1", "receivedDateTime": "2024-11-03T14:32:00Z"},
			},
			"@odata.deltaLink": srv.URL + "/me/mailFolders/f1/messages/delta?token=2",
		})
	})
	mux.HandleFunc("/me/messages/m3/$value", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("Subject: Neu\r\nDate: Sun, 03 Nov 2024 14:32:00 +0000\r\n\r\nbody"))
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()
	old := graph.Base
	graph.Base = srv.URL
	defer func() { graph.Base = old }()

	c := graph.NewClient(graph.NewHTTPClient(), graph.StaticToken("t"))
	f := &folderInfo{ID: 1, GraphID: "f1", Name: "Posteingang", FSPath: "Posteingang", Delta: srv.URL + "/me/mailFolders/f1/messages/delta?old=1"}
	if err := s.syncFolder(context.Background(), c, a, f); err != nil {
		t.Fatal(err)
	}
	var m1, m2 int
	d.QueryRow(`SELECT missing FROM emails WHERE graph_id = 'm1'`).Scan(&m1)
	d.QueryRow(`SELECT missing FROM emails WHERE graph_id = 'm2'`).Scan(&m2)
	if m1 != 0 || m2 != 1 {
		t.Fatalf("missing flags: m1=%d m2=%d", m1, m2)
	}
	var p string
	var missing int
	if err := d.QueryRow(`SELECT eml_path, missing FROM emails WHERE graph_id = 'm3'`).Scan(&p, &missing); err != nil || missing != 0 {
		t.Fatalf("new mail: %v missing=%d", err, missing)
	}
	if !exists(dir, p) || p[:len("patrick/max@outlook.de/Posteingang/2024-11/")] != "patrick/max@outlook.de/Posteingang/2024-11/" {
		t.Fatalf("new mail path %q", p)
	}
	var link string
	d.QueryRow(`SELECT delta_link FROM folders WHERE id = 1`).Scan(&link)
	if link != srv.URL+"/me/mailFolders/f1/messages/delta?token=2" {
		t.Fatalf("delta link %q", link)
	}
}

func TestIncrementalSyncDoesNotMarkUnseen(t *testing.T) {
	s, a, dir, d := setup(t)
	put(t, dir, "p/m1.eml")
	addMail(d, 1, "m1", "p/m1.eml", "", 0)
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/me/mailFolders/f1/messages/delta", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"value": []any{}, "@odata.deltaLink": srv.URL + "/x?t=2"})
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()
	old := graph.Base
	graph.Base = srv.URL
	defer func() { graph.Base = old }()
	c := graph.NewClient(graph.NewHTTPClient(), graph.StaticToken("t"))
	f := &folderInfo{ID: 1, GraphID: "f1", Name: "Posteingang", FSPath: "Posteingang", Delta: srv.URL + "/me/mailFolders/f1/messages/delta?t=1"}
	if err := s.syncFolder(context.Background(), c, a, f); err != nil {
		t.Fatal(err)
	}
	var m int
	d.QueryRow(`SELECT missing FROM emails WHERE id = 1`).Scan(&m)
	if m != 0 {
		t.Fatal("incremental delta must not mark unseen mails")
	}
}

func TestStopAccountsWaitsForRunningJob(t *testing.T) {
	s, _, _, _ := setup(t)
	ctx, end, ok := s.beginAccount(context.Background(), 1, true)
	if !ok {
		t.Fatal("begin")
	}
	finished := make(chan struct{})
	go func() {
		<-ctx.Done() // the running job is cancelled by the deletion
		time.Sleep(50 * time.Millisecond)
		close(finished)
		end()
	}()
	ran := false
	err := s.StopAccounts([]int64{1}, func() error {
		select {
		case <-finished:
			ran = true
		default:
			t.Error("deletion ran while the job was still active")
		}
		// no new job may start for an account that is being deleted
		if _, _, ok := s.beginAccount(context.Background(), 1, false); ok {
			t.Error("job started during deletion")
		}
		return nil
	})
	if err != nil || !ran {
		t.Fatalf("err=%v ran=%v", err, ran)
	}
}

func TestStatusVisibility(t *testing.T) {
	st := Status{Syncing: true, Account: "secret@outlook.de", Folder: "Privat", New: 7, UserID: 1}
	if got := st.VisibleTo(1); got.Account != "secret@outlook.de" || got.New != 7 {
		t.Errorf("owner: %+v", got)
	}
	if got := st.VisibleTo(2); !got.Syncing || got.Account != "" || got.Folder != "" || got.New != 0 {
		t.Errorf("other user: %+v", got)
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("network down")
}

func TestMoveRecoveryDoesNotNeedGraph(t *testing.T) {
	s, a, dir, d := setup(t)
	put(t, dir, "new/a.eml")
	addMail(d, 1, "g1", "old/a.eml", "new/a.eml", 1)
	put(t, dir, "old/b.eml")
	addMail(d, 2, "g2", "old/b.eml", "new/b.eml", 1)

	// startup recovery
	s.recoverMoves(context.Background())
	var p1, p2 string
	d.QueryRow(`SELECT eml_path FROM emails WHERE id = 1`).Scan(&p1)
	d.QueryRow(`SELECT eml_path FROM emails WHERE id = 2`).Scan(&p2)
	if p1 != "new/a.eml" || p2 != "new/b.eml" || !exists(dir, "new/b.eml") {
		t.Fatalf("startup recovery: %q %q", p1, p2)
	}

	// and inside a sync run, even though Microsoft Graph / the token endpoint is unreachable
	put(t, dir, "old/c.eml")
	addMail(d, 3, "g3", "old/c.eml", "new/c.eml", 1)
	s.OAuth = &graph.OAuth{ClientID: "x", Authority: "consumers", HTTP: &http.Client{Transport: failingTransport{}}}
	if err := s.syncAccount(context.Background(), a); err == nil {
		t.Fatal("expected a network error")
	}
	var p3 string
	d.QueryRow(`SELECT eml_path FROM emails WHERE id = 3`).Scan(&p3)
	if p3 != "new/c.eml" || !exists(dir, "new/c.eml") {
		t.Fatalf("recovery must run before the first network access: %q", p3)
	}
}

func TestLinkGuardWaitsForDeletion(t *testing.T) {
	s, _, _, _ := setup(t)
	inDelete := make(chan struct{})
	release := make(chan struct{})
	var done atomic.Bool
	go s.StopAccounts([]int64{1}, func() error {
		close(inDelete)
		<-release
		done.Store(true)
		return nil
	})
	<-inDelete
	got := make(chan bool, 1)
	go s.LinkGuard(func() error { got <- done.Load(); return nil })
	select {
	case <-got:
		t.Fatal("an account was linked while another one was still being deleted")
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	if !<-got {
		t.Fatal("link ran before the deletion finished")
	}
}

func TestDeselectDuringSyncKeepsTokenReset(t *testing.T) {
	s, a, _, d := setup(t)
	d.Exec(`UPDATE folders SET delta_link = 'old-token' WHERE id = 1`)

	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/me/mailFolders/f1/messages/delta", func(w http.ResponseWriter, r *http.Request) {
		// the user deselects the folder (PUT /folders) while this run is in progress
		d.Exec(`UPDATE folders SET selected = 0, delta_link = '', sync_gen = sync_gen + 1 WHERE id = 1`)
		json.NewEncoder(w).Encode(map[string]any{"value": []any{}, "@odata.deltaLink": srv.URL + "/new-token"})
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()
	old := graph.Base
	graph.Base = srv.URL
	defer func() { graph.Base = old }()

	c := graph.NewClient(graph.NewHTTPClient(), graph.StaticToken("t"))
	f := &folderInfo{ID: 1, GraphID: "f1", Name: "Posteingang", FSPath: "Posteingang", Delta: srv.URL + "/me/mailFolders/f1/messages/delta?t=1", Gen: 0}
	if err := s.syncFolder(context.Background(), c, a, f); err != nil {
		t.Fatal(err)
	}
	var link string
	d.QueryRow(`SELECT delta_link FROM folders WHERE id = 1`).Scan(&link)
	if link != "" {
		t.Fatalf("the running sync must not store a token after deselection, got %q", link)
	}

	// a sync that was not interrupted stores its token as before
	d.Exec(`UPDATE folders SET selected = 1 WHERE id = 1`)
	mux2 := http.NewServeMux()
	var srv2 *httptest.Server
	mux2.HandleFunc("/me/mailFolders/f1/messages/delta", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"value": []any{}, "@odata.deltaLink": srv2.URL + "/new-token"})
	})
	srv2 = httptest.NewServer(mux2)
	defer srv2.Close()
	graph.Base = srv2.URL
	var gen int64
	d.QueryRow(`SELECT sync_gen FROM folders WHERE id = 1`).Scan(&gen)
	f = &folderInfo{ID: 1, GraphID: "f1", Name: "Posteingang", FSPath: "Posteingang", Gen: gen}
	if err := s.syncFolder(context.Background(), c, a, f); err != nil {
		t.Fatal(err)
	}
	d.QueryRow(`SELECT delta_link FROM folders WHERE id = 1`).Scan(&link)
	if link != srv2.URL+"/new-token" {
		t.Fatalf("token not stored: %q", link)
	}
}
