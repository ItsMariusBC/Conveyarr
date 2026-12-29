package fakedebrid

import (
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

func (s *Server) alldebrid(w http.ResponseWriter, r *http.Request) {
	_, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	s.mu.Lock()
	if s.calls == nil {
		s.torrents, s.calls = map[string]*entry{}, map[string]int{}
	}
	if s.magnets == nil {
		s.magnets = map[string]*entry{}
	}
	s.calls["alldebrid/"+path]++
	s.mu.Unlock()
	fail := func(status int, code string) {
		send(w, status, map[string]any{"status": "error", "error": map[string]string{"code": code}})
	}
	if s.Fault != nil {
		if status, code := s.Fault(r); status != 0 {
			fail(status, code)
			return
		}
	}
	if key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); !ok || key == "" || key == "bad" {
		fail(401, "AUTH_BAD_APIKEY")
		return
	}
	if r.URL.Query().Get("agent") == "" {
		fail(400, "GENERIC")
		return
	}
	if path == "magnet/upload/file" {
		r.ParseMultipartForm(1 << 20)
	} else {
		r.ParseForm()
	}
	data, code := s.allData(r)
	if code != "" {
		fail(200, code)
		return
	}
	send(w, 200, map[string]any{"status": "success", "data": data})
}

func (s *Server) allData(r *http.Request) (any, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.Method + " " + r.URL.Path {
	case "GET /v4/user":
		return map[string]any{"user": map[string]any{"username": "demo", "isPremium": true, "premiumUntil": time.Now().Add(90 * 24 * time.Hour).Unix()}}, ""
	case "POST /v4/magnet/upload", "POST /v4/magnet/upload/file":
		return s.allAdd(r)
	case "POST /v4.1/magnet/status":
		rows := []any{}
		for _, e := range s.magnets {
			pct, _ := s.progress(e)
			status := 1
			switch {
			case strings.Contains(e.name, "FAILED"):
				status = 9
			case pct >= 100:
				status = 4
			}
			rows = append(rows, map[string]any{"id": boxID(e), "filename": e.name, "hash": e.hash, "size": total(e), "statusCode": status, "downloaded": int64(float64(total(e)) * pct / 100), "uploadDate": e.created.Unix()})
		}
		return map[string]any{"magnets": rows}, ""
	case "POST /v4/magnet/files":
		var rows []any
		for _, id := range r.PostForm["id[]"] {
			e := s.magnets[id]
			if e == nil {
				return nil, "MAGNET_INVALID_ID"
			}
			var files []any
			for _, f := range e.files {
				path := strings.Split(filepath.ToSlash(f.rel), "/")
				node := map[string]any{"n": path[len(path)-1], "s": f.size, "l": "http://" + r.Host + "/f/" + f.id}
				for i := len(path) - 2; i >= 0; i-- {
					node = map[string]any{"n": path[i], "e": []any{node}}
				}
				files = append(files, node)
			}
			rows = append(rows, map[string]any{"id": id, "files": files})
		}
		return map[string]any{"magnets": rows}, ""
	case "POST /v4/link/unlock":
		id := strings.TrimPrefix(r.FormValue("link"), "http://"+r.Host+"/f/")
		for _, e := range s.magnets {
			for _, f := range e.files {
				if f.id == id {
					return map[string]string{"link": fmt.Sprintf("http://%s/dl/%s/file", r.Host, id)}, ""
				}
			}
		}
		return nil, "LINK_DOWN"
	case "POST /v4/magnet/delete":
		id := r.FormValue("id")
		if s.magnets[id] == nil {
			return nil, "MAGNET_INVALID_ID"
		}
		delete(s.magnets, id)
		return map[string]string{"message": "Magnet was successfully deleted"}, ""
	}
	return nil, "404"
}

func (s *Server) allAdd(r *http.Request) (any, string) {
	var meta torrent.Meta
	var err error
	field := "magnets"
	if strings.HasSuffix(r.URL.Path, "/file") {
		field = "files"
		f, _, err := r.FormFile("files[]")
		if err != nil {
			return nil, "MAGNET_INVALID_FILE"
		}
		defer f.Close()
		data, err := io.ReadAll(f)
		if err != nil {
			return nil, "MAGNET_FILE_UPLOAD_FAILED"
		}
		if meta, err = torrent.ParseFile(data); err != nil {
			return nil, "MAGNET_INVALID_FILE"
		}
	} else if meta, err = torrent.ParseMagnet(r.FormValue("magnets[]")); err != nil {
		return nil, "MAGNET_INVALID_URI"
	}
	var e *entry
	for _, old := range s.magnets {
		if old.hash == meta.Hash {
			e = old
			break
		}
	}
	if e == nil {
		s.added++
		e, err = s.load(strconv.Itoa(2000+s.added), meta)
		if err != nil {
			return nil, "MAGNET_INVALID_URI"
		}
		s.magnets[e.id] = e
	}
	pct, _ := s.progress(e)
	return map[string]any{field: []any{map[string]any{"id": boxID(e), "hash": e.hash, "name": e.name, "size": total(e), "ready": pct >= 100 && !strings.Contains(e.name, "FAILED")}}}, ""
}
