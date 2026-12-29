// Package arr talks to the *arr applications.
package arr

import (
	"bytes"
	"cmp"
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
	Lidarr   = "lidarr"
	Readarr  = "readarr"
	Whisparr = "whisparr"
	Prowlarr = "prowlarr"
)

// ClientName is the name of the download client that Conveyarr creates.
const ClientName = "Conveyarr"

// Instance is a configured application.
type Instance struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	APIKey     string `json:"apiKey"`
	Category   string `json:"category"`
	ClientID   int    `json:"clientId,omitempty"`
	SABID      int    `json:"sabId,omitempty"`
	Provider   string `json:"provider,omitempty"`
	CachedOnly *bool  `json:"cachedOnly,omitempty"` // nil inherits the general setting
	Plex       bool   `json:"plex,omitempty"`
	Streaming  bool   `json:"streaming,omitempty"`
}

func (i Instance) CanStream() bool { return i.Kind == Radarr || i.Kind == Sonarr || i.Kind == Whisparr }

// Imports reports whether the application imports files (Prowlarr does not).
func (i Instance) Imports() bool {
	switch i.Kind {
	case Radarr, Sonarr, Lidarr, Readarr, Whisparr:
		return true
	}
	return false
}

func (i Instance) root() string {
	v := "/api/v3"
	if i.Kind == Prowlarr || i.Kind == Lidarr || i.Kind == Readarr {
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
		// Proxies may quote the request, including credentials.
		if i.APIKey != "" && bytes.Contains(raw, []byte(i.APIKey)) {
			return &StatusError{res.StatusCode, i.Name + " : HTTP " + strconv.Itoa(res.StatusCode)}
		}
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
		if len(bytes.TrimSpace(raw)) == 0 || json.Valid(raw) {
			return nil
		}
		return fmt.Errorf("%s : réponse inattendue de l’application", i.Name)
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
	major, minor, _ := strings.Cut(s.Version, ".")
	minor, _, _ = strings.Cut(minor, ".")
	_, majorErr := strconv.ParseUint(major, 10, 32)
	_, minorErr := strconv.ParseUint(minor, 10, 32)
	if majorErr != nil || minorErr != nil {
		return "", fmt.Errorf("%s : la réponse n'est pas celle d'une API %s, vérifie l'adresse", i.Name, i.Kind)
	}
	return s.Version, nil
}

// SeesFile reports whether the application finds the file name in dir.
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
	if r.Files == nil {
		return false, errors.New("liste des fichiers illisible")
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
	SABKey   string
}

func (ep Endpoint) fields(category string) (map[string]any, error) {
	u, err := url.Parse(ep.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(ep.URL, "?#") || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("adresse de Conveyarr invalide, exemple : http://conveyarr:8585")
	}
	host := u.Hostname()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return nil, errors.New("port de Conveyarr invalide")
	}
	return map[string]any{
		"host": host, "port": float64(n), "useSsl": u.Scheme == "https",
		"urlBase": strings.Trim(u.Path, "/"), "apiKey": "",
		"username": ep.Username, "password": ep.Password,
		"category": category, "movieCategory": category, "tvCategory": category, "musicCategory": category,
	}, nil
}

// Keep fields specific to each application and the user's other settings.
type downloadClient map[string]any

func (c downloadClient) id() int {
	id, _ := c["id"].(float64)
	return int(id)
}

func (c downloadClient) fields() map[string]map[string]any {
	out := map[string]map[string]any{}
	fields, _ := c["fields"].([]any)
	for _, f := range fields {
		m, _ := f.(map[string]any)
		if name, ok := m["name"].(string); ok {
			out[name] = m
		}
	}
	return out
}

// has compares one field. The applications leave out empty values.
func (c downloadClient) has(want map[string]any, keys ...string) bool {
	got := c.fields()
	for _, key := range keys {
		v := got[key]["value"]
		if s, ok := v.(string); ok && key == "urlBase" {
			v = strings.Trim(s, "/")
		}
		if v != want[key] && (v != nil || want[key] != "" && want[key] != false) {
			return false
		}
	}
	return true
}

type clientKind struct {
	implementation, protocol, name string
	id                             int
}

func (i Instance) qbit() clientKind {
	return clientKind{"QBittorrent", "torrent", ClientName, i.ClientID}
}

func (i Instance) sab() clientKind {
	return clientKind{"Sabnzbd", "usenet", ClientName + " Usenet", i.SABID}
}

// Newer Lidarr versions use the protocol class name.
func protocolMatches(got any, want string) bool {
	return got == want || want == "torrent" && got == "TorrentDownloadProtocol" || want == "usenet" && got == "UsenetDownloadProtocol"
}

func (c downloadClient) is(k clientKind) bool {
	return c.id() > 0 && c["implementation"] == k.implementation && protocolMatches(c["protocol"], k.protocol)
}

// matches reports whether the client is enabled with the requested settings.
func (c downloadClient) matches(ep Endpoint, i Instance, k clientKind) bool {
	want, err := ep.fields(i.Category)
	category := "category"
	switch i.Kind {
	case Radarr:
		category = "movieCategory"
	case Sonarr:
		category = "tvCategory"
	case Lidarr, Readarr:
		category = "musicCategory" // Readarr kept Lidarr's field name.
	case Whisparr:
		category = "tvCategory" // v2 tracks episodes, v3 tracks movies.
		if c.fields()["movieCategory"] != nil {
			category = "movieCategory"
		}
	}
	return err == nil && c.is(k) && c["enable"] == true && c.has(want, "host", "port", "useSsl", "urlBase", category)
}

// client finds our download client by its address, or by its ID as long as it
// keeps its name. The user may rename it, and an application outlives a new
// installation of Conveyarr. It also returns the other enabled clients of that protocol.
func (i Instance) client(ctx context.Context, k clientKind, urls ...string) (downloadClient, []string, error) {
	var clients []downloadClient
	if err := i.do(ctx, "GET", "/downloadclient", nil, nil, &clients); err != nil {
		return nil, nil, err
	}
	if clients == nil {
		return nil, nil, errors.New("liste des clients illisible")
	}
	var target downloadClient
	best := 0
	for _, c := range clients {
		if !c.is(k) {
			continue
		}
		rank := 0
		for _, u := range urls {
			if want, err := (Endpoint{URL: u}).fields(""); err == nil && c.has(want, "host", "port", "urlBase") {
				rank = 1
			}
		}
		if c["name"] == k.name && (rank > 0 || c.id() == k.id) {
			rank = 2
		}
		if rank > 0 && c.id() == k.id {
			rank = 3
		}
		if rank > best {
			target, best = c, rank
		}
	}
	others := []string{}
	for _, c := range clients {
		name, _ := c["name"].(string)
		switch {
		case target != nil && c.id() == target.id():
		case strings.EqualFold(name, k.name):
			return nil, nil, fmt.Errorf("un autre client s’appelle %s dans %s. Renomme-le puis réessaie", k.name, i.Name)
		case c["enable"] == true && protocolMatches(c["protocol"], k.protocol):
			others = append(others, name)
		}
	}
	return target, others, nil
}

// ClientStatus returns the ID and name of our client in the application, empty
// if there is none, and whether it has the requested settings.
func (i Instance) ClientStatus(ctx context.Context, ep Endpoint) (id int, name string, connected bool, err error) {
	return i.status(ctx, ep, i.qbit())
}

func (i Instance) SABStatus(ctx context.Context, ep Endpoint) (int, string, bool, error) {
	return i.status(ctx, ep, i.sab())
}

func (i Instance) status(ctx context.Context, ep Endpoint, k clientKind) (id int, name string, connected bool, err error) {
	c, _, err := i.client(ctx, k, ep.URL)
	name, _ = c["name"].(string)
	return c.id(), name, c.matches(ep, i, k), err
}

type Connection struct {
	SABID   int
	ID      int
	Others  []string
	Warning string
}

// Connect creates or updates the clients and checks the saved resources.
func (i Instance) Connect(ctx context.Context, ep Endpoint, previousURL string) (Connection, error) {
	result, err := i.connect(ctx, ep, previousURL, i.qbit())
	if err != nil || !i.Imports() || ep.SABKey == "" {
		return result, err
	}
	sab, err := i.connect(ctx, ep, previousURL, i.sab())
	if err != nil {
		return result, fmt.Errorf("qBittorrent est configuré, mais la connexion SABnzbd a échoué. %s", strings.ReplaceAll(err.Error(), ep.SABKey, "***"))
	}
	result.SABID = sab.ID
	result.Others = append(result.Others, sab.Others...)
	if sab.Warning != "" {
		result.Warning = strings.TrimSpace(result.Warning + " " + strings.ReplaceAll(sab.Warning, ep.SABKey, "***"))
	}
	return result, nil
}

func (i Instance) connect(ctx context.Context, ep Endpoint, previousURL string, k clientKind) (Connection, error) {
	var result Connection
	set, err := ep.fields(i.Category)
	if err != nil {
		return result, err
	}
	if k.protocol == "usenet" {
		set["username"], set["password"], set["apiKey"] = "", "", ep.SABKey
	}
	target, others, err := i.client(ctx, k, previousURL, ep.URL)
	if err != nil {
		return result, err
	}
	result.Others = others
	method, path := "POST", "/downloadclient"
	if target == nil {
		var schemas []downloadClient
		if err := i.do(ctx, "GET", "/downloadclient/schema", nil, nil, &schemas); err != nil {
			return result, err
		}
		for _, s := range schemas {
			if s["implementation"] == k.implementation {
				target = s
			}
		}
		if target == nil {
			return result, fmt.Errorf("%s ne propose pas de client %s", i.Name, k.implementation)
		}
		target["name"] = k.name
		target["priority"] = 1
		target["removeCompletedDownloads"] = true
		target["removeFailedDownloads"] = true
	} else {
		method, path = "PUT", "/downloadclient/"+strconv.Itoa(target.id())
	}
	target["enable"] = true
	for name, field := range target.fields() {
		if v, ok := set[name]; ok {
			field["value"] = v
		}
	}
	var saved downloadClient
	err = i.do(ctx, method, path, nil, target, &saved)
	var v ValidationError
	if errors.As(err, &v) && v.onlyWarnings() {
		result.Warning = v.Error()
		err = i.do(ctx, method, path, url.Values{"forceSave": {"true"}}, target, &saved)
	}
	if err != nil {
		return result, err
	}
	if method == "PUT" && saved.id() != target.id() || saved["name"] != target["name"] || !saved.matches(ep, i, k) {
		return result, errors.New("vérifie le client dans l’application, les réglages demandés ne sont pas confirmés")
	}
	result.ID = saved.id()
	return result, nil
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

// QueueItem groups all entries of the same download.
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

// clockSkew is the tolerated difference between the clocks of the application
// and of Conveyarr.
const clockSkew = time.Minute

// Fresh reports whether the entry can belong to a download added at that time.
// A torrent that the application did not grab itself has no date.
func (q QueueItem) Fresh(added time.Time) bool {
	return q.Added.IsZero() || !q.Added.Before(added.Add(-clockSkew))
}

// Reportable reports whether the entry is a grab handled by our own client. The
// application deletes the data of a blocklisted entry, whoever holds it.
func (q QueueItem) Reportable(client, protocol string, added time.Time) bool {
	return q.ID > 0 && client != "" && q.Client == client && protocolMatches(q.Protocol, protocol) && !q.Added.IsZero() && q.Fresh(added)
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
	q := url.Values{}
	switch i.Kind {
	case Lidarr:
		q.Set("includeUnknownArtistItems", "true")
	case Readarr:
		q.Set("includeUnknownAuthorItems", "true")
	default:
		// Whisparr v2 and v3 each understand one of these flags.
		q.Set("includeUnknownMovieItems", "true")
		q.Set("includeUnknownSeriesItems", "true")
	}
	err := readPages(ctx, i, "/queue", q, func(it QueueItem) int {
		// Lidarr and Readarr use different names for these queue states.
		switch it.State {
		case "importFailed":
			it.State = "importBlocked"
		case "downloadFailed":
			it.State = "failed"
		case "downloadFailedPending":
			it.State = "failedPending"
		}
		h := strings.ToLower(it.DownloadID)
		if prev, ok := out[h]; ok {
			if prev.Client != it.Client || prev.Protocol != it.Protocol || !prev.Added.Equal(it.Added) {
				prev.ID = 0 // ambiguous ownership
			}
			if prev.State != it.State {
				prev.State = "importBlocked"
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

// ErrPartial means the application has not confirmed the whole import.
var ErrPartial = errors.New("import incomplet, vérifie les fichiers dans l’application")

// Imported reports whether every item of the download was imported, from its
// latest event. An import before the last grab belongs to a previous download.
func (i Instance) Imported(ctx context.Context, hash string, added time.Time) (bool, error) {
	// Lidarr grabs and confirms whole albums (trackId 0). A single imported
	// track must not replace the grab or an incomplete album notification.
	type item struct {
		EpisodeID, MovieID, AlbumID, TrackID, BookID int
	}
	type event struct {
		item
		ID         int
		DownloadID string
		EventType  string
		Date       time.Time
		success    bool
	}
	latest := map[item]event{}
	started := false
	err := readPages(ctx, i, "/history", url.Values{"downloadId": {strings.ToUpper(hash)}}, func(e event) int {
		if !strings.EqualFold(e.DownloadID, hash) {
			return 0
		}
		if e.Date.Before(added.Add(-clockSkew)) {
			return e.ID
		}
		switch i.Kind {
		case Lidarr:
			e.success = e.EventType == "trackFileImported" || e.EventType == "downloadImported"
		case Readarr:
			e.success = e.EventType == "bookFileImported" || e.EventType == "downloadImported"
		default:
			e.success = e.EventType == "downloadFolderImported"
		}
		switch {
		case e.success, e.EventType == "albumImportIncomplete", e.EventType == "bookImportIncomplete":
			started = true
		case e.EventType == "grabbed", e.EventType == "downloadFailed", e.EventType == "downloadIgnored":
		default:
			return e.ID
		}
		if prev := latest[e.item]; e.Date.After(prev.Date) || e.Date.Equal(prev.Date) && e.ID > prev.ID {
			latest[e.item] = e
		}
		return e.ID
	})
	if err != nil || !started {
		return false, err
	}
	for _, e := range latest {
		if !e.success {
			if i.Kind != Radarr {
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

// Media describes a release for notifications. Everything may be empty.
type Media struct {
	Title   string
	Episode string // or the season
	Quality string
	Poster  string // on a public site
	Link    string
}

// Do not forward application credentials or signed links to an alert service.
func (i Instance) coverURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	if i.APIKey != "" && strings.Contains(u.Path, i.APIKey) {
		return ""
	}
	// The original weighs several megabytes.
	return strings.Replace(raw, "image.tmdb.org/t/p/original/", "image.tmdb.org/t/p/w500/", 1)
}

// Media reads the name of a release as the application does.
func (i Instance) Media(ctx context.Context, release string) (Media, error) {
	type work struct {
		Title       string
		Year        int
		TmdbID      int
		Images      []struct{ CoverType, RemoteURL, URL string }
		RemoteCover string
	}
	type info struct {
		Quality                                       struct{ Quality struct{ Name string } }
		ArtistName, AlbumTitle, AuthorName, BookTitle string
	}
	var r struct {
		Movie, Series *work
		Episodes      []struct {
			SeasonNumber, EpisodeNumber int
			Title                       string
		}
		ParsedMovieInfo, ParsedEpisodeInfo info
		ParsedAlbumInfo, ParsedBookInfo    info
		Artist                             struct{ ArtistName string }
		Author                             struct{ AuthorName string }
		Albums, Books                      []work
	}
	if err := i.do(ctx, "GET", "/parse", url.Values{"title": {release}}, nil, &r); err != nil {
		return Media{}, err
	}
	m := Media{Quality: cmp.Or(r.ParsedMovieInfo.Quality.Quality.Name, r.ParsedEpisodeInfo.Quality.Quality.Name,
		r.ParsedAlbumInfo.Quality.Quality.Name, r.ParsedBookInfo.Quality.Quality.Name)}
	if m.Quality == "Unknown" {
		m.Quality = ""
	}
	w, page := r.Movie, "movie"
	if w == nil {
		w, page = r.Series, "tv"
	}
	if i.Kind == Lidarr || i.Kind == Readarr {
		creator := cmp.Or(r.Artist.ArtistName, r.Author.AuthorName, r.ParsedAlbumInfo.ArtistName, r.ParsedBookInfo.AuthorName)
		works := r.Albums
		if i.Kind == Readarr {
			works = r.Books
		}
		switch len(works) {
		case 0:
			w = &work{Title: cmp.Or(r.ParsedAlbumInfo.AlbumTitle, r.ParsedBookInfo.BookTitle)}
		case 1:
			w = &works[0]
		default:
			var titles []string
			for _, entry := range works {
				titles = append(titles, entry.Title)
			}
			w = &work{Title: strings.Join(titles, ", ")}
		}
		m.Title = cmp.Or(w.Title, creator)
		if creator != "" && w.Title != "" {
			m.Title = creator + " — " + w.Title
		}
	} else if w != nil {
		m.Title = w.Title
	} else {
		return m, nil
	}
	if r.Movie != nil && w.Year > 0 {
		m.Title = fmt.Sprintf("%s (%d)", w.Title, w.Year)
	}
	if w.TmdbID > 0 {
		m.Link = fmt.Sprintf("https://www.themoviedb.org/%s/%d", page, w.TmdbID)
	}
	for _, img := range w.Images {
		if img.CoverType == "poster" || img.CoverType == "cover" {
			// Readarr's /parse returns the original URL in url.
			m.Poster = i.coverURL(cmp.Or(img.RemoteURL, img.URL))
			if m.Poster != "" {
				break
			}
		}
	}
	if m.Poster == "" {
		m.Poster = i.coverURL(w.RemoteCover)
	}
	if n := len(r.Episodes); n == 1 {
		e := r.Episodes[0]
		m.Episode = fmt.Sprintf("S%02dE%02d", e.SeasonNumber, e.EpisodeNumber)
		if e.Title != "" {
			m.Episode += ", " + e.Title
		}
	} else if n > 1 {
		m.Episode = fmt.Sprintf("%d épisodes", n)
		if s := r.Episodes[0].SeasonNumber; s == r.Episodes[n-1].SeasonNumber {
			m.Episode = fmt.Sprintf("Saison %d, %s", s, m.Episode)
		}
	}
	return m, nil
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

// Search keeps releases that Conveyarr can download.
func (i Instance) Search(ctx context.Context, query string, categories []string, usenet bool) ([]Release, error) {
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
		if r.Protocol == "torrent" && (r.DownloadURL != "" || r.MagnetURL != "") || usenet && r.Protocol == "usenet" && r.DownloadURL != "" {
			out = append(out, r)
		}
	}
	return out, nil
}
