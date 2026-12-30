// Package server exposes the web interface, its JSON API and an emulation of
// qBittorrent's WebUI API.
package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
	"github.com/ItsMariusBC/Conveyarr/internal/store"
	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

// dist is the interface built from the web folder (npm run build).
//
//go:embed all:dist
var webFS embed.FS

const (
	sessionCookie = "conveyarr_session"
	qbitCookie    = "SID"
	sessionLife   = 30 * 24 * time.Hour
	maxRequest    = 16 << 10
	maxUpload     = 64 << 20
	maxTorrent    = 20 << 20
)

// Server is the HTTP side of Conveyarr.
type Server struct {
	Engine       *engine.Engine
	DB           *store.Store
	Logs         *Logs
	Version      string
	TrustedProxy netip.Addr

	mu            sync.Mutex
	fails         map[loginClient]*loginFails
	flows         map[string]*oidcFlow // by state
	checks        chan struct{}
	releases      map[string]cachedRelease
	accountMu     sync.Mutex
	accounts      map[string]*accountCheck // by service
	tuningMu      sync.Mutex
	tuningPending bool
	lastReady     time.Time
	release       lastRelease
	github        http.RoundTripper // nil but in tests
}

type loginClient struct {
	ip                             netip.Addr
	qbit, sab, token, webdav, oidc bool
}

type loginFails struct {
	n     int
	until time.Time
}

type cachedRelease struct {
	download, magnet, hash string
	nzb                    string
	source                 arr.Instance
	at                     time.Time
}

// Handler returns the routes.
func (s *Server) Handler() http.Handler {
	s.fails = map[loginClient]*loginFails{}
	s.flows = map[string]*oidcFlow{}
	s.checks = make(chan struct{}, 2)
	s.releases = map[string]cachedRelease{}
	s.accounts = map[string]*accountCheck{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /stream/", s.Engine.ServeStream)
	s.qbitRoutes(mux)
	mux.HandleFunc("GET /api", s.sab)
	mux.HandleFunc("POST /api", s.sab)
	s.apiRoutes(mux)
	web, _ := fs.Sub(webFS, "dist")
	files := http.FileServerFS(web)
	_, missing := fs.Stat(web, "index.html")
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if missing != nil {
			http.Error(w, "L'interface n'est pas compilée : lance « npm run build » dans le dossier web, puis recompile.", http.StatusNotFound)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable") // names contain a hash
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
	s.lastReady = time.Now()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if !s.healthy(s.Engine.Aria.Ready()) {
			http.Error(w, "aria2 indisponible", http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, "ok")
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'self'")
		// ServeMux would redirect unclean paths before the registry sees them.
		if r.URL.Path == "/webdav" || strings.HasPrefix(r.URL.Path, "/webdav/") {
			s.webdav(w, r)
			return
		}
		switch r.URL.Path {
		case "/api/login", "/api/oidc/login", "/api/setup", "/api/v2/auth/login":
			http.NewResponseController(w).SetReadDeadline(time.Now().Add(10 * time.Second))
		}
		limit := int64(maxRequest)
		if r.URL.Path == "/api" || r.URL.Path == "/api/add" || strings.HasPrefix(r.URL.Path, "/api/v2/") && r.URL.Path != "/api/v2/auth/login" {
			limit = maxUpload
		}
		if r.ContentLength > limit {
			fail(w, http.StatusRequestEntityTooLarge, "requête trop volumineuse")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		mux.ServeHTTP(w, r)
	})
}

// Allow for aria2's restart backoff (up to 30s) and startup.
func (s *Server) healthy(ready bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ready {
		s.lastReady = time.Now()
	}
	return time.Since(s.lastReady) < 45*time.Second
}

// WatchAria tracks readiness even between probes and retries pending limits.
func (s *Server) WatchAria(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if s.Engine.Aria.Ready() {
				s.healthy(true)
				s.retryTuning(ctx)
			}
		}
	}
}

func (s *Server) retryTuning(ctx context.Context) {
	if !s.tuningMu.TryLock() {
		return
	}
	defer s.tuningMu.Unlock()
	if s.tuningPending && s.Engine.Aria.ApplyTuning(ctx, s.Engine.Config.Get().Tuning()) == nil {
		s.tuningPending = false
		slog.Info("réglages aria2 appliqués")
	}
}

// Sessions are signed tokens "expiry.scope:nonce.signature". Older tokens
// have no nonce. Changing the secret revokes every session.
func sign(secret, scope string, exp int64) string {
	payload := strconv.FormatInt(exp, 10) + "." + scope
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(payload))
	return payload + "." + hex.EncodeToString(m.Sum(nil))
}

func setSession(w http.ResponseWriter, r *http.Request, secret, name, scope string, site http.SameSite) {
	exp := time.Now().Add(sessionLife)
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: sign(secret, scope+":"+engine.RandomToken(16), exp.Unix()), Path: "/",
		HttpOnly: true, SameSite: site, Expires: exp,
		Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
	})
}

func hasSession(r *http.Request, set engine.Settings, name, scope string) bool {
	c, err := r.Cookie(name)
	if err != nil || set.RevokedSessions[c.Value] != 0 {
		return false
	}
	expS, rest, _ := strings.Cut(c.Value, ".")
	exp, err := strconv.ParseInt(expS, 10, 64)
	id, _, _ := strings.Cut(rest, ".")
	kind, _, _ := strings.Cut(id, ":")
	return err == nil && time.Now().Unix() < exp && kind == scope && same(c.Value, sign(set.SessionSecret, id, exp))
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request, name, scope string) bool {
	set := s.Engine.Config.Get()
	if hasSession(r, set, name, scope) {
		c, _ := r.Cookie(name)
		expS, _, _ := strings.Cut(c.Value, ".")
		exp, _ := strconv.ParseInt(expS, 10, 64)
		err := s.Engine.Config.Update(func(current *engine.Settings) error {
			if current.RevokedSessions == nil {
				current.RevokedSessions = map[string]int64{}
			}
			current.RevokedSessions[c.Value] = exp
			return nil
		})
		if err != nil {
			fail(w, http.StatusInternalServerError, "déconnexion impossible")
			return false
		}
	}
	http.SetCookie(w, &http.Cookie{Name: name, Path: "/", MaxAge: -1})
	return true
}

func peerIP(r *http.Request) netip.Addr {
	addr, _ := netip.ParseAddrPort(r.RemoteAddr)
	return addr.Addr().Unmap()
}

func (s *Server) clientIP(r *http.Request) netip.Addr {
	ip := peerIP(r)
	if ip.IsValid() && ip == s.TrustedProxy {
		// Only the last hop was added by our proxy.
		if headers := r.Header.Values("X-Forwarded-For"); len(headers) > 0 {
			last := headers[len(headers)-1]
			if client, err := netip.ParseAddr(strings.TrimSpace(last[strings.LastIndexByte(last, ',')+1:])); err == nil {
				return client.Unmap().WithZone("")
			}
		}
	}
	return ip
}

const (
	maxFails   = 10
	banTime    = 5 * time.Minute
	maxTracked = 1000
)

// Reserve before bcrypt so concurrent attempts count towards the same limit.
func (s *Server) reserve(client loginClient) *loginFails {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	f := s.fails[client]
	if f == nil || !now.Before(f.until) {
		if f == nil && len(s.fails) >= maxTracked {
			var oldest loginClient
			for c, entry := range s.fails {
				if !now.Before(entry.until) {
					delete(s.fails, c)
				} else if s.fails[oldest] == nil || entry.until.Before(s.fails[oldest].until) {
					oldest = c
				}
			}
			if len(s.fails) >= maxTracked {
				delete(s.fails, oldest)
			}
		}
		f = &loginFails{}
		s.fails[client] = f
	}
	if f.n >= maxFails {
		return nil
	}
	f.n++
	f.until = now.Add(banTime)
	return f
}

func (s *Server) visitor(r *http.Request) netip.Addr {
	ip := s.clientIP(r)
	if ip.Is6() {
		// A subscriber owns a whole /64: one address isn't one visitor.
		network, _ := ip.Prefix(64)
		ip = network.Addr()
	}
	return ip
}

func (s *Server) login(r *http.Request, set engine.Settings, user, pass string, qbit bool) (ok, limited bool) {
	f := s.reserve(loginClient{ip: s.visitor(r), qbit: qbit})
	if f == nil {
		return false, true
	}
	user = strings.TrimSpace(user)
	ok = qbit && same(user, set.ClientUser) && same(pass, set.ClientPass)
	if !ok {
		select {
		case s.checks <- struct{}{}:
			ok = checkUser(set, user, pass)
			<-s.checks
		case <-r.Context().Done():
			return false, false
		}
	}
	if ok {
		s.mu.Lock()
		f.n--
		s.mu.Unlock()
	}
	return ok, false
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func checkUser(set engine.Settings, user, pass string) bool {
	if set.PasswordHash == "" || len(pass) > 72 {
		return false
	}
	okPass := bcrypt.CompareHashAndPassword([]byte(set.PasswordHash), []byte(pass)) == nil
	return same(user, set.Username) && okPass
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

var fetcher = &http.Client{
	Timeout: 60 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		req.Header.Del("Referer") // Prowlarr links contain its API key.
		if req.URL.Scheme == "magnet" || len(via) > 5 {
			return http.ErrUseLastResponse
		}
		return nil
	},
}

// fetchTorrent resolves a link to a magnet or to a .torrent file. The seedbox
// only accepts public URLs, and those of Prowlarr are private.
func fetchTorrent(ctx context.Context, link string) (magnet string, file []byte, err error) {
	link = strings.TrimSpace(link)
	low := strings.ToLower(link)
	switch {
	case strings.HasPrefix(low, "magnet:"):
		return link, nil, nil
	case strings.HasPrefix(low, "http://"), strings.HasPrefix(low, "https://"):
	default:
		if h, err := torrent.NormalizeHash(link); err == nil {
			return magnetURI(h), nil, nil
		}
		return "", nil, &engine.RejectError{Msg: "lien non reconnu : il faut un magnet, une empreinte ou l'adresse d'un .torrent"}
	}
	req, err := http.NewRequestWithContext(ctx, "GET", link, nil)
	if err != nil {
		return "", nil, &engine.RejectError{Msg: "adresse invalide"}
	}
	res, err := fetcher.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the URL may hold an API key
		}
		return "", nil, fmt.Errorf("téléchargement du .torrent impossible : %w", err)
	}
	defer res.Body.Close()
	if loc := res.Header.Get("Location"); strings.HasPrefix(strings.ToLower(loc), "magnet:") {
		return loc, nil, nil
	}
	if res.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("téléchargement du .torrent impossible : HTTP %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxTorrent+1))
	if err != nil {
		return "", nil, err
	}
	if len(data) > maxTorrent {
		return "", nil, &engine.RejectError{Msg: "fichier .torrent trop gros"}
	}
	if strings.HasPrefix(string(data), "magnet:") {
		return strings.TrimSpace(string(data)), nil, nil
	}
	return "", data, nil
}

// addAll adds links (one per line) and uploaded .torrent files from a form. It
// returns the number of torrents accepted and the first error.
func (s *Server) addAll(r *http.Request, filesKey string, base engine.AddRequest) (added int, first error) {
	s.eachTorrent(r, filesKey, base, s.Engine.Add, func(_ string, err error) {
		if err == nil {
			added++
		} else if first == nil {
			first = err
		}
	})
	if added == 0 && first == nil {
		first = &engine.RejectError{Msg: "aucun torrent fourni"}
	}
	return added, first
}

// eachTorrent reports one result per non-empty line, then per uploaded file.
func (s *Server) eachTorrent(r *http.Request, filesKey string, base engine.AddRequest, add func(engine.AddRequest) (string, error), note func(string, error)) {
	for _, link := range strings.FieldsFunc(r.FormValue("urls"), func(c rune) bool { return c == '\n' || c == '\r' }) {
		if link = strings.TrimSpace(link); link == "" {
			continue
		}
		req := base
		if err := s.readLink(r, &req, link); err == nil {
			note(add(req))
		} else {
			note("", err)
		}
	}
	if r.MultipartForm != nil {
		for _, fh := range r.MultipartForm.File[filesKey] {
			f, err := fh.Open()
			if err != nil {
				note("", err)
				continue
			}
			req := base
			var data []byte
			if !base.Automatic && strings.HasSuffix(strings.ToLower(fh.Filename), ".nzb") {
				req.NZB = fh.Filename
				data, err = readNZB(f)
				if r.FormValue("mode") == "share" {
					err = errors.New("un NZB ne peut pas être partagé")
				}
			} else {
				data, err = io.ReadAll(io.LimitReader(f, maxTorrent+1))
			}
			f.Close()
			if err == nil && len(data) > maxTorrent {
				err = &engine.RejectError{Msg: "fichier .torrent trop gros"}
			}
			if err == nil {
				req.File = data
				note(add(req))
			} else {
				note("", err)
			}
		}
	}
}

type accountInfo struct {
	identity string
	OK       bool                    `json:"ok"`
	Error    string                  `json:"error,omitempty"`
	Type     int                     `json:"type"`
	Premium  int64                   `json:"premiumDays"`
	Cooldown int64                   `json:"cooldownUntil,omitempty"`
	Limits   map[string]debrid.Limit `json:"limits,omitempty"`
	Username string                  `json:"username,omitempty"`
	LimitsAt int64                   `json:"limitsAt,omitempty"`
}

type accountCheck struct {
	info *accountInfo // nil until the first check ends
	at   time.Time
	busy bool
}

func keyRejected(err error) bool {
	code := debrid.Code(err)
	return code == "badToken" || code == "access_denied"
}

func readAccount(ctx context.Context, dl debrid.Client) (accountInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	a, err := dl.Account(ctx)
	if err == nil && a.Username == "" {
		err = fmt.Errorf("réponse %s incomplète", dl.Name())
	}
	if err != nil {
		return accountInfo{Error: err.Error()}, err
	}
	info := accountInfo{identity: a.Identity(), OK: true, Type: a.AccountType, Premium: a.PremiumLeft / 86400, Username: a.Username, Cooldown: a.CooldownUntil}
	if info.Limits, err = dl.Limits(ctx); err != nil {
		// The key may allow account access but not the seedbox.
		if keyRejected(err) {
			return accountInfo{Error: err.Error()}, err
		}
		slog.Debug("limites "+dl.Name()+" indisponibles", "err", err)
	} else if len(info.Limits) > 0 {
		info.LimitsAt = time.Now().Unix()
	}
	return info, nil
}

// accountStatus returns the last known account of a service and refreshes it in
// the background, so that a slow service never holds the page.
func (s *Server) accountStatus(dl debrid.Client) *accountInfo {
	s.accountMu.Lock()
	defer s.accountMu.Unlock()
	c := s.accounts[dl.ID()]
	if c == nil {
		c = &accountCheck{}
		s.accounts[dl.ID()] = c
	}
	ttl := 10 * time.Minute
	if c.info == nil || c.info.LimitsAt == 0 {
		ttl = time.Minute
	}
	if !c.busy && time.Since(c.at) >= ttl {
		c.busy = true
		key := s.Engine.Config.Get().DebridKey
		go func() {
			info, _ := readAccount(context.Background(), dl)
			s.accountMu.Lock()
			defer s.accountMu.Unlock()
			c.busy = false
			// A key saved meanwhile comes with its own, newer account.
			if !slices.Contains(s.Engine.DebridClients(), dl) {
				return
			}
			c.info, c.at = &info, time.Now()
			// Remember an environment key's account before the key expires.
			if set := s.Engine.Config.Get(); info.OK && set.Provider == dl.ID() && set.DebridAccount == "" {
				if err := s.Engine.Config.Update(func(set *engine.Settings) error {
					if set.Provider == dl.ID() && set.DebridKey == key {
						set.DebridAccount = info.identity
					}
					return nil
				}); err != nil {
					slog.Warn("compte "+dl.Name()+" non enregistré", "err", err)
				}
			}
		}()
	}
	return c.info
}
