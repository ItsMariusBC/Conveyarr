// Package torbox is a client for the TorBox API v1.
// Reference: https://api-docs.torbox.app
package torbox

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

// DefaultBase is the public API root.
const DefaultBase = "https://api.torbox.app"

const (
	name     = "TorBox"
	pageSize = 1000 // also the API's default
	// Beyond this, one list with every file costs less than one call each.
	maxSingle = 10
)

// codes translates TorBox's errors into those the engine handles. Any other
// keeps its own code and explanation.
var codes = map[string]string{
	"NO_AUTH": "badToken", "BAD_TOKEN": "badToken",
	"AUTH_ERROR": "access_denied", "PLAN_RESTRICTED_FEATURE": "access_denied", "UPGRADE_REQUIRED": "access_denied",
	"RATE_LIMIT_EXCEEDED": "floodDetected",
	"MONTHLY_LIMIT":       "maxTorrent", "COOLDOWN_LIMIT": "maxTorrent",
	"ACTIVE_LIMIT":                   "maxTransfer",
	"DAILY_BANDWIDTH_LIMIT_EXCEEDED": "maxData",
	"DOWNLOAD_TOO_LARGE":             "torrentTooBig",
	"BOZO_TORRENT":                   "badTorrentFile",
	"ITEM_NOT_ALLOWED":               "infringingFile",
	"DOWNLOAD_NOT_CACHED":            "notAddTorrent",
	"ITEM_NOT_FOUND":                 "badId", "NOT_OWNER": "badId",
}

var french = map[string]string{
	"PLAN_RESTRICTED_FEATURE": "ton abonnement ne donne pas accès à cette fonction",
	"UPGRADE_REQUIRED":        "ton abonnement ne donne pas accès à cette fonction",
	"MONTHLY_LIMIT":           "limite mensuelle de téléchargements atteinte",
	"COOLDOWN_LIMIT":          "ton compte est en pause",
	"DOWNLOAD_TOO_LARGE":      "torrent trop gros pour ton abonnement",
	"DOWNLOAD_NOT_CACHED":     "le torrent n'est pas dans le cache",
	"AIRLOCK_LIMIT_REACHED":   "l'espace protégé (Airlock) de ton abonnement est plein",
}

func failure(code, message string) *debrid.Error {
	return &debrid.Error{Service: name, Code: code, Message: message}
}

// Client calls the API. It is safe for concurrent use.
type Client struct {
	base   string
	key    string
	usenet bool
	web    bool
	http   *http.Client
	*debrid.Blocks
}

// New returns a client without key.
func New(base string) *Client {
	return &Client{
		base: strings.TrimRight(cmp.Or(base, DefaultBase), "/"),
		http: &http.Client{
			Timeout: 45 * time.Second,
			// Following a redirect would send it the URL of Link, with the key.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		Blocks: debrid.NewBlocks(),
	}
}

// ID implements debrid.Client.
func (c *Client) ID() string { return "torbox" }

// Name implements debrid.Client.
func (c *Client) Name() string { return name }

// Endpoint implements debrid.Client.
func (c *Client) Endpoint() string { return c.base }

// WithKey pins all calls to one key, keeping the same account's rate limits.
func (c *Client) WithKey(key string) debrid.Client {
	copy := *c
	copy.key = key
	return &copy
}

// ForAccount returns a client with its own rate limits.
func (c *Client) ForAccount(key string) debrid.Client {
	return &Client{base: c.base, key: key, http: c.http, usenet: c.usenet, web: c.web, Blocks: debrid.NewBlocks()}
}

func (c *Client) do(ctx context.Context, method, endpoint, path string, body io.Reader, ctype string, out any) error {
	if c.key == "" {
		return failure("badToken", "clé API TorBox non configurée")
	}
	if until := c.Until(endpoint); time.Now().Before(until) {
		e := failure("floodDetected", debrid.French["floodDetected"])
		e.RetryAt = until
		return e
	}
	if c.web && endpoint == "add" {
		if until := c.Reserve("webdl", 60, time.Hour); !until.IsZero() {
			e := failure("floodDetected", "limite de 60 liens par heure atteinte")
			e.RetryAt = until
			return e
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/v1/api/"+path, body)
	if err != nil {
		return errors.New("requête TorBox invalide")
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("User-Agent", "Conveyarr")
	req.Header.Set("Accept", "application/json")
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	res, raw, err := debrid.Send(c.http, name, req)
	if err != nil {
		return err
	}
	if file, ok := out.(*[]byte); ok && res.StatusCode == http.StatusOK && bytes.HasPrefix(raw, []byte("d")) {
		*file = raw // a .torrent, not JSON
		return nil
	}
	var env struct {
		Success bool            `json:"success"`
		Error   string          `json:"error"`
		Detail  string          `json:"detail"`
		Data    json.RawMessage `json:"data"`
	}
	bad := json.Unmarshal(raw, &env) != nil
	if bad && res.StatusCode == http.StatusTooManyRequests {
		env.Error = "RATE_LIMIT_EXCEEDED"
	} else if noData := len(env.Data) == 0 || string(env.Data) == "null"; bad || env.Success && env.Error == "" && (res.StatusCode/100 != 2 || out != nil && noData) {
		e := failure("internalError", fmt.Sprintf("réponse inattendue (HTTP %d)", res.StatusCode))
		e.Status = res.StatusCode
		return e
	}
	// Nothing to list is a success with ITEM_NOT_FOUND.
	if env.Success && env.Error == "" {
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(env.Data, out); err != nil {
			return fmt.Errorf("réponse TorBox illisible : %w", err)
		}
		return nil
	}
	if c.usenet {
		// TorBox can include the submitted link in its explanation.
		env.Detail = "requête Usenet refusée"
		if strings.ContainsFunc(env.Error, func(r rune) bool { return r != '_' && (r < 'A' || r > 'Z') && (r < '0' || r > '9') }) {
			env.Error = ""
		}
	}
	code := cmp.Or(codes[env.Error], env.Error)
	if code == "" || res.StatusCode >= 500 {
		code = "internalError"
	}
	e := failure(code, cmp.Or(french[env.Error], debrid.French[codes[env.Error]], env.Detail))
	if c.web {
		e = webError(env.Error)
	} else if c.usenet {
		switch env.Error {
		case "BOZO_NZB", "BOZO_TORRENT", "URL_NOT_ALLOWED":
			e.Code, e.Message = "badTorrentFile", "fichier NZB invalide"
		case "TOO_MUCH_DATA", "DOWNLOAD_TOO_LARGE":
			e.Code, e.Message = "torrentTooBig", "fichier NZB trop volumineux"
		case "DOWNLOAD_NOT_CACHED":
			e.Message = "le téléchargement Usenet n’est pas dans le cache"
		case "MONTHLY_LIMIT", "COOLDOWN_LIMIT":
			e.Message = "limite de téléchargements atteinte"
		}
	}
	e.Status = res.StatusCode
	if e.Code == "floodDetected" {
		wait := time.Minute
		if c.web && endpoint == "add" {
			wait = time.Hour
		}
		e.RetryAt = c.Block(endpoint, debrid.RetryAfter(res.Header.Get("Retry-After"), wait))
	}
	if endpoint == "add" && env.Error == "COOLDOWN_LIMIT" {
		var data struct {
			Until string `json:"cooldown_until"`
		}
		json.Unmarshal(env.Data, &data)
		until := unix(data.Until)
		if until <= time.Now().Unix() {
			a, _ := c.Account(ctx)
			until = a.CooldownUntil
		}
		if until > time.Now().Unix() {
			e.RetryAt = time.Unix(until, 0)
		}
	}
	return e
}

// Account returns the user's account.
func (c *Client) Account(ctx context.Context) (debrid.Account, error) {
	var u struct {
		ID       int64  `json:"id"`
		Email    string `json:"email"`
		Plan     int    `json:"plan"` // 0 is the free one
		Expires  string `json:"premium_expires_at"`
		Cooldown string `json:"cooldown_until"`
	}
	if err := c.do(ctx, "GET", "account", "user/me", nil, "", &u); err != nil {
		return debrid.Account{}, err
	}
	if u.ID == 0 {
		return debrid.Account{}, errors.New("compte TorBox sans identifiant")
	}
	a := debrid.Account{ID: strconv.FormatInt(u.ID, 10), Username: cmp.Or(u.Email, "TorBox"), AccountType: min(u.Plan, 1)}
	if at, err := time.Parse(time.RFC3339, u.Expires); err == nil {
		a.PremiumLeft = max(0, int64(time.Until(at).Seconds()))
	}
	if until := unix(u.Cooldown); until > time.Now().Unix() {
		a.CooldownUntil = until
	}
	return a, nil
}

// Limits only checks that the plan gives access to the torrents: the API does
// not publish any counter.
func (c *Client) Limits(ctx context.Context) (map[string]debrid.Limit, error) {
	err := c.do(ctx, "GET", "list", "torrents/mylist?files=false&limit=1", nil, "", nil)
	if debrid.Code(err) == "badId" { // no torrent yet
		err = nil
	}
	return nil, err
}

type row struct {
	Original string  `json:"original_url"`
	WebError string  `json:"error"`
	ID       int64   `json:"id"`
	Hash     string  `json:"hash"`
	Name     string  `json:"name"`
	Size     int64   `json:"size"`
	State    string  `json:"download_state"`
	Progress float64 `json:"progress"` // up to 1
	Speed    float64 `json:"download_speed"`
	Seeds    int     `json:"seeds"`
	Peers    int     `json:"peers"`
	Finished bool    `json:"download_finished"`
	Present  bool    `json:"download_present"` // on TorBox's storage
	Created  string  `json:"created_at"`
	Expires  string  `json:"expires_at"`
	Private  bool    `json:"private"`
	Airlock  bool    `json:"airlocked"`
	Magnet   string  `json:"magnet"`
	Tracker  string  `json:"tracker"`
	Message  string  `json:"tracker_message"`
	UpSpeed  float64 `json:"upload_speed"`
	Uploaded int64   `json:"total_uploaded"`
	Ratio    float64 `json:"ratio"`

	Tags      []string `json:"tags"`
	AltHashes []string `json:"alternative_hashes"`

	Files []struct {
		ID     int64  `json:"id"`
		Name   string `json:"name"` // with the folders
		Short  string `json:"short_name"`
		Size   int64  `json:"size"`
		Zipped bool   `json:"zipped"`
	} `json:"files"`

	queued bool // ID is the one of the queue
}

func (r row) ready() bool { return r.Finished && r.Present && !r.queued }

// id keeps the hash of a queued torrent: it gets another ID when it starts.
func (r row) id() string {
	if r.queued {
		return fmt.Sprintf("q%d:%s", r.ID, strings.ToLower(r.Hash))
	}
	return strconv.FormatInt(r.ID, 10)
}

func (r row) is(prefixes ...string) bool {
	return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(strings.ToLower(r.State), p) })
}

func (r row) failed() bool {
	return !r.ready() && r.is("failed", "error", "missing", "expired", "reported missing")
}

func (r row) progress() (status int, percent float64) {
	percent = min(r.Progress*100, 99.9)
	switch {
	case r.queued:
		return debrid.StatusQueued, 0
	case r.ready() && r.is("uploading", "forcedup", "stalledup"):
		return debrid.StatusSeeding, 100
	case r.ready():
		return debrid.StatusFinished, 100
	case r.failed():
		return debrid.StatusDownloading, percent // it will not move: let the engine give up
	case r.Finished || r.Progress >= 1: // on its way to the storage
		return debrid.StatusVerifying, percent
	case r.is("paused", "stopped"):
		return debrid.StatusPaused, percent
	case r.is("queued"):
		return debrid.StatusQueued, percent
	case r.is("checking", "repairing", "extracting", "verifying", "processing"):
		return debrid.StatusVerifying, percent
	}
	return debrid.StatusDownloading, percent
}

func (r row) torrent() debrid.Torrent {
	t := debrid.Torrent{
		ID: r.id(), Name: r.Name, Hash: r.Hash, Speed: int64(r.Speed), Peers: r.Seeds + r.Peers, TotalSize: r.Size,
		UpSpeed: int64(r.UpSpeed), Ratio: r.Ratio, Uploaded: r.Uploaded, Seeds: r.Seeds, Created: unix(r.Created), Expires: unix(r.Expires),
		Failed: r.failed(), Cached: r.is("cached"), Private: r.Private, Protected: r.Airlock, Tags: r.Tags, Magnet: r.Magnet, Tracker: r.Tracker, TrackerMessage: r.Message,
	}
	t.Status, t.Percent = r.progress()
	if !r.ready() || r.Files == nil {
		return t
	}
	t.Nodes = make([]debrid.Node, len(r.Files))
	for i, f := range r.Files {
		id := fmt.Sprintf("%d/%d", r.ID, f.ID)
		t.Nodes[i] = debrid.Node{Type: "file", ID: id, URL: id, Name: cmp.Or(f.Name, f.Short), Size: f.Size, Percent: 100, Index: &i}
		t.IsZip = t.IsZip || f.Zipped
	}
	return t
}

func unix(date string) int64 {
	at, err := time.Parse(time.RFC3339, date)
	if err != nil {
		return 0
	}
	return at.Unix()
}

func (c *Client) pages(ctx context.Context, endpoint, path string) ([]row, error) {
	var out []row
	for {
		var page []row
		err := c.do(ctx, "GET", endpoint, fmt.Sprintf("%s&bypass_cache=true&offset=%d&limit=%d", path, len(out), pageSize), nil, "", &page)
		if debrid.Code(err) == "badId" { // the list ends here
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		for _, r := range page {
			if r.ID <= 0 {
				return nil, errors.New("téléchargement TorBox sans identifiant")
			}
		}
		out = append(out, page...)
		if len(page) < pageSize {
			return out, nil
		}
	}
}

func (c *Client) collection() string {
	if c.web {
		return "webdl"
	}
	if c.usenet {
		return "usenet"
	}
	return "torrents"
}

func (c *Client) torrents(ctx context.Context, files bool) ([]row, error) {
	return c.pages(ctx, "list", fmt.Sprintf("%s/mylist?files=%t", c.collection(), files))
}

func (c *Client) queue(ctx context.Context) ([]row, error) {
	rows, err := c.pages(ctx, "queue", "queued/getqueued?type="+strings.TrimSuffix(c.collection(), "s"))
	for i := range rows {
		rows[i].queued = true
	}
	return rows, err
}

// all reads the queue first: a torrent that starts meanwhile is seen twice
// rather than never.
func (c *Client) all(ctx context.Context) ([]row, error) {
	queued, err := c.queue(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := c.torrents(ctx, false)
	return append(queued, rows...), err
}

// find returns the torrents by the ID asked for, with badId if any is missing.
func (c *Client) find(ctx context.Context, ids []string) (map[string]row, error) {
	read := func(ctx context.Context) ([]row, error) { return c.torrents(ctx, false) }
	for _, id := range ids {
		if strings.HasPrefix(id, "q") {
			read = c.all
		}
	}
	rows, err := read(ctx)
	if err != nil {
		return nil, err
	}
	byID, byHash := map[string]row{}, map[string]row{}
	for _, r := range rows {
		byID[r.id()] = r
		if !r.queued {
			byHash[strings.ToLower(r.Hash)] = r
		}
	}
	out := map[string]row{}
	for _, id := range ids {
		r, ok := byID[id]
		if _, hash, queued := strings.Cut(id, ":"); !ok && queued {
			r, ok = byHash[hash]
		}
		if ok {
			out[id] = r
		} else {
			err = failure("badId", debrid.French["badId"])
		}
	}
	return out, err
}

// List implements debrid.Client. TorBox only gives the files of a finished
// torrent.
func (c *Client) List(ctx context.Context, ids []string) (map[string]debrid.Torrent, error) {
	found, missing := c.find(ctx, ids)
	if missing != nil && found == nil {
		return nil, missing
	}
	var ready []string
	for id, r := range found {
		if r.ready() {
			ready = append(ready, id)
		}
	}
	if len(ready) > maxSingle {
		rows, err := c.torrents(ctx, true)
		if err != nil {
			return nil, err
		}
		byID := map[int64]row{}
		for _, r := range rows {
			byID[r.ID] = r
		}
		for _, id := range ready {
			if r, ok := byID[found[id].ID]; ok {
				found[id] = r
			}
		}
	} else {
		for _, id := range ready {
			r, err := c.item(ctx, found[id].id())
			if err != nil && debrid.Code(err) != "badId" {
				return nil, err
			}
			if err == nil {
				found[id] = r
			}
		}
	}
	out := map[string]debrid.Torrent{}
	for id, r := range found {
		out[id] = c.transfer(r)
	}
	return out, missing
}

// Activity implements debrid.Client.
func (c *Client) Activity(ctx context.Context, ids []string) (map[string]debrid.Activity, error) {
	found, err := c.find(ctx, ids)
	out := map[string]debrid.Activity{}
	for id, r := range found {
		t := r.torrent()
		out[id] = debrid.Activity{Status: t.Status, Percent: t.Percent, Speed: t.Speed, Peers: t.Peers, Size: t.TotalSize}
	}
	return out, err
}

// Seedbox implements debrid.Client. It includes the queue.
func (c *Client) Seedbox(ctx context.Context) (map[string]string, error) {
	rows, err := c.all(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, r := range rows {
		hash := strings.ToLower(r.Hash)
		if c.web {
			// A failed job still exists, but cannot resume a link after a quota.
			hash = ""
			if r.Original != "" && !r.failed() {
				hash = debrid.WebHash(r.Original)
			}
		}
		out[r.id()] = hash
	}
	return out, nil
}

// Cached is only a hint: TorBox keeps its answers for an hour.
func (c *Client) Cached(ctx context.Context, hashes []string) (map[string]bool, error) {
	out := make(map[string]bool, len(hashes))
	for batch := range slices.Chunk(hashes, 100) {
		body, _ := json.Marshal(map[string][]string{"hashes": batch})
		var hits map[string]*struct{}
		if err := c.do(ctx, "POST", "cache", "torrents/checkcached", bytes.NewReader(body), "application/json", &hits); err != nil {
			return out, err
		}
		for _, hash := range batch {
			out[hash] = hits[strings.ToLower(hash)] != nil || hits[strings.ToUpper(hash)] != nil
		}
	}
	return out, nil
}

// Add implements debrid.Client.
func (c *Client) Add(ctx context.Context, r debrid.Request) (debrid.Torrent, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	extension, path := ".torrent", "torrents/createtorrent"
	if c.web {
		path = "webdl/createwebdownload"
		if r.Password != "" {
			w.WriteField("password", r.Password)
		}
	} else if c.usenet {
		extension, path = ".nzb", "usenet/createusenetdownload"
		w.WriteField("post_processing", "-1")
		if r.Name != "" {
			w.WriteField("name", r.Name)
		}
	}
	if len(r.File) > 0 {
		part, err := w.CreateFormFile("file", r.Name+extension)
		if err != nil {
			return debrid.Torrent{}, err
		}
		part.Write(r.File)
	} else if c.usenet || c.web {
		w.WriteField("link", r.Link)
	} else {
		w.WriteField("magnet", r.Magnet)
	}
	if !c.usenet && !c.web {
		w.WriteField("allow_zip", "false") // keep the individual files

		if r.NoSeed {
			w.WriteField("seed", "3") // never
		} else if r.Seed {
			w.WriteField("seed", "2") // always
		}
	}
	w.WriteField("details", "true")
	w.WriteField("add_only_if_cached", strconv.FormatBool(r.CachedOnly))
	w.Close()
	var data json.RawMessage
	err := c.do(ctx, "POST", "add", path, &buf, w.FormDataContentType(), &data)
	if code := debrid.Code(err); code == "DUPLICATE_ITEM" || code == "DIFF_ISSUE" {
		// The account, or its queue, may already have it.
		rows, listErr := c.all(ctx)
		if listErr != nil {
			return debrid.Torrent{}, listErr
		}
		for _, old := range rows {
			if r.Hash != "" && strings.EqualFold(old.Hash, r.Hash) || c.web && old.Original == r.Link && r.Link != "" {
				return c.transfer(old), nil
			}
		}
		if c.usenet {
			old, err := c.existingNZB(ctx, r, rows)
			if err != nil {
				return debrid.Torrent{}, err
			}
			return old.torrent(), nil
		}
	}
	if err != nil {
		return debrid.Torrent{}, err
	}
	// TorBox can return a list with id instead of the service-specific field.
	if data[0] == '{' {
		data = append(append([]byte{'['}, data...), ']')
	}
	type addition struct {
		Hash      string `json:"hash"`
		TorrentID int64  `json:"torrent_id"`
		WebID     int64  `json:"webdownload_id"`
		UsenetID  int64  `json:"usenetdownload_id"`
		ID        int64  `json:"id"`
		Queued    int64  `json:"queued_id"`
		Details   *row   `json:"details"`
	}
	var results []addition
	if err := json.Unmarshal(data, &results); err != nil {
		return debrid.Torrent{}, errors.New("réponse TorBox illisible")
	}
	if c.web && len(results) > 1 {
		return debrid.Torrent{}, failure("folder", debrid.FolderError)
	}
	i := slices.IndexFunc(results, func(a addition) bool {
		return len(results) == 1 || r.Hash != "" && strings.EqualFold(a.Hash, r.Hash)
	})
	if i < 0 {
		return debrid.Torrent{}, errors.New("téléchargement absent de la réponse TorBox")
	}
	added := results[i]
	hash, id := cmp.Or(added.Hash, r.Hash), cmp.Or(added.TorrentID, added.ID)
	if c.web {
		hash, id = added.Hash, cmp.Or(added.WebID, added.ID)
	} else if c.usenet {
		// The local SHA-1 cannot stand in for TorBox's hash.
		hash, id = added.Hash, cmp.Or(added.UsenetID, added.ID)
	}
	switch {
	case added.Details != nil && added.Details.ID > 0:
		added.Details.Hash = cmp.Or(added.Details.Hash, hash)
		return c.transfer(*added.Details), nil
	case id > 0:
		return row{ID: id, Hash: hash}.torrent(), nil
	case added.Queued > 0:
		t := row{ID: added.Queued, Hash: hash, queued: true}.torrent()
		if r.NoQueue {
			if gone, _ := c.Remove(ctx, t.ID); len(gone) == 1 {
				return debrid.Torrent{}, failure("maxTransfer", "toutes les places de ton abonnement sont prises")
			}
		}
		return t, nil
	}
	return debrid.Torrent{}, errors.New("ajout TorBox sans identifiant valide")
}

// Link asks for a direct link, which only starts a download during 3 hours.
func (c *Client) Link(ctx context.Context, id string) (string, error) {
	torrent, file, _ := strings.Cut(id, "/")
	field := "torrent_id"
	if c.web {
		field = "web_id"
	} else if c.usenet {
		field = "usenet_id"
	}
	return c.request(ctx, url.Values{field: {torrent}, "file_id": {file}})
}

func (c *Client) request(ctx context.Context, q url.Values) (string, error) {
	q.Set("token", c.key)
	var link string
	if err := c.do(ctx, "GET", "link", c.collection()+"/requestdl?"+q.Encode(), nil, "", &link); err != nil {
		return "", err
	}
	if u, err := url.Parse(link); err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
		return "", errors.New("lien TorBox invalide")
	}
	return link, nil
}

// Torrents implements debrid.Client. It includes the queue.
func (c *Client) Torrents(ctx context.Context) ([]debrid.Torrent, error) {
	rows, err := c.all(ctx)
	out := make([]debrid.Torrent, len(rows))
	for i, r := range rows {
		out[i] = r.torrent()
	}
	return out, err
}

// Actions implements debrid.Client.
func (c *Client) Actions() []string {
	if c.usenet || c.web {
		return nil
	}
	return []string{debrid.Reannounce, debrid.Resume, debrid.Start, debrid.Stop, debrid.ActionEdit, debrid.ActionExport, debrid.ActionShare}
}

// Do implements debrid.Client.
func (c *Client) Do(ctx context.Context, id, action string) error {
	if !slices.Contains([]string{debrid.Reannounce, debrid.Resume, debrid.Start, debrid.Stop}, action) {
		return debrid.ErrUnsupported
	}
	if strings.HasPrefix(id, "q") != (action == debrid.Start) {
		return errors.New("l'état du torrent ne permet pas cette action")
	}
	if action == debrid.Stop {
		action = "stop_seeding" // missing from the overview of the API, but in the list its errors give
	}
	return c.control(ctx, "control", id, action)
}

func (c *Client) control(ctx context.Context, endpoint, id, operation string) error {
	path, field := "torrents/controltorrent", "torrent_id"
	if c.web {
		path, field = "webdl/controlwebdownload", "webdl_id"
	} else if c.usenet {
		path, field = "usenet/controlusenetdownload", "usenet_id"
	}
	number := id
	if q, _, queued := strings.Cut(id, ":"); queued {
		path, field, number = "queued/controlqueued", "queued_id", strings.TrimPrefix(q, "q")
	}
	n, err := strconv.ParseInt(number, 10, 64)
	if err != nil {
		return errors.New("identifiant TorBox invalide")
	}
	body, _ := json.Marshal(map[string]any{"operation": operation, field: n})
	return c.do(ctx, "POST", endpoint, path, bytes.NewReader(body), "application/json", nil)
}

func (c *Client) item(ctx context.Context, id string) (row, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return row{}, errors.New("ce torrent attend encore dans la file de TorBox")
	}
	var r row
	err = c.do(ctx, "GET", "item", fmt.Sprintf("%s/myitem?bypass_cache=true&id=%d", c.collection(), n), nil, "", &r)
	return r, err
}

// Edit implements debrid.Client. The API replaces every field at once.
func (c *Client) Edit(ctx context.Context, id string, e debrid.Edit) error {
	r, err := c.item(ctx, id)
	if err != nil {
		return err
	}
	if e.Name != nil {
		r.Name = *e.Name
	}
	if e.Tags != nil {
		r.Tags = *e.Tags
	}
	if e.Protected != nil {
		r.Airlock = *e.Protected
	}
	body, _ := json.Marshal(map[string]any{
		"torrent_id": r.ID, "name": r.Name, "airlocked": r.Airlock,
		"tags": append([]string{}, r.Tags...), "alternative_hashes": append([]string{}, r.AltHashes...),
	})
	return c.do(ctx, "PUT", "edit", "torrents/edittorrent", bytes.NewReader(body), "application/json", nil)
}

// Choose implements debrid.Client. TorBox always downloads every file.
func (c *Client) Choose(context.Context, string, []string) error { return debrid.ErrUnsupported }

// Export implements debrid.Client.
func (c *Client) Export(ctx context.Context, id string) ([]byte, error) {
	var file []byte
	err := c.do(ctx, "GET", "export", "torrents/exportdata?"+url.Values{"torrent_id": {id}, "type": {"file"}}.Encode(), nil, "", &file)
	return file, err
}

// Zip implements debrid.Client.
func (c *Client) Zip(ctx context.Context, id string) (string, error) {
	return c.request(ctx, url.Values{"torrent_id": {id}, "zip_link": {"true"}})
}

// Stats implements debrid.Client.
func (c *Client) Stats(ctx context.Context) (debrid.Stats, error) {
	var s struct {
		General struct {
			Downloaded int64   `json:"total_downloaded"`
			Uploaded   int64   `json:"total_uploaded"`
			Ratio      float64 `json:"ratio"`
			Items      int64   `json:"total_items_downloaded"`
		} `json:"general"`
	}
	err := c.do(ctx, "GET", "stats", "user/stats", nil, "", &s)
	g := s.General
	return debrid.Stats{Torrents: g.Items, Downloaded: g.Downloaded, Uploaded: g.Uploaded, Ratio: g.Ratio}, err
}

// Remove implements debrid.Client. The API deletes one torrent at a time.
func (c *Client) Remove(ctx context.Context, ids ...string) ([]string, error) {
	var confirmed []string
	var missing error
	for _, id := range ids {
		err := c.control(ctx, "remove", id, "delete")
		if debrid.Code(err) == "badId" {
			missing = err
			continue
		}
		if err != nil {
			return confirmed, err
		}
		confirmed = append(confirmed, id)
	}
	return confirmed, missing
}
