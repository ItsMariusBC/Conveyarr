// Package alldebrid implements the v4 and v4.1 API at https://docs.alldebrid.com.
package alldebrid

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

// DefaultBase is the public API root.
const DefaultBase = "https://api.alldebrid.com"

const name = "AllDebrid"

var codes = map[string]string{
	"AUTH_BAD_APIKEY": "badToken", "AUTH_MISSING_APIKEY": "badToken",
	"AUTH_BLOCKED": "access_denied", "AUTH_USER_BANNED": "access_denied", "ACCOUNT_INVALID": "access_denied",
	"MAGNET_MUST_BE_PREMIUM": "access_denied", "MUST_BE_PREMIUM": "access_denied",
	"NO_SERVER": "access_denied", "MAGNET_NO_SERVER": "access_denied",
	"MAGNET_INVALID_URI": "badTorrentFile", "MAGNET_INVALID_FILE": "badTorrentFile", "MAGNET_NO_URI": "badArguments",
	"MAGNET_TOO_MANY_ACTIVE": "maxTransfer", "MAGNET_TOO_MANY": "maxTorrent",
	"MAGNET_TOO_LARGE": "torrentTooBig", "MAGNET_MAGNET_TOO_BIG": "torrentTooBig",
	"MAGNET_INVALID_ID": "badId", "DELAYED_INVALID_ID": "badId", "LINK_DOWN": "badId", "BAD_LINK": "badId",
	"LINK_HOST_LIMIT_REACHED": "maxData", "FREE_TRIAL_LIMIT_REACHED": "maxData",
	"LINK_TOO_MANY_DOWNLOADS": "maxTransfer",
}

var french = map[string]string{
	"AUTH_BLOCKED":           "confirme la connexion depuis cette adresse IP sur ton compte",
	"AUTH_USER_BANNED":       "ton compte est suspendu",
	"MAGNET_MUST_BE_PREMIUM": "un abonnement premium est nécessaire pour les torrents",
	"MAGNET_NO_SERVER":       "cette adresse IP n'est pas autorisée à ajouter des torrents",
	"MAGNET_INVALID_URI":     "magnet invalide",
	"MAGNET_TOO_MANY":        "ton compte contient trop de torrents",
	"MAINTENANCE":            "maintenance en cours, réessaie plus tard",
}

type problem struct {
	Code string `json:"code"`
}

// Never echo the service's messages: they can contain the submitted link.
func (p problem) err() *debrid.Error {
	code := cmp.Or(codes[p.Code], "internalError")
	return &debrid.Error{Service: name, Code: code, Message: cmp.Or(french[p.Code], debrid.French[code])}
}

// Client shares the request budget and pending links across changes of key.
type Client struct {
	base, key string
	http      *http.Client
	*debrid.Blocks
	account *account
}

type account struct {
	mu      sync.Mutex
	calls   [600]time.Time
	next    int
	delayed sync.Map // file link to delayed ID
}

// New returns a client without a key.
func New(base string) *Client {
	return &Client{
		base: strings.TrimRight(cmp.Or(base, DefaultBase), "/"),
		http: &http.Client{
			Timeout:       45 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		Blocks:  debrid.NewBlocks(),
		account: &account{},
	}
}

func (c *Client) ID() string       { return "alldebrid" }
func (c *Client) Name() string     { return name }
func (c *Client) Endpoint() string { return c.base }

func (c *Client) WithKey(key string) debrid.Client {
	copy := *c
	copy.key = key
	return &copy
}

func (c *Client) ForAccount(key string) debrid.Client {
	return &Client{base: c.base, key: key, http: c.http, Blocks: debrid.NewBlocks(), account: &account{}}
}

// The two sliding windows cover the whole API, including link requests.
func (c *Client) wait(ctx context.Context) error {
	a := c.account
	for {
		if until := c.Until("api"); time.Now().Before(until) {
			return &debrid.Error{Service: name, Code: "floodDetected", Message: debrid.French["floodDetected"], RetryAt: until}
		}
		a.mu.Lock()
		now := time.Now()
		last := (a.next + len(a.calls) - 12) % len(a.calls)
		delay := max(a.calls[last].Add(time.Second).Sub(now), a.calls[a.next].Add(time.Minute).Sub(now))
		if delay <= 0 {
			a.calls[a.next] = now
			a.next = (a.next + 1) % len(a.calls)
			a.mu.Unlock()
			return nil
		}
		a.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

func (c *Client) post(ctx context.Context, path string, form url.Values, out any) error {
	return c.do(ctx, path, strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", out)
}

func (c *Client) do(ctx context.Context, path string, body io.Reader, ctype string, out any) error {
	if c.key == "" {
		return problem{"AUTH_MISSING_APIKEY"}.err()
	}
	method := "POST"
	if body == nil {
		method = "GET"
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path+"?agent=Conveyarr", body)
	if err != nil {
		return errors.New("requête AllDebrid invalide")
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("User-Agent", "Conveyarr")
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if err := c.wait(ctx); err != nil {
		return err
	}
	res, raw, err := debrid.Send(c.http, name, req)
	if err != nil {
		return err
	}
	var env struct {
		Status string          `json:"status"`
		Error  problem         `json:"error"`
		Data   json.RawMessage `json:"data"`
	}
	valid := json.Unmarshal(raw, &env) == nil
	hasData := len(env.Data) > 0 && string(env.Data) != "null"
	if valid && res.StatusCode/100 == 2 && env.Status == "success" && env.Error.Code == "" && hasData && (out == nil || json.Unmarshal(env.Data, out) == nil) {
		return nil
	}
	e := env.Error.err()
	switch {
	case res.StatusCode == 429 && codes[env.Error.Code] == "" || res.StatusCode == 503 && env.Error.Code == "":
		e.Code, e.Message = "floodDetected", debrid.French["floodDetected"]
		e.RetryAt = c.Block("api", debrid.RetryAfter(res.Header.Get("Retry-After"), time.Minute))
	case res.StatusCode >= 500 && env.Error.Code != "MAINTENANCE":
		e = problem{}.err()
	case res.StatusCode == 401 && env.Error.Code == "":
		e = problem{"AUTH_BAD_APIKEY"}.err()
	}
	e.Status = res.StatusCode
	return e
}

func (c *Client) Account(ctx context.Context) (debrid.Account, error) {
	var data struct {
		User struct {
			Username string `json:"username"`
			Premium  bool   `json:"isPremium"`
			Until    int64  `json:"premiumUntil"`
		} `json:"user"`
	}
	if err := c.do(ctx, "/v4/user", nil, "", &data); err != nil {
		return debrid.Account{}, err
	}
	u := data.User
	if u.Username == "" {
		return debrid.Account{}, errors.New("compte AllDebrid sans identifiant")
	}
	a := debrid.Account{Username: u.Username}
	if u.Premium {
		a.AccountType = 1
		a.PremiumLeft = max(0, u.Until-time.Now().Unix())
	}
	return a, nil
}

// Limits checks access to the magnets. There are no daily torrent counters.
func (c *Client) Limits(ctx context.Context) (map[string]debrid.Limit, error) {
	_, err := c.Torrents(ctx)
	return nil, err
}

func (c *Client) Actions() []string                               { return []string{} }
func (c *Client) Do(context.Context, string, string) error        { return debrid.ErrUnsupported }
func (c *Client) Edit(context.Context, string, debrid.Edit) error { return debrid.ErrUnsupported }
func (c *Client) Choose(context.Context, string, []string) error  { return debrid.ErrUnsupported }
func (c *Client) Export(context.Context, string) ([]byte, error)  { return nil, debrid.ErrUnsupported }
func (c *Client) Zip(context.Context, string) (string, error)     { return "", debrid.ErrUnsupported }
func (c *Client) Stats(context.Context) (debrid.Stats, error) {
	return debrid.Stats{}, debrid.ErrUnsupported
}
