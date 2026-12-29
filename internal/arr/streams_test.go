package arr

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"
)

func TestStreamCopies(t *testing.T) {
	for _, kind := range []string{Radarr, Sonarr, Whisparr} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			current := 30
			ext := ".strm"
			size := 1000
			endpoint := "moviefile"
			if kind == Sonarr {
				endpoint = "episodefile"
			}
			file := func(w http.ResponseWriter, r *http.Request) {
				name := "New name" + ext
				if current != 30 {
					name = "New name.mkv"
				}
				fmt.Fprintf(w, `{"id":%d,"relativePath":%q,"quality":{"quality":{"id":7}},"size":%d}`, current, name, size)
			}
			app := serve(t, kind, map[string]http.HandlerFunc{
				"GET /base/api/v3/history": func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Query().Get("downloadId") != "AB" {
						t.Error("wrong hash")
					}
					event := func(id int) string {
						target := fmt.Sprintf(`"movieId":3,"movie":{"movieFileId":%d}`, current)
						if kind == Sonarr {
							target = fmt.Sprintf(`"seriesId":2,"episodeId":%d,"episode":{"episodeFileId":%d}`, id, current)
						}
						return fmt.Sprintf(`{"id":%d,"date":%q,"downloadId":"AB","eventType":"downloadFolderImported","data":{"fileId":"30","droppedPath":"/mapped/Pack/Film%s"},%s}`, id, time.Now().UTC().Format(time.RFC3339), ext, target)
					}
					if kind == Sonarr {
						fmt.Fprintf(w, `{"totalRecords":2,"records":[%s,%s]}`, event(10), event(11))
						return
					}
					fmt.Fprintf(w, `{"totalRecords":1,"records":[%s]}`, event(10))
				},
				"GET /base/api/v3/" + endpoint + "/30": file,
				"GET /base/api/v3/" + endpoint + "/31": file,
			})
			src := []StreamFile{{Path: "Film.mkv", Strm: "Film.strm", Size: 1000}}
			files, err := app.StreamCopies(t.Context(), "ab", time.Now(), "Pack", "Pack 2", src, false)
			if err != nil || len(files) != 1 || files[0].Path != "/mapped/Pack 2/Film.mkv" || kind == Sonarr && !slices.Equal(files[0].EpisodeIDs, []int{10, 11}) || kind != Sonarr && files[0].MovieID != 3 {
				t.Fatal(files, err)
			}
			if _, err := app.StreamCopies(t.Context(), "ab", time.Now(), "Pack", "Pack 2", src, true); err == nil {
				t.Fatal("old import counted")
			}
			ext = ".mkv"
			src[0].Strm = ""
			if _, err := app.StreamCopies(t.Context(), "ab", time.Now(), "Pack", "Pack 2", src, false); err != nil {
				t.Fatal("Plex link not recognized", err)
			}
			size = 999
			if _, err := app.StreamCopies(t.Context(), "ab", time.Now(), "Pack", "Pack 2", src, false); err == nil {
				t.Fatal("wrong link size accepted")
			}
			size = 1000
			current = 31
			if _, err := app.StreamCopies(t.Context(), "ab", time.Now(), "Pack", "Pack 2", src, false); err == nil {
				t.Fatal("replacement would overwrite another video")
			}
			if _, err := app.StreamCopies(t.Context(), "ab", time.Now(), "Pack", "Pack 2", src, true); err != nil {
				t.Fatal(err)
			}
			size = 999
			if _, err := app.StreamCopies(t.Context(), "ab", time.Now(), "Pack", "Pack 2", src, true); err == nil {
				t.Fatal("other size counted")
			}
		})
	}
}
