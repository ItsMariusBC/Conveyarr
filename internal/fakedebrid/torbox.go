package fakedebrid

import (
	"cmp"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

func boxed(w http.ResponseWriter, data any) {
	send(w, 200, map[string]any{"success": true, "error": nil, "detail": "ok", "data": data})
}

func unboxed(w http.ResponseWriter, status int, code string) {
	send(w, status, map[string]any{"success": false, "error": code, "detail": "Detail of " + code, "data": nil})
}

// nothing is TorBox's answer when there is nothing to show.
func nothing(w http.ResponseWriter) {
	send(w, 404, map[string]any{"success": true, "error": "ITEM_NOT_FOUND", "detail": "nothing found", "data": nil})
}

// torbox answers the routes under /v1/api.
func (s *Server) torbox(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/v1/api")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.box == nil {
		s.box = map[string]*entry{}
	}
	if s.calls == nil {
		s.torrents, s.calls = map[string]*entry{}, map[string]int{}
	}
	s.calls["torbox"+path]++
	if s.Fault != nil {
		if status, code := s.Fault(r); status != 0 {
			unboxed(w, status, code)
			return
		}
	}
	if key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "); key == "" || key == "bad" {
		unboxed(w, 401, "BAD_TOKEN")
		return
	}
	q := r.URL.Query()
	web := strings.HasPrefix(path, "/webdl/") || q.Get("type") == "webdl"
	usenet := strings.HasPrefix(path, "/usenet/") || q.Get("type") == "usenet"
	switch r.Method + " " + path {
	case "GET /webdl/hosters":
		boxed(w, []any{map[string]any{"domains": []string{"rapidgator.net", "rg.to", "file.example"}, "status": true}})
	case "POST /webdl/createwebdownload":
		link := r.FormValue("link")
		if strings.Contains(link, "EXPIRED") && r.FormValue("password") != "secret" {
			unboxed(w, 400, "INVALID_OPTION")
			return
		}
		e, err := s.webFile(link)
		if err != nil {
			unboxed(w, 400, "INVALID_OPTION")
			return
		}
		s.box[e.id] = e
		boxed(w, map[string]any{"webdownload_id": boxID(e), "hash": e.hash})
	case "GET /user/me":
		boxed(w, map[string]any{"id": 42, "email": "demo@example.com", "plan": 2, "premium_expires_at": time.Now().Add(90*24*time.Hour + time.Hour).Format(time.RFC3339)})
	case "GET /webdl/mylist", "GET /usenet/mylist", "GET /torrents/mylist", "GET /queued/getqueued":
		queued := path == "/queued/getqueued"
		rows := []any{}
		for _, e := range slices.SortedFunc(maps.Values(s.box), func(a, b *entry) int { return cmp.Compare(boxID(b), boxID(a)) }) {
			if (e.link != "") == web && e.usenet == usenet && s.queued(e) == queued {
				rows = append(rows, s.boxRow(e, q.Get("files") != "false"))
			}
		}
		offset, _ := strconv.Atoi(q.Get("offset"))
		limit, _ := strconv.Atoi(cmp.Or(q.Get("limit"), "1000"))
		if rows = rows[min(offset, len(rows)):]; len(rows) == 0 {
			nothing(w)
			return
		}
		boxed(w, rows[:min(limit, len(rows))])
	case "GET /webdl/myitem", "GET /usenet/myitem", "GET /torrents/myitem":
		e := s.box[q.Get("id")]
		if e == nil || (e.link != "") != web || e.usenet != usenet || s.queued(e) {
			nothing(w)
			return
		}
		boxed(w, s.boxRow(e, true))
	case "GET /user/stats":
		boxed(w, map[string]any{"general": map[string]any{"total_downloaded": 812_000_000_000, "total_uploaded": 934_000_000_000, "ratio": 1.15, "total_items_downloaded": 214}, "bandwidth": nil})
	case "PUT /torrents/edittorrent":
		var body struct {
			ID      int      `json:"torrent_id"`
			Name    string   `json:"name"`
			Tags    []string `json:"tags"`
			Hashes  []string `json:"alternative_hashes"`
			Airlock bool     `json:"airlocked"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Name) < 2 || len(body.Name) > 200 {
			unboxed(w, 400, "INVALID_OPTION")
			return
		}
		e := s.box[strconv.Itoa(body.ID)]
		if e == nil || s.queued(e) {
			unboxed(w, 404, "ITEM_NOT_FOUND")
			return
		}
		e.label, e.tags, e.hashes, e.airlock = body.Name, body.Tags, body.Hashes, body.Airlock
		boxed(w, nil)
	case "GET /torrents/exportdata":
		e := s.box[q.Get("torrent_id")]
		if e == nil || inCache(e) {
			unboxed(w, 404, "ITEM_NOT_FOUND")
			return
		}
		if q.Get("type") == "magnet" {
			boxed(w, "magnet:?xt=urn:btih:"+e.hash)
			return
		}
		w.Header().Set("Content-Type", "application/x-bittorrent")
		fmt.Fprintf(w, "d4:infod4:name%d:%see", len(e.name), e.name)
	case "POST /usenet/checkcached", "POST /torrents/checkcached":
		var body struct{ Hashes []string }
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			unboxed(w, 400, "BAD_REQUEST")
			return
		}
		found := map[string]any{}
		for _, e := range s.box {
			if e.usenet == usenet && inCache(e) && slices.Contains(body.Hashes, e.hash) {
				found[e.hash] = map[string]any{"name": e.name, "hash": e.hash, "size": total(e)}
			}
		}
		boxed(w, found)
	case "GET /webdl/requestdl", "GET /usenet/requestdl", "GET /torrents/requestdl":
		field := "torrent_id"
		if web {
			field = "web_id"
		} else if usenet {
			field = "usenet_id"
		}
		e, n := s.box[q.Get(field)], q.Get("file_id")
		if e != nil && e.usenet != usenet {
			nothing(w)
			return
		}
		if q.Get("token") == "" {
			unboxed(w, 401, "NO_AUTH")
			return
		}
		if e != nil && q.Get("zip_link") == "true" {
			boxed(w, fmt.Sprintf("http://%s/dl/%s.zip", r.Host, e.id))
			return
		}
		i, err := strconv.Atoi(n)
		if e == nil || err != nil || i < 0 || i >= len(e.files) {
			unboxed(w, 404, "ITEM_NOT_FOUND")
			return
		}
		if s.boxRow(e, false)["download_present"] != true {
			unboxed(w, 404, "DOWNLOAD_NOT_CACHED")
			return
		}
		link := fmt.Sprintf("http://%s/dl/%s/%s", r.Host, e.files[i].id, url.PathEscape(filepath.Base(e.files[i].rel)))
		if e.links++; e.links == 1 && strings.Contains(e.name, "EXPIRED") {
			link += "?expired=1"
		}
		boxed(w, link)
	case "POST /usenet/createusenetdownload", "POST /torrents/createtorrent":
		s.boxAdd(w, r, usenet)
	case "POST /webdl/controlwebdownload", "POST /usenet/controlusenetdownload", "POST /torrents/controltorrent", "POST /queued/controlqueued":
		var body struct {
			Operation string `json:"operation"`
			Torrent   int    `json:"torrent_id"`
			Web       int    `json:"webdl_id"`
			Usenet    int    `json:"usenet_id"`
			Queued    int    `json:"queued_id"`
		}
		queued := path == "/queued/controlqueued"
		known := []string{"delete", "reannounce", "resume", "stop_seeding"}
		if usenet {
			known = []string{"delete"}
		}
		if queued {
			known = []string{"delete", "start"}
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || !slices.Contains(known, body.Operation) {
			unboxed(w, 400, "INVALID_OPTION")
			return
		}
		id := strconv.Itoa(body.Torrent + body.Usenet + body.Queued + body.Web)
		e := s.box[id]
		if e == nil || !queued && (web != (e.link != "") || web && body.Web == 0 || e.usenet != usenet || usenet && body.Usenet == 0) || s.queued(e) != queued {
			unboxed(w, 409, "NOT_OWNER")
			return
		}
		switch body.Operation {
		case "delete":
			delete(s.box, id)
		case "start":
			s.start(e)
		case "stop_seeding":
			e.stopped = true
		case "resume":
			if s.paused(e) {
				e.started, e.added = true, time.Now()
			}
		}
		boxed(w, nil)
	default:
		unboxed(w, 404, "ENDPOINT_NOT_FOUND")
	}
}

// BoxNames returns the names of TorBox's torrents, queue included.
func (s *Server) BoxNames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for _, e := range s.box {
		out = append(out, e.name)
	}
	slices.Sort(out)
	return out
}

// A torrent that leaves the queue gets another ID.
func (s *Server) queued(e *entry) bool {
	if e.waits {
		if active(s.box) >= s.Slots {
			return true
		}
		e.waits, e.added = false, time.Now()
		s.start(e)
		return false
	}
	if !strings.Contains(e.name, "QUEUED") || e.started {
		return false
	}
	if time.Since(e.added) < s.Delay {
		return true
	}
	s.start(e)
	return false
}

func (s *Server) start(e *entry) {
	delete(s.box, e.id)
	s.added++
	e.id, e.started = strconv.Itoa(1000+s.added), true
	s.box[e.id] = e
}

func (s *Server) paused(e *entry) bool { return strings.Contains(e.name, "PAUSED") && !e.started }

func inCache(e *entry) bool {
	return !slices.ContainsFunc([]string{"SLOW", "DEAD", "PREPARE", "META", "QUEUED", "PAUSED"}, func(w string) bool { return strings.Contains(e.name, w) })
}

func boxID(e *entry) int {
	n, _ := strconv.Atoi(e.id)
	return n
}

func (s *Server) boxRow(e *entry, withFiles bool) map[string]any {
	pct, _ := s.progress(e)
	state, present := "cached", pct >= 100
	switch {
	case strings.Contains(e.name, "DEAD"):
		state = "stalled (no seeds)"
	case strings.Contains(e.name, "PREPARE") && !present:
		state, pct = "completed", 100 // not on the storage yet
	case s.paused(e):
		state, pct, present = "paused", 0, false
	case !e.known():
		state = "metaDL"
	case !present:
		state = "downloading"
	case !inCache(e) && !e.stopped:
		state = "uploading"
	}
	speed := 0
	if state == "downloading" {
		speed = 12_000_000
	}
	ratio, up := s.shared(e, pct)
	if e.stopped {
		up = 0
	}
	keep := 30 * 24 * time.Hour
	if strings.Contains(e.name, "EXPIRING") {
		keep = 2 * 24 * time.Hour
	}
	row := map[string]any{
		"ratio": ratio, "upload_speed": up, "total_uploaded": int64(ratio * float64(total(e))), "tracker": "udp://tracker.example.org:1337", "tracker_message": "",
		"private": strings.Contains(e.name, "PRIVATE"), "cached": inCache(e), "tags": append([]string{}, e.tags...), "alternative_hashes": append([]string{}, e.hashes...), "airlocked": e.airlock,
		"magnet": nil, "expires_at": e.created.Add(keep).Format(time.RFC3339),
		"id": boxID(e), "hash": e.hash, "name": cmp.Or(e.label, e.name), "size": total(e), "created_at": e.created.Format(time.RFC3339), "download_state": state,
		"seeds": 3, "peers": 1, "progress": pct / 100, "download_speed": speed, "download_present": present, "download_finished": pct >= 100, "files": nil,
	}
	if e.link != "" {
		row["original_url"] = e.link
	}
	if e.usenet || e.link != "" {
		for _, field := range []string{"ratio", "upload_speed", "total_uploaded", "tracker", "tracker_message", "private", "magnet", "seeds", "peers"} {
			delete(row, field)
		}
		if strings.Contains(e.name, "FAILED") {
			row["download_state"], row["download_present"], row["download_finished"], present = "failed (encrypted)", false, false, false
		} else if present && !inCache(e) {
			row["download_state"] = "completed"
		}
	}
	if withFiles && present {
		files := []any{}
		for i, f := range e.files {
			files = append(files, map[string]any{"id": i, "md5": nil, "name": filepath.ToSlash(f.rel), "short_name": filepath.Base(f.rel), "size": f.size, "zipped": false})
		}
		row["files"] = files
	}
	return row
}

func (s *Server) boxAdd(w http.ResponseWriter, r *http.Request, usenet bool) {
	var meta torrent.Meta
	var err error
	if f, _, ferr := r.FormFile("file"); ferr == nil {
		data, readErr := io.ReadAll(f)
		if f.Close(); readErr != nil {
			unboxed(w, 400, "BAD_REQUEST")
			return
		}
		if usenet {
			meta = torrent.Meta{Hash: fmt.Sprintf("%x", md5.Sum(data)), Name: r.FormValue("name")}
		} else {
			meta, err = torrent.ParseFile(data)
		}
	} else if usenet {
		link := r.FormValue("link")
		if link == "" {
			unboxed(w, 400, "BOZO_NZB")
			return
		}
		meta = torrent.Meta{Hash: fmt.Sprintf("%x", md5.Sum([]byte(link))), Name: r.FormValue("name")}
	} else {
		meta, err = torrent.ParseMagnet(r.FormValue("magnet"))
	}
	if err != nil {
		unboxed(w, 400, "BOZO_TORRENT")
		return
	}
	for _, e := range s.box {
		if e.usenet == usenet && e.hash == meta.Hash {
			unboxed(w, 409, "DUPLICATE_ITEM")
			return
		}
	}
	if strings.Contains(meta.Name, "BANNED") {
		unboxed(w, 403, "ITEM_NOT_ALLOWED")
		return
	}
	s.added++
	e, err := s.load(strconv.Itoa(1000+s.added), meta)
	if err != nil {
		unboxed(w, 500, "DOWNLOAD_SERVER_ERROR")
		return
	}
	e.usenet = usenet
	for i := range e.files {
		e.files[i].id = "box" + e.files[i].id
	}
	cached := inCache(e)
	if !cached && r.FormValue("add_only_if_cached") == "true" {
		unboxed(w, 404, "DOWNLOAD_NOT_CACHED")
		return
	}
	e.waits = s.Slots > 0 && !cached && active(s.box) >= s.Slots
	s.box[e.id] = e
	if s.queued(e) {
		boxed(w, map[string]any{"hash": e.hash, "name": e.name, "queued_id": boxID(e)})
		return
	}
	field := "torrent_id"
	if usenet {
		field = "usenetdownload_id"
	}
	data := map[string]any{"hash": e.hash, field: boxID(e), "auth_id": "demo"}
	if r.FormValue("details") == "true" {
		data["details"] = s.boxRow(e, true)
	}
	boxed(w, data)
}
