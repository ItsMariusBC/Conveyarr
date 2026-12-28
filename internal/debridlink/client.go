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
	"floodDetected":      "trop de requêtes, l'API demande d'attendre environ une heure",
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

	mu      sync.Mutex
	blocked map[string]time.Time
}

// New returns a client that reads its key on every call, so a key changed in
// the settings applies at once.
func New(base string, key func() string) *Client {
	if base == "" {
		base = DefaultBase
	}
	return &Client{
		Base:    strings.TrimRight(base, "/"),
		Key:     key,
		HTTP:    &http.Client{Timeout: 45 * time.Second},
		blocked: map[string]time.Time{},
	}
}

// ResetBlocks forgets flood blocks, for example after the key changed.
func (c *Client) ResetBlocks() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.blocked)
}

func (c *Client) blockedUntil(endpoint string) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.blocked[endpoint]
}

type envelope struct {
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
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("réponse Debrid-Link interrompue : %w", stripURL(err))
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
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
			e.RetryAt = time.Now().Add(time.Hour)
			c.mu.Lock()
			c.blocked[endpoint] = e.RetryAt
			c.mu.Unlock()
		}
		return e
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(env.Value, out); err != nil {
		return fmt.Errorf("réponse Debrid-Link illisible : %w", err)
	}
	return nil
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
	AccountType int    `json:"accountType"`
	PremiumLeft int64  `json:"premiumLeft"`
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

// Files flattens the tree, ordered by the index that /seedbox/activity uses.
func (t Torrent) Files() []File {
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
			i := len(out)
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
			return out
		}
		sorted[i], seen[i] = out[k], true
	}
	return sorted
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

// List returns full details of the given torrents, by ID. Passing explicit IDs
// is what makes the API list every file instead of a single ZIP.
func (c *Client) List(ctx context.Context, ids []string) (map[string]Torrent, error) {
	out := map[string]Torrent{}
	for len(ids) > 0 {
		n := min(len(ids), MaxIDs)
		q := url.Values{"ids": {strings.Join(ids[:n], ",")}, "structureType": {"tree"}, "perPage": {"500"}}
		var ts []Torrent
		if err := c.do(ctx, "GET", "list", "/seedbox/list?"+q.Encode(), nil, "", &ts); err != nil {
			return nil, err
		}
		for _, t := range ts {
			out[t.ID] = t
		}
		ids = ids[n:]
	}
	return out, nil
}

// Seedbox returns the info hash of every torrent of the account, by torrent ID.
func (c *Client) Seedbox(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	for page := 0; ; page++ {
		var ts []Torrent
		if err := c.do(ctx, "GET", "list", fmt.Sprintf("/seedbox/list?perPage=%d&page=%d", MaxIDs, page), nil, "", &ts); err != nil {
			return nil, err
		}
		for _, t := range ts {
			out[t.ID] = strings.ToLower(t.Hash)
		}
		if len(ts) < MaxIDs {
			return out, nil
		}
	}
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
	for len(ids) > 0 {
		n := min(len(ids), MaxIDs)
		q := url.Values{"ids": {strings.Join(ids[:n], ",")}, "perPage": {"500"}}
		var raw json.RawMessage
		if err := c.do(ctx, "GET", "activity", "/seedbox/activity?"+q.Encode(), nil, "", &raw); err != nil {
			return nil, err
		}
		// An empty result is encoded as [] instead of {}.
		if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) {
			var m map[string]Activity
			if err := json.Unmarshal(raw, &m); err != nil {
				return nil, fmt.Errorf("réponse Debrid-Link illisible : %w", err)
			}
			for id, a := range m {
				out[id] = a
			}
		}
		ids = ids[n:]
	}
	return out, nil
}

// Remove deletes torrents from the seedbox.
func (c *Client) Remove(ctx context.Context, ids ...string) error {
	if len(ids) == 0 {
		return nil
	}
	return c.do(ctx, "DELETE", "remove", "/seedbox/"+url.PathEscape(strings.Join(ids, ","))+"/remove", nil, "", nil)
}
