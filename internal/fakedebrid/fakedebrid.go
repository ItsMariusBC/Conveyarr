// Package fakedebrid imitates the Debrid-Link seedbox API, for tests and for
// development without an account. Its answers copy those of the real API.
//
// Every folder or file of Dir is a torrent that a magnet finds by its display
// name (dn). Some words in the name change the behaviour:
//
//	SLOW    not cached: progresses during Delay, one file after the other
//	DEAD    not cached: never progresses
//	BANNED  refused with infringingFile
//	META    its files are unknown for the first three seconds
package fakedebrid

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

// Server is the fake API. Set its fields before the first request.
type Server struct {
	Dir   string
	Delay time.Duration
	// Fault, when set, may refuse a request: it returns an HTTP status and an
	// API error code, or 0.
	Fault func(r *http.Request) (int, string)

	mu       sync.Mutex
	torrents map[string]*entry // by torrent ID
	calls    map[string]int
	added    int
}

type entry struct {
	id, name, hash string
	added          time.Time
	created        time.Time
	files          []file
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
	path := strings.TrimPrefix(r.URL.Path, "/api/v2")
	endpoint := path
	if strings.HasPrefix(path, "/dl/") {
		endpoint = "/dl"
	} else if strings.HasSuffix(path, "/remove") {
		endpoint = "/remove"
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
	switch endpoint {
	case "/account/infos":
		send(w, 200, ok(map[string]any{"username": "demo", "accountType": 1, "premiumLeft": 180 * 86400}))
	case "/seedbox/limits":
		send(w, 200, ok(map[string]any{
			"usagePercent": lim(4.3, 100), "dayCount": lim(2, 50), "daySize": lim(12e9, 429496729600), "monthCount": lim(6, 600), "monthSize": lim(118e9, 2748779069440),
		}))
	case "/seedbox/add":
		s.add(w, r)
	case "/seedbox/list", "/seedbox/activity":
		// One unknown ID makes the real API refuse the whole request.
		if ids := r.URL.Query().Get("ids"); ids != "" {
			for _, id := range strings.Split(ids, ",") {
				if s.torrents[id] == nil {
					refuse(w, 404, "badId")
					return
				}
			}
		}
		if endpoint == "/seedbox/activity" {
			s.activity(w, r)
			return
		}
		list := []any{}
		all := r.URL.Query().Get("ids") == ""
		if r.URL.Query().Get("page") == "" || r.URL.Query().Get("page") == "0" {
			for _, e := range s.pick(r) {
				list = append(list, s.describe(e, r, all))
			}
		}
		send(w, 200, ok(list))
	case "/remove":
		ids := strings.Split(strings.TrimSuffix(strings.TrimPrefix(path, "/seedbox/"), "/remove"), ",")
		for _, id := range ids {
			delete(s.torrents, id)
		}
		send(w, 200, ok(ids))
	default:
		refuse(w, 404, "unknowR")
	}
}

func (s *Server) activity(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{}
	for _, e := range s.pick(r) {
		pct, files := s.progress(e)
		speed := 0
		if pct > 0 && pct < 100 {
			speed = 12_000_000
		}
		if !e.known() {
			files = []float64{}
		}
		out[e.id] = map[string]any{"uploadRatio": 1, "peersConnected": 3, "downloadSpeed": speed, "uploadSpeed": 0,
			"status": status(pct), "wait": false, "act_progress": false, "size": total(e), "files": files, "downloadPercent": pct, "zip": map[string]any{}}
	}
	if len(out) == 0 {
		send(w, 200, ok([]any{}))
		return
	}
	send(w, 200, ok(out))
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

func status(pct float64) int {
	if pct >= 100 {
		return 100
	}
	return 4
}

func (s *Server) progress(e *entry) (float64, []float64) {
	files := make([]float64, len(e.files))
	pct := 100.0
	switch {
	case !e.known(), strings.Contains(e.name, "DEAD"):
		pct = 0
	case strings.Contains(e.name, "SLOW") && s.Delay > 0:
		pct = min(100, 100*float64(time.Since(e.added))/float64(s.Delay))
	}
	for i := range files {
		files[i] = min(100, max(0, pct*float64(len(files))-100*float64(i)))
	}
	return pct, files
}

func (s *Server) pick(r *http.Request) []*entry {
	ids := r.URL.Query().Get("ids")
	if ids == "" {
		return slices.SortedFunc(maps.Values(s.torrents), func(a, b *entry) int { return strings.Compare(a.id, b.id) })
	}
	var out []*entry
	for _, id := range strings.Split(ids, ",") {
		if e := s.torrents[id]; e != nil {
			out = append(out, e)
		}
	}
	return out
}

// describe builds a torrent object. Without explicit ids, the real API
// replaces the files of a big torrent by a single ZIP.
func (s *Server) describe(e *entry, r *http.Request, all bool) map[string]any {
	pct, percents := s.progress(e)
	var root []map[string]any
	folders := map[string]map[string]any{}
	for i, f := range e.files {
		item := map[string]any{"type": "file", "id": f.id, "name": filepath.Base(f.rel), "size": f.size, "downloaded": false, "downloadPercent": percents[i], "i": i, "downloadUrl": ""}
		if percents[i] >= 100 {
			item["downloadUrl"] = fmt.Sprintf("http://%s/dl/%s/%s", r.Host, f.id, url.PathEscape(filepath.Base(f.rel)))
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
	return map[string]any{
		"id": e.id, "name": name, "created": e.created.Unix(), "error": 0, "errorString": "", "hashString": e.hash, "uploadRatio": 1, "serverId": "",
		"wait": false, "downloaded": false, "downloadPercent": pct, "zip": map[string]any{}, "peersConnected": 3, "downloadSpeed": 0, "uploadSpeed": 0,
		"status": status(pct), "act_progress": false, "totalSize": size, "files": root, "trackers": []any{}, "isZip": zip, "srvMaint": false,
	}
}

func (s *Server) add(w http.ResponseWriter, r *http.Request) {
	var meta torrent.Meta
	var err error
	bare := false
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		f, _, ferr := r.FormFile("file")
		if ferr != nil {
			refuse(w, 400, "badArguments")
			return
		}
		data, _ := io.ReadAll(f)
		meta, err = torrent.ParseFile(data)
	} else {
		var body struct {
			URL string `json:"url"`
		}
		json.NewDecoder(r.Body).Decode(&body)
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
	if strings.Contains(meta.Name, "BANNED") {
		refuse(w, 422, "infringingFile")
		return
	}
	name := filepath.Base(filepath.Clean("/" + meta.Name))
	root := filepath.Join(s.Dir, name)
	if st, serr := os.Stat(root); bare || meta.Name == "" || serr != nil {
		refuse(w, 422, "notAddTorrent")
		return
	} else {
		s.added++ // a torrent added again gets a new ID
		id := fmt.Sprintf("t%d%s", s.added, meta.Hash[:16])
		e := &entry{id: id, name: name, hash: meta.Hash, added: time.Now(), created: time.Now()}
		addFile := func(rel, path string, size int64) {
			e.files = append(e.files, file{id: fmt.Sprintf("%s-%d", id, len(e.files)+1), rel: rel, path: path, size: size})
		}
		if !st.IsDir() {
			addFile(name, root, st.Size())
		} else {
			filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					info, _ := d.Info()
					rel, _ := filepath.Rel(s.Dir, p)
					addFile(rel, p, info.Size())
				}
				return nil
			})
		}
		s.torrents[id] = e
		send(w, 200, ok(s.describe(e, r, true)))
	}
}

func (s *Server) download(w http.ResponseWriter, r *http.Request, rest string) {
	id, _, _ := strings.Cut(rest, "/")
	s.mu.Lock()
	var path string
	for _, e := range s.torrents {
		for _, f := range e.files {
			if f.id == id {
				path = f.path
			}
		}
	}
	s.mu.Unlock()
	if path == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, path)
}
