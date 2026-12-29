// Package realdebrid implements the torrent API at https://api.real-debrid.com.
package realdebrid

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

const (
	DefaultBase = "https://api.real-debrid.com"
	name        = "Real-Debrid"
)

// All endpoints count towards the same 250 requests per minute, even on 429.
type quota struct {
	*debrid.Blocks
	mu   sync.Mutex
	next time.Time
}

func (q *quota) wait(ctx context.Context) error {
	for {
		if until := q.Until("api"); time.Now().Before(until) {
			return &debrid.Error{Service: name, Code: "floodDetected", Message: debrid.French["floodDetected"], RetryAt: until}
		}
		q.mu.Lock()
		delay := time.Until(q.next)
		if delay <= 0 {
			q.next = time.Now().Add(time.Minute / 250)
		}
		q.mu.Unlock()
		if delay <= 0 {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

// Client is one account, including its rate limit across key changes.
type Client struct {
	base, key string
	http      *http.Client
	*quota
}

func New(base string) *Client {
	base = strings.TrimRight(cmp.Or(base, DefaultBase), "/")
	return &Client{
		base: strings.TrimSuffix(base, "/rest/1.0"),
		http: &http.Client{
			Timeout:       45 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		quota: &quota{Blocks: debrid.NewBlocks()},
	}
}

func (c *Client) ID() string       { return "realdebrid" }
func (c *Client) Name() string     { return name }
func (c *Client) Endpoint() string { return c.base }

func (c *Client) WithKey(key string) debrid.Client {
	copy := *c
	copy.key = key
	return &copy
}

func (c *Client) ForAccount(key string) debrid.Client {
	return &Client{base: c.base, key: key, http: c.http, quota: &quota{Blocks: debrid.NewBlocks()}}
}

var codes = map[int]string{
	1: "badArguments", 2: "badArguments", 5: "floodDetected", 7: "badId", 8: "badToken", 9: "access_denied",
	10: "access_denied", 11: "access_denied", 14: "access_denied", 15: "unverifiedEmail", 18: "maxData", 20: "access_denied",
	21: "maxTransfer", 22: "access_denied", 23: "maxData", 24: "badId", 26: "torrentTooBig", 27: "notAddTorrent", 28: "notAddTorrent",
	29: "torrentTooBig", 30: "badTorrentFile", 31: "alreadyDone", 33: "alreadyActive", 34: "floodDetected", 35: "infringingFile", 36: "maxData",
}

var french = map[int]string{
	14: "ton compte est bloqué", 20: "un abonnement premium est nécessaire", 22: "adresse IP refusée, utilise ton compte depuis une seule adresse IP à la fois",
	24: "ce fichier n'est plus disponible", 31: "les fichiers ont déjà été choisis", 33: "ce torrent est déjà actif", 35: "ce fichier est bloqué pour des raisons légales, essaie une autre version",
}

func failure(code, message string) *debrid.Error {
	return &debrid.Error{Service: name, Code: code, Message: cmp.Or(message, debrid.French[code])}
}

// Never echo the body or a URL: either can contain credentials.
func (c *Client) do(ctx context.Context, method, path string, body io.Reader, out any) (http.Header, error) {
	if c.key == "" {
		return nil, failure("badToken", "clé API Real-Debrid non configurée")
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/rest/1.0/"+path, body)
	if err != nil {
		return nil, errors.New("requête Real-Debrid invalide")
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Conveyarr")
	switch method {
	case "POST":
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	case "PUT":
		req.Header.Set("Content-Type", "application/x-bittorrent")
	}
	if err = c.wait(ctx); err != nil {
		return nil, err
	}
	res, raw, err := debrid.Send(c.http, name, req)
	if err != nil {
		return nil, err
	}
	status := res.StatusCode
	if status == 204 && (out == nil || strings.HasPrefix(path, "torrents?")) {
		return res.Header, nil
	}
	if (status == 200 || status == 201) && out != nil && string(raw) != "null" && json.Unmarshal(raw, out) == nil {
		return res.Header, nil
	}
	var api struct {
		Code int `json:"error_code"`
	}
	json.Unmarshal(raw, &api)
	code := codes[api.Code]
	switch {
	case status == 429:
		code = "floodDetected"
	case status == 451:
		api.Code, code = 35, "infringingFile"
	case status == 509:
		code = "maxTransfer"
	case status >= 500:
		code = "internalError"
	case code == "":
		code = map[int]string{401: "badToken", 403: "access_denied", 404: "badId", 202: "alreadyDone"}[status]
	}
	e := failure(cmp.Or(code, "internalError"), french[api.Code])
	e.Status = status
	if e.Code == "floodDetected" {
		e.RetryAt = c.Block("api", debrid.RetryAfter(res.Header.Get("Retry-After"), time.Minute))
	}
	return nil, e
}

func (c *Client) Account(ctx context.Context) (debrid.Account, error) {
	var u struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
		Type     string `json:"type"`
		Premium  int64  `json:"premium"`
	}
	if _, err := c.do(ctx, "GET", "user", nil, &u); err != nil {
		return debrid.Account{}, err
	}
	if u.ID == 0 {
		return debrid.Account{}, errors.New("compte Real-Debrid sans identifiant")
	}
	a := debrid.Account{ID: strconv.FormatInt(u.ID, 10), Username: u.Username, PremiumLeft: u.Premium}
	if u.Type == "premium" {
		a.AccountType = 1
	}
	return a, nil
}

func (c *Client) Limits(ctx context.Context) (map[string]debrid.Limit, error) {
	var count struct {
		Active float64 `json:"nb"`
		Limit  float64 `json:"limit"`
	}
	if _, err := c.do(ctx, "GET", "torrents/activeCount", nil, &count); err != nil {
		return nil, err
	}
	return map[string]debrid.Limit{"activeTransferCount": {Current: count.Active, Value: count.Limit}}, nil
}

func (c *Client) Link(ctx context.Context, link string) (string, error) {
	var d struct {
		Download string `json:"download"`
	}
	form := url.Values{"link": {link}}
	if _, err := c.do(ctx, "POST", "unrestrict/link", strings.NewReader(form.Encode()), &d); err != nil {
		return "", err
	}
	u, err := url.Parse(d.Download)
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" || strings.Contains(d.Download, c.key) {
		return "", errors.New("lien Real-Debrid invalide")
	}
	return d.Download, nil
}

func (c *Client) Remove(ctx context.Context, ids ...string) ([]string, error) {
	var gone []string
	var missing error
	for _, id := range ids {
		_, err := c.do(ctx, "DELETE", "torrents/delete/"+url.PathEscape(id), nil, nil)
		if debrid.Code(err) == "badId" {
			missing = err
			continue
		}
		if err != nil {
			return gone, err
		}
		gone = append(gone, id)
	}
	return gone, missing
}

func (c *Client) Actions() []string                               { return []string{debrid.ActionChoose} }
func (c *Client) Do(context.Context, string, string) error        { return debrid.ErrUnsupported }
func (c *Client) Edit(context.Context, string, debrid.Edit) error { return debrid.ErrUnsupported }
func (c *Client) Export(context.Context, string) ([]byte, error)  { return nil, debrid.ErrUnsupported }
func (c *Client) Zip(context.Context, string) (string, error)     { return "", debrid.ErrUnsupported }
func (c *Client) Stats(context.Context) (debrid.Stats, error) {
	return debrid.Stats{}, debrid.ErrUnsupported
}
