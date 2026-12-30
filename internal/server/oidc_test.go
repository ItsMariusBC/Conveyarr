package server_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/coreos/go-oidc/v3/oidc/oidctest"

	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

// identities is a provider that signs its visitors in at once, as subject.
type identities struct {
	*httptest.Server
	issuer  string
	subject string
	secret  string         // the last one received
	change  map[string]any // claims to replace in the next tokens
	forged  bool           // signs with a key that it does not publish
	asked   url.Values     // the last authorization request
}

func newIdentities(t *testing.T, suffix string) *identities {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &identities{subject: "user-1"}
	known := &oidctest.Server{PublicKeys: []oidctest.PublicKey{{PublicKey: key.Public(), KeyID: "k", Algorithm: oidc.RS256}}}
	mux := http.NewServeMux()
	mux.Handle("/", known)
	mux.HandleFunc("GET "+suffix+"/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"issuer": p.issuer, "authorization_endpoint": p.URL + "/authorize", "token_endpoint": p.URL + "/token", "jwks_uri": p.URL + "/keys",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		p.asked = r.URL.Query()
		back := url.Values{"state": {p.asked.Get("state")}, "code": {"code"}}
		if p.subject == "" {
			back = url.Values{"state": {p.asked.Get("state")}, "error": {"access_denied"}}
		}
		http.Redirect(w, r, p.asked.Get("redirect_uri")+"?"+back.Encode(), http.StatusFound)
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		id, secret, _ := r.BasicAuth()
		p.secret = secret
		sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		if id != "conveyarr" || r.FormValue("code") != "code" || r.FormValue("redirect_uri") != p.asked.Get("redirect_uri") ||
			p.asked.Get("code_challenge_method") != "S256" || base64.RawURLEncoding.EncodeToString(sum[:]) != p.asked.Get("code_challenge") {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		claims := map[string]any{
			"iss": p.issuer, "aud": "conveyarr", "sub": p.subject, "nonce": p.asked.Get("nonce"), "preferred_username": "marie",
			"iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(),
		}
		maps.Copy(claims, p.change)
		raw, _ := json.Marshal(claims)
		var signer crypto.Signer = key
		if p.forged {
			signer = other
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"access_token": "a", "token_type": "Bearer", "id_token": oidctest.SignIDToken(signer.(*rsa.PrivateKey), "k", oidc.RS256, string(raw))})
	})
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)
	known.SetIssuer(p.URL)
	p.issuer = p.URL + suffix
	return p
}

func oidcRig(t *testing.T) (*rig, *identities, *http.Client) {
	t.Helper()
	r, p, c := newRigWithoutAria(t), newIdentities(t, ""), client()
	code, body := r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	r.want("setup", code, body, 200, "")
	return r, p, c
}

func (r *rig) callback() string { return r.url + "/api/oidc/callback" }

// follow opens the address that the interface gets, and returns the page where
// the browser ends up.
func (r *rig) follow(c *http.Client, body string) string {
	r.Helper()
	var out struct{ URL string }
	if json.Unmarshal([]byte(body), &out); out.URL == "" {
		r.Fatalf("no address in %s", body)
	}
	res, err := c.Get(out.URL)
	if err != nil {
		r.Fatal(err)
	}
	res.Body.Close()
	return strings.TrimPrefix(res.Request.URL.String(), r.url)
}

func (r *rig) link(c *http.Client, p *identities) string {
	r.Helper()
	code, body := r.api(c, "PUT", "/oidc", map[string]string{"issuer": p.issuer, "clientID": "conveyarr", "clientSecret": "oidc-secret", "password": "long enough", "redirect": r.callback()})
	r.want("provider", code, body, 200, "url")
	return r.follow(c, body)
}

func (r *rig) signIn(c *http.Client) string {
	r.Helper()
	code, body := r.api(c, "POST", "/oidc/login", map[string]string{"redirect": r.callback()})
	r.want("sign in", code, body, 200, "url")
	return r.follow(c, body)
}

func (r *rig) wantSession(what string, c *http.Client, want int) {
	r.Helper()
	code, body := r.api(c, "GET", "/state", nil)
	r.want(what, code, body, want, "")
}

func TestOIDC(t *testing.T) {
	r, p, owner := oidcRig(t)
	code, body := r.api(client(), "POST", "/oidc/login", map[string]string{"redirect": r.callback()})
	r.want("before any provider", code, body, 400, "OIDC")
	code, body = r.api(client(), "PUT", "/oidc", map[string]string{"issuer": p.issuer, "clientID": "conveyarr", "redirect": r.callback()})
	r.want("provider chosen by a stranger", code, body, 401, "")

	if page := r.link(owner, p); page != "/#/reglages/compte" {
		t.Fatal("after the link:", page)
	}
	if p.secret != "oidc-secret" || p.asked.Get("scope") != "openid profile" {
		t.Fatal("request to the provider", p.secret, p.asked)
	}
	code, body = r.api(owner, "GET", "/settings", nil)
	r.want("linked account", code, body, 200, `"linked":true,"name":"marie"`)
	if strings.Contains(body, "oidc-secret") || strings.Contains(body, "user-1") {
		t.Fatal("secret shown:", body)
	}

	visitor := client()
	code, body = r.api(visitor, "GET", "/me", nil)
	r.want("login page", code, body, 200, `"oidc":"127.0.0.1"`)
	if page := r.signIn(visitor); page != "/" {
		t.Fatal("after the login:", page)
	}
	r.wantSession("linked account", visitor, 200)

	p.subject = "user-2" // another account of the same provider
	stranger := client()
	if page := r.signIn(stranger); page != "/?oidc=compte" {
		t.Fatal("other account:", page)
	}
	r.wantSession("other account", stranger, 401)

	code, body = r.api(owner, "DELETE", "/oidc", nil)
	r.want("removal", code, body, 200, "")
	r.wantSession("owner after the removal", owner, 200)
	r.wantSession("other devices after the removal", visitor, 401)
	code, body = r.api(client(), "GET", "/me", nil)
	r.want("login page after the removal", code, body, 200, `"oidc":""`)
	code, body = r.api(client(), "POST", "/login", map[string]string{"username": "me", "password": "long enough"})
	r.want("password", code, body, 200, "")
}

func TestOIDCRefusesWhatTheProviderDidNotSign(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(p *identities)
		page    string
	}{
		"other key":      {func(p *identities) { p.forged = true }, "/?oidc=echec"},
		"other audience": {func(p *identities) { p.change = map[string]any{"aud": "another-app"} }, "/?oidc=echec"},
		"other issuer":   {func(p *identities) { p.change = map[string]any{"iss": "https://example.org"} }, "/?oidc=echec"},
		"other nonce":    {func(p *identities) { p.change = map[string]any{"nonce": "replayed"} }, "/?oidc=echec"},
		"expired":        {func(p *identities) { p.change = map[string]any{"exp": 1} }, "/?oidc=echec"},
		"no subject":     {func(p *identities) { p.change = map[string]any{"sub": ""} }, "/?oidc=echec"},
		"cancelled":      {func(p *identities) { p.subject = "" }, "/?oidc=annule"},
	} {
		t.Run(name, func(t *testing.T) {
			r, p, owner := oidcRig(t)
			r.link(owner, p)
			tc.prepare(p)
			c := client()
			if page := r.signIn(c); page != tc.page {
				t.Error("page:", page)
			}
			r.wantSession("session", c, 401)
		})
	}
}

// The answer of the provider only counts in the browser that asked for it.
func TestOIDCBelongsToOneBrowser(t *testing.T) {
	r, p, owner := oidcRig(t)
	r.link(owner, p)
	stay := func(c *http.Client) *http.Client {
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return c
	}
	ask := func(c *http.Client, method, path string, in map[string]string) string {
		_, body := r.api(c, method, path, in)
		var out struct{ URL string }
		json.Unmarshal([]byte(body), &out)
		res, err := c.Get(out.URL)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.Header.Get("Location")
	}
	answer := func(c *http.Client, address string) string {
		res, err := c.Get(address)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.Header.Get("Location")
	}
	login := map[string]string{"redirect": r.callback()}

	first, second := stay(client()), stay(client())
	address := ask(first, "POST", "/oidc/login", login)
	if page := answer(second, address); page != "../../?oidc=expire" {
		t.Error("without a request:", page)
	}
	ask(second, "POST", "/oidc/login", login)
	if page := answer(second, address); page != "../../?oidc=expire" {
		t.Error("with another request:", page)
	}
	r.wantSession("other browser", second, 401)

	// A request to sign in must not link the account of someone else.
	p.subject = "user-2"
	if page := answer(owner, ask(stay(owner), "POST", "/oidc/login", login)); page != "../../?oidc=compte" {
		t.Error("login of another account:", page)
	}
	// Nor can a link end once its session is over.
	settings := map[string]string{"issuer": p.issuer, "clientID": "conveyarr", "password": "long enough", "redirect": r.callback()}
	address = ask(owner, "PUT", "/oidc", settings)
	r.api(owner, "POST", "/logout", nil)
	if page := answer(owner, address); page != "../../?oidc=expire#/reglages/compte" {
		t.Error("link without a session:", page)
	}
	if o := r.eng.Config.Get().OIDC; o.Subject != "user-1" {
		t.Error("linked to", o.Subject)
	}
}

func TestOIDCSettings(t *testing.T) {
	r, p, c := oidcRig(t)
	put := func(in map[string]string) (int, string) {
		body := map[string]string{"issuer": p.issuer, "clientID": "conveyarr", "password": "long enough", "redirect": r.callback()}
		maps.Copy(body, in)
		return r.api(c, "PUT", "/oidc", body)
	}
	for what, tc := range map[string]struct {
		in   map[string]string
		want string
	}{
		"no address":     {map[string]string{"issuer": ""}, "adresse"},
		"file address":   {map[string]string{"issuer": "file:///etc/passwd"}, "adresse"},
		"no client":      {map[string]string{"clientID": " "}, "identifiant"},
		"wrong password": {map[string]string{"password": "nope"}, "mot de passe"},
		"other callback": {map[string]string{"redirect": "https://example.org/"}, "retour"},
		"no provider":    {map[string]string{"issuer": r.url}, "fournisseur"},
	} {
		code, body := put(tc.in)
		r.want(what, code, body, 400, tc.want)
	}

	r.link(c, p)
	visitor := client()
	r.signIn(visitor)
	linked := r.eng.Config.Get().OIDC
	p.subject = "" // cancels: the first link must survive
	code, body := put(map[string]string{"clientSecret": "typo"})
	r.want("cancelled change", code, body, 200, "url")
	if page := r.follow(c, body); page != "/?oidc=annule#/reglages/compte" {
		t.Error("cancelled change:", page)
	}
	if got := r.eng.Config.Get().OIDC; got != linked {
		t.Error("cancelled change:", got)
	}
	r.wantSession("other devices after a cancelled change", visitor, 200)

	p.subject = "user-2"
	code, body = put(nil) // the saved secret stays with its provider
	r.want("same provider", code, body, 200, "url")
	if page := r.follow(c, body); page != "/#/reglages/compte" {
		t.Error("same provider:", page)
	}
	r.wantSession("owner after a change", c, 200)
	r.wantSession("other devices after a change", visitor, 401)
	if got := r.eng.Config.Get().OIDC; got.ClientSecret != "oidc-secret" || got.Subject != "user-2" {
		t.Error("same provider:", got)
	}
	// As pasted from a provider whose issuer ends with a slash.
	slash := newIdentities(t, "/application/o/conveyarr")
	slash.issuer += "/"
	code, body = put(map[string]string{"issuer": strings.TrimSuffix(slash.issuer, "/") + "/.well-known/openid-configuration"})
	r.want("other provider", code, body, 200, "url")
	r.follow(c, body)
	if got := r.eng.Config.Get().OIDC; got.ClientSecret != "" || got.Issuer != slash.issuer {
		t.Error("other provider:", got)
	}
}

// A stranger does not learn the network of the provider, only the journal does.
func TestOIDCProviderDown(t *testing.T) {
	r, p, owner := oidcRig(t)
	r.link(owner, p)
	p.Close()
	code, body := r.api(client(), "POST", "/oidc/login", map[string]string{"redirect": r.callback()})
	r.want("provider down", code, body, 502, "injoignable")
	if strings.Contains(body, "127.0.0.1") || strings.Contains(body, "refused") {
		t.Error("details shown:", body)
	}
}

func TestOIDCNeedsAnAccount(t *testing.T) {
	r, p, owner := oidcRig(t)
	r.link(owner, p)
	r.eng.Config.Update(func(set *engine.Settings) error { set.PasswordHash = ""; return nil })
	code, body := r.api(client(), "POST", "/oidc/login", map[string]string{"redirect": r.callback()})
	r.want("login before the setup", code, body, 400, "OIDC")
}

func TestOIDCAttemptsAreLimited(t *testing.T) {
	r, p, owner := oidcRig(t)
	r.link(owner, p)
	p.subject = "user-2"
	c := client()
	for range 10 {
		r.signIn(c)
	}
	code, body := r.api(c, "POST", "/oidc/login", map[string]string{"redirect": r.callback()})
	r.want("eleventh attempt", code, body, 429, "5 minutes")
}
