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
	"sync"
	"time"
)

// DefaultBase is the public API root.
const DefaultBase = "https://debrid-link.com/api/v2"

// Torrent status values documented by the API.
const (
	StatusPaused      = 0
	StatusQueued      = 1
	StatusVerifying   = 2
	StatusDownloading = 4
	StatusSeeding     = 8
	StatusFinished    = 100
)

// Error is an API error. Code is the documented error code.
type Error struct {
	Code    string
	Message string
	Status  int
	// RetryAt is set when the client refuses to call because the API asked it
	// to slow down.
	RetryAt time.Time
}

func (e *Error) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("Debrid-Link : %s (%s)", e.Message, e.Code)
	}
	return "Debrid-Link : " + e.Code
}

// Code returns the API error code of err, or "".
func Code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

var french = map[string]string{
	"badToken":           "clé API invalide ou expirée",
	"access_denied":      "la clé API n'a pas les droits nécessaires",
	"floodDetected":      "trop de requêtes, l'API demande de patienter",
	"unverifiedEmail":    "adresse e-mail du compte non vérifiée",
	"infringingFile":     "fichier indisponible pour raisons légales",
	"notAddTorrent":      "le torrent n'a pas pu être ajouté",
	"torrentTooBig":      "torrent trop gros ou contenant trop de fichiers",
	"maxTorrent":         "nombre maximum de nouveaux torrents atteint",
	"badTorrentFile":     "fichier .torrent invalide",
	"maxTransfer":        "limite de transferts simultanés atteinte",
	"badArguments":       "paramètre manquant ou invalide",
	"badId":              "identifiant inconnu",
	"internalError":      "erreur interne, réessai plus tard",
	"server_error":       "erreur serveur, réessai plus tard",
	"freeServerOverload": "serveurs gratuits surchargés",
	"maxData":            "limite de données quotidienne atteinte",
}

// Client calls the API. It is safe for concurrent use.
type Client struct {
	Base string
	Key  func() string
	HTTP *http.Client
	*throttle
}

type throttle struct {
	mu      sync.Mutex
	blocked map[string]time.Time
	save    func(map[string]time.Time)
}

// New returns a client that reads its key on every call, so a key changed in
// the settings applies at once.
func New(base string, key func() string) *Client {
	if base == "" {
		base = DefaultBase
	}
	return &Client{
		Base:     strings.TrimRight(base, "/"),
		Key:      key,
		HTTP:     &http.Client{Timeout: 45 * time.Second},
		throttle: &throttle{blocked: map[string]time.Time{}},
	}
}

// WithKey pins all calls to one key, keeping the same account's rate limits.
func (c *Client) WithKey(key string) *Client {
	copy := *c
	copy.Key = func() string { return key }
	return &copy
}

// TrackBlocks restores the account's endpoint limits before the first call.
func (c *Client) TrackBlocks(blocks map[string]time.Time, save func(map[string]time.Time)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.blocked, c.save = blocks, save
}

// ResetBlocks forgets flood blocks.
func (c *Client) ResetBlocks() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.blocked)
	if c.save != nil {
		c.save(c.blocked)
	}
}

func (c *Client) blockedUntil(endpoint string) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.blocked[endpoint]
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
		return &Error{Code: "badToken", Message: "clé API Debrid-Link non configurée"}
	}
	// The documentation says a floodDetected answer blocks that endpoint for
	// about an hour. Calling again would only prolong it.
	if until := c.blockedUntil(endpoint); time.Now().Before(until) {
		return &Error{Code: "floodDetected", Message: french["floodDetected"], RetryAt: until}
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
	res, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("Debrid-Link injoignable : %w", stripURL(err))
	}
	defer res.Body.Close()
	const maxBody = 64 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if len(raw) > maxBody {
		return &Error{Code: "tooLarge", Message: "réponse trop volumineuse"}
	}
	if err != nil {
		return fmt.Errorf("réponse Debrid-Link interrompue : %w", stripURL(err))
	}
	var env envelope
	if res.StatusCode == http.StatusTooManyRequests {
		env.Error = "floodDetected"
	} else if err := json.Unmarshal(raw, &env); err != nil || env.Success && (res.StatusCode/100 != 2 || env.Error != "" || len(env.Value) == 0 || string(env.Value) == "null") {
		return &Error{Code: "internalError", Message: fmt.Sprintf("réponse inattendue (HTTP %d)", res.StatusCode), Status: res.StatusCode}
	}
	if !env.Success {
		e := &Error{Code: env.Error, Message: french[env.Error], Status: res.StatusCode}
		if e.Message == "" {
			e.Message = env.Desc
		}
		if e.Code == "" {
			e.Code = "internalError"
		}
		if e.Code == "floodDetected" {
			e.RetryAt = retryAfter(res.Header.Get("Retry-After"))
			c.mu.Lock()
			if until := c.blocked[endpoint]; until.After(e.RetryAt) {
				e.RetryAt = until
			} else {
				c.blocked[endpoint] = e.RetryAt
				if c.save != nil {
					c.save(c.blocked)
				}
			}
			c.mu.Unlock()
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
	if t, ok := out.(*Torrent); ok && !validID(t.ID) {
		return errors.New("ajout Debrid-Link sans identifiant valide")
	}
	return nil
}

func retryAfter(value string) time.Time {
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
		return time.Now().Add(time.Duration(seconds) * time.Second)
	}
	if at, err := http.ParseTime(value); err == nil {
		return at
	}
	return time.Now().Add(time.Hour)
}

// stripURL drops the request URL from transport errors.
func stripURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// Account is the useful part of /account/infos.
type Account struct {
	Username    string `json:"username"`
	Registered  string `json:"registerDate"`
	AccountType int    `json:"accountType"`
	PremiumLeft int64  `json:"premiumLeft"`
}

// Identity uses the account details published by /account/infos.
func (a Account) Identity() string {
	if a.Username == "" {
		return ""
	}
	return a.Username + "\x00" + a.Registered
}

// Account returns the user's account.
func (c *Client) Account(ctx context.Context) (Account, error) {
	var a Account
	return a, c.do(ctx, "GET", "account", "/account/infos", nil, "", &a)
}

// Limit is a usage counter.
type Limit struct {
	Current float64 `json:"current"`
	Value   float64 `json:"value"`
}

// Limits returns the seedbox limits by name.
func (c *Client) Limits(ctx context.Context) (map[string]Limit, error) {
	var l map[string]Limit
	return l, c.do(ctx, "GET", "limits", "/seedbox/limits", nil, "", &l)
}

// File is a file of a remote torrent. Path keeps the torrent's folders.
type File struct {
	ID      string
	Path    string
	Size    int64
	Percent float64
	URL     string
}

type node struct {
	Type    string  `json:"type"`
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Size    int64   `json:"size"`
	URL     string  `json:"downloadUrl"`
	Percent float64 `json:"downloadPercent"`
	Index   *int    `json:"i"`
	Files   []node  `json:"files"`
}

// Torrent is a torrent of the remote seedbox.
type Torrent struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Created     int64   `json:"created"`
	Hash        string  `json:"hashString"`
	ErrorCode   int     `json:"error"`
	ErrorString string  `json:"errorString"`
	Status      int     `json:"status"`
	Percent     float64 `json:"downloadPercent"`
	Speed       int64   `json:"downloadSpeed"`
	Peers       int     `json:"peersConnected"`
	TotalSize   int64   `json:"totalSize"`
	IsZip       bool    `json:"isZip"`
	SrvMaint    bool    `json:"srvMaint"`
	Nodes       []node  `json:"files"`
}

// Files flattens the tree and reports whether /activity uses this order.
func (t Torrent) Files() ([]File, bool) {
	var out []File
	var index []int
	var walk func(ns []node, prefix string)
	walk = func(ns []node, prefix string) {
		for _, n := range ns {
			p := n.Name
			if prefix != "" {
				p = prefix + "/" + n.Name
			}
			if n.Type == "folder" {
				walk(n.Files, p)
				continue
			}
			i := -1
			if n.Index != nil {
				i = *n.Index
			}
			out = append(out, File{ID: n.ID, Path: p, Size: n.Size, Percent: n.Percent, URL: n.URL})
			index = append(index, i)
		}
	}
	walk(t.Nodes, "")
	sorted := make([]File, len(out))
	seen := make([]bool, len(out))
	for k, i := range index {
		if i < 0 || i >= len(out) || seen[i] {
			return out, false
		}
		sorted[i], seen[i] = out[k], true
	}
	return sorted, true
}

// AddURL adds a magnet, or a bare hash. A bare hash is only accepted when the
// torrent is already in Debrid-Link's cache.
func (c *Client) AddURL(ctx context.Context, link string) (Torrent, error) {
	body, _ := json.Marshal(map[string]any{"url": link, "structureType": "tree"})
	var t Torrent
	return t, c.do(ctx, "POST", "add", "/seedbox/add", bytes.NewReader(body), "application/json", &t)
}

// AddFile uploads a .torrent file.
func (c *Client) AddFile(ctx context.Context, name string, data []byte) (Torrent, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("file", name)
	if err != nil {
		return Torrent{}, err
	}
	part.Write(data)
	w.WriteField("structureType", "tree")
	w.Close()
	var t Torrent
	return t, c.do(ctx, "POST", "add", "/seedbox/add", &buf, w.FormDataContentType(), &t)
}

// MaxIDs is the API's limit on the ids parameter.
const MaxIDs = 500

func validID(id string) bool {
	return strings.TrimSpace(id) != "" && !strings.ContainsAny(id, ",/[]")
}

func sizeError(err error) bool {
	var de *Error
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

func (c *Client) pages(ctx context.Context, endpoint string, ids []string, read func(int, json.RawMessage) (int, error)) error {
	perPage := MaxIDs
	q := url.Values{}
	if len(ids) > 0 {
		q.Set("ids", strings.Join(ids, ","))
		if endpoint == "list" {
			q.Set("structureType", "tree")
		}
	}
	for page := 0; ; {
		q.Set("page", strconv.Itoa(page))
		q.Set("perPage", strconv.Itoa(perPage))
		var env envelope
		if err := c.do(ctx, "GET", endpoint, "/seedbox/"+endpoint+"?"+q.Encode(), nil, "", &env); err != nil {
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
func (c *Client) List(ctx context.Context, ids []string) (map[string]Torrent, error) {
	out := map[string]Torrent{}
	err := batches(ids, func(batch []string) error {
		return c.pages(ctx, "list", batch, func(_ int, raw json.RawMessage) (int, error) {
			var ts []Torrent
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
	err := c.pages(ctx, "list", nil, func(page int, raw json.RawMessage) (int, error) {
		var rows []struct {
			ID   string `json:"id"`
			Hash string `json:"hashString"`
		}
		if err := json.Unmarshal(raw, &rows); err != nil {
			return 0, err
		}
		if page == 0 {
			clear(out) // restarted with smaller pages
		}
		for _, t := range rows {
			if _, seen := out[t.ID]; seen || !validID(t.ID) {
				return 0, errors.New("identifiant absent ou répété dans la liste du compte")
			}
			out[t.ID] = strings.ToLower(t.Hash)
		}
		return len(rows), nil
	})
	return out, err
}

// Activity is the light state returned by /seedbox/activity.
type Activity struct {
	Status  int       `json:"status"`
	Percent float64   `json:"downloadPercent"`
	Speed   int64     `json:"downloadSpeed"`
	Peers   int       `json:"peersConnected"`
	Size    int64     `json:"size"`
	Files   []float64 `json:"files"`
}

// Activity returns the state of the given torrents, by ID.
func (c *Client) Activity(ctx context.Context, ids []string) (map[string]Activity, error) {
	out := map[string]Activity{}
	err := batches(ids, func(batch []string) error {
		return c.pages(ctx, "activity", batch, func(_ int, raw json.RawMessage) (int, error) {
			// Only the empty object may be encoded as an array.
			if raw[0] == '[' && len(bytes.TrimSpace(raw[1:len(raw)-1])) == 0 {
				return 0, nil
			}
			var acts map[string]struct {
				Activity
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

// Remove returns only the IDs explicitly confirmed by the service.
func (c *Client) Remove(ctx context.Context, ids ...string) ([]string, error) {
	var confirmed []string
	err := batches(ids, func(batch []string) error {
		var done []string
		if err := c.do(ctx, "DELETE", "remove", "/seedbox/"+url.PathEscape(strings.Join(batch, ","))+"/remove", nil, "", &done); err != nil {
			return err
		}
		confirmed = append(confirmed, done...)
		return nil
	})
	return confirmed, err
}
