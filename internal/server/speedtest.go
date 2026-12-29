package server

import (
	"errors"
	"net/http"

	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

func (s *Server) speedTestRoutes(private func(string, http.HandlerFunc)) {
	private("GET /api/speedtest", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.Engine.SpeedTests()) })
	// It answers at the end of the test, which a closed page stops.
	private("POST /api/speedtest/{provider}", func(w http.ResponseWriter, r *http.Request) {
		err := s.Engine.TestSpeed(r.Context(), r.PathValue("provider"))
		switch {
		case errors.Is(err, engine.ErrTesting):
			fail(w, http.StatusConflict, err.Error())
		case errors.Is(err, engine.ErrNothingToTest):
			fail(w, http.StatusNotFound, err.Error())
		default:
			s.reply(w, err, map[string]bool{"ok": true})
		}
	})
}
