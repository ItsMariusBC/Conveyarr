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
					if q.Get("downloadId") != "AB" || tc.kind == Sonarr && q.Get("includeEpisode") != "true" || tc.kind == Radarr && q.Get("includeMovie") != "true" {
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
