package server

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

func (s *Server) webdavRoutes(private func(string, http.HandlerFunc)) {
	private("POST /api/webdav", func(w http.ResponseWriter, r *http.Request) {
		in, ok := decode[struct{ User string }](w, r)
		if !ok {
			return
		}
		user := strings.TrimSpace(in.User)
		if user == "" || len(user) > 128 || strings.Contains(user, ":") || strings.IndexFunc(user, unicode.IsControl) >= 0 {
			fail(w, 400, "choisis un identifiant WebDAV sans deux-points")
			return
		}
		pass := engine.RandomToken(32)
		err := s.Engine.Config.Update(func(set *engine.Settings) error {
			set.WebDAVUser, set.WebDAVHash, set.WebDAVMount = user, tokenHash(pass), ""
			return nil
		})
		s.reply(w, err, map[string]any{"ok": true, "password": pass})
	})
	private("DELETE /api/webdav", func(w http.ResponseWriter, r *http.Request) {
		err := s.Engine.Config.Update(func(set *engine.Settings) error {
			set.WebDAVUser, set.WebDAVHash, set.WebDAVMount = "", "", ""
			return nil
		})
		s.reply(w, err, map[string]bool{"ok": true})
	})
	private("POST /api/webdav/mount", func(w http.ResponseWriter, r *http.Request) {
		in, ok := decode[struct{ Path string }](w, r)
		if !ok {
			return
		}
		dir := filepath.Clean(strings.TrimSpace(in.Path))
		hash := s.Engine.Config.Get().WebDAVHash
		if hash == "" || !s.Engine.WebDAVMounted(dir) {
			fail(w, 400, "montage WebDAV introuvable, vérifie le chemin et rclone")
			return
		}
		err := s.Engine.Config.Update(func(set *engine.Settings) error {
			if set.WebDAVHash != hash {
				return errors.New("l’accès WebDAV a changé, réessaie")
			}
			set.WebDAVMount = dir
			return nil
		})
		s.reply(w, err, map[string]bool{"ok": true})
	})
}

func (s *Server) webdav(w http.ResponseWriter, r *http.Request) {
	set := s.Engine.Config.Get()
	if set.WebDAVHash == "" {
		http.NotFound(w, r)
		return
	}
	const allow = "OPTIONS, PROPFIND, GET, HEAD"
	switch r.Method {
	case "OPTIONS", "PROPFIND", "GET", "HEAD":
	default:
		w.Header().Set("Allow", allow)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	user, pass, ok := r.BasicAuth()
	if ok {
		f := s.reserve(loginClient{ip: s.visitor(r), webdav: true})
		if f == nil {
			fail(w, 429, "trop d'essais, réessaie dans 5 minutes")
			return
		}
		ok = same(tokenHash(pass), set.WebDAVHash) && same(user, set.WebDAVUser)
		if ok {
			s.mu.Lock()
			f.n = 0
			s.mu.Unlock()
		}
	}
	if !ok {
		w.Header().Set("WWW-Authenticate", `Basic realm="Conveyarr WebDAV", charset="UTF-8"`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Method == "OPTIONS" {
		w.Header().Set("Allow", allow)
		w.Header().Set("DAV", "1")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequest)
	s.Engine.ServeWebDAV(w, r)
}
