package arr

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAlternatives(t *testing.T) {
	for _, kind := range []string{Radarr, Sonarr} {
		target := Target{MovieID: 6}
		query := "movieId=6"
		mapping := `"mappedMovieId":6`
		other := `"mappedMovieId":1`
		if kind == Sonarr {
			target = Target{SeriesID: 7, EpisodeIDs: []int{12, 34}}
			query = "episodeId=12"
			mapping = `"mappedSeriesId":7,"mappedEpisodeInfo":[{"id":34},{"id":12}]`
			other = `"mappedSeriesId":7,"mappedEpisodeInfo":[{"id":12}]`
		}
		i := serve(t, kind, map[string]http.HandlerFunc{
			"GET /base/api/v3/release": func(w http.ResponseWriter, r *http.Request) {
				if r.URL.RawQuery != query {
					t.Error(r.URL)
				}
				const reason = `"Existing file on disk is of equal or higher preference: WEB-1080p"`
				offer := func(guid, protocol, hash, mapTo, reasons string, weight int) string {
					return fmt.Sprintf(`{"guid":%q,"title":%q,"indexerId":8,"protocol":%q,"downloadAllowed":true,"infoHash":%q,"releaseWeight":%d,"rejections":[%s],%s}`, guid, guid, protocol, hash, weight, reasons, mapTo)
				}
				fmt.Fprint(w, "["+strings.Join([]string{
					offer("original", "torrent", "", mapping, reason, 0),
					offer("same hash", "torrent", "ABC", mapping, reason, 1),
					offer("other", "torrent", "", other, reason, 2),
					offer("rejected", "torrent", "", mapping, reason+`,"Release is blocklisted"`, 3),
					offer("usenet", "usenet", "", mapping, reason, 4),
					offer("unknown", "torrent", "", mapping, `"Unknown upgrade error"`, 5),
					offer("second", "torrent", "", mapping, `"Existing file meets cutoff: WEB"`, 7),
					offer("first", "torrent", "", mapping, reason, 6),
				}, ",")+"]")
			},
			"POST /base/api/v3/release": func(w http.ResponseWriter, r *http.Request) {
				var data map[string]any
				json.NewDecoder(r.Body).Decode(&data)
				if data["guid"] != "first" || data["indexerId"] != 8.0 || data["downloadClientId"] != 6.0 {
					t.Error(data)
				}
				json.NewEncoder(w).Encode(data)
			},
		})
		old := Original{Target: target, Hash: "abc", GUID: "original"}
		nzb, err := i.Alternative(t.Context(), old, "usenet")
		if err != nil || nzb.GUID != "usenet" {
			t.Fatalf("got %+v %v", nzb, err)
		}
		choice, err := i.Alternative(t.Context(), old, "torrent")
		if err != nil || choice.GUID != "first" {
			t.Fatalf("got %+v %v", choice, err)
		}
		if err := i.Grab(t.Context(), choice, 6); err != nil {
			t.Error(err)
		}
	}
}

func TestOriginalAndGrabbed(t *testing.T) {
	const grab = `{"id":7,"movieId":11,"eventType":"grabbed","date":"1970-01-01T00:02:00Z","downloadId":"AAA","sourceTitle":"old","data":{"downloadClientName":"Conveyarr","guid":"private"}}`
	const imported = `{"id":8,"movieId":11,"eventType":"downloadFolderImported","date":"1970-01-01T00:03:00Z","downloadId":"AAA"}`
	i := serve(t, Radarr, map[string]http.HandlerFunc{
		"GET /base/api/v3/history": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("downloadId") != "AAA" {
				t.Error(r.URL)
			}
			fmt.Fprint(w, `{"totalRecords":2,"records":[`+imported+","+grab+"]}")
		},
		"POST /base/api/v3/history/failed/7": body(`{}`),
		"GET /base/api/v3/history/since":     body(`[` + strings.NewReplacer("AAA", "BBB", "private", "chosen").Replace(grab) + "," + grab + "]"),
	})
	old, err := i.Original(t.Context(), "aaa", time.Unix(100, 0), "Conveyarr")
	if err != nil || old.MovieID != 11 || old.GrabID != 7 || old.GUID != "private" {
		t.Fatalf("%+v %v", old, err)
	}
	if err := i.MarkFailed(t.Context(), old.GrabID); err != nil {
		t.Error(err)
	}
	if _, err := i.Original(t.Context(), "aaa", time.Unix(100, 0), "Other"); err == nil {
		t.Fatal("other client")
	}
	if _, err := i.Original(t.Context(), "aaa", time.Unix(300, 0), "Conveyarr"); err == nil {
		t.Fatal("old download")
	}
	for _, guid := range []string{"chosen", "wrong"} {
		got, err := i.Grabbed(t.Context(), old.Target, "aaa", "Conveyarr", time.Unix(100, 0), Choice{GUID: guid}.Fingerprint())
		if err != nil || (got == "bbb") != (guid == "chosen") {
			t.Error(got, err)
		}
	}
}

func TestOnlyExistingFileCanBeOverridden(t *testing.T) {
	for reason, want := range map[string]bool{
		"Existing file on disk meets Custom Format cutoff: 5":                    true,
		"Existing file on disk and Quality Profile 'HD' does not allow upgrades": true,
		"Existing file on disk is of equal or higher revision: 1":                true,
		"Existing file on disk is unreadable":                                    false,
		"Release in queue and Quality Profile 'HD' does not allow upgrades":      false,
		"Unable to determine release group for the existing file":                false,
	} {
		if diskRejection(reason) != want {
			t.Error(reason)
		}
	}
}

func TestRedownloadOrigin(t *testing.T) {
	for _, source := range []string{"InteractiveSearch", "Rss", "Search", ""} {
		i := serve(t, Sonarr, map[string]http.HandlerFunc{
			"GET /base/api/v3/config/downloadclient": body(`{"id":1,"autoRedownloadFailed":true,"autoRedownloadFailedFromInteractiveSearch":false}`),
			"GET /base/api/v3/history":               body(fmt.Sprintf(`{"totalRecords":1,"records":[{"id":3,"downloadId":"AAA","eventType":"grabbed","date":"1970-01-01T00:02:00Z","data":{"releaseSource":%q}}]}`, source)),
		})
		if got := i.CanRedownload(t.Context(), "aaa", time.Unix(100, 0)); got != (source == "Rss" || source == "Search") {
			t.Error(source, got)
		}
	}
}

func TestExistingSearch(t *testing.T) {
	i := serve(t, Sonarr, map[string]http.HandlerFunc{
		"GET /base/api/v3/command": body(`[{"name":"EpisodeSearch","status":"started","body":{"episodeIds":[2,3]}},{"name":"SeasonSearch","status":"completed","body":{"seriesId":7}}]`),
	})
	for _, id := range []int{1, 2, 3} {
		got, err := i.Searching(t.Context(), Target{SeriesID: 7, EpisodeIDs: []int{id}})
		if err != nil || got != (id > 1) {
			t.Error(id, got, err)
		}
	}
}

func TestGrabbedChecksWholePack(t *testing.T) {
	const events = `[{"seriesId":4,"episodeId":10,"downloadId":"BBB","eventType":"grabbed","date":"1970-01-01T00:02:00Z","data":{"downloadClientName":"Conveyarr"}},
		{"seriesId":4,"episodeId":11,"downloadId":"BBB","eventType":"grabbed","date":"1970-01-01T00:02:00Z","data":{"downloadClientName":"Conveyarr"}}]`
	i := serve(t, Sonarr, map[string]http.HandlerFunc{"GET /base/api/v3/history/since": body(events)})
	for _, tc := range []struct {
		episodes []int
		hash     string
		mismatch bool
	}{
		{[]int{10}, "", true},
		{[]int{10, 11}, "bbb", false},
		{[]int{13}, "", false},
	} {
		got, err := i.Grabbed(t.Context(), Target{SeriesID: 4, EpisodeIDs: tc.episodes}, "aaa", "Conveyarr", time.Unix(100, 0), "")
		if got != tc.hash || (err != nil) != tc.mismatch {
			t.Error(tc.episodes, got, err)
		}
	}
}
