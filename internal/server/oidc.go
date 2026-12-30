package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

const (
	oidcCookie   = "conveyarr_oidc"
	oidcCallback = "/api/oidc/callback"
	oidcLife     = 10 * time.Minute
)

var (
	oidcClient  = &http.Client{Timeout: 15 * time.Second}
	errOIDCOver = errors.New("demande expirée")
)

// oidcFlow is a visit to the identity provider, until its answer.
type oidcFlow struct {
	settings        engine.OIDC // to log in with
	saved           engine.OIDC // when it started
	link            bool        // from the settings, to choose the account
	attempt         *loginFails // of a login
	provider        *oidc.Provider
	config          oauth2.Config
	nonce, verifier string
	until           time.Time
}

type publicOIDC struct {
	Issuer    string `json:"issuer"`
	ClientID  string `json:"clientID"`
	HasSecret bool   `json:"hasSecret"`
	Linked    bool   `json:"linked"`
	Name      string `json:"name"`
}

// The provider replaces the password for one of its accounts: the one that the
// user has linked. Its other accounts, however many, stay outside.
func (s *Server) oidcRoutes(open, private func(string, http.HandlerFunc)) {
	open("POST /api/oidc/login", func(w http.ResponseWriter, r *http.Request) {
		in, ok := decode[struct {
			Redirect string `json:"redirect"`
		}](w, r)
		if !ok {
			return
		}
		set := s.Engine.Config.Get()
		if oidcHost(set) == "" {
			fail(w, http.StatusBadRequest, "aucun compte OIDC n'est lié")
			return
		}
		attempt := s.reserve(loginClient{ip: s.visitor(r), oidc: true})
		if attempt == nil {
			fail(w, http.StatusTooManyRequests, "trop d'essais, réessaie dans 5 minutes")
			return
		}
		provider, _, err := discover(r.Context(), set.OIDC.Issuer)
		if err != nil { // its address may be private
			slog.Warn("connexion OIDC impossible", "err", err)
			fail(w, http.StatusBadGateway, "fournisseur OIDC injoignable, réessaie plus tard")
			return
		}
		s.startOIDC(w, r, in.Redirect, &oidcFlow{settings: set.OIDC, saved: set.OIDC, attempt: attempt, provider: provider})
	})
	open("GET "+oidcCallback, s.finishOIDC)
	private("PUT /api/oidc", func(w http.ResponseWriter, r *http.Request) {
		in, ok := decode[struct {
			Issuer       string `json:"issuer"`
			ClientID     string `json:"clientID"`
			ClientSecret string `json:"clientSecret"`
			Password     string `json:"password"`
			Redirect     string `json:"redirect"`
		}](w, r)
		if !ok {
			return
		}
		next := engine.OIDC{ClientID: strings.TrimSpace(in.ClientID), ClientSecret: strings.TrimSpace(in.ClientSecret)}
		issuer := strings.TrimSuffix(strings.TrimSpace(in.Issuer), "/.well-known/openid-configuration")
		if !strings.Contains(issuer, "://") {
			issuer = "https://" + issuer
		}
		switch set := s.Engine.Config.Get(); {
		case appURL(issuer) == "":
			fail(w, http.StatusBadRequest, "adresse du fournisseur invalide")
			return
		case next.ClientID == "":
			fail(w, http.StatusBadRequest, "il manque l'identifiant client")
			return
		// Like a new password: an unattended session must not add a way in.
		case !checkUser(set, set.Username, in.Password):
			fail(w, http.StatusBadRequest, "mot de passe de Conveyarr incorrect")
			return
		}
		provider, issuer, err := discover(r.Context(), appURL(issuer))
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		next.Issuer = issuer
		var saved engine.OIDC
		if err := s.Engine.Config.Update(func(set *engine.Settings) error {
			if next.ClientSecret == "" && next.Issuer == set.OIDC.Issuer && next.ClientID == set.OIDC.ClientID {
				next.ClientSecret = set.OIDC.ClientSecret
			}
			if set.OIDC.Subject == "" { // a linked account stays until the next one is
				set.OIDC = next
			}
			saved = set.OIDC
			return nil
		}); err != nil {
			fail(w, http.StatusInternalServerError, "réglages non enregistrés")
			return
		}
		s.startOIDC(w, r, in.Redirect, &oidcFlow{settings: next, saved: saved, link: true, provider: provider})
	})
	private("DELETE /api/oidc", func(w http.ResponseWriter, r *http.Request) {
		if s.saveOIDC(w, r, func(set *engine.Settings) error { set.OIDC = engine.OIDC{}; return nil }) != nil {
			fail(w, http.StatusInternalServerError, "réglages non enregistrés")
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
}

// oidcHost is empty while the provider cannot open the interface.
func oidcHost(set engine.Settings) string {
	if set.PasswordHash == "" || set.OIDC.Subject == "" {
		return ""
	}
	u, _ := url.Parse(set.OIDC.Issuer)
	return u.Hostname()
}

// saveOIDC ends the sessions that the previous account may have opened.
func (s *Server) saveOIDC(w http.ResponseWriter, r *http.Request, change func(*engine.Settings) error) error {
	linked := false
	err := s.Engine.Config.Update(func(set *engine.Settings) error {
		linked = set.OIDC.Subject != ""
		if err := change(set); err != nil {
			return err
		}
		if linked {
			set.SessionSecret = engine.RandomToken(32)
		}
		return nil
	})
	if err == nil && linked {
		setSession(w, r, s.Engine.Config.Get().SessionSecret, sessionCookie, "ui", http.SameSiteLaxMode)
	}
	return err
}

// discover reads the addresses of a provider, and its exact name: the tokens
// repeat it, and it may end with a slash.
func discover(ctx context.Context, issuer string) (*oidc.Provider, string, error) {
	ctx = oidc.ClientContext(ctx, oidcClient)
	p, err := oidc.NewProvider(ctx, issuer)
	other, mismatch := errors.AsType[*oidc.IssuerMismatchError](err)
	if mismatch && strings.TrimSuffix(other.Discovered, "/") == strings.TrimSuffix(issuer, "/") {
		issuer = other.Discovered
		p, err = oidc.NewProvider(ctx, issuer)
	}
	if err == nil && !strings.HasPrefix(p.Endpoint().AuthURL, "http") { // the browser opens it
		err = errors.New("no page to log in")
	}
	if failed, ok := errors.AsType[*url.Error](err); ok {
		return nil, "", fmt.Errorf("fournisseur injoignable : %w", failed.Err)
	}
	if mismatch && err != nil {
		return nil, "", fmt.Errorf("ce fournisseur s'annonce sous une autre adresse : %s", other.Discovered)
	}
	if err != nil {
		return nil, "", errors.New("aucun fournisseur OIDC à cette adresse")
	}
	return p, issuer, nil
}

// startOIDC gives the interface the address to open. The browser tells where to
// come back, as a proxy may hide it, and the provider only accepts known ones.
func (s *Server) startOIDC(w http.ResponseWriter, r *http.Request, redirect string, flow *oidcFlow) {
	if redirect = appURL(redirect); !strings.HasSuffix(redirect, oidcCallback) {
		fail(w, http.StatusBadRequest, "adresse de retour invalide")
		return
	}
	flow.config = oauth2.Config{
		ClientID: flow.settings.ClientID, ClientSecret: flow.settings.ClientSecret, Endpoint: flow.provider.Endpoint(),
		RedirectURL: redirect, Scopes: []string{oidc.ScopeOpenID, "profile"},
	}
	now := time.Now()
	state := engine.RandomToken(16)
	flow.nonce, flow.verifier, flow.until = engine.RandomToken(16), oauth2.GenerateVerifier(), now.Add(oidcLife)
	s.mu.Lock()
	oldest := ""
	for id, f := range s.flows {
		if now.After(f.until) {
			delete(s.flows, id)
		} else if oldest == "" || f.until.Before(s.flows[oldest].until) {
			oldest = id
		}
	}
	if len(s.flows) >= maxTracked {
		delete(s.flows, oldest)
	}
	s.flows[state] = flow
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name: oidcCookie, Value: state, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Expires: flow.until,
		Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
	})
	writeJSON(w, 200, map[string]any{"ok": true, "url": flow.config.AuthCodeURL(state, oidc.Nonce(flow.nonce), oauth2.S256ChallengeOption(flow.verifier))})
}

func (s *Server) finishOIDC(w http.ResponseWriter, r *http.Request) {
	problem, page := "expire", ""
	state := r.FormValue("state")
	if c, err := r.Cookie(oidcCookie); err == nil && same(c.Value, state) {
		http.SetCookie(w, &http.Cookie{Name: oidcCookie, Path: "/", MaxAge: -1})
		s.mu.Lock()
		flow := s.flows[state]
		delete(s.flows, state)
		s.mu.Unlock()
		if flow != nil && time.Now().Before(flow.until) {
			problem = s.answerOIDC(w, r, flow)
			if flow.link {
				page = "#/reglages/compte"
			}
		}
	}
	if problem != "" {
		problem = "?oidc=" + problem
	}
	// Relative, as a proxy may serve Conveyarr under a prefix.
	w.Header().Set("Location", "../../"+problem+page)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusFound)
}

// answerOIDC returns what went wrong, for the interface to explain.
func (s *Server) answerOIDC(w http.ResponseWriter, r *http.Request, flow *oidcFlow) string {
	if r.FormValue("error") == "access_denied" {
		return "annule"
	}
	token, name, err := flow.identity(r.Context(), r.FormValue("code"))
	if err != nil {
		slog.Warn("connexion OIDC refusée", "err", err)
		return "echec"
	}
	if flow.link {
		err := s.saveOIDC(w, r, func(set *engine.Settings) error {
			if set.OIDC != flow.saved || !hasSession(r, *set, sessionCookie, "ui") {
				return errOIDCOver
			}
			set.OIDC = flow.settings
			set.OIDC.Subject, set.OIDC.Name = token.Subject, name
			return nil
		})
		if errors.Is(err, errOIDCOver) {
			return "expire"
		} else if err != nil {
			slog.Warn("compte OIDC non lié", "err", err)
			return "echec"
		}
		slog.Info("compte OIDC lié")
		return ""
	}
	set := s.Engine.Config.Get()
	if set.OIDC != flow.saved || oidcHost(set) == "" {
		return "expire"
	}
	if !same(token.Subject, set.OIDC.Subject) {
		slog.Warn("connexion OIDC refusée : ce n’est pas le compte lié")
		return "compte"
	}
	s.mu.Lock()
	flow.attempt.n--
	s.mu.Unlock()
	setSession(w, r, set.SessionSecret, sessionCookie, "ui", http.SameSiteLaxMode)
	return ""
}

// identity trades the code for a token, and only trusts it once it is checked.
func (f *oidcFlow) identity(ctx context.Context, code string) (*oidc.IDToken, string, error) {
	ctx = oidc.ClientContext(ctx, oidcClient)
	access, err := f.config.Exchange(ctx, code, oauth2.VerifierOption(f.verifier))
	if refused, ok := errors.AsType[*oauth2.RetrieveError](err); ok {
		// Without the rest of the answer, which may hold anything.
		return nil, "", fmt.Errorf("code refusé par le fournisseur : HTTP %d %s", refused.Response.StatusCode, refused.ErrorCode)
	} else if err != nil {
		return nil, "", err
	}
	raw, _ := access.Extra("id_token").(string)
	token, err := f.provider.Verifier(&oidc.Config{ClientID: f.config.ClientID}).Verify(ctx, raw)
	if err != nil {
		return nil, "", err
	}
	if token.Subject == "" || !same(token.Nonce, f.nonce) {
		return nil, "", errors.New("jeton d’une autre demande")
	}
	var who struct {
		Username string `json:"preferred_username"`
		Name     string `json:"name"`
	}
	_ = token.Claims(&who) // only shown to the user
	return token, cmp.Or(who.Username, who.Name), nil
}
