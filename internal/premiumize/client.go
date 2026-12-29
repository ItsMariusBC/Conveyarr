// Package premiumize is a client for Premiumize cloud transfers.
// Reference: https://www.premiumize.me/api
package premiumize

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

// DefaultBase is the public API root.
const DefaultBase = "https://www.premiumize.me/api"

const name = "Premiumize"

// Client calls the API. It is safe for concurrent use.
type Client struct {
	base, key string
	http      *http.Client
	hashes    *sync.Map // transfer/list does not give the info hash
	*debrid.Blocks
}

// New returns a client without a key.
func New(base string) *Client {
	base = strings.TrimRight(cmp.Or(base, DefaultBase), "/")
	if !strings.HasSuffix(base, "/api") {
		base += "/api"
	}
	return &Client{
		base: base, hashes: new(sync.Map), Blocks: debrid.NewBlocks(),
		http: &http.Client{
			Timeout:       45 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (c *Client) ID() string       { return "premiumize" }
func (c *Client) Name() string     { return name }
func (c *Client) Endpoint() string { return c.base }

func (c *Client) WithKey(key string) debrid.Client {
	copy := *c
	copy.key = key
	return &copy
}

func (c *Client) ForAccount(key string) debrid.Client {
	return &Client{base: c.base, key: key, http: c.http, hashes: new(sync.Map), Blocks: debrid.NewBlocks()}
}

func failure(code string) *debrid.Error {
	return &debrid.Error{Service: name, Code: code, Message: debrid.French[code]}
}

// Never echo the free-form message: it may contain a private URL.
func apiError(status int, code string) *debrid.Error {
	switch {
	case status == http.StatusTooManyRequests:
		return failure("floodDetected")
	case status == http.StatusUnauthorized:
		return failure("badToken")
	case status == http.StatusForbidden:
		return failure("access_denied")
	case status >= 500:
		return failure("internalError")
	}
	switch code {
	case "authentication_failed":
		return failure("badToken")
	case "permission_denied":
		return failure("access_denied")
	case "rate_limit_reached":
		return failure("floodDetected")
	case "account_limit_reached", "service_limit_reached":
		return &debrid.Error{Service: name, Code: "maxData", Message: "limite d’utilisation du compte atteinte"}
	case "invalid_request":
		return failure("badArguments")
	case "not_found":
		return failure("badId")
	case "service_unsupported", "permanent_error":
		return failure("notAddTorrent")
	}
	return failure("internalError")
}

func (c *Client) do(ctx context.Context, path string, body io.Reader, contentType string, out any) error {
	if c.key == "" {
		return failure("badToken")
	}
	if until := c.Until("api"); time.Now().Before(until) {
		e := failure("floodDetected")
		e.RetryAt = until
		return e
	}
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/"+path, body)
	if err != nil {
		return errors.New("requête Premiumize invalide")
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("User-Agent", "Conveyarr")
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	res, raw, err := debrid.Send(c.http, name, req)
	if err != nil {
		return err
	}
	var env struct{ Status, Code, Message string }
	if json.Unmarshal(raw, &env) != nil || res.StatusCode/100 != 2 || env.Status != "success" {
		// Older responses to a duplicate have only this message, without an ID.
		if path == "transfer/create" && res.StatusCode == http.StatusOK && env.Status == "error" && strings.TrimSuffix(env.Message, ".") == "You already added this job" {
			return &debrid.Error{Service: name, Code: "alreadyAdded", Message: "ce torrent est déjà sur ton compte, mais son identifiant n’a pas pu être confirmé"}
		}
		e := apiError(res.StatusCode, env.Code)
		e.Status = res.StatusCode
		if e.Code == "floodDetected" {
			e.RetryAt = c.Block("api", debrid.RetryAfter(res.Header.Get("Retry-After"), time.Minute))
		}
		return e
	}
	if out != nil && json.Unmarshal(raw, out) != nil {
		return failure("internalError")
	}
	return nil
}

func (c *Client) post(ctx context.Context, path string, form url.Values, out any) error {
	return c.do(ctx, path, strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", out)
}

type account struct {
	ID    json.Number `json:"customer_id"`
	Until int64       `json:"premium_until"`
	Used  *float64    `json:"limit_used"`
}

func (c *Client) Account(ctx context.Context) (debrid.Account, error) {
	var a account
	if err := c.do(ctx, "account/info", nil, "", &a); err != nil {
		return debrid.Account{}, err
	}
	if a.ID == "" {
		return debrid.Account{}, errors.New("compte Premiumize sans identifiant")
	}
	user := debrid.Account{ID: a.ID.String(), Username: a.ID.String(), PremiumLeft: max(0, a.Until-time.Now().Unix())}
	if user.PremiumLeft > 0 {
		user.AccountType = 1
	}
	return user, nil
}

func (c *Client) Limits(ctx context.Context) (map[string]debrid.Limit, error) {
	var a account
	if err := c.do(ctx, "account/info", nil, "", &a); err != nil || a.Used == nil {
		return nil, err
	}
	return map[string]debrid.Limit{"usagePercent": {Current: *a.Used * 100, Value: 100}}, nil
}

// Cached checks magnets in batches. The only correspondence is their order.
func (c *Client) Cached(ctx context.Context, hashes []string) (map[string]bool, error) {
	out := make(map[string]bool, len(hashes))
	var keys []string
	for _, h := range hashes {
		if h, err := torrent.NormalizeHash(h); err == nil {
			keys = append(keys, h)
		}
	}
	for group := range slices.Chunk(keys, 100) {
		form := url.Values{}
		for _, h := range group {
			xt := "urn:btih:"
			if len(h) == 64 {
				xt = "urn:btmh:1220"
			}
			form.Add("items[]", "magnet:?xt="+xt+h)
		}
		var result struct{ Response []*bool }
		if err := c.post(ctx, "cache/check", form, &result); err != nil {
			return out, err
		}
		if len(result.Response) != len(group) {
			return out, errors.New("réponse du cache Premiumize incomplète")
		}
		for i, hit := range result.Response {
			if hit != nil {
				out[group[i]] = *hit
			}
		}
	}
	return out, nil
}

// RememberHash restores the association saved with a transfer or a removal.
func (c *Client) RememberHash(id, hash string) {
	c.hashes.Store(id, strings.ToLower(hash))
}

func (c *Client) Add(ctx context.Context, r debrid.Request) (debrid.Torrent, error) {
	if r.CachedOnly {
		hits, err := c.Cached(ctx, []string{r.Hash})
		if err != nil {
			return debrid.Torrent{}, err
		}
		hit, known := hits[strings.ToLower(r.Hash)]
		if !known {
			return debrid.Torrent{}, errors.New("réponse du cache Premiumize incomplète")
		}
		if !hit {
			return debrid.Torrent{}, &debrid.Error{Service: name, Code: "notAddTorrent", Message: "le torrent n’est pas dans le cache"}
		}
	}
	var added struct{ ID, Name string }
	var err error
	if len(r.File) == 0 {
		err = c.post(ctx, "transfer/create", url.Values{"src": {r.Magnet}}, &added)
	} else {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		part, partErr := w.CreateFormFile("src", r.Name+".torrent")
		if partErr != nil {
			return debrid.Torrent{}, partErr
		}
		part.Write(r.File)
		w.Close()
		err = c.do(ctx, "transfer/create", &buf, w.FormDataContentType(), &added)
	}
	switch debrid.Code(err) {
	case "alreadyAdded":
		if t := c.existing(ctx, r.Hash); t.ID != "" {
			return t, nil
		}
	case "badArguments", "badId":
		return debrid.Torrent{}, failure("notAddTorrent")
	}
	if err != nil {
		return debrid.Torrent{}, err
	}
	if added.ID == "" {
		return debrid.Torrent{}, errors.New("ajout Premiumize sans identifiant")
	}
	c.RememberHash(added.ID, r.Hash)
	// Once accepted, keep the ID even if the first poll fails.
	if list, _ := c.List(ctx, []string{added.ID}); list[added.ID].ID != "" {
		return list[added.ID], nil
	}
	return debrid.Torrent{ID: added.ID, Name: added.Name, Hash: r.Hash, Status: debrid.StatusQueued}, nil
}

// Only a single matching hash identifies the transfer. Legacy src may still
// contain a magnet. Never follow the authenticated proxy or match by name.
func (c *Client) existing(ctx context.Context, hash string) debrid.Torrent {
	rows, err := c.transfers(ctx)
	if err != nil || hash == "" {
		return debrid.Torrent{}
	}
	var match transfer
	for _, row := range rows {
		if meta, err := torrent.ParseMagnet(row.Src); err == nil {
			if row.hash != "" && row.hash != meta.Hash {
				continue
			}
			row.hash = meta.Hash
		}
		if !strings.EqualFold(row.hash, hash) {
			continue
		}
		if match.ID != "" {
			return debrid.Torrent{}
		}
		match = row
	}
	if match.ID == "" {
		return debrid.Torrent{}
	}
	c.RememberHash(match.ID, match.hash)
	t := match.torrent()
	t.Existing = true
	if t.Percent == 100 {
		_ = c.files(ctx, match, &t)
	}
	return t
}

// Remove deletes only the transfer record, never the user's cloud folders.
func (c *Client) Remove(ctx context.Context, ids ...string) ([]string, error) {
	var gone []string
	var missing error
	for _, id := range ids {
		err := c.post(ctx, "transfer/delete", url.Values{"id": {id}}, nil)
		if debrid.Code(err) == "badId" {
			missing = err
		} else if err != nil {
			return gone, err
		} else {
			gone = append(gone, id)
		}
		c.hashes.Delete(id)
	}
	return gone, missing
}

func (c *Client) Actions() []string                               { return []string{} }
func (c *Client) Do(context.Context, string, string) error        { return debrid.ErrUnsupported }
func (c *Client) Edit(context.Context, string, debrid.Edit) error { return debrid.ErrUnsupported }
func (c *Client) Choose(context.Context, string, []string) error  { return debrid.ErrUnsupported }
func (c *Client) Export(context.Context, string) ([]byte, error)  { return nil, debrid.ErrUnsupported }
func (c *Client) Stats(context.Context) (debrid.Stats, error) {
	return debrid.Stats{}, debrid.ErrUnsupported
}
