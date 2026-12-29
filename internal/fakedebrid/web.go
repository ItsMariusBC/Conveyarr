package fakedebrid

import (
	"crypto/md5"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

func (s *Server) webFile(link string) (*entry, error) {
	u, err := url.Parse(link)
	if err != nil {
		return nil, err
	}
	s.added++
	e, err := s.load(strconv.Itoa(1000+s.added), torrent.Meta{Name: path.Base(u.Path), Hash: fmt.Sprintf("%x", md5.Sum([]byte(link)))})
	if err == nil {
		e.link = link
	}
	return e, err
}

func (s *Server) downloader(w http.ResponseWriter, r *http.Request, endpoint string) {
	if s.links == nil {
		s.links = map[string]*entry{}
	}
	describe := func(e *entry) any {
		link := fmt.Sprintf("http://%s/dl/%s/file", r.Host, e.files[0].id)
		if r.Method == "POST" && strings.Contains(e.name, "EXPIRED") {
			link += "?expired=1"
		}
		return map[string]any{"id": e.id, "name": e.name, "url": e.link, "downloadUrl": link, "size": total(e), "expired": false}
	}
	switch endpoint {
	case "/downloader/hosts":
		send(w, 200, ok([]any{map[string]any{"domains": []string{"1fichier.com", "file.example"}, "status": 1}, map[string]any{"domains": []string{"down.example"}, "status": 0}}))
	case "/downloader/add":
		var body struct{ URL, Password string }
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			refuse(w, 400, "badArguments")
			return
		}
		if strings.Contains(body.URL, "EXPIRED") && body.Password != "secret" {
			refuse(w, 422, "badFilePassword")
			return
		}
		e, err := s.webFile(body.URL)
		if err != nil {
			refuse(w, 422, "fileNotFound")
			return
		}
		if len(e.files) != 1 {
			send(w, 200, ok([]any{map[string]any{}, map[string]any{}}))
			return
		}
		s.links[e.id] = e
		send(w, 200, ok(describe(e)))
	case "/downloader/list":
		rows := []any{}
		ids := r.URL.Query().Get("ids")
		for id, e := range s.links {
			if ids == "" || slices.Contains(splitIDs(ids), id) {
				rows = append(rows, describe(e))
			}
		}
		send(w, 200, ok(rows))
	case "/downloader/remove":
		ids := splitIDs(strings.TrimSuffix(strings.Split(r.URL.Path, "/downloader/")[1], "/remove"))
		for _, id := range ids {
			delete(s.links, id)
		}
		send(w, 200, ok(ids))
	}
}
