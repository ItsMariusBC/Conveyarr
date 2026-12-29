package arr

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestRedownload(t *testing.T) {
	for _, kind := range []string{Radarr, Sonarr} {
		reads := 0
		i := serve(t, kind, map[string]http.HandlerFunc{
			"GET /base/api/v3/config/downloadclient": func(w http.ResponseWriter, _ *http.Request) {
				reads++
				fmt.Fprintf(w, `{"id":7,"autoRedownloadFailed":true,"autoRedownloadFailedFromInteractiveSearch":false,"other":[%d,9007199254740993]}`, reads)
			},
			"PUT /base/api/v3/config/downloadclient/7": func(w http.ResponseWriter, r *http.Request) {
				var got map[string]json.RawMessage
				json.NewDecoder(r.Body).Decode(&got)
				if string(got["other"]) != "[2,9007199254740993]" || string(got["id"]) != "7" || string(got["autoRedownloadFailed"]) != "true" || string(got["autoRedownloadFailedFromInteractiveSearch"]) != "true" {
					t.Errorf("bad update: %s", got)
				}
				json.NewEncoder(w).Encode(got)
			},
		})
		if c, err := i.Redownload(t.Context()); err != nil || !c.Automatic || c.Interactive {
			t.Fatalf("%+v %v", c, err)
		}
		if err := i.EnableRedownload(t.Context()); err != nil {
			t.Error(err)
		}
	}
	for _, data := range []string{`{}`, `{"id":1,"autoRedownloadFailed":true}`, `{"id":1,"autoRedownloadFailed":null,"autoRedownloadFailedFromInteractiveSearch":true}`} {
		i := serve(t, Radarr, map[string]http.HandlerFunc{"GET /base/api/v3/config/downloadclient": body(data)})
		if i.EnableRedownload(t.Context()) == nil {
			t.Error("updated incomplete resource")
		}
	}
}

func TestManualImport(t *testing.T) {
	for _, kind := range []string{Radarr, Sonarr} {
		var got struct {
			Name, ImportMode string
			Files            []struct {
				Path, FolderName, DownloadID, ReleaseGroup string
				MovieID, SeriesID, IndexerFlags            int
				EpisodeIDs                                 []int
				Quality, Languages                         json.RawMessage
			}
		}
		const quality = `{"quality":{"id":8},"revision":{"version":2}}`
		const languages = `[{"id":2}]`
		i := serve(t, kind, map[string]http.HandlerFunc{
			"GET /base/api/v3/manualimport": func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("downloadId") != "ABC" {
					t.Error(r.URL)
				}
				media := `"movie":{"id":12}`
				if kind == Sonarr {
					media = `"series":{"id":11},"episodes":[{"id":34},{"id":35}]`
				}
				fmt.Fprintf(w, `[{"path":"/a/b.mkv","folderName":"a","downloadId":"ABC","quality":%s,"languages":%s,"releaseGroup":"group","indexerFlags":8,%s}]`, quality, languages, media)
			},
			"POST /base/api/v3/command": func(w http.ResponseWriter, r *http.Request) {
				json.NewDecoder(r.Body).Decode(&got)
				fmt.Fprint(w, `{"id":23,"status":"queued"}`)
			},
		})
		files, err := i.ImportFiles(t.Context(), "abc", Target{})
		if err != nil {
			t.Fatal(err)
		}
		if err := i.ManualImport(t.Context(), files); err != nil || got.Name != "ManualImport" || got.ImportMode != "auto" || len(got.Files) != 1 {
			t.Fatalf("%+v %v", got, err)
		}
		f := got.Files[0]
		if f.Path != "/a/b.mkv" || f.FolderName != "a" || f.DownloadID != "ABC" || string(f.Quality) != quality || string(f.Languages) != languages || f.ReleaseGroup != "group" || f.IndexerFlags != 8 ||
			kind == Radarr && (f.MovieID != 12 || f.SeriesID != 0) || kind == Sonarr && (f.SeriesID != 11 || !slices.Equal(f.EpisodeIDs, []int{34, 35})) {
			t.Errorf("%+v", f)
		}
	}
}

func TestManualImportRefusesUnknownFiles(t *testing.T) {
	for _, tc := range []struct {
		kind, data string
		target     Target
	}{
		{Radarr, `[]`, Target{}},
		{Radarr, `[{"path":"a","movie":{"id":1}},{"path":"b"}]`, Target{}},
		{Radarr, `[{"path":"a","movie":{"id":1},"downloadId":"other"}]`, Target{}},
		{Radarr, `[{"path":"a","movie":{"id":1}}]`, Target{MovieID: 2}},
		{Sonarr, `[{"path":"a","series":{"id":1},"episodes":[]}]`, Target{}},
		{Sonarr, `[{"path":"a","series":{"id":1},"episodes":[{"id":2},{}]}]`, Target{}},
		{Sonarr, `[{"path":"a","series":{"id":1},"episodes":[{"id":2}]}]`, Target{SeriesID: 1, EpisodeIDs: []int{2, 3}}},
	} {
		i := serve(t, tc.kind, map[string]http.HandlerFunc{"GET /base/api/v3/manualimport": body(tc.data)})
		if _, err := i.ImportFiles(t.Context(), "abc", tc.target); err == nil {
			t.Error("accepted", tc.data)
		}
	}
	i := serve(t, Sonarr, map[string]http.HandlerFunc{"GET /base/api/v3/manualimport": func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(500)
		fmt.Fprint(w, `{"message":"http://x/?apikey=secret"}`)
	}})
	if _, err := i.ImportFiles(t.Context(), "abc", Target{}); err == nil || strings.Contains(err.Error(), "secret") {
		t.Error(err)
	}
}
