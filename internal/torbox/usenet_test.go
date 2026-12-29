package torbox

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

func TestUsenet(t *testing.T) {
	var removed int
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch r.URL.Path {
		case "/v1/api/usenet/createusenetdownload":
			if r.FormValue("post_processing") != "-1" || r.FormValue("add_only_if_cached") != "true" || r.FormValue("seed") != "" || r.FormValue("magnet") != "" || r.FormValue("details") != "true" {
				t.Error("wrong Usenet options")
			}
			if r.FormValue("link") == "https://example.org/id.nzb" {
				fmt.Fprint(w, `{"success":true,"data":[{"id":15,"hash":"abc"}]}`)
				return
			}
			if r.FormValue("link") == "https://example.org/a.nzb" {
				fmt.Fprint(w, `{"success":true,"data":[{"usenetdownload_id":14,"hash":"abc"}]}`)
				return
			}
			f, h, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				return
			}
			defer f.Close()
			data, _ := io.ReadAll(f)
			if string(data) != "NZB" || h.Filename != "Film.nzb" {
				t.Error("wrong file")
			}
			fmt.Fprint(w, `{"success":true,"data":{"queued_id":7,"hash":"ABC"}}`)
		case "/v1/api/queued/getqueued":
			if q.Get("type") != "usenet" {
				t.Error("wrong queue")
			}
			fmt.Fprint(w, nothing)
		case "/v1/api/usenet/mylist":
			fmt.Fprint(w, `{"success":true,"data":[{"id":14,"hash":"abc","download_finished":true,"download_present":true},{"id":6,"download_state":"failed (encrypted)"},{"id":5,"download_state":"repairing","progress":1}]}`)
		case "/v1/api/usenet/myitem":
			if q.Get("id") != "14" {
				t.Error("wrong item")
			}
			fmt.Fprint(w, `{"success":true,"data":{"id":14,"hash":"abc","download_finished":true,"download_present":true,"files":[{"id":0,"name":"Film.mkv","size":9}]}}`)
		case "/v1/api/usenet/requestdl":
			if q.Get("usenet_id") != "14" || q.Get("file_id") != "0" || q.Get("token") != "secret" {
				t.Error("wrong download request")
			}
			fmt.Fprint(w, `{"success":true,"data":"https://example.org/film"}`)
		case "/v1/api/usenet/controlusenetdownload":
			var body struct {
				ID        int `json:"usenet_id"`
				Operation string
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Operation != "delete" {
				t.Error("wrong operation")
			}
			removed = body.ID
			fmt.Fprint(w, `{"success":true,"data":null}`)
		case "/v1/api/usenet/checkcached":
			var body struct{ Hashes []string }
			if q.Get("format") != "object" || json.NewDecoder(r.Body).Decode(&body) != nil || !slices.Equal(body.Hashes, []string{"abc", "def"}) {
				t.Error("wrong hashes")
			}
			fmt.Fprint(w, `{"success":true,"data":{"abc":{"hash":"abc","name":"Film"}}}`)
		default:
			t.Error("unexpected", r.URL.Path)
		}
	})
	service, ok := c.(interface{ Usenet() debrid.Client })
	if !ok {
		t.Fatal("no Usenet client")
	}
	u := service.Usenet()
	ctx := t.Context()
	got, err := u.Add(ctx, debrid.Request{Name: "Film", File: []byte("NZB"), CachedOnly: true, Seed: true})
	if err != nil || got.ID != "q7:abc" {
		t.Fatal(got, err)
	}
	linked, err := u.Add(ctx, debrid.Request{Link: "https://example.org/a.nzb", CachedOnly: true})
	if err != nil || linked.ID != "14" {
		t.Fatal(linked, err)
	}
	if linked, err := u.Add(ctx, debrid.Request{Link: "https://example.org/id.nzb", CachedOnly: true}); err != nil || linked.ID != "15" {
		t.Error(linked, err)
	}
	if len(u.Actions()) != 0 {
		t.Error("Usenet cannot be shared")
	}
	list, err := u.List(ctx, []string{got.ID, "5", "6"})
	if err != nil || !list["6"].Failed || list["5"].Percent >= 100 || list[got.ID].ID != "14" {
		t.Fatal(list, err)
	}
	files, _ := list[got.ID].Files()
	if len(files) != 1 || files[0].Path != "Film.mkv" {
		t.Fatal(files)
	}
	if link, err := u.Link(ctx, files[0].URL); err != nil || link != "https://example.org/film" {
		t.Error(link, err)
	}
	if gone, err := u.Remove(ctx, "14"); err != nil || len(gone) != 1 || removed != 14 {
		t.Error(gone, err)
	}
	check, ok := u.(interface {
		CheckCached(context.Context, []string) (map[string]string, error)
	})
	if !ok {
		t.Fatal("no cache check")
	}
	if cached, err := check.CheckCached(ctx, []string{"abc", "def"}); err != nil || len(cached) != 1 || cached["abc"] != "abc" {
		t.Error(cached, err)
	}
}

func TestUsenetRefusal(t *testing.T) {
	for _, tc := range []struct{ body, code string }{
		{`{"success":false,"error":"BOZO_NZB","detail":"https://example.org?apikey=secret"}`, "badTorrentFile"},
		{`{"success":false,"error":"DOWNLOAD_NOT_CACHED"}`, "notAddTorrent"},
		{`{"success":false,"error":"UNKNOWN","detail":"https://example.org?apikey=secret"}`, "UNKNOWN"},
		{`{"success":false,"error":"https://example.org?apikey=secret"}`, "internalError"},
		{`{"success":true,"data":[]}`, ""},
	} {
		c := client(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, tc.body) })
		service, ok := c.(interface{ Usenet() debrid.Client })
		if !ok {
			t.Fatal("no Usenet client")
		}
		_, err := service.Usenet().Add(t.Context(), debrid.Request{File: []byte("bad")})
		if err == nil || debrid.Code(err) != tc.code || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "torrent") {
			t.Error(err)
		}
	}
}

func TestUsenetDuplicate(t *testing.T) {
	file := []byte(`<nzb><file><segments><segment>article@usenet</segment><segment>other@usenet</segment></segments></file></nzb>`)
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/api/usenet/createusenetdownload":
			fmt.Fprint(w, `{"success":false,"error":"DUPLICATE_ITEM"}`)
		case "/v1/api/queued/getqueued":
			fmt.Fprint(w, nothing)
		case "/v1/api/usenet/mylist":
			fmt.Fprint(w, `{"success":true,"data":[{"id":7,"name":"Film","hash":"other"},{"id":8,"name":"Film","hash":"remote"}]}`)
		case "/v1/api/usenet/checkcached":
			var body struct{ Hashes []string }
			hash := fmt.Sprintf("%x", md5.Sum([]byte("article@usenet")))
			if json.NewDecoder(r.Body).Decode(&body) != nil || !slices.Contains(body.Hashes, hash) {
				t.Error("missing message ID")
			}
			fmt.Fprintf(w, `{"success":true,"data":{"%s":{"hash":"remote"}}}`, hash)
		default:
			t.Error(r.URL.Path)
		}
	})
	u := c.(interface{ Usenet() debrid.Client }).Usenet()
	got, err := u.Add(t.Context(), debrid.Request{Name: "Film", File: file, Hash: "local"})
	if err != nil || got.ID != "8" {
		t.Error(got, err)
	}
}
