package server

import (
	"context"
	"net/http"
	"strconv"
	"time"
)

func (s *Server) applicationRoutes(private func(string, http.HandlerFunc)) {
	private("POST /api/arrs/{id}/redownload", func(w http.ResponseWriter, r *http.Request) {
		inst, ok := s.instance(r.PathValue("id"))
		if !ok || !inst.SupportsActions() {
			fail(w, http.StatusNotFound, "application inconnue")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		s.reply(w, inst.EnableRedownload(ctx), map[string]bool{"ok": true})
	})
	private("POST /api/history/{id}/replace", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseUint(r.PathValue("id"), 10, 64)
		s.reply(w, s.Engine.Replace(id), map[string]bool{"ok": true})
	})
	for _, action := range []string{"import", "reject"} {
		private("POST /api/items/{hash}/"+action, func(w http.ResponseWriter, r *http.Request) {
			in, ok := decode[struct {
				AddedAt int64 `json:"addedAt"`
			}](w, r)
			if ok {
				s.reply(w, s.Engine.ResolveImport(r.Context(), r.PathValue("hash"), in.AddedAt, action == "reject"), map[string]bool{"ok": true})
			}
		})
	}
}
