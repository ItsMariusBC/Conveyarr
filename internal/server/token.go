package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

// The token of the dashboards opens this summary and nothing else.
func (s *Server) tokenRoutes(mux *http.ServeMux, private func(string, http.HandlerFunc)) {
	mux.HandleFunc("GET /api/summary", func(w http.ResponseWriter, r *http.Request) {
		token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		ok, limited := false, false
		if found {
			ok, limited = s.checkToken(r, token)
		}
		switch {
		case limited:
			fail(w, http.StatusTooManyRequests, "trop d'essais, réessaie dans 5 minutes")
		case !ok:
			fail(w, http.StatusUnauthorized, "jeton d'API requis")
		default:
			writeJSON(w, 200, s.summary())
		}
	})
	private("POST /api/token", func(w http.ResponseWriter, r *http.Request) {
		token := engine.RandomToken(32)
		s.reply(w, s.setToken(tokenHash(token)), map[string]any{"ok": true, "token": token})
	})
	private("DELETE /api/token", func(w http.ResponseWriter, r *http.Request) {
		s.reply(w, s.setToken(""), map[string]bool{"ok": true})
	})
}

func (s *Server) setToken(hash string) error {
	return s.Engine.Config.Update(func(set *engine.Settings) error { set.TokenHash = hash; return nil })
}

// A random token needs no slow hash, unlike a password.
func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *Server) checkToken(r *http.Request, token string) (ok, limited bool) {
	f := s.reserve(loginClient{ip: s.visitor(r), token: true})
	if f == nil {
		return false, true
	}
	hash := s.Engine.Config.Get().TokenHash
	if hash == "" || !same(tokenHash(token), hash) {
		return false, false
	}
	// A dashboard comes back all day long: its old failures must not add up.
	s.mu.Lock()
	f.n = 0
	s.mu.Unlock()
	return true, false
}

type summaryDebrid struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	OK   bool   `json:"ok"`
	Full bool   `json:"full"` // takes no other torrent for now
}

type summaryFailure struct {
	Name  string `json:"name"`
	Error string `json:"error"`
}

// summary is documented in docs/api.md: fields can be added, not changed.
type summary struct {
	Active   int              `json:"active"`
	Speed    int64            `json:"speed"`
	Left     int64            `json:"left"`
	DiskFree int64            `json:"diskFree"`
	Debrids  []summaryDebrid  `json:"debrids"`
	Failed   int              `json:"failed"`
	Failures []summaryFailure `json:"failures"`
}

func (s *Server) summary() summary {
	status := s.Engine.Status()
	out := summary{DiskFree: status.DiskFree, Debrids: []summaryDebrid{}, Failures: []summaryFailure{}}
	failed := func(name, reason string) {
		if out.Failed++; len(out.Failures) < 5 {
			out.Failures = append(out.Failures, summaryFailure{name, reason})
		}
	}
	for _, v := range s.Engine.Summaries() {
		out.Speed += v.Speed
		if v.Phase == engine.Failed {
			failed(v.Name, v.Error)
		} else if v.Phase != engine.Done && !v.Paused {
			out.Active++
			out.Left += v.Size - v.Completed
		}
	}
	// The applications remove their failed transfers at once.
	since := time.Now().Add(-24 * time.Hour).Unix()
	for _, raw := range s.DB.History() {
		var r engine.Record
		if json.Unmarshal(raw, &r) == nil && r.Result == "failed" && r.EndedAt >= since {
			failed(r.Name, r.Error)
		}
	}
	if s.Engine.Config.Get().DebridKey == "" {
		return out
	}
	for _, dl := range s.Engine.DebridClients() {
		account := s.accountStatus(dl)
		for _, st := range status.Debrids {
			if st.ID == dl.ID() {
				ok := (st.Error == "" || st.Full) && (account == nil || account.OK)
				out.Debrids = append(out.Debrids, summaryDebrid{dl.ID(), dl.Name(), ok, st.Full})
			}
		}
	}
	return out
}
