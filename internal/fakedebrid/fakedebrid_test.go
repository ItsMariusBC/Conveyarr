package fakedebrid

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func request(s *Server, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/v2"+path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer test")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestPagedRequests(t *testing.T) {
	s := &Server{torrents: map[string]*entry{}, calls: map[string]int{}}
	for i := range 21 {
		id := fmt.Sprintf("t%02d", i)
		s.torrents[id] = &entry{id: id}
	}
	for _, path := range []string{"/seedbox/list", "/seedbox/activity"} {
		for _, page := range []int{0, 1} {
			w := request(s, "GET", fmt.Sprintf("%s?page=%d&perPage=20", path, page), "")
			var res struct {
				Value      json.RawMessage
				Pagination *struct{ Page, Pages, Next, Previous int }
			}
			if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
				t.Fatal(err)
			}
			p := res.Pagination
			if p == nil || p.Page != page || p.Pages != 2 || p.Next != 1-2*page || p.Previous != page-1 || strings.Contains(string(res.Value), "t20") != (page == 1) || strings.Contains(string(res.Value), "t00") != (page == 0) {
				t.Errorf("bad page %d of %s: %+v", page, path, p)
			}
		}
		for _, query := range []string{"page=-1", "perPage=19", "perPage=501", "ids=" + strings.Repeat("t00,", 500) + "t00"} {
			if w := request(s, "GET", path+"?"+query, ""); w.Code < 400 {
				t.Errorf("%s accepted invalid parameters", path)
			}
		}
	}
}

func TestMethodsAndMissingIDs(t *testing.T) {
	s := &Server{torrents: map[string]*entry{"a": {id: "a"}}, calls: map[string]int{}}
	for _, path := range []string{"/seedbox/list", "/seedbox/activity", "/seedbox/add", "/seedbox/a/remove", "/seedbox/limits", "/account/infos"} {
		if w := request(s, "PUT", path, ""); w.Code != 405 {
			t.Errorf("PUT %s returned %d", path, w.Code)
		}
	}
	w := request(s, "DELETE", "/seedbox/a,missing/remove", "")
	if !strings.Contains(w.Body.String(), "badId") || s.torrents["a"] == nil {
		t.Errorf("confirmed an unknown ID: %s", w.Body)
	}
}

func TestAdditionReadErrors(t *testing.T) {
	s := &Server{Dir: t.TempDir()}
	dir := filepath.Join(s.Dir, "S", "hidden")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Dir, "S", "a"), []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	body := `{"url":"magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&dn=S"}`
	if w := request(s, "POST", "/seedbox/add", `{"url":42,`+body[1:]); w.Code < 400 || len(s.Names()) != 0 {
		t.Error("accepted a malformed request")
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0700)
	if _, err := os.ReadDir(dir); err == nil {
		t.Skip("cannot simulate a denied directory")
	}
	if w := request(s, "POST", "/seedbox/add", body); w.Code < 400 || len(s.Names()) != 0 {
		t.Error("published an unreadable directory")
	}
}
