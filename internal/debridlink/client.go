// Package debridlink is a client for the Debrid-Link API v2 seedbox.
// Reference: https://debrid-link.com/api_doc/v2/introduction
package debridlink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

// DefaultBase is the public API root.
const DefaultBase = "https://debrid-link.com/api/v2"

const name = "Debrid-Link"

func failure(code, message string) *debrid.Error {
	return &debrid.Error{Service: name, Code: code, Message: message}
}

// Client calls the API. It is safe for concurrent use.
type Client struct {
	web  bool
	Base string
	Key  func() string
	HTTP *http.Client
	*debrid.Blocks
}

// New returns a client that reads its key on every call.
func New(base string, key func() string) *Client {
	if base == "" {
		base = DefaultBase
	}
	return &Client{
		Base:   strings.TrimRight(base, "/"),
		Key:    key,
		HTTP:   &http.Client{Timeout: 45 * time.Second},
		Blocks: debrid.NewBlocks(),
	}
}

// ID implements debrid.Client.
func (c *Client) ID() string { return "debridlink" }

// Name implements debrid.Client.
func (c *Client) Name() string { return name }

// Endpoint implements debrid.Client.
func (c *Client) Endpoint() string { return c.Base }

// WithKey pins all calls to one key, keeping the same account's rate limits.
func (c *Client) WithKey(key string) debrid.Client {
	copy := *c
	copy.Key = func() string { return key }
	return &copy
}

// ForAccount returns a client with its own rate limits.
func (c *Client) ForAccount(key string) debrid.Client {
	return &Client{web: c.web, Base: c.Base, Key: func() string { return key }, HTTP: c.HTTP, Blocks: debrid.NewBlocks()}
}

type envelope struct {
	Pagination *struct {
		Page  *int `json:"page"`
		Pages int  `json:"pages"`
		Next  int  `json:"next"`
	} `json:"pagination"`
	Success bool            `json:"success"`
	Value   json.RawMessage `json:"value"`
	Error   string          `json:"error"`
	Desc    string          `json:"error_description"`
}

func (c *Client) do(ctx context.Context, method, endpoint, path string, body io.Reader, ctype string, out any) error {
	key := c.Key()
	if key == "" {
		return failure("badToken", "clé API Debrid-Link non configurée")
	}
	// The documentation says a floodDetected answer blocks that endpoint for
	// about an hour. Calling again would only prolong it.
	if until := c.Until(endpoint); time.Now().Before(until) {
		e := failure("floodDetected", debrid.French["floodDetected"])
		e.RetryAt = until
		return e
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("User-Agent", "Conveyarr")
	req.Header.Set("Accept", "application/json")
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	res, raw, err := debrid.Send(c.HTTP, name, req)
	if err != nil {
		return err
	}
	var env envelope
	if res.StatusCode == http.StatusTooManyRequests {
		if !c.web || json.Unmarshal(raw, &env) != nil || !strings.HasPrefix(env.Error, "max") {
			env.Error = "floodDetected"
		}
	} else if err := json.Unmarshal(raw, &env); err != nil || env.Success && (res.StatusCode/100 != 2 || env.Error != "" || len(env.Value) == 0 || string(env.Value) == "null") {
		e := failure("internalError", fmt.Sprintf("réponse inattendue (HTTP %d)", res.StatusCode))
		e.Status = res.StatusCode
		return e
	}
	if !env.Success {
		e := failure(env.Error, debrid.French[env.Error])
		if c.web {
			e = webError(env.Error)
		}
		e.Status = res.StatusCode
		if e.Message == "" {
			e.Message = env.Desc
		}
		if e.Code == "" {
			e.Code = "internalError"
		}
		if e.Code == "floodDetected" {
			e.RetryAt = c.Block(endpoint, debrid.RetryAfter(res.Header.Get("Retry-After"), time.Hour))
		}
		return e
	}
	if page, ok := out.(*envelope); ok {
		*page = env
		return nil
	}
	if err := json.Unmarshal(env.Value, out); err != nil {
		return fmt.Errorf("réponse Debrid-Link illisible : %w", err)
	}
	if t, ok := out.(*debrid.Torrent); ok && !validID(t.ID) {
		return errors.New("ajout Debrid-Link sans identifiant valide")
	}
	return nil
}

// Account returns the user's account.
func (c *Client) Account(ctx context.Context) (debrid.Account, error) {
	var a debrid.Account
	return a, c.do(ctx, "GET", "account", "/account/infos", nil, "", &a)
}

// Limits returns the seedbox limits by name.
func (c *Client) Limits(ctx context.Context) (map[string]debrid.Limit, error) {
	var l map[string]debrid.Limit
	return l, c.do(ctx, "GET", "limits", "/seedbox/limits", nil, "", &l)
}

// Add adds a magnet or a .torrent file.
func (c *Client) Add(ctx context.Context, r debrid.Request) (debrid.Torrent, error) {
	if c.web {
		return c.addWeb(ctx, r)
	}
	if r.CachedOnly {
		return c.addURL(ctx, r.Hash, r.Wait)
	}
	if len(r.File) > 0 {
		return c.addFile(ctx, r.Name+".torrent", r.File, r.Wait)
	}
	return c.addURL(ctx, r.Magnet, r.Wait)
}

// AddURL adds a magnet, or a bare hash. A bare hash is only accepted when the
// torrent is already in Debrid-Link's cache.
func (c *Client) AddURL(ctx context.Context, link string) (debrid.Torrent, error) {
	return c.addURL(ctx, link, false)
}

func (c *Client) addURL(ctx context.Context, link string, wait bool) (debrid.Torrent, error) {
	body, _ := json.Marshal(map[string]any{"url": link, "structureType": "tree", "wait": wait})
	var t debrid.Torrent
	return t, c.do(ctx, "POST", "add", "/seedbox/add", bytes.NewReader(body), "application/json", &t)
}

// AddFile uploads a .torrent file.
func (c *Client) AddFile(ctx context.Context, name string, data []byte) (debrid.Torrent, error) {
	return c.addFile(ctx, name, data, false)
}

func (c *Client) addFile(ctx context.Context, name string, data []byte, wait bool) (debrid.Torrent, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("file", name)
	if err != nil {
		return debrid.Torrent{}, err
	}
	part.Write(data)
	w.WriteField("structureType", "tree")
	w.WriteField("wait", strconv.FormatBool(wait))
	w.Close()
	var t debrid.Torrent
	return t, c.do(ctx, "POST", "add", "/seedbox/add", &buf, w.FormDataContentType(), &t)
}

// MaxIDs is the API's limit on the ids parameter.
const MaxIDs = 500

func validID(id string) bool {
	return strings.TrimSpace(id) != "" && !strings.ContainsAny(id, ",/[]")
}

func sizeError(err error) bool {
	var de *debrid.Error
	return errors.As(err, &de) && (de.Status == 414 || de.Status == 413 || de.Code == "tooLarge")
}

// Bound the encoded request target as well as the number of IDs. A gateway
// can have a lower limit, and a single list can contain millions of files.
func batches(ids []string, send func([]string) error) error {
	for len(ids) > 0 {
		n, size := 0, 0
		for _, id := range ids[:min(len(ids), MaxIDs)] {
			if !validID(id) {
				return errors.New("identifiant Debrid-Link invalide")
			}
			size += len(url.QueryEscape(id)) + 3
			if size > 7500 && n > 0 {
				break
			}
			n++
		}
		for {
			err := send(ids[:n])
			if err == nil {
				break
			}
			if n == 1 || !sizeError(err) {
				return err
			}
			n /= 2
		}
		ids = ids[n:]
	}
	return nil
}

func (c *Client) collection() string {
	if c.web {
		return "/downloader/"
	}
	return "/seedbox/"
}

func (c *Client) pages(ctx context.Context, endpoint string, ids []string, read func(int, json.RawMessage) (int, error)) error {
	perPage := MaxIDs
	q := url.Values{}
	if len(ids) > 0 {
		q.Set("ids", strings.Join(ids, ","))
		if endpoint == "list" && !c.web {
			q.Set("structureType", "tree")
		}
	}
	for page := 0; ; {
		q.Set("page", strconv.Itoa(page))
		q.Set("perPage", strconv.Itoa(perPage))
		var env envelope
		if err := c.do(ctx, "GET", endpoint, c.collection()+endpoint+"?"+q.Encode(), nil, "", &env); err != nil {
			if len(ids) == 0 && perPage > 20 && sizeError(err) {
				// Changing the page size changes every offset.
				page, perPage = 0, max(20, perPage/2)
				continue
			}
			return err
		}
		n, err := read(page, env.Value)
		if err != nil {
			return fmt.Errorf("réponse Debrid-Link illisible : %w", err)
		}
		p := env.Pagination
		if p == nil {
			if len(ids) > 0 || n < perPage {
				return nil
			}
			page++
			continue
		}
		if p.Page != nil && *p.Page != page || p.Pages > 0 && p.Next == -1 && page+1 != p.Pages || p.Next != -1 && p.Next <= page {
			return errors.New("pagination Debrid-Link incohérente")
		}
		if p.Next == -1 {
			return nil
		}
		page = p.Next
	}
}

// List returns full details of the given torrents, by ID. Passing explicit IDs
// is what makes the API list every file instead of a single ZIP.
func (c *Client) List(ctx context.Context, ids []string) (map[string]debrid.Torrent, error) {
	out := map[string]debrid.Torrent{}
	err := batches(ids, func(batch []string) error {
		if c.web {
			return c.downloads(ctx, batch, func(d download) error {
				t, err := d.torrent()
				if err == nil {
					out[t.ID] = t
				}
				return err
			})
		}
		return c.pages(ctx, "list", batch, func(_ int, raw json.RawMessage) (int, error) {
			var ts []debrid.Torrent
			if err := json.Unmarshal(raw, &ts); err != nil {
				return 0, err
			}
			for _, t := range ts {
				if !validID(t.ID) {
					return 0, errors.New("torrent sans identifiant valide")
				}
				out[t.ID] = t
			}
			return len(ts), nil
		})
	})
	return out, err
}

// Seedbox returns the info hash of every torrent of the account, by torrent ID.
func (c *Client) Seedbox(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	if c.web {
		err := c.downloads(ctx, nil, func(d download) error {
			if !validID(d.ID) {
				return errors.New("identifiant Debrid-Link invalide")
			}
			out[d.ID] = ""
			if !d.Expired {
				out[d.ID] = debrid.WebHash(d.Original)
			}
			return nil
		})
		return out, err
	}
	rows, err := c.Torrents(ctx)
	for _, t := range rows {
		out[t.ID] = strings.ToLower(t.Hash)
	}
	return out, err
}

// Torrents implements debrid.Client.
func (c *Client) Torrents(ctx context.Context) ([]debrid.Torrent, error) {
	var out []debrid.Torrent
	seen := map[string]bool{}
	err := c.pages(ctx, "list", nil, func(page int, raw json.RawMessage) (int, error) {
		var rows []debrid.Torrent
		if err := json.Unmarshal(raw, &rows); err != nil {
			return 0, err
		}
		if page == 0 { // restarted with smaller pages
			out = nil
			clear(seen)
		}
		for _, t := range rows {
			if seen[t.ID] || !validID(t.ID) {
				return 0, errors.New("identifiant absent ou répété dans la liste du compte")
			}
			seen[t.ID] = true
		}
		out = append(out, rows...)
		return len(rows), nil
	})
	return out, err
}

// Actions implements debrid.Client.
func (c *Client) Actions() []string {
	if c.web {
		return nil
	}
	return []string{debrid.ActionChoose, debrid.ActionShare}
}

// Do implements debrid.Client.
func (c *Client) Do(context.Context, string, string) error { return debrid.ErrUnsupported }

// Edit implements debrid.Client.
func (c *Client) Edit(context.Context, string, debrid.Edit) error { return debrid.ErrUnsupported }

// Export implements debrid.Client.
func (c *Client) Export(context.Context, string) ([]byte, error) { return nil, debrid.ErrUnsupported }

func (c *Client) post(ctx context.Context, endpoint, id string, body, out any) error {
	if !validID(id) {
		return errors.New("identifiant Debrid-Link invalide")
	}
	raw, _ := json.Marshal(body)
	return c.do(ctx, "POST", endpoint, "/seedbox/"+url.PathEscape(id)+"/"+endpoint, bytes.NewReader(raw), "application/json", out)
}

// Choose implements debrid.Client.
func (c *Client) Choose(ctx context.Context, id string, unwanted []string) error {
	list, _ := json.Marshal(append([]string{}, unwanted...))
	var done json.RawMessage
	return c.post(ctx, "config", id, map[string]string{"files-unwanted": string(list)}, &done)
}

// Zip implements debrid.Client.
func (c *Client) Zip(ctx context.Context, id string) (string, error) {
	ts, err := c.List(ctx, []string{id})
	if err != nil {
		return "", err
	}
	files, _ := ts[id].Files()
	if len(files) == 0 {
		return "", errors.New("aucun fichier à télécharger")
	}
	ids := make([]string, len(files))
	for i, f := range files {
		ids[i] = f.ID
	}
	var zip struct {
		URL string `json:"downloadUrl"`
	}
	err = c.post(ctx, "zip", id, map[string]string{"ids": strings.Join(ids, ",")}, &zip)
	return zip.URL, err
}

// Stats implements debrid.Client.
func (c *Client) Stats(ctx context.Context) (debrid.Stats, error) {
	var s struct {
		Size        float64 `json:"size"`
		Count       int64   `json:"count"`
		PrivateUp   float64 `json:"privateUploadSize"`
		PrivateDown float64 `json:"privateDownloadSize"`
	}
	err := c.do(ctx, "GET", "stats", "/seedbox/stats", nil, "", &s)
	return debrid.Stats{Torrents: s.Count, Downloaded: int64(s.Size), PrivateUploaded: int64(s.PrivateUp), PrivateDownloaded: int64(s.PrivateDown)}, err
}

// Activity returns the state of the given torrents, by ID.
func (c *Client) Activity(ctx context.Context, ids []string) (map[string]debrid.Activity, error) {
	out := map[string]debrid.Activity{}
	err := batches(ids, func(batch []string) error {
		return c.pages(ctx, "activity", batch, func(_ int, raw json.RawMessage) (int, error) {
			// Only the empty object may be encoded as an array.
			if raw[0] == '[' && len(bytes.TrimSpace(raw[1:len(raw)-1])) == 0 {
				return 0, nil
			}
			var acts map[string]struct {
				debrid.Activity
				Percent *float64 `json:"downloadPercent"`
			}
			if err := json.Unmarshal(raw, &acts); err != nil {
				return 0, err
			}
			for id, a := range acts {
				if !validID(id) || a.Percent == nil {
					return 0, errors.New("activité incomplète")
				}
				a.Activity.Percent = *a.Percent
				out[id] = a.Activity
			}
			return len(acts), nil
		})
	})
	return out, err
}

// Link returns the URL as it is: Debrid-Link gives direct ones.
func (c *Client) Link(_ context.Context, url string) (string, error) { return url, nil }

// Remove returns only the IDs explicitly confirmed by the service.
func (c *Client) Remove(ctx context.Context, ids ...string) ([]string, error) {
	var confirmed []string
	err := batches(ids, func(batch []string) error {
		var done []string
		if err := c.do(ctx, "DELETE", "remove", c.collection()+url.PathEscape(strings.Join(batch, ","))+"/remove", nil, "", &done); err != nil {
			return err
		}
		confirmed = append(confirmed, done...)
		return nil
	})
	return confirmed, err
}
