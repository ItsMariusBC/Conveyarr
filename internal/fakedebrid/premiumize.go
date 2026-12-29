package fakedebrid

import (
	"cmp"
	"crypto/sha1"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

// PremiumizeNames returns the transfers left on Premiumize.
func (s *Server) PremiumizeNames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	for _, e := range s.pm {
		names = append(names, e.name)
	}
	slices.Sort(names)
	return names
}

func (s *Server) premiumize(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api")
	s.mu.Lock()
	if s.pm == nil {
		s.pm = map[string]*entry{}
	}
	if s.calls == nil {
		s.torrents, s.calls = map[string]*entry{}, map[string]int{}
	}
	s.calls["premiumize"+path]++
	s.mu.Unlock()
	if s.Fault != nil {
		if status, code := s.Fault(r); status != 0 {
			send(w, status, map[string]any{"status": "error", "code": code})
			return
		}
	}
	if key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "); key == "" || key == "bad" {
		send(w, 200, map[string]any{"status": "error", "code": "authentication_failed"})
		return
	}
	r.ParseMultipartForm(1 << 20)
	s.mu.Lock()
	reply := s.pmReply(r, path)
	s.mu.Unlock()
	if reply["code"] == nil {
		reply["status"] = "success"
	} else {
		reply["status"] = "error"
	}
	send(w, 200, reply)
}

func (s *Server) pmReply(r *http.Request, path string) map[string]any {
	id := r.FormValue("id")
	switch r.Method + " " + path {
	case "GET /account/info":
		return map[string]any{"customer_id": "1234567", "premium_until": time.Now().Add(90*24*time.Hour + time.Hour).Unix(), "limit_used": 0.42}
	case "POST /cache/check":
		entries, _ := os.ReadDir(s.Dir)
		cached := map[string]bool{}
		for _, d := range entries {
			cached[fmt.Sprintf("%x", sha1.Sum([]byte(d.Name())))] = inCache(&entry{name: d.Name()})
		}
		hits := []bool{}
		for _, src := range r.PostForm["items[]"] {
			meta, _ := torrent.ParseMagnet(src)
			hits = append(hits, cached[meta.Hash])
		}
		return map[string]any{"response": hits}
	case "POST /transfer/create":
		return s.pmCreate(r)
	case "GET /transfer/list":
		rows := []any{}
		for _, e := range s.pm {
			pct, _ := s.progress(e)
			row := map[string]any{"id": e.id, "name": e.name, "created_at": e.created.Unix(), "status": "running", "progress": pct / 100}
			if strings.Contains(e.name, "FAILED") {
				row["status"], row["progress"] = "error", 0
			} else if pct >= 100 {
				row["status"], row["folder_id"] = "finished", e.id
				if !inCache(e) {
					row["status"] = "seeding"
				}
				if len(e.files) == 1 && e.files[0].rel == e.name {
					row["file_id"], row["folder_id"] = e.files[0].id, "parent"
				}
			} else if strings.Contains(e.name, "PREPARE") {
				row["status"] = "queued"
			}
			rows = append(rows, row)
		}
		return map[string]any{"transfers": rows}
	case "POST /transfer/delete":
		if s.pm[id] != nil {
			delete(s.pm, id)
			return map[string]any{}
		}
	case "GET /folder/list":
		root, sub, _ := strings.Cut(id, "/")
		if e := s.pm[root]; e != nil {
			return pmFolder(e, sub)
		}
	case "GET /item/details":
		for _, e := range s.pm {
			for _, f := range e.files {
				if f.id != id {
					continue
				}
				link := fmt.Sprintf("http://%s/dl/%s/%s", r.Host, f.id, url.PathEscape(filepath.Base(f.rel)))
				if e.links++; e.links == 1 && strings.Contains(e.name, "EXPIRED") {
					link += "?expired=1"
				}
				return map[string]any{"id": id, "name": filepath.Base(f.rel), "size": f.size, "link": link}
			}
		}
	case "POST /zip/generate":
		for _, e := range s.pm {
			if e.id == r.FormValue("folders[]") || slices.ContainsFunc(e.files, func(f file) bool { return f.id == r.FormValue("files[]") }) {
				return map[string]any{"location": fmt.Sprintf("http://%s/dl/%s.zip", r.Host, e.id)}
			}
		}
	}
	return map[string]any{"code": "not_found"}
}

func (s *Server) pmCreate(r *http.Request) map[string]any {
	var meta torrent.Meta
	var err error
	if f, _, ferr := r.FormFile("src"); ferr == nil {
		data, readErr := io.ReadAll(f)
		f.Close()
		meta, err = torrent.ParseFile(data)
		err = cmp.Or(readErr, err)
	} else {
		meta, err = torrent.ParseMagnet(r.FormValue("src"))
	}
	if err != nil {
		return map[string]any{"code": "invalid_request"}
	}
	for _, e := range s.pm {
		if e.hash == meta.Hash {
			return map[string]any{"id": e.id, "name": e.name}
		}
	}
	s.added++
	e, err := s.load(fmt.Sprintf("pm%d", s.added), meta)
	if err != nil {
		return map[string]any{"code": "permanent_error"}
	}
	s.pm[e.id] = e
	return map[string]any{"id": e.id, "name": e.name}
}

func pmFolder(e *entry, sub string) map[string]any {
	content := []any{}
	seen := map[string]bool{}
	for _, f := range e.files {
		rel, ok := strings.CutPrefix(filepath.ToSlash(f.rel), e.name+"/"+sub)
		if !ok {
			continue
		}
		name, _, dir := strings.Cut(rel, "/")
		if dir {
			if !seen[name] {
				content = append(content, map[string]any{"type": "folder", "id": e.id + "/" + sub + name + "/", "name": name})
				seen[name] = true
			}
		} else {
			content = append(content, map[string]any{"type": "file", "id": f.id, "name": name, "size": f.size})
		}
	}
	return map[string]any{"content": content}
}
