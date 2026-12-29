package fakedebrid

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

func rdError(w http.ResponseWriter, status, code int) {
	send(w, status, map[string]any{"error_code": code, "error": fmt.Sprintf("Error %d", code)})
}

func (s *Server) realdebrid(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/rest/1.0")
	op, id, _ := strings.Cut(strings.TrimPrefix(path, "/torrents/"), "/")
	if strings.HasPrefix(path, "/torrents/") {
		path = "/torrents/" + op
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calls == nil {
		s.calls, s.torrents = map[string]int{}, map[string]*entry{}
	}
	if s.real == nil {
		s.real = map[string]*entry{}
	}
	s.calls["realdebrid"+path]++
	if s.Fault != nil {
		if status, code := s.Fault(r); status != 0 {
			n, _ := strconv.Atoi(code)
			rdError(w, status, n)
			return
		}
	}
	if key := r.Header.Get("Authorization"); key == "" || key == "Bearer bad" {
		rdError(w, 401, 8)
		return
	}
	e := s.real[id]
	if strings.HasPrefix(path, "/torrents/") && id != "" && e == nil {
		rdError(w, 404, 7)
		return
	}
	switch r.Method + " " + path {
	case "GET /user":
		send(w, 200, map[string]any{"id": 123, "username": "demo", "type": "premium", "premium": 90 * 86400})
	case "GET /torrents/activeCount":
		send(w, 200, map[string]int{"nb": active(s.real), "limit": cmp.Or(s.Slots, 32)})
	case "GET /torrents":
		rows := []any{}
		for _, id := range slices.Sorted(maps.Keys(s.real)) {
			rows = append(rows, s.rdRow(s.real[id], false))
		}
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		limit, _ := strconv.Atoi(cmp.Or(r.URL.Query().Get("limit"), "100"))
		w.Header().Set("X-Total-Count", strconv.Itoa(len(rows)))
		rows = rows[min(offset, len(rows)):]
		send(w, 200, rows[:min(limit, len(rows))])
	case "POST /torrents/addMagnet", "PUT /torrents/addTorrent":
		s.rdAdd(w, r)
	case "GET /torrents/info":
		send(w, 200, s.rdRow(e, true))
	case "DELETE /torrents/delete":
		delete(s.real, id)
		w.WriteHeader(204)
	case "POST /torrents/selectFiles":
		if !e.wait && !strings.Contains(e.name, "RAR") {
			rdError(w, 202, 31)
			return
		}
		selected := r.FormValue("files")
		ids := strings.Split(selected, ",")
		e.unwanted = map[string]bool{}
		for i, f := range e.files {
			if selected != "all" && !slices.Contains(ids, strconv.Itoa(i+1)) {
				e.unwanted[f.id] = true
			}
		}
		if !e.known() || len(e.unwanted) == len(e.files) {
			rdError(w, 400, 2)
			return
		}
		if !e.wait {
			e.links = 1 // the next read sees the archive being prepared again
		}
		e.wait = false
		w.WriteHeader(204)
	case "POST /unrestrict/link":
		link := r.FormValue("link")
		for _, e := range s.real {
			for _, f := range e.files {
				if link == "https://real-debrid.com/d/"+f.id && !e.wait && !e.unwanted[f.id] {
					send(w, 200, map[string]string{"download": "http://" + r.Host + "/dl/" + f.id})
					return
				}
			}
		}
		rdError(w, 404, 24)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) rdRow(e *entry, detail bool) map[string]any {
	pct, _ := s.progress(e)
	state := "downloading"
	switch {
	case !e.known():
		state = "magnet_conversion"
	case e.wait:
		state = "waiting_files_selection"
	case strings.Contains(e.name, "DEAD"):
		state = "dead"
	case e.links > 0:
		state = "compressing"
		if detail {
			e.links--
		}
	case pct == 100:
		state = "downloaded"
	}
	row := map[string]any{"id": e.id, "hash": e.hash, "filename": e.name, "status": state, "added": e.created.Format(time.RFC3339), "progress": pct, "bytes": total(e)}
	if detail && e.known() {
		var size int64
		var files []any
		var links []string
		for i, f := range e.files {
			selected := 0
			if !e.wait && !e.unwanted[f.id] {
				selected = 1
				size += f.size
				if state == "downloaded" {
					links = append(links, "https://real-debrid.com/d/"+f.id)
				}
			}
			files = append(files, map[string]any{"id": i + 1, "path": "/" + f.rel, "bytes": f.size, "selected": selected})
		}
		if strings.Contains(e.name, "RAR") && len(links) > 1 {
			links = links[:1]
		}
		row["files"], row["links"], row["bytes"], row["original_bytes"] = files, links, size, total(e)
	}
	return row
}

func (s *Server) rdAdd(w http.ResponseWriter, r *http.Request) {
	var meta torrent.Meta
	var err error
	if r.Method == "PUT" {
		data, _ := io.ReadAll(r.Body)
		meta, err = torrent.ParseFile(data)
	} else {
		meta, err = torrent.ParseMagnet(r.FormValue("magnet"))
	}
	if err != nil {
		rdError(w, 400, 30)
		return
	}
	if strings.Contains(meta.Name, "BANNED") {
		rdError(w, 403, 35)
		return
	}
	s.added++
	e, err := s.load(fmt.Sprintf("RD%d", s.added), meta)
	if err != nil {
		rdError(w, 400, 27)
		return
	}
	e.wait = true
	s.real[e.id] = e
	send(w, 201, map[string]string{"id": e.id})
}
