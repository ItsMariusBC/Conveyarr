package fakedebrid

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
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

func TestExpiredLinkStaysInvalid(t *testing.T) {
	s := &Server{Dir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(s.Dir, "EXPIRED"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	defer srv.Close()
	c := debridlink.New(srv.URL, func() string { return "test" })
	tor, err := c.AddURL(t.Context(), "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&dn=EXPIRED")
	if err != nil {
		t.Fatal(err)
	}
	first, _ := tor.Files()
	next, err := c.List(t.Context(), []string{tor.ID})
	if err != nil {
		t.Fatal(err)
	}
	second, _ := next[tor.ID].Files()
	for _, tc := range []struct {
		url  string
		want int
	}{{first[0].URL, 403}, {second[0].URL, 200}, {first[0].URL, 403}} {
		res, err := http.Get(tc.url)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Errorf("%s returned %d, want %d", tc.url, res.StatusCode, tc.want)
		}
	}
}

func TestProgressBySize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Server{Delay: 10 * time.Second}
		e := &entry{name: "SLOW", added: time.Now(), files: []file{{size: 1}, {size: 9}, {size: 0}}}
		time.Sleep(time.Second)
		pct, files := s.progress(e)
		if pct != 10 || files[0] != 100 || files[1] != 0 {
			t.Fatal(pct, files)
		}
		time.Sleep(9 * time.Second)
		_, files = s.progress(e)
		if files[2] != 100 {
			t.Error("empty file not ready")
		}
	})
}

func TestPreparation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Server{Delay: 10 * time.Second}
		e := &entry{id: "t", name: "PREPARE", added: time.Now(), files: []file{{size: 4}}}
		r := httptest.NewRequest("GET", "/seedbox/list", nil)
		for _, want := range []int{1, 2, 8} {
			if got := s.describe(e, r, false)["status"]; got != want {
				t.Errorf("status %v, want %d", got, want)
			}
			time.Sleep(5 * time.Second)
		}
		e.name = "MAINT"
		if got := s.describe(e, r, false)["srvMaint"]; got != true {
			t.Error("missing maintenance")
		}
	})
}
