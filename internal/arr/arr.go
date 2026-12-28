// Package arr talks to the APIs of Radarr, Sonarr and Prowlarr.
package arr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Kinds of application.
const (
	Radarr   = "radarr"
	Sonarr   = "sonarr"
	Prowlarr = "prowlarr"
)

// ClientName is the name of the download client that Conveyarr creates.
const ClientName = "Conveyarr"

// Instance is a configured application.
type Instance struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	APIKey   string `json:"apiKey"`
	Category string `json:"category"`
}

// Imports reports whether the application imports files (Prowlarr does not).
func (i Instance) Imports() bool { return i.Kind == Radarr || i.Kind == Sonarr }

func (i Instance) root() string {
	v := "/api/v3"
	if i.Kind == Prowlarr {
		v = "/api/v1"
	}
	return strings.TrimRight(i.URL, "/") + v
}

var client = &http.Client{
	// Prowlarr searches wait for the slowest indexer.
	Timeout:   100 * time.Second,
	Transport: &http.Transport{MaxIdleConnsPerHost: 4, IdleConnTimeout: time.Minute},
	// A redirect usually means a login page or a missing URL base.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// ValidationFailure is an error that an *arr app reports about a setting.
type ValidationFailure struct {
	PropertyName        string `json:"propertyName"`
	ErrorMessage        string `json:"errorMessage"`
	DetailedDescription string `json:"detailedDescription"`
	IsWarning           bool   `json:"isWarning"`
	Severity            string `json:"severity"`
}

// ValidationError groups validation failures.
type ValidationError []ValidationFailure

func (v ValidationError) Error() string {
	var parts []string
	for _, f := range v {
		s := f.ErrorMessage
		if f.DetailedDescription != "" {
			s += " (" + f.DetailedDescription + ")"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " ; ")
}

func (v ValidationError) onlyWarnings() bool {
	for _, f := range v {
		if !f.IsWarning && f.Severity != "warning" {
			return false
		}
	}
	return len(v) > 0
}

// StatusError is an unexpected HTTP status.
type StatusError struct {
	Code int
	Msg  string
}

func (e *StatusError) Error() string { return e.Msg }

func (i Instance) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	u := i.root() + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return fmt.Errorf("%s : adresse invalide", i.Name)
	}
	req.Header.Set("X-Api-Key", i.APIKey)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("%s injoignable : %w", i.Name, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("%s : réponse interrompue : %w", i.Name, err)
	}
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		return &StatusError{res.StatusCode, i.Name + " : clé API refusée"}
	case res.StatusCode >= 300 && res.StatusCode < 400:
		return &StatusError{res.StatusCode, i.Name + " redirige vers une autre page : vérifie l'adresse et son éventuel préfixe (URL Base)"}
	case res.StatusCode >= 400:
		var v ValidationError
		if json.Unmarshal(raw, &v) == nil && len(v) > 0 {
			return v
		}
		var m struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &m)
		if m.Message == "" {
			m.Message = "HTTP " + strconv.Itoa(res.StatusCode)
		}
		return &StatusError{res.StatusCode, i.Name + " : " + m.Message}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s : la réponse n'est pas celle d'une API %s, vérifie l'adresse", i.Name, i.Kind)
	}
	return nil
}

// Test checks the address, the key and the type of application. It returns
// the application's version.
func (i Instance) Test(ctx context.Context) (string, error) {
	var s struct {
		AppName string `json:"appName"`
		Version string `json:"version"`
	}
	if err := i.do(ctx, "GET", "/system/status", nil, nil, &s); err != nil {
		var se *StatusError
		if errors.As(err, &se) && se.Code == http.StatusNotFound {
			return "", fmt.Errorf("%s : aucune API %s à cette adresse", i.Name, i.Kind)
		}
		return "", err
	}
	if s.AppName != "" && !strings.EqualFold(s.AppName, i.Kind) {
		return "", fmt.Errorf("cette adresse est celle de %s, pas de %s", s.AppName, i.Kind)
	}
	return s.Version, nil
}

// SeesFile reports whether the application finds the file name in dir. This
// proves that both containers mount the same folder at the same path.
func (i Instance) SeesFile(ctx context.Context, dir, name string) (bool, error) {
	q := url.Values{"path": {strings.TrimRight(dir, "/") + "/"}, "includeFiles": {"true"}}
	var r struct {
		Files []struct {
			Name string `json:"name"`
		} `json:"files"`
	}
	if err := i.do(ctx, "GET", "/filesystem", q, nil, &r); err != nil {
		return false, err
	}
	for _, f := range r.Files {
		if f.Name == name {
			return true, nil
		}
	}
	return false, nil
}

// Endpoint is how the *arr apps reach Conveyarr.
type Endpoint struct {
	URL      string // e.g. http://conveyarr:8585
	Username string
	Password string
}

// Connect creates or updates the Conveyarr download client in the application.
// The application tests the connection before it saves. Connect returns the
// names of the other enabled torrent clients.
func (i Instance) Connect(ctx context.Context, ep Endpoint) (others []string, err error) {
	u, err := url.Parse(ep.URL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("adresse de Conveyarr invalide, exemple : http://conveyarr:8585")
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	portN, _ := strconv.Atoi(port)

	var existing []map[string]any
	if err := i.do(ctx, "GET", "/downloadclient", nil, nil, &existing); err != nil {
		return nil, err
	}
	var target map[string]any
	others = []string{}
	for _, c := range existing {
		if c["name"] == ClientName {
			target = c
		} else if c["enable"] == true && c["protocol"] == "torrent" {
			name, _ := c["name"].(string)
			others = append(others, name)
		}
	}
	if target == nil {
		var schemas []map[string]any
		if err := i.do(ctx, "GET", "/downloadclient/schema", nil, nil, &schemas); err != nil {
			return nil, err
		}
		for _, s := range schemas {
			if s["implementation"] == "QBittorrent" {
				target = s
			}
		}
		if target == nil {
			return nil, fmt.Errorf("%s ne propose pas de client qBittorrent", i.Name)
		}
		target["name"] = ClientName
		target["priority"] = 1
		target["removeCompletedDownloads"] = true
		target["removeFailedDownloads"] = true
	}
	target["enable"] = true
	set := map[string]any{
		"host": u.Hostname(), "port": portN, "useSsl": u.Scheme == "https",
		"urlBase": strings.Trim(u.Path, "/"), "apiKey": "",
		"username": ep.Username, "password": ep.Password,
		"category": i.Category, "movieCategory": i.Category, "tvCategory": i.Category,
	}
	fields, _ := target["fields"].([]any)
	for _, f := range fields {
		if m, ok := f.(map[string]any); ok {
			if name, _ := m["name"].(string); name != "" {
				if v, ok := set[name]; ok {
					m["value"] = v
				}
			}
		}
	}

	method, path := "POST", "/downloadclient"
	if id, ok := target["id"].(float64); ok && id > 0 {
		method, path = "PUT", "/downloadclient/"+strconv.Itoa(int(id))
	}
	err = i.do(ctx, method, path, nil, target, nil)
	var v ValidationError
	if errors.As(err, &v) && v.onlyWarnings() {
		err = i.do(ctx, method, path, url.Values{"forceSave": {"true"}}, target, nil)
	}
	return others, err
}

// Connected reports whether the application has an enabled Conveyarr client.
func (i Instance) Connected(ctx context.Context) (bool, error) {
	var existing []struct {
		Name   string `json:"name"`
		Enable bool   `json:"enable"`
	}
	if err := i.do(ctx, "GET", "/downloadclient", nil, nil, &existing); err != nil {
		return false, err
	}
	for _, c := range existing {
		if c.Name == ClientName && c.Enable {
			return true, nil
		}
	}
	return false, nil
}

// Refresh makes the application look at its download clients now instead of at
// its next one-minute check.
func (i Instance) Refresh(ctx context.Context) error {
	return i.do(ctx, "POST", "/command", nil, map[string]string{"name": "RefreshMonitoredDownloads"}, nil)
}

// readPages refuses an incomplete or changing result, including repeated pages.
func readPages[T any](ctx context.Context, i Instance, path string, q url.Values, visit func(T) int) error {
	seen := map[int]bool{}
	total := -1
	q.Set("pageSize", "500")
	for page := 1; ; page++ {
		q.Set("page", strconv.Itoa(page))
		var r struct {
			Page    int  `json:"page"`
			Total   *int `json:"totalRecords"`
			Records []T  `json:"records"`
		}
		if err := i.do(ctx, "GET", path, q, nil, &r); err != nil {
			return err
		}
		incomplete := fmt.Errorf("%s : réponse incomplète (%s)", i.Name, path)
		if r.Records == nil || r.Total == nil || r.Page != 0 && r.Page != page || page > 1 && total != *r.Total {
			return incomplete
		}
		total = *r.Total
		for _, record := range r.Records {
			id := visit(record)
			if id <= 0 || seen[id] {
				return incomplete
			}
			seen[id] = true
		}
		if len(seen) == total {
			return nil
		}
		if len(r.Records) == 0 || len(seen) > total {
			return incomplete
		}
	}
}

// QueueItem groups all episodes of the same download.
type QueueItem struct {
	ID         int       `json:"id"`
	DownloadID string    `json:"downloadId"`
	Client     string    `json:"downloadClient"`
	Protocol   string    `json:"protocol"`
	Added      time.Time `json:"added"`
	State      string    `json:"trackedDownloadState"`
	Messages   []struct {
		Title    string   `json:"title"`
		Messages []string `json:"messages"`
	} `json:"statusMessages"`
}

// Current checks the grab time, which the applications return in whole seconds.
func (q QueueItem) Current(added time.Time) bool {
	return q.ID > 0 && q.Client == ClientName && q.Protocol == "torrent" && !added.IsZero() && !q.Added.Before(added.Truncate(time.Second))
}

// Reasons returns the import messages without duplicates.
func (q QueueItem) Reasons() []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range q.Messages {
		details := m.Messages
		if len(details) == 0 {
			details = []string{""}
		}
		for _, s := range details {
			if m.Title != "" {
				if s == "" {
					s = m.Title
				} else {
					s = m.Title + " : " + s
				}
			}
			if s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return out
}

// Queue returns the queue indexed by lowercase info hash.
func (i Instance) Queue(ctx context.Context) (map[string]QueueItem, error) {
	out := map[string]QueueItem{}
	q := url.Values{"includeUnknownMovieItems": {"true"}, "includeUnknownSeriesItems": {"true"}}
	err := readPages(ctx, i, "/queue", q, func(it QueueItem) int {
		h := strings.ToLower(it.DownloadID)
		if prev, ok := out[h]; ok {
			if prev.Client != it.Client || prev.Protocol != it.Protocol || !prev.Added.Equal(it.Added) {
				prev.ID = 0 // ambiguous ownership
			}
			if prev.State == "imported" || it.State == "importBlocked" {
				prev.State = it.State
			}
			prev.Messages = append(prev.Messages, it.Messages...)
			out[h] = prev
		} else if h != "" {
			out[h] = it
		}
		return it.ID
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ErrPartial means that some files were imported but the set is unconfirmed.
var ErrPartial = errors.New("import incomplet, vérifie les épisodes dans Sonarr")

// Imported checks the latest event for every episode grabbed in this attempt.
func (i Instance) Imported(ctx context.Context, hash string, added, done time.Time) (bool, error) {
	type event struct {
		ID         int
		DownloadID string
		EpisodeID  int
		EventType  string
		Date       time.Time
		Data       struct{ DownloadClientName string }
	}
	q := url.Values{"downloadId": {strings.ToUpper(hash)}}
	latest := map[int]event{}
	grabbed, imported := false, false
	err := readPages(ctx, i, "/history", q, func(e event) int {
		if !strings.EqualFold(e.DownloadID, hash) {
			return 0
		}
		if e.Date.Before(added.Truncate(time.Second)) {
			return e.ID
		}
		switch e.EventType {
		case "grabbed":
			grabbed = true
		case "downloadFolderImported":
			if !e.Date.After(done) || done.IsZero() {
				return e.ID
			}
			imported = true
		case "downloadFailed", "downloadIgnored":
		default:
			return e.ID
		}
		if e.Data.DownloadClientName != "" && e.Data.DownloadClientName != ClientName || i.Kind == Sonarr && e.EpisodeID <= 0 {
			return 0
		}
		prev := latest[e.EpisodeID]
		if e.Date.After(prev.Date) || e.Date.Equal(prev.Date) && e.ID > prev.ID {
			latest[e.EpisodeID] = e
		}
		return e.ID
	})
	if err != nil || !imported {
		return false, err
	}
	if i.Kind == Sonarr && !grabbed {
		return false, ErrPartial
	}
	for _, e := range latest {
		if e.EventType != "downloadFolderImported" {
			if i.Kind == Sonarr {
				return false, ErrPartial
			}
			return false, nil
		}
	}
	return true, nil
}

// Blocklist asks the application to reject a queued release.
func (i Instance) Blocklist(ctx context.Context, queueID int) error {
	q := url.Values{"removeFromClient": {"true"}, "blocklist": {"true"}, "skipRedownload": {"false"}}
	return i.do(ctx, "DELETE", "/queue/"+strconv.Itoa(queueID), q, nil, nil)
}

// Release is a Prowlarr search result.
type Release struct {
	GUID        string    `json:"guid"`
	Title       string    `json:"title"`
	Size        int64     `json:"size"`
	Indexer     string    `json:"indexer"`
	Seeders     int       `json:"seeders"`
	Leechers    int       `json:"leechers"`
	PublishDate time.Time `json:"publishDate"`
	DownloadURL string    `json:"downloadUrl"`
	MagnetURL   string    `json:"magnetUrl"`
	InfoHash    string    `json:"infoHash"`
	InfoURL     string    `json:"infoUrl"`
	Protocol    string    `json:"protocol"`
	Categories  []struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	} `json:"categories"`
}

// Search queries every indexer of Prowlarr and keeps the torrents.
func (i Instance) Search(ctx context.Context, query string, categories []string) ([]Release, error) {
	q := url.Values{"query": {query}, "type": {"search"}, "limit": {"200"}}
	for _, c := range categories {
		q.Add("categories", c)
	}
	var all []Release
	if err := i.do(ctx, "GET", "/search", q, nil, &all); err != nil {
		return nil, err
	}
	out := all[:0]
	for _, r := range all {
		if r.Protocol == "torrent" && (r.DownloadURL != "" || r.MagnetURL != "") {
			out = append(out, r)
		}
	}
	return out, nil
}
