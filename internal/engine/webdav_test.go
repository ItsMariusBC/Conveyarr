package engine

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWebDAVRegistry(t *testing.T) {
	t.Parallel()
	e, d, _ := relayFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("credentials forwarded")
		}
		http.ServeContent(w, r, "film.mp4", time.Time{}, strings.NewReader("0123456789"))
	})
	s := e.streams["title"]
	s.Created = time.Date(2025, 1, 2, 12, 30, 1, 0, time.UTC)
	s.Files = append(s.Files, streamFile{Path: "dir/Été & 100%.mkv", Size: 1 << 40})
	request := func(method, name, depth string, code int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "/webdav/title/"+name, strings.NewReader(`<d:propfind xmlns:d="DAV:"><d:allprop/></d:propfind>`))
		r.Header.Set("Depth", depth)
		r.SetBasicAuth("test", "pass")
		if method == "GET" {
			r.Header.Set("Range", "bytes=3-5")
		}
		w := httptest.NewRecorder()
		e.ServeWebDAV(w, r)
		if w.Code != code {
			t.Fatalf("%s: %d", name, w.Code)
		}
		return w
	}
	list := func(depth string, want int) {
		t.Helper()
		w := request("PROPFIND", "", depth, 207)
		var data struct {
			Rows []struct {
				Href string `xml:"href"`
				Name string `xml:"propstat>prop>displayname"`
				Size int64  `xml:"propstat>prop>getcontentlength"`
				Time string `xml:"propstat>prop>getlastmodified"`
				Tag  string `xml:"propstat>prop>getetag"`
			} `xml:"response"`
		}
		if err := xml.Unmarshal(w.Body.Bytes(), &data); err != nil || len(data.Rows) != want {
			t.Fatal(err, w.Body)
		}
		if want == 1 {
			return
		}
		row := data.Rows[2]
		if row.Href != "/webdav/title/1-%C3%89t%C3%A9%20&%20100%25.mkv" || row.Name != "1-Été & 100%.mkv" || row.Size != 1<<40 || row.Time != "Thu, 02 Jan 2025 12:30:01 GMT" || row.Tag != `"title-1"` {
			t.Fatal(row)
		}
	}
	list("0", 1)
	list("1", 3)
	for _, bad := range []string{"0-other.mp4", "1-film.mp4", "-1-film.mp4", "0-../film.mp4", "0-film.mp4/", "00-film.mp4"} {
		request("HEAD", bad, "", 404)
	}
	h := request("HEAD", "0-film.mp4", "", 200).Header()
	if h.Get("Content-Length") != "10" || h.Get("ETag") != `"title-0"` || h.Get("Last-Modified") != "Thu, 02 Jan 2025 12:30:01 GMT" || d.links.Load() != 0 {
		t.Fatal(h)
	}
	if w := request("GET", "0-film.mp4", "", 206); w.Body.String() != "345" {
		t.Fatal(w.Body)
	}
	if err := e.StopStream("title"); err != nil {
		t.Fatal(err)
	}
	request("GET", "0-film.mp4", "", 404)
	request("PROPFIND", "", "1", 404)
}
