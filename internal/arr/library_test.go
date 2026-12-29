package arr

import (
	"fmt"
	"net/http"
	"testing"
)

func TestLibraryFiles(t *testing.T) {
	for _, tc := range []struct {
		name, kind, events string
		want               LibraryState
		fail               bool
	}{
		{"scene missing", Whisparr, `{"totalRecords":1,"records":[{"id":1,"downloadId":"AB","episode":{"episodeFileId":0}}]}`, Missing, false},
		{"scene present", Whisparr, `{"totalRecords":1,"records":[{"id":1,"downloadId":"AB","episode":{"episodeFileId":12}}]}`, Present, false},
		{"movie missing", Whisparr, `{"totalRecords":1,"records":[{"id":1,"downloadId":"AB","movie":{"movieFileId":0}}]}`, Missing, false},
		{"movie present", Whisparr, `{"totalRecords":1,"records":[{"id":1,"downloadId":"AB","movie":{"movieFileId":12}}]}`, Present, false},
		{"unknown", Radarr, `{"totalRecords":0,"records":[]}`, Unknown, false},
		{"movie file removed", Radarr, `{"totalRecords":1,"records":[{"id":1,"downloadId":"AB","movie":{"movieFileId":0}}]}`, Missing, false},
		{"movie file present", Radarr, `{"totalRecords":1,"records":[{"id":1,"downloadId":"AB","movie":{"movieFileId":12}}]}`, Present, false},
		{"episode file present", Sonarr, `{"totalRecords":1,"records":[{"id":1,"downloadId":"AB","episode":{"episodeFileId":2,"hasFile":false}}]}`, Present, false},
		{"gone", Radarr, `{"totalRecords":1,"records":[{"id":1,"downloadId":"AB","movie":{"hasFile":false}}]}`, Missing, false},
		{"still there", Radarr, `{"totalRecords":1,"records":[{"id":1,"downloadId":"ab","movie":{"hasFile":true}}]}`, Present, false},
		{"one episode left", Sonarr, `{"totalRecords":2,"records":[{"id":1,"downloadId":"ab","episode":{"hasFile":false}},{"id":2,"downloadId":"ab","episode":{"hasFile":true}}]}`, Present, false},
		{"incomplete", Sonarr, `{"totalRecords":2,"records":[{"id":1,"downloadId":"ab","episode":{"hasFile":false}},{"id":2,"downloadId":"ab","episode":{}}]}`, Unknown, true},
		{"wrong hash", Radarr, `{"totalRecords":1,"records":[{"id":1,"downloadId":"C","movie":{"hasFile":false}}]}`, Unknown, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := serve(t, tc.kind, map[string]http.HandlerFunc{
				"GET /base/api/v3/history": func(w http.ResponseWriter, r *http.Request) {
					q := r.URL.Query()
					if q.Get("downloadId") != "AB" || (tc.kind == Sonarr || tc.kind == Whisparr) && q.Get("includeEpisode") != "true" || (tc.kind == Radarr || tc.kind == Whisparr) && q.Get("includeMovie") != "true" {
						t.Error(q)
					}
					fmt.Fprint(w, tc.events)
				},
			})
			got, err := app.LibraryFiles(t.Context(), "ab")
			if got != tc.want || (err != nil) != tc.fail {
				t.Fatal(got, err)
			}
		})
	}
}

func TestLibraryAlbumsAndBooks(t *testing.T) {
	for _, tc := range []struct{ kind, param, endpoint string }{
		{Lidarr, "albumId", "trackfile"},
		{Readarr, "bookId", "bookfile"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			history := fmt.Sprintf(`{"totalRecords":3,"records":[{"id":1,"downloadId":"AB","%[1]s":5},{"id":2,"downloadId":"AB","%[1]s":5},{"id":3,"downloadId":"AB","%[1]s":9}]}`, tc.param)
			files := "[]"
			app := serve(t, tc.kind, map[string]http.HandlerFunc{
				"GET /base/api/v1/history": func(w http.ResponseWriter, r *http.Request) {
					if q := r.URL.Query(); q.Get("downloadId") != "AB" || q.Has("includeMovie") {
						t.Error(q)
					}
					fmt.Fprint(w, history)
				},
				"GET /base/api/v1/" + tc.endpoint: func(w http.ResponseWriter, r *http.Request) {
					if ids := r.URL.Query()[tc.param]; len(ids) != 2 || ids[0] != "5" || ids[1] != "9" {
						t.Error(ids)
					}
					fmt.Fprint(w, files)
				},
			})
			check := func(want LibraryState, fail bool) {
				t.Helper()
				if got, err := app.LibraryFiles(t.Context(), "ab"); got != want || (err != nil) != fail {
					t.Fatal(got, err)
				}
			}
			check(Missing, false)
			files = `[{"id":3}]`
			check(Present, false)
			files = "null"
			check(Unknown, true)
			history = `{"totalRecords":1,"records":[{"id":1,"downloadId":"AB","movie":{"movieFileId":0}}]}`
			check(Unknown, true)
			history = `{"totalRecords":0,"records":[]}`
			check(Unknown, false)
		})
	}
}
