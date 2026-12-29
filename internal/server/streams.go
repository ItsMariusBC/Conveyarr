package server

import "net/http"

func (s *Server) streamRoutes(private func(string, http.HandlerFunc)) {
	private("GET /api/streams", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.Engine.Streams()) })
	private("POST /api/streams/{id}/keep", func(w http.ResponseWriter, r *http.Request) {
		s.reply(w, s.Engine.KeepStream(r.Context(), r.PathValue("id")), map[string]bool{"ok": true})
	})
	private("DELETE /api/streams/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.reply(w, s.Engine.StopStream(r.PathValue("id")), map[string]bool{"ok": true})
	})
}
