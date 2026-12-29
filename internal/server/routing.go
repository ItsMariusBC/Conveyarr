package server

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

func (s *Server) apiSendTo(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[struct {
		Provider  string `json:"provider"`
		Confirmed bool   `json:"confirmed"`
	}](w, r)
	if ok {
		err := s.Engine.SendTo(r.PathValue("hash"), in.Provider, in.Confirmed)
		s.reply(w, err, map[string]bool{"ok": true})
	}
}

// apiCache runs after the browser has displayed the results. Only hashes go
// to the services, never an indexer's download URL or a private tracker URL.
func (s *Server) apiCache(w http.ResponseWriter, r *http.Request) {
	tokens, ok := decode[[]string](w, r)
	if !ok {
		return
	}
	apps := s.Engine.Config.Get().Arrs
	byHash := map[string][]string{}
	s.mu.Lock()
	for _, token := range tokens {
		c, ok := s.releases[token]
		if !ok || c.nzb != "" || time.Since(c.at) >= time.Hour || !slices.Contains(apps, c.source) {
			continue
		}
		hash, err := torrent.NormalizeHash(c.hash)
		if err != nil {
			meta, _ := torrent.ParseMagnet(c.magnet)
			hash = meta.Hash
		}
		if hash != "" {
			byHash[hash] = append(byHash[hash], token)
		}
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	hits := s.Engine.Cached(ctx, slices.Collect(maps.Keys(byHash)))
	out := map[string][]string{}
	for hash, services := range hits {
		for _, token := range byHash[hash] {
			out[token] = services
		}
	}
	writeJSON(w, 200, out)
}
