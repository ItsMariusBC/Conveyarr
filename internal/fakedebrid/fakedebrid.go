// Package fakedebrid imitates the seedbox APIs for tests and development
// without an account. Each service has its own torrents.
//
// Every folder or file of Dir is a torrent that a magnet finds by its display
// name (dn). Some words in the name change the behaviour:
//
//	SLOW    not cached: progresses during Delay, one file after the other
//	DEAD    not cached: never progresses
//	FAILED  transfer failed (Premiumize and AllDebrid)
//	BANNED  refused with infringingFile
//	RAR     stays packed after a second selection (Real-Debrid only)
//	META    its files are unknown for the first three seconds
//	PARTIAL only the first file is known at addition
//	PREPARE queued, verifying, then seeding after Delay
//	MAINT   the server is under maintenance
//	CACHED  accepts the bare hash printed by the demo
//	EXPIRED the first link is already expired
//	QUEUED  waits in the queue during Delay (TorBox only)
//	PAUSED  not cached: paused until it is resumed (TorBox only)
//	PRIVATE comes from a private tracker (TorBox only)
//	EXPIRING is deleted by the service in two days (TorBox only)
package fakedebrid

import (
	"archive/zip"
	"cmp"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

// Server is the fake API. Set its fields before the first request.
type Server struct {
	Dir   string
	Delay time.Duration
	// Ratio, when set, is that of every finished torrent instead of growing.
	Ratio float64
	// Slots, when set, is how many torrents may download or seed at once. Those
	// already cached do not count.
	Slots int
	// Fault, when set, may refuse a request: it returns an HTTP status and an
	// API error code, or 0.
	Fault func(r *http.Request) (int, string)

	mu       sync.Mutex
	torrents map[string]*entry // by torrent ID
	links    map[string]*entry
	box      map[string]*entry // the same for TorBox
	real     map[string]*entry // Real-Debrid
	pm       map[string]*entry // Premiumize
	magnets  map[string]*entry // AllDebrid
	calls    map[string]int
	added    int
}

type entry struct {
	id, name, hash string
	link           string
	usenet         bool
	added          time.Time
	created        time.Time
	files          []file
	links          int  // link requests on TorBox or archive preparation on Real-Debrid
	started        bool // out of TorBox's queue
	waits          bool // for a slot, TorBox only
	stopped        bool // no longer seeds, TorBox only

	wait     bool            // for its files to be chosen
	unwanted map[string]bool // by file ID
	zips     int             // asked for
	label    string          // the name given by the user, TorBox only
	tags     []string
	hashes   []string
	airlock  bool
}

type file struct {
	id, rel string
	path    string
	size    int64
}

// Calls returns how many times each endpoint was called.
func (s *Server) Calls() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.calls)
}

// Names returns the names of the torrents in the seedbox.
func (s *Server) Names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, e := range s.torrents {
		out = append(out, e.name)
	}
	slices.Sort(out)
	return out
}

func send(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func refuse(w http.ResponseWriter, status int, code string) {
	send(w, status, map[string]any{"success": false, "error": code, "error_description": code})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/v4/") || strings.HasPrefix(r.URL.Path, "/v4.1/") {
		s.alldebrid(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/rest/1.0/") {
		s.realdebrid(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/v1/api/") {
		s.torbox(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/api/v2/") {
		s.premiumize(w, r)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v2")
	endpoint := path
	if strings.HasPrefix(path, "/downloader/") && strings.HasSuffix(path, "/remove") {
		endpoint = "/downloader/remove"
	} else if strings.HasPrefix(path, "/dl/") {
		endpoint = "/dl"
	} else if _, last, _ := strings.Cut(strings.TrimPrefix(path, "/seedbox/"), "/"); last == "remove" || last == "zip" || last == "config" {
		endpoint = "/" + last
	}
	s.mu.Lock()
	if s.torrents == nil {
		s.torrents, s.calls = map[string]*entry{}, map[string]int{}
	}
	s.calls[endpoint]++
	s.mu.Unlock()

	if s.Fault != nil {
		if status, code := s.Fault(r); status != 0 {
			refuse(w, status, code)
			return
		}
	}
	method := "GET"
	switch endpoint {
	case "/seedbox/add", "/zip", "/config", "/downloader/add":
		method = "POST"
	case "/remove", "/downloader/remove":
		method = "DELETE"
	case "/dl":
		if r.Method == "HEAD" {
			method = "HEAD"
		}
	}
	if r.Method != method {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if endpoint == "/dl" {
		s.download(w, r, strings.TrimPrefix(path, "/dl/"))
		return
	}
	if r.Header.Get("Authorization") == "" || r.Header.Get("Authorization") == "Bearer bad" {
		refuse(w, 401, "badToken")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.HasPrefix(endpoint, "/downloader/") {
		s.downloader(w, r, endpoint)
		return
	}
	switch endpoint {
	case "/account/infos":
		send(w, 200, ok(map[string]any{"username": "demo", "accountType": 1, "premiumLeft": 180 * 86400}))
	case "/seedbox/limits":
		limits := map[string]any{
			"usagePercent": lim(4.3, 100), "dayCount": lim(2, 50), "daySize": lim(12e9, 429496729600), "monthCount": lim(6, 600), "monthSize": lim(118e9, 2748779069440),
		}
		if s.Slots > 0 {
			limits["activeTransferCount"] = lim(float64(active(s.torrents)), float64(s.Slots))
		}
		send(w, 200, ok(limits))
	case "/seedbox/stats":
		send(w, 200, ok(map[string]any{"size": 4617948836659.2, "count": 1963, "files": 5889, "privateUploadSize": 21e9, "privateDownloadSize": 14e9}))
	case "/zip", "/config":
		s.configure(w, r, strings.Split(path, "/")[2], endpoint)
	case "/seedbox/add":
		s.add(w, r)
	case "/seedbox/list", "/seedbox/activity":
		s.page(w, r, endpoint)
	case "/remove":
		ids := splitIDs(strings.TrimSuffix(strings.TrimPrefix(path, "/seedbox/"), "/remove"))
		if !s.knownIDs(ids) {
			refuse(w, 404, "badId")
			return
		}
		for _, id := range ids {
			delete(s.torrents, id)
		}
		send(w, 200, ok(ids))
	default:
		refuse(w, 404, "unknowR")
	}
}

func splitIDs(raw string) []string {
	if strings.HasPrefix(raw, "[") {
		var ids []string
		if json.Unmarshal([]byte(raw), &ids) != nil {
			return nil
		}
		return ids
	}
	return strings.Split(raw, ",")
}

// Simulate badId for the whole request, including a mixed removal.
func (s *Server) knownIDs(ids []string) bool {
	for _, id := range ids {
		if s.torrents[id] == nil {
			return false
		}
	}
	return len(ids) != 0
}

// configure prepares a ZIP, or starts a torrent without its unwanted files.
func (s *Server) configure(w http.ResponseWriter, r *http.Request, id, endpoint string) {
	var body struct {
		IDs      *string `json:"ids"`
		Unwanted *string `json:"files-unwanted"`
	}
	e := s.torrents[id]
	if e == nil {
		refuse(w, 404, "badId")
		return
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.IDs == nil && body.Unwanted == nil || endpoint == "/config" && !e.wait {
		refuse(w, 400, "badArguments")
		return
	}
	if endpoint == "/config" {
		e.wait, e.added, e.unwanted = false, time.Now(), map[string]bool{}
		for _, f := range splitIDs(*body.Unwanted) {
			e.unwanted[f] = true
		}
		send(w, 200, ok([]any{}))
		return
	}
	zip := map[string]any{"status": "create", "name": e.name + ".zip", "size": total(e), "downloadUrl": ""}
	if e.zips++; e.zips > 1 {
		zip["status"], zip["downloadUrl"] = "ready", fmt.Sprintf("http://%s/dl/%s.zip", r.Host, e.id)
	}
	send(w, 200, ok(zip))
}

func (s *Server) page(w http.ResponseWriter, r *http.Request, endpoint string) {
	q := r.URL.Query()
	page, err := strconv.Atoi(cmp.Or(q.Get("page"), "0"))
	size, sizeErr := strconv.Atoi(cmp.Or(q.Get("perPage"), "100"))
	ids := splitIDs(q.Get("ids"))
	if err != nil || page < 0 || sizeErr != nil || size < 20 || size > 500 || len(ids) > 500 {
		refuse(w, 400, "badArguments")
		return
	}
	var entries []*entry
	all := q.Get("ids") == ""
	if all {
		entries = slices.SortedFunc(maps.Values(s.torrents), func(a, b *entry) int { return strings.Compare(a.id, b.id) })
	} else {
		if !s.knownIDs(ids) {
			refuse(w, 404, "badId")
			return
		}
		for _, id := range ids {
			entries = append(entries, s.torrents[id])
		}
	}
	pages := (len(entries) + size - 1) / size
	next := -1
	if page < pages-1 {
		next = page + 1
	}
	start := min(min(page, pages)*size, len(entries))
	entries = entries[start:min(start+size, len(entries))]
	var value any
	if endpoint == "/seedbox/activity" {
		value = s.activity(entries)
	} else {
		list := []any{}
		for _, e := range entries {
			list = append(list, s.describe(e, r, all))
		}
		value = list
	}
	res := ok(value)
	res["pagination"] = map[string]int{"page": page, "pages": pages, "next": next, "previous": page - 1}
	send(w, 200, res)
}

func (s *Server) activity(entries []*entry) any {
	out := map[string]any{}
	for _, e := range entries {
		pct, files := s.progress(e)
		speed := 0
		if pct > 0 && pct < 100 {
			speed = 12_000_000
		}
		if !e.known() {
			files = []float64{}
		}
		ratio, up := s.shared(e, pct)
		out[e.id] = map[string]any{"uploadRatio": ratio, "peersConnected": 3, "downloadSpeed": speed, "uploadSpeed": up,
			"status": s.status(e, pct), "wait": e.wait, "act_progress": false, "size": total(e), "files": files, "downloadPercent": pct, "zip": map[string]any{}}
	}
	if len(out) == 0 {
		return []any{}
	}
	return out
}

// Delete removes a torrent by name, as its owner could do on the website.
func (s *Server) Delete(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.torrents, func(_ string, e *entry) bool { return e.name == name })
}

// known reports whether the metadata has arrived.
func (e *entry) known() bool {
	return !strings.Contains(e.name, "META") || time.Since(e.added) > 3*time.Second
}

func ok(v any) map[string]any { return map[string]any{"success": true, "value": v} }

func lim(cur, max float64) map[string]float64 {
	return map[string]float64{"current": cur, "value": max}
}

func total(e *entry) (n int64) {
	for _, f := range e.files {
		n += f.size
	}
	return n
}

// active counts the torrents that take a slot.
func active(torrents map[string]*entry) (n int) {
	for _, e := range torrents {
		if !inCache(e) && !e.waits && !e.stopped {
			n++
		}
	}
	return n
}

// shared returns the ratio of a torrent, which grows by one every half hour, and
// the speed of its upload.
func (s *Server) shared(e *entry, pct float64) (ratio float64, speed int) {
	if pct < 100 || inCache(e) && !strings.Contains(e.name, "PREPARE") {
		return 0, 0
	}
	if s.Ratio > 0 || s.Delay == 0 {
		return max(s.Ratio, 1), 0
	}
	ratio = float64(max(0, time.Since(e.added)-s.Delay)) / float64(30*time.Minute)
	return math.Round(ratio*100) / 100, int(total(e) / 1800)
}

func (s *Server) status(e *entry, pct float64) int {
	if e.wait {
		return 0
	}
	if strings.Contains(e.name, "PREPARE") {
		if pct >= 100 {
			return 8
		}
		if time.Since(e.added) < s.Delay/2 {
			return 1
		}
		return 2
	}
	if pct >= 100 {
		if inCache(e) {
			return 100
		}
		return 8
	}
	return 4
}

func (s *Server) progress(e *entry) (float64, []float64) {
	files := make([]float64, len(e.files))
	pct := 100.0
	switch {
	case e.wait, !e.known(), strings.Contains(e.name, "DEAD"), strings.Contains(e.name, "MAINT"):
		pct = 0
	case strings.Contains(e.name, "PREPARE") && time.Since(e.added) < s.Delay:
		pct = 0
	case strings.Contains(e.name, "SLOW") && s.Delay > 0:
		pct = min(100, 100*float64(time.Since(e.added))/float64(s.Delay))
	}
	left := float64(total(e)) * pct / 100
	for i, f := range e.files {
		if e.unwanted[f.id] {
			files[i] = 0
		} else if pct == 100 || f.size == 0 {
			files[i] = 100
		} else {
			files[i] = min(100, max(0, left*100/float64(f.size)))
		}
		left -= float64(f.size)
	}
	return pct, files
}

// describe builds a torrent object. Without explicit ids, the real API
// replaces the files of a big torrent by a single ZIP.
func (s *Server) describe(e *entry, r *http.Request, all bool) map[string]any {
	pct, percents := s.progress(e)
	var root []map[string]any
	folders := map[string]map[string]any{}
	for i, f := range e.files {
		if i == 1 && r.Method == "POST" && strings.Contains(e.name, "PARTIAL") {
			pct = 100 * float64(e.files[0].size) / float64(max(total(e), 1))
			break
		}
		item := map[string]any{"type": "file", "id": f.id, "name": filepath.Base(f.rel), "size": f.size, "downloaded": false, "downloadPercent": percents[i], "i": i, "downloadUrl": ""}
		if percents[i] >= 100 {
			link := fmt.Sprintf("http://%s/dl/%s/%s", r.Host, f.id, url.PathEscape(filepath.Base(f.rel)))
			if r.Method == "POST" && strings.Contains(e.name, "EXPIRED") {
				link += "?expired=1"
			}
			item["downloadUrl"] = link
		}
		parent := ""
		for _, p := range strings.Split(filepath.ToSlash(filepath.Dir(f.rel)), "/") {
			if p == "." {
				continue
			}
			key := parent + "/" + p
			if folders[key] == nil {
				d := map[string]any{"type": "folder", "name": p, "size": 0, "files": []map[string]any{}}
				folders[key] = d
				if parent == "" {
					root = append(root, d)
				} else {
					folders[parent]["files"] = append(folders[parent]["files"].([]map[string]any), d)
				}
			}
			parent = key
		}
		if parent == "" {
			root = append(root, item)
		} else {
			folders[parent]["files"] = append(folders[parent]["files"].([]map[string]any), item)
		}
	}
	zip := all && len(e.files) > 50
	if zip {
		root = []map[string]any{{"type": "file", "id": e.id + "-zip", "name": e.name + ".zip", "size": total(e), "downloadPercent": pct, "downloadUrl": "", "i": 0}}
	}
	name, size := e.name, total(e)
	if !e.known() {
		name, size, root = e.hash, 0, nil
	}
	if root == nil {
		root = []map[string]any{}
	}
	ratio, up := s.shared(e, pct)
	return map[string]any{
		"id": e.id, "name": name, "created": e.created.Unix(), "error": 0, "errorString": "", "hashString": e.hash, "uploadRatio": ratio, "serverId": "",
		"wait": e.wait, "downloaded": false, "downloadPercent": pct, "zip": map[string]any{}, "peersConnected": 3, "downloadSpeed": 0, "uploadSpeed": up,
		"status": s.status(e, pct), "act_progress": false, "totalSize": size, "files": root, "trackers": []any{}, "isZip": zip, "srvMaint": strings.Contains(e.name, "MAINT"),
	}
}

func (s *Server) add(w http.ResponseWriter, r *http.Request) {
	var meta torrent.Meta
	var err error
	bare, wait := false, false
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		f, _, ferr := r.FormFile("file")
		if ferr != nil {
			refuse(w, 400, "badArguments")
			return
		}
		data, readErr := io.ReadAll(f)
		if closeErr := f.Close(); readErr != nil || closeErr != nil {
			refuse(w, 400, "badArguments")
			return
		}
		meta, err = torrent.ParseFile(data)
		wait = r.FormValue("wait") == "true"
	} else {
		var body struct {
			URL  string `json:"url"`
			Wait bool   `json:"wait"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			refuse(w, 400, "badArguments")
			return
		}
		wait = body.Wait
		if h, herr := torrent.NormalizeHash(body.URL); herr == nil {
			bare, meta.Hash = true, h
		} else {
			meta, err = torrent.ParseMagnet(body.URL)
		}
	}
	if err != nil {
		refuse(w, 400, "badArguments")
		return
	}
	for _, e := range s.torrents {
		if e.hash == meta.Hash {
			e.created = time.Now() // as the real API does
			send(w, 200, ok(s.describe(e, r, true)))
			return
		}
	}
	if bare {
		entries, err := os.ReadDir(s.Dir)
		if err != nil {
			refuse(w, 500, "internalError")
			return
		}
		for _, d := range entries {
			if strings.Contains(d.Name(), "CACHED") && fmt.Sprintf("%x", sha1.Sum([]byte(d.Name()))) == meta.Hash {
				meta.Name = d.Name()
				break
			}
		}
	}
	if strings.Contains(meta.Name, "BANNED") {
		refuse(w, 422, "infringingFile")
		return
	}
	if s.Slots > 0 && active(s.torrents) >= s.Slots && !inCache(&entry{name: meta.Name}) {
		refuse(w, 422, "maxTransfer")
		return
	}
	s.added++ // a torrent added again gets a new ID
	e, err := s.load(fmt.Sprintf("t%d%s", s.added, meta.Hash[:16]), meta)
	if err != nil {
		refuse(w, 422, "notAddTorrent")
		return
	}
	e.wait = wait
	s.torrents[e.id] = e
	send(w, 200, ok(s.describe(e, r, true)))
}

// load finds the files of a torrent by its display name.
func (s *Server) load(id string, meta torrent.Meta) (*entry, error) {
	name := filepath.Base(filepath.Clean("/" + meta.Name))
	root := filepath.Join(s.Dir, name)
	if meta.Name == "" {
		return nil, os.ErrNotExist
	}
	e := &entry{id: id, name: name, hash: meta.Hash, added: time.Now(), created: time.Now()}
	return e, filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(s.Dir, p)
		if err != nil {
			return err
		}
		e.files = append(e.files, file{id: fmt.Sprintf("%s-%d", id, len(e.files)+1), rel: rel, path: p, size: info.Size()})
		return nil
	})
}

func (s *Server) download(w http.ResponseWriter, r *http.Request, rest string) {
	if r.URL.Query().Has("expired") {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	id, _, _ := strings.Cut(rest, "/")
	s.mu.Lock()
	var path string
	for _, torrents := range []map[string]*entry{s.torrents, s.box, s.magnets, s.real, s.pm, s.links} {
		for _, e := range torrents {
			if id == e.id+".zip" {
				defer zipped(w, slices.Clone(e.files), e.name)
				path = "-"
			}
			for _, f := range e.files {
				if f.id == id {
					path = f.path
				}
			}
		}
	}
	s.mu.Unlock()
	if path == "" {
		http.NotFound(w, r)
	}
	if path == "" || path == "-" {
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, path)
}

func zipped(w http.ResponseWriter, files []file, name string) {
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name+".zip"))
	out := zip.NewWriter(w)
	defer out.Close()
	for _, f := range files {
		data, err := os.ReadFile(f.path)
		if err != nil {
			return
		}
		if part, err := out.Create(filepath.ToSlash(f.rel)); err == nil {
			part.Write(data)
		}
	}
}
