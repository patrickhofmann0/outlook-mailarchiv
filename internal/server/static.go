package server

import (
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/mailarchiv/outlook-mailarchiv/internal/web"
)

func staticHandler() http.Handler {
	sub, _ := fs.Sub(web.FS, "dist")
	serve := func(w http.ResponseWriter, r *http.Request, name string) bool {
		f, err := sub.Open(name)
		if err != nil {
			return false
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || st.IsDir() {
			return false
		}
		rs, ok := f.(io.ReadSeeker)
		if !ok {
			return false
		}
		if strings.HasPrefix(name, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		http.ServeContent(w, r, name, st.ModTime(), rs)
		return true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeErr(w, 404, "Nicht gefunden")
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name != "" && serve(w, r, name) {
			return
		}
		if !serve(w, r, "index.html") {
			http.Error(w, "Frontend nicht gebaut", http.StatusNotFound)
		}
	})
}
