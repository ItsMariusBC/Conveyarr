package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

func (s *Server) apiRoutes(mux *http.ServeMux) {
	// open routes only need the anti-CSRF header, the others also a session.
	open := func(route string, h http.HandlerFunc) {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			// Other sites cannot send this header without a CORS preflight.
			if r.Method != http.MethodGet && r.Header.Get("X-Conveyarr") == "" {
				fail(w, http.StatusForbidden, "requête refusée")
				return
			}
			h(w, r)
		})
	}
	private := func(route string, h http.HandlerFunc) {
		open(route, func(w http.ResponseWriter, r *http.Request) {
			if !hasSession(r, s.Engine.Config.Get(), sessionCookie, "ui") {
				fail(w, http.StatusUnauthorized, "connexion requise")
				return
			}
			h(w, r)
		})
	}
	hash := func(fn func(r *http.Request, h string) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if err := fn(r, r.PathValue("hash")); err != nil {
				fail(w, http.StatusNotFound, err.Error())
				return
			}
			writeJSON(w, 200, map[string]bool{"ok": true})
		}
	}

	open("GET /api/me", func(w http.ResponseWriter, r *http.Request) {
		set := s.Engine.Config.Get()
		writeJSON(w, 200, map[string]any{
			"setup": set.PasswordHash == "", "auth": hasSession(r, set, sessionCookie, "ui"), "version": s.Version, "oidc": oidcHost(set),
		})
	})
	open("POST /api/setup", s.apiSetup)
	open("POST /api/login", s.apiLogin)
	open("POST /api/logout", func(w http.ResponseWriter, r *http.Request) {
		if s.logout(w, r, sessionCookie, "ui") {
			writeJSON(w, 200, map[string]bool{"ok": true})
		}
	})

	private("GET /api/state", s.apiState)
	private("GET /api/items/{hash}/files", func(w http.ResponseWriter, r *http.Request) {
		v, ok := s.Engine.Item(r.PathValue("hash"))
		if !ok {
			fail(w, http.StatusNotFound, engine.ErrNotFound.Error())
			return
		}
		writeJSON(w, 200, v.Files)
	})
	private("GET /api/hosts", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.Engine.WebHosts(r.Context())) })
	private("POST /api/add", s.apiAdd)
	private("POST /api/items/{hash}/pause", hash(func(_ *http.Request, h string) error { return s.Engine.SetPaused(h, true) }))
	private("POST /api/items/{hash}/resume", hash(func(_ *http.Request, h string) error { return s.Engine.SetPaused(h, false) }))
	private("POST /api/items/{hash}/retry", hash(func(_ *http.Request, h string) error { return s.Engine.Retry(h) }))
	private("POST /api/items/{hash}/send", s.apiSendTo)
	private("POST /api/items/{hash}/top", hash(func(_ *http.Request, h string) error { return s.Engine.SetPriority(h, true) }))
	private("DELETE /api/items/{hash}", hash(func(r *http.Request, h string) error {
		return s.Engine.Delete(h, r.URL.Query().Get("files") == "1")
	}))
	s.sharingRoutes(private)
	s.streamRoutes(private)
	s.webdavRoutes(private)
	s.tokenRoutes(mux, private)
	s.oidcRoutes(open, private)
	s.speedTestRoutes(private)
	s.applicationRoutes(private)
	private("GET /api/alerts", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.Engine.Alerts()) })
	private("POST /api/alerts/seen", func(w http.ResponseWriter, r *http.Request) {
		if in, ok := decode[struct {
			ID int64 `json:"id"` // of the last one shown
		}](w, r); ok {
			s.Engine.SeeAlerts(in.ID)
			writeJSON(w, 200, map[string]bool{"ok": true})
		}
	})
	private("POST /api/alerts/test", func(w http.ResponseWriter, r *http.Request) {
		raw, ok := decode[json.RawMessage](w, r)
		if !ok {
			return
		}
		set := s.Engine.Config.Get()
		var in struct {
			publicSettings
			Kind string `json:"kind"`
		}
		in.publicSettings, in.Kind = s.publicSettings(set), engine.AlertImported
		if json.Unmarshal(raw, &in) != nil {
			fail(w, http.StatusBadRequest, "réglages illisibles")
			return
		}
		address, err := in.alertAddress(set)
		if err == nil {
			in.alertContent(&set)
			err = s.Engine.TestAlert(r.Context(), in.AlertTo, address, in.Kind, set)
		}
		s.reply(w, err, map[string]bool{"ok": true})
	})
	private("GET /api/alerts/preview", func(w http.ResponseWriter, r *http.Request) {
		on := func(name string) bool { return r.FormValue(name) == "true" }
		m, ok := engine.Preview(r.FormValue("kind"), engine.Settings{AlertNames: on("names"), AlertDetails: on("details"), AlertPoster: on("poster"), AutoBlocklist: s.Engine.Config.Get().AutoBlocklist})
		if !ok {
			fail(w, http.StatusBadRequest, "alerte inconnue")
			return
		}
		writeJSON(w, 200, m)
	})
	private("GET /api/history", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.Engine.History()) })
	private("GET /api/stats", func(w http.ResponseWriter, r *http.Request) {
		loc, err := time.LoadLocation(r.FormValue("tz")) // of the browser, where the days start
		if err != nil {
			loc = time.Local
		}
		stats, err := s.Engine.Stats(r.FormValue("period"), loc)
		s.reply(w, err, stats)
	})
	private("GET /api/stats/speed", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.Engine.Speeds()) })
	private("GET /api/logs", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.Logs.Lines()) })
	private("GET /api/diagnostic", s.apiDiagnostic)

	private("GET /api/settings", s.apiSettings)
	private("PUT /api/settings", s.apiSaveSettings)
	private("POST /api/password", s.apiPassword)
	private("POST /api/arrs", s.apiSaveArr)
	private("DELETE /api/arrs/{id}", func(w http.ResponseWriter, r *http.Request) {
		err := s.Engine.Config.Update(func(set *engine.Settings) error {
			set.Arrs = slices.DeleteFunc(set.Arrs, func(i arr.Instance) bool { return i.ID == r.PathValue("id") })
			return nil
		})
		s.reply(w, err, map[string]bool{"ok": true})
	})
	private("GET /api/arrs/{id}/status", s.apiArrStatus)
	private("POST /api/arrs/{id}/connect", s.apiArrConnect)

	private("GET /api/search", s.apiSearch)
	private("POST /api/search/cache", s.apiCache)
	private("POST /api/grab", s.apiGrab)
}

func (s *Server) reply(w http.ResponseWriter, err error, v any) {
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, 200, v)
}

func decode[T any](w http.ResponseWriter, r *http.Request) (T, bool) {
	var v T
	body, err := io.ReadAll(r.Body)
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		fail(w, http.StatusRequestEntityTooLarge, "requête trop volumineuse")
		return v, false
	}
	if err != nil || json.Unmarshal(body, &v) != nil {
		fail(w, http.StatusBadRequest, "requête illisible")
		return v, false
	}
	return v, true
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Current  string `json:"current"`
}

func (c credentials) apply(set *engine.Settings) error {
	c.Username = strings.TrimSpace(c.Username)
	if c.Username == "" || utf8.RuneCountInString(c.Password) < 8 {
		return errors.New("il faut un identifiant et un mot de passe d'au moins 8 caractères")
	}
	if len(c.Password) > 72 {
		return errors.New("mot de passe trop long (72 caractères au maximum, moins avec des accents ou des emojis)")
	}
	h, err := bcrypt.GenerateFromPassword([]byte(c.Password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	set.Username, set.PasswordHash = c.Username, string(h)
	set.SessionSecret = engine.RandomToken(32) // logs out every other session
	return nil
}

func (s *Server) localSetup(r *http.Request) bool {
	local := func(ip netip.Addr) bool { return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() }
	peer := peerIP(r)
	if !local(peer) || peer == s.TrustedProxy || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != "" || r.Header.Get("X-Real-IP") != "" {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	scheme := "http://"
	if r.TLS != nil {
		scheme = "https://"
	}
	if origin := r.Header.Get("Origin"); origin != "" && !strings.EqualFold(origin, scheme+r.Host) {
		return false
	}
	host := (&url.URL{Host: r.Host}).Hostname()
	ip, _ := netip.ParseAddr(host)
	return local(ip.Unmap()) || strings.EqualFold(host, "localhost")
}

func (s *Server) apiSetup(w http.ResponseWriter, r *http.Request) {
	if !s.localSetup(r) {
		fail(w, http.StatusForbidden, "pour créer ton compte, ouvre Conveyarr directement sur localhost ou son adresse IP privée")
		return
	}
	c, ok := decode[credentials](w, r)
	if !ok {
		return
	}
	err := s.Engine.Config.Update(func(set *engine.Settings) error {
		if set.PasswordHash != "" {
			return errors.New("le compte existe déjà")
		}
		return c.apply(set)
	})
	if err == nil {
		setSession(w, r, s.Engine.Config.Get().SessionSecret, sessionCookie, "ui", http.SameSiteLaxMode)
		slog.Info("compte créé", "utilisateur", c.Username)
	}
	s.reply(w, err, map[string]bool{"ok": true})
}

func (s *Server) apiLogin(w http.ResponseWriter, r *http.Request) {
	c, ok := decode[credentials](w, r)
	if !ok {
		return
	}
	set := s.Engine.Config.Get()
	good, limited := s.login(r, set, c.Username, c.Password, false)
	if limited {
		fail(w, http.StatusTooManyRequests, "trop d'essais, réessaie dans 5 minutes")
		return
	}
	if !good {
		fail(w, http.StatusUnauthorized, "identifiant ou mot de passe incorrect")
		return
	}
	setSession(w, r, set.SessionSecret, sessionCookie, "ui", http.SameSiteLaxMode)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) apiPassword(w http.ResponseWriter, r *http.Request) {
	c, ok := decode[credentials](w, r)
	if !ok {
		return
	}
	err := s.Engine.Config.Update(func(set *engine.Settings) error {
		if !checkUser(*set, set.Username, c.Current) {
			return errors.New("mot de passe actuel incorrect")
		}
		return c.apply(set)
	})
	if err == nil {
		setSession(w, r, s.Engine.Config.Get().SessionSecret, sessionCookie, "ui", http.SameSiteLaxMode)
	}
	s.reply(w, err, map[string]bool{"ok": true})
}

func (s *Server) apiState(w http.ResponseWriter, r *http.Request) {
	set := s.Engine.Config.Get()
	type app struct {
		ID        string `json:"id"`
		Kind      string `json:"kind"`
		Name      string `json:"name"`
		Category  string `json:"category"`
		Connected bool   `json:"connected"`
		Streaming bool   `json:"streaming"`
		Plex      bool   `json:"plex,omitempty"`
	}
	apps := []app{}
	for _, i := range set.Arrs {
		apps = append(apps, app{i.ID, i.Kind, i.Name, i.Category, i.ClientID > 0 && (!i.Imports() || !set.UsenetEnabled() || i.SABID > 0), i.Streaming, i.Plex})
	}
	type service struct {
		engine.DebridStatus
		Account *accountInfo `json:"account,omitempty"`
	}
	status, services := s.Engine.Status(), []service{}
	if set.DebridKey != "" {
		for _, dl := range s.Engine.DebridClients() {
			for _, st := range status.Debrids {
				if st.ID == dl.ID() {
					services = append(services, service{st, s.accountStatus(dl)})
				}
			}
		}
	}
	writeJSON(w, 200, map[string]any{
		"webdav": set.WebDAVMount != "", "usenet": set.UsenetEnabled(), "streams": s.Engine.StreamCount(), "items": s.Engine.Summaries(), "status": status, "apps": apps, "debrids": services,
		"categories": append([]string{}, s.Engine.Categories()...), "seeds": s.Engine.SeedCount(),
		"alerts": s.Engine.NewAlerts(), "alertTo": s.Engine.Config.Get().AlertTo, "update": s.update(),
	})
}

func (s *Server) apiAdd(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(maxTorrent); err != nil {
		fail(w, http.StatusBadRequest, "formulaire illisible")
		return
	}
	req := engine.AddRequest{Category: r.FormValue("category"), Paused: r.FormValue("paused") == "1"}
	if err := addOptions(r, &req); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	known, add := s.knownTorrents(), s.Engine.Add
	only := r.FormValue("mode") == "share" // nothing is downloaded here
	if only {
		add = func(req engine.AddRequest) (string, error) { return s.Engine.Share(r.Context(), req) }
	}
	var results []addResult
	added := 0
	s.eachTorrent(r, "torrents", req, add, func(hash string, err error) {
		result := s.addResult(known, hash, err)
		if only && err == nil {
			result = addResult{Status: "added", Hash: hash}
		}
		results = append(results, result)
		if result.Status == "added" || result.Status == "queued" {
			added++
		}
	})
	if len(results) == 0 {
		fail(w, http.StatusBadRequest, "aucun torrent fourni")
		return
	}
	writeJSON(w, 200, map[string]any{"added": added, "results": results})
}

type addResult struct {
	Status  string `json:"status"`
	Hash    string `json:"hash,omitempty"`
	RetryAt int64  `json:"retryAt,omitempty"`
	Error   string `json:"error,omitempty"`
}

// knownTorrents leaves out the failed ones: adding them again restarts them.
func (s *Server) knownTorrents() map[string]bool {
	known := make(map[string]bool)
	for _, v := range s.Engine.Summaries() {
		if v.Phase != engine.Failed {
			known[v.Hash] = true
		}
	}
	return known
}

func (s *Server) addResult(known map[string]bool, hash string, err error) addResult {
	if err != nil {
		return addResult{Status: "rejected", Error: err.Error()}
	}
	v, ok := s.Engine.Item(hash)
	result := addResult{Status: "added", Hash: hash, RetryAt: v.RetryAt}
	if known[hash] {
		result.Status = "duplicate"
	} else if !ok || v.Phase == engine.Pending {
		result.Status = "queued"
	}
	known[hash] = true
	return result
}

// publicSettings is what the interface may see and change. Secrets are write
// only.
type publicSettings struct {
	Usenet        bool     `json:"usenet"`
	Provider      string   `json:"provider"`
	SavedKeys     []string `json:"savedKeys"` // services that have a key
	Together      bool     `json:"together"`  // they are all in use
	DebridKey     string   `json:"debridKey,omitempty"`
	HasKey        bool     `json:"hasKey"`
	CachedOnly    bool     `json:"cachedOnly"`
	RemoveRemote  bool     `json:"removeRemote"`
	AutoBlocklist bool     `json:"autoBlocklist"`
	SeedHours     int      `json:"seedHours"`
	SeedPrivate   int      `json:"seedPrivateHours"`
	SeedRatio     float64  `json:"seedRatio"`
	MakeRoom      bool     `json:"makeRoom"`

	AlertShared       bool `json:"alertShared"`
	AlertExpiry       bool `json:"alertExpiry"`
	AlertFull         bool `json:"alertFull"`
	AlertSubscription bool `json:"alertSubscription"`

	AlertTo       string   `json:"alertTo"`
	AlertURL      string   `json:"alertURL,omitempty"`
	HasAlertURL   bool     `json:"hasAlertURL"`
	AlertSend     []string `json:"alertSend"`
	AlertKinds    []string `json:"alertKinds"` // all those it can contain
	AlertNames    bool     `json:"alertNames"`
	AlertDetails  bool     `json:"alertDetails"`
	AlertPoster   bool     `json:"alertPoster"`
	StallMinutes  int      `json:"stallMinutes"`
	MaxConcurrent int      `json:"maxConcurrent"`
	Connections   int      `json:"connections"`
	MinSplitMB    int      `json:"minSplitMB"`
	LimitKB       int      `json:"limitKB"`
	AutoFetch     bool     `json:"autoFetch"`
	FetchCategory string   `json:"fetchCategory"`
	MinVideoMB    int      `json:"minVideoMB"`
	AllowExt      []string `json:"allowExt"`
	IgnoreExt     []string `json:"ignoreExt"`
	SkipSamples   bool     `json:"skipSamples"`
	PublicURL     string   `json:"publicURL"`
	WebDAVUser    string   `json:"webdavUser"`
	WebDAVMount   string   `json:"webdavMount"`
	StreamURL     string   `json:"streamURL"`
	Username      string   `json:"username"`
	HasToken      bool     `json:"hasToken"`
	CheckUpdates  bool     `json:"checkUpdates"`
	DownloadDir   string   `json:"downloadDir"`

	BlockedMinutes int `json:"blockedMinutes"`

	OIDC publicOIDC `json:"oidc"`

	Arrs []publicArr `json:"arrs"`
}

type publicArr struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	APIKey     string `json:"apiKey,omitempty"`
	Category   string `json:"category"`
	Provider   string `json:"provider,omitempty"`
	CachedOnly *bool  `json:"cachedOnly,omitempty"`
	Streaming  bool   `json:"streaming"`
	Plex       bool   `json:"plex,omitempty"`
}

// alertAddress returns the address typed by the user, or the saved one as long
// as it is for the same service.
func (in publicSettings) alertAddress(set engine.Settings) (string, error) {
	address := strings.TrimSpace(in.AlertURL)
	if in.AlertTo == "" {
		return "", nil
	}
	if address == "" && in.AlertTo == set.AlertTo {
		return set.AlertURL, nil
	}
	return address, engine.CheckAlertURL(in.AlertTo, address)
}

func (in publicSettings) alertContent(set *engine.Settings) {
	set.AlertNames, set.AlertDetails, set.AlertPoster = in.AlertNames, in.AlertDetails, in.AlertPoster
}

func (s *Server) publicSettings(set engine.Settings) publicSettings {
	saved := []string{}
	for _, dl := range s.Engine.Services() {
		if set.Debrid(dl.ID()).Key != "" {
			saved = append(saved, dl.ID())
		}
	}
	return publicSettings{
		Provider: set.Provider, SavedKeys: saved, Together: set.Together, Usenet: set.Usenet,
		HasKey: set.DebridKey != "", CachedOnly: set.CachedOnly, RemoveRemote: set.RemoveRemote, SeedHours: set.SeedHours, SeedPrivate: set.SeedPrivateHours, SeedRatio: set.SeedRatio, AutoBlocklist: set.AutoBlocklist,
		BlockedMinutes: set.BlockedMinutes, StallMinutes: set.StallMinutes, MaxConcurrent: set.MaxConcurrent, Connections: set.Connections, MinSplitMB: set.MinSplitMB,
		AutoFetch: !set.FetchSince.IsZero(), FetchCategory: set.FetchCategory,
		MinVideoMB: set.MinVideoMB, AllowExt: append([]string{}, set.AllowExt...),
		LimitKB: set.LimitKB, IgnoreExt: append([]string{}, set.IgnoreExt...), SkipSamples: set.SkipSamples, PublicURL: set.PublicURL, StreamURL: set.StreamURL,
		WebDAVUser: set.WebDAVUser, WebDAVMount: set.WebDAVMount,
		MakeRoom: set.MakeRoom, AlertShared: set.AlertShared, AlertExpiry: set.AlertExpiry, AlertFull: set.AlertFull, AlertSubscription: set.AlertSubscription,
		AlertTo: set.AlertTo, HasAlertURL: set.AlertURL != "",
		AlertSend: set.AlertSend, AlertKinds: engine.AlertKinds(), AlertNames: set.AlertNames, AlertDetails: set.AlertDetails, AlertPoster: set.AlertPoster,
		Username: set.Username, HasToken: set.TokenHash != "", OIDC: publicOIDC{set.OIDC.Issuer, set.OIDC.ClientID, set.OIDC.ClientSecret != "", set.OIDC.Subject != "", set.OIDC.Name}, CheckUpdates: set.CheckUpdates, DownloadDir: s.Engine.Root(), Arrs: []publicArr{},
	}
}

func (s *Server) apiSettings(w http.ResponseWriter, r *http.Request) {
	set := s.Engine.Config.Get()
	out := s.publicSettings(set)
	for _, i := range set.Arrs {
		out.Arrs = append(out.Arrs, publicArr{ID: i.ID, Kind: i.Kind, Name: i.Name, URL: i.URL, Category: i.Category, Streaming: i.Streaming, Plex: i.Plex, Provider: i.Provider, CachedOnly: i.CachedOnly})
	}
	writeJSON(w, 200, out)
}

func (s *Server) apiSaveSettings(w http.ResponseWriter, r *http.Request) {
	raw, ok := decode[json.RawMessage](w, r)
	if !ok {
		return
	}
	// The initial account inventory can take time. Read the other settings
	// again afterwards, under the usual lock.
	var change struct{ AutoFetch bool }
	var since time.Time
	if json.Unmarshal(raw, &change) == nil && change.AutoFetch && s.Engine.Config.Get().FetchSince.IsZero() {
		var err error
		since, err = s.Engine.PrepareFetch(r.Context())
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	s.tuningMu.Lock()
	defer s.tuningMu.Unlock()
	// Decode over the current values so a missing field stays untouched.
	current := s.Engine.Config.Get()
	in := s.publicSettings(current)
	if json.Unmarshal(raw, &in) != nil {
		fail(w, http.StatusBadRequest, "réglages illisibles")
		return
	}
	// With together, provider only tells whose key it is.
	if key := strings.TrimSpace(in.DebridKey); key != "" || in.Provider != current.Provider || in.Together != current.Together {
		s.saveKey(w, r, in.Provider, cmp.Or(key, current.Debrid(in.Provider).Key), in.Together)
		return
	}
	in.FetchCategory = strings.TrimSpace(in.FetchCategory)
	if in.AutoFetch && (current.FetchSince.IsZero() || current.FetchCategory != in.FetchCategory) {
		if err := s.Engine.AddCategory(in.FetchCategory); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	err := s.Engine.Config.Update(func(set *engine.Settings) error {
		address, err := in.alertAddress(*set)
		if err != nil {
			return err
		}
		set.AlertTo, set.AlertURL, set.AlertSend = in.AlertTo, address, in.AlertSend
		in.alertContent(set)
		set.AlertShared, set.AlertExpiry, set.AlertFull = in.AlertShared, in.AlertExpiry, in.AlertFull
		set.AlertSubscription = in.AlertSubscription
		set.StreamURL = appURL(in.StreamURL)
		if strings.TrimSpace(in.StreamURL) != "" && set.StreamURL == "" {
			return errors.New("adresse de streaming invalide")
		}
		set.MakeRoom, set.CheckUpdates = in.MakeRoom, in.CheckUpdates
		set.Usenet = in.Usenet
		set.BlockedMinutes = in.BlockedMinutes
		set.CachedOnly, set.RemoveRemote, set.AutoBlocklist = in.CachedOnly, in.RemoveRemote, in.AutoBlocklist
		set.SeedHours, set.SeedPrivateHours, set.SeedRatio = in.SeedHours, in.SeedPrivate, in.SeedRatio
		set.StallMinutes, set.MaxConcurrent, set.Connections = in.StallMinutes, in.MaxConcurrent, in.Connections
		if !in.AutoFetch {
			set.FetchSince = time.Time{}
		} else if set.FetchSince.IsZero() {
			if since.IsZero() {
				return errors.New("réglages modifiés, réessaie")
			}
			set.FetchSince = since
		}
		set.FetchCategory = in.FetchCategory
		set.MinVideoMB, set.AllowExt = in.MinVideoMB, in.AllowExt
		set.MinSplitMB, set.LimitKB, set.IgnoreExt, set.SkipSamples = in.MinSplitMB, in.LimitKB, in.IgnoreExt, in.SkipSamples
		return nil
	})
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	err = s.Engine.Aria.ApplyTuning(r.Context(), s.Engine.Config.Get().Tuning())
	s.tuningPending = err != nil
	if err != nil {
		slog.Warn("réglages aria2 en attente", "err", err)
	}
	writeJSON(w, 200, map[string]bool{"ok": true, "applied": !s.tuningPending})
}

// saveKey uses this key, and its service, only once it works.
func (s *Server) saveKey(w http.ResponseWriter, r *http.Request, provider, key string, together bool) {
	dl := s.Engine.Service(provider)
	if dl == nil {
		fail(w, http.StatusBadRequest, "service inconnu")
		return
	}
	if key == "" {
		fail(w, http.StatusBadRequest, "aucune clé enregistrée pour "+dl.Name())
		return
	}
	refused := "clé non enregistrée. "
	if key == s.Engine.Config.Get().Debrid(provider).Key {
		refused = "service inchangé. "
	}
	info, err := readAccount(r.Context(), dl.ForAccount(key))
	if err != nil {
		code := http.StatusBadGateway
		if keyRejected(err) {
			code = http.StatusBadRequest
		}
		fail(w, code, refused+err.Error())
		return
	}
	if err = s.Engine.SetDebrid(r.Context(), provider, key, info.identity, together); err == nil {
		s.accountMu.Lock()
		s.accounts[provider] = &accountCheck{info: &info, at: time.Now()}
		s.accountMu.Unlock()
	}
	s.reply(w, err, map[string]any{"ok": true, "account": info})
}

func (s *Server) instance(id string) (arr.Instance, bool) {
	for _, i := range s.Engine.Config.Get().Arrs {
		if i.ID == id {
			return i, true
		}
	}
	return arr.Instance{}, false
}

// Keep the base path: two applications can share a reverse proxy.
func appURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "?#") || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	u.Host = strings.ToLower(u.Host)
	if u.Scheme == "http" && u.Port() == "80" || u.Scheme == "https" && u.Port() == "443" {
		u.Host = strings.TrimSuffix(u.Host, ":"+u.Port())
	}
	u.Path = strings.TrimSuffix(path.Clean("/"+u.Path), "/")
	return u.String()
}

func (s *Server) apiSaveArr(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[publicArr](w, r)
	if !ok {
		return
	}
	inst := arr.Instance{
		Streaming: in.Streaming, Plex: in.Streaming && in.Plex, ID: in.ID, Kind: in.Kind, Name: strings.TrimSpace(in.Name), URL: appURL(in.URL),
		APIKey: strings.TrimSpace(in.APIKey), Category: strings.TrimSpace(in.Category),
	}
	if inst.Imports() {
		inst.Provider, inst.CachedOnly = in.Provider, in.CachedOnly
	}
	if old, found := s.instance(in.ID); found && appURL(old.URL) == inst.URL && old.Kind == inst.Kind && inst.APIKey == "" {
		inst.APIKey = old.APIKey
	}
	var err error
	switch {
	case inst.Streaming && !inst.CanStream():
		err = errors.New("cette application ne gère pas le streaming")
	case !inst.Imports() && inst.Kind != arr.Prowlarr:
		err = errors.New("application inconnue")
	case inst.URL == "":
		err = errors.New("adresse invalide, exemple : http://radarr:7878")
	case inst.APIKey == "":
		err = errors.New("clé API manquante. Si tu changes l’adresse, saisis la clé à nouveau")
	case inst.Name == "":
		err = errors.New("nom manquant")
	case inst.Provider != "" && s.Engine.Service(inst.Provider) == nil:
		err = errors.New("débrideur inconnu")
	}
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if inst.Category == "" {
		inst.Category = strings.ToLower(engine.CleanName(strings.ReplaceAll(inst.Name, " ", "-")))
	}
	check := func(set engine.Settings) error {
		for _, o := range set.Arrs {
			if o.ID != inst.ID && appURL(o.URL) == inst.URL {
				return errors.New("cette adresse est déjà celle de " + o.Name)
			}
			if o.ID != inst.ID && o.Category == inst.Category {
				return errors.New("la catégorie « " + o.Category + " » est déjà celle de " + o.Name)
			}
		}
		return nil
	}
	if err := check(s.Engine.Config.Get()); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	version, err := inst.Test(ctx)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := s.Engine.AppFolder(inst.Category); err != nil {
		fail(w, http.StatusBadRequest, "création du dossier impossible. "+err.Error())
		return
	}
	err = s.Engine.Config.Update(func(set *engine.Settings) error {
		if err := check(*set); err != nil {
			return err
		}
		for i, o := range set.Arrs {
			if o.ID == inst.ID && inst.ID != "" {
				if appURL(o.URL) == inst.URL && o.Kind == inst.Kind {
					inst.ClientID, inst.SABID = o.ClientID, o.SABID
				}
				set.Arrs[i] = inst
				return nil
			}
		}
		if inst.ID != "" {
			return errors.New("application retirée entre-temps")
		}
		inst.ID = engine.RandomToken(6)
		set.Arrs = append(set.Arrs, inst)
		return nil
	})
	s.reply(w, err, map[string]string{"id": inst.ID, "version": version})
}

func (s *Server) apiArrStatus(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.instance(r.PathValue("id"))
	if !ok {
		fail(w, http.StatusNotFound, "application inconnue")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	version, err := inst.Test(ctx)
	if err != nil {
		writeJSON(w, 200, map[string]any{"error": err.Error()})
		return
	}
	set := s.Engine.Config.Get()
	ep := arr.Endpoint{URL: set.PublicURL}
	id, _, connected, err := inst.ClientStatus(ctx, ep)
	configured := id != 0
	if configured && !connected {
		id = inst.ClientID
	}
	sabID := inst.SABID
	if err == nil && inst.Imports() && set.UsenetEnabled() {
		var sabConnected bool
		sabID, _, sabConnected, err = inst.SABStatus(ctx, ep)
		if sabID != 0 && !sabConnected {
			sabID = inst.SABID
		}
		connected = connected && sabConnected
	}
	out := map[string]any{"version": version, "connected": connected, "configured": configured}
	if err != nil {
		out["error"] = err.Error()
	} else if id != inst.ClientID || sabID != inst.SABID {
		// The client may have been declared by hand, or deleted since.
		if err := s.Engine.Config.Update(func(set *engine.Settings) error {
			if n := slices.Index(set.Arrs, inst); n >= 0 {
				set.Arrs[n].ClientID, set.Arrs[n].SABID = id, sabID
			}
			return nil
		}); err != nil {
			slog.Error("client de l’application non enregistré", "app", inst.Name, "err", err)
		}
	}
	if inst.SupportsActions() {
		if c, err := inst.Redownload(ctx); err == nil {
			out["redownload"] = c
		} else {
			out["redownloadError"] = err.Error()
		}
	}
	writeJSON(w, 200, out)
}

// apiArrConnect declares Conveyarr as a download client in the application and
// checks that both see the same download folder.
func (s *Server) apiArrConnect(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.instance(r.PathValue("id"))
	if !ok {
		fail(w, http.StatusNotFound, "application inconnue")
		return
	}
	in, ok := decode[struct {
		PublicURL string `json:"publicURL"`
	}](w, r)
	if !ok {
		return
	}
	pub := strings.TrimRight(strings.TrimSpace(in.PublicURL), "/")
	if pub != "" && !strings.Contains(pub, "://") {
		pub = "http://" + pub
	}
	set := s.Engine.Config.Get()
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	if _, err := inst.Test(ctx); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	ep := arr.Endpoint{URL: pub, Username: set.ClientUser, Password: set.ClientPass}
	if inst.Imports() && set.UsenetEnabled() {
		ep.SABKey = set.SABKey
	}
	result, err := inst.Connect(ctx, ep, set.PublicURL)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.Engine.Config.Update(func(set *engine.Settings) error {
		for n, a := range set.Arrs {
			if a == inst {
				set.Arrs[n].ClientID = result.ID
				if result.SABID > 0 {
					set.Arrs[n].SABID = result.SABID
				}
				set.PublicURL = pub
				return nil
			}
		}
		return errors.New("application modifiée entre-temps")
	}); err != nil {
		fail(w, http.StatusInternalServerError, "client enregistré dans "+inst.Name+", mais sauvegarde impossible dans Conveyarr. "+err.Error())
		return
	}
	out := map[string]any{"ok": true, "others": result.Others, "warning": result.Warning}
	if inst.Imports() {
		dir, sees, err := s.sharedFolder(ctx, inst)
		out["folder"] = dir
		if err != nil {
			out["folderError"] = err.Error()
		} else {
			out["sharedFolder"] = sees
		}
	}
	slog.Info("client de téléchargement configuré", "app", inst.Name)
	writeJSON(w, 200, out)
}

func (s *Server) sharedFolder(ctx context.Context, inst arr.Instance) (string, bool, error) {
	dir, err := s.Engine.AppFolder(inst.Category)
	if err != nil {
		return "", false, err
	}
	f, err := os.CreateTemp(dir, "conveyarr-test-*.txt")
	if err != nil {
		return dir, false, err
	}
	defer os.Remove(f.Name())
	if err := f.Close(); err != nil {
		return dir, false, err
	}
	sees, err := inst.SeesFile(ctx, dir, filepath.Base(f.Name()))
	return dir, sees, err
}

type searchResult struct {
	Source   string `json:"source,omitempty"`
	Token    string `json:"token"`
	Title    string `json:"title"`
	Size     int64  `json:"size"`
	Indexer  string `json:"indexer"`
	Seeders  int    `json:"seeders"`
	Leechers int    `json:"leechers"`
	Date     int64  `json:"date"`
	InfoURL  string `json:"infoUrl"`
	Category string `json:"category"`
}

func (s *Server) apiSearch(w http.ResponseWriter, r *http.Request) {
	var prowlarr *arr.Instance
	for _, i := range s.Engine.Config.Get().Arrs {
		if i.Kind == arr.Prowlarr {
			prowlarr = &i
			break
		}
	}
	if prowlarr == nil {
		fail(w, http.StatusBadRequest, "ajoute Prowlarr dans les réglages pour chercher")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		fail(w, http.StatusBadRequest, "recherche vide")
		return
	}
	var cats []string
	if c := r.URL.Query().Get("cat"); c != "" {
		cats = strings.Split(c, ",")
	}
	found, err := prowlarr.Search(r.Context(), q, cats, s.Engine.Config.Get().UsenetEnabled())
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	// Download links contain Prowlarr's API key: the browser only gets a token.
	const maxReleases = 5000
	found = found[:min(len(found), maxReleases)]
	s.mu.Lock()
	maps.DeleteFunc(s.releases, func(_ string, c cachedRelease) bool { return time.Since(c.at) >= time.Hour })
	if excess := len(s.releases) + len(found) - maxReleases; excess > 0 {
		oldest := slices.SortedFunc(maps.Keys(s.releases), func(a, b string) int {
			return s.releases[a].at.Compare(s.releases[b].at)
		})
		for _, t := range oldest[:excess] {
			delete(s.releases, t)
		}
	}
	out := make([]searchResult, 0, len(found))
	for _, f := range found {
		t := engine.RandomToken(8)
		release := cachedRelease{download: f.DownloadURL, magnet: f.MagnetURL, hash: f.InfoHash, source: *prowlarr, at: time.Now()}
		source := ""
		if f.Protocol == engine.Usenet {
			release.nzb = cmp.Or(f.Title, "Téléchargement Usenet")
			source = engine.Usenet
			f.InfoURL = "" // indexers can include credentials even in NZB details links
		}
		s.releases[t] = release
		cat := ""
		if len(f.Categories) > 0 {
			cat = f.Categories[0].Name
		}
		if !strings.HasPrefix(f.InfoURL, "http://") && !strings.HasPrefix(f.InfoURL, "https://") {
			f.InfoURL = ""
		}
		out = append(out, searchResult{source, t, f.Title, f.Size, f.Indexer, f.Seeders, f.Leechers, max(0, f.PublishDate.Unix()), f.InfoURL, cat})
	}
	s.mu.Unlock()
	writeJSON(w, 200, out)
}

func (s *Server) apiGrab(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[struct {
		Token     string `json:"token"`
		Streaming *bool  `json:"streaming"`
		Plex      bool   `json:"plex"`
		Category  string `json:"category"`
	}](w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	c, found := s.releases[in.Token]
	s.mu.Unlock()
	if !found || time.Since(c.at) >= time.Hour || !slices.Contains(s.Engine.Config.Get().Arrs, c.source) {
		fail(w, http.StatusGone, "résultat expiré, relance la recherche")
		return
	}
	req := engine.AddRequest{Category: in.Category, Streaming: in.Streaming, Plex: in.Plex}
	var err error
	if c.nzb != "" {
		if !s.Engine.Config.Get().UsenetEnabled() {
			fail(w, http.StatusBadRequest, "Usenet est désactivé")
			return
		}
		req.File, req.NZB, err = fetchNZB(r.Context(), c.download, c.nzb)
	} else {
		// Only the file can carry the private flag. Fall back before submission.
		if c.download != "" {
			req.Magnet, req.File, err = fetchTorrent(r.Context(), c.download)
			if err == nil && c.magnet != "" {
				if req.Magnet != "" {
					_, err = torrent.ParseMagnet(req.Magnet)
				} else {
					_, err = torrent.ParseFile(req.File)
				}
			}
		}
		if c.download == "" || err != nil && c.magnet != "" && c.magnet != c.download {
			req.Magnet, req.File, err = fetchTorrent(r.Context(), c.magnet)
		}
	}
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	known := s.knownTorrents()
	hash, err := s.Engine.Add(req)
	s.reply(w, err, s.addResult(known, hash, err))
}
