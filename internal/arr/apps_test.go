package arr

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestImportClients(t *testing.T) {
	for _, tc := range []struct {
		app, version, api, category, unknown, protocol string
	}{
		{"Lidarr", "3.1.0", "v1", "musicCategory", "Artist", "TorrentDownloadProtocol"},
		{"Readarr", "0.4.18", "v1", "musicCategory", "Author", "torrent"},
		{"Whisparr", "2.0.0", "v3", "tvCategory", "Series", "torrent"},
		{"Whisparr", "3.0.0", "v3", "movieCategory", "Movie", "torrent"},
	} {
		t.Run(tc.app+tc.version, func(t *testing.T) {
			base := "/base/api/" + tc.api
			client := "[]"
			i := serve(t, strings.ToLower(tc.app), map[string]http.HandlerFunc{
				"GET " + base + "/system/status":         body(fmt.Sprintf(`{"appName":%q,"instanceName":"Maison","version":%q}`, tc.app, tc.version)),
				"GET " + base + "/downloadclient":        func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, client) },
				"GET " + base + "/downloadclient/schema": body(strings.NewReplacer("movieCategory", tc.category, `"torrent"`, fmt.Sprintf("%q", tc.protocol)).Replace(schema)),
				"POST " + base + "/downloadclient": func(w http.ResponseWriter, r *http.Request) {
					var c map[string]any
					json.NewDecoder(r.Body).Decode(&c)
					if fields(c)[tc.category] != "maison" || c["protocol"] != tc.protocol {
						t.Errorf("wrong category or protocol: %v", c)
					}
					c["id"] = 4
					raw, _ := json.Marshal(c)
					client = "[" + string(raw) + "]"
					w.Write(raw)
				},
				"GET " + base + "/queue": func(w http.ResponseWriter, r *http.Request) {
					if q := r.URL.Query(); q.Get("includeUnknown"+tc.unknown+"Items") != "true" || q.Get("page") != "1" {
						t.Errorf("queue query: %v", q)
					}
					added := `,"added":"2026-01-01T10:00:00Z"`
					if tc.app == "Readarr" {
						added = ""
					}
					fmt.Fprintf(w, `{"page":1,"totalRecords":1,"records":[{"id":12,"downloadId":"ABCD","protocol":%q,"downloadClient":"Conveyarr","trackedDownloadState":"downloading"%s}]}`, tc.protocol, added)
				},
			})
			i.Category = "maison"
			if !i.Imports() {
				t.Error("not an importer")
			}
			if v, err := i.Test(t.Context()); err != nil || v != tc.version {
				t.Errorf("version %q, %v", v, err)
			}
			ep := Endpoint{URL: "http://box:8585"}
			if c, err := i.Connect(t.Context(), ep, ""); err != nil || c.ID != 4 {
				t.Errorf("connect: %v, %v", c, err)
			}
			if _, _, ok, err := i.ClientStatus(t.Context(), ep); err != nil || !ok {
				t.Errorf("saved client: %v, %v", ok, err)
			}
			i.Category = "autre"
			if _, _, ok, err := i.ClientStatus(t.Context(), ep); err != nil || ok {
				t.Errorf("wrong category: %v, %v", ok, err)
			}
			q, err := i.Queue(t.Context())
			if err != nil || q["abcd"].ID != 12 || q["abcd"].Reportable(ClientName, "torrent", time.Time{}) != (tc.app != "Readarr") {
				t.Errorf("queue: %v, %v", q, err)
			}
		})
	}
}

func TestImportHistory(t *testing.T) {
	const (
		album = `"albumId":7,"trackId":0`
		track = `"albumId":7,"trackId":3`
		book  = `"bookId":5`
	)
	type event struct{ ids, kind string }
	for _, tc := range []struct {
		name, kind    string
		events        []event
		want, partial bool
	}{
		{"album", "lidarr", []event{{album, "grabbed"}, {track, "trackFileImported"}, {album, "downloadImported"}}, true, false},
		{"unfinished album", "lidarr", []event{{album, "grabbed"}, {track, "trackFileImported"}}, false, true},
		{"missing album", "lidarr", []event{{`"albumId":6`, "grabbed"}, {album, "downloadImported"}}, false, true},
		{"one track", "lidarr", []event{{track, "trackFileImported"}}, true, false},
		{"missing track", "lidarr", []event{{`"albumId":7,"trackId":4`, "grabbed"}, {track, "trackFileImported"}}, false, true},
		{"incomplete", "lidarr", []event{{track, "trackFileImported"}, {album, "albumImportIncomplete"}}, false, true},
		{"retry", "lidarr", []event{{album, "downloadImported"}, {album, "grabbed"}}, false, true},
		{"books", "readarr", []event{{book, "grabbed"}, {`"bookId":6`, "bookFileImported"}, {book, "bookFileImported"}}, true, false},
		{"failed book", "readarr", []event{{book, "bookFileImported"}, {book, "bookImportIncomplete"}, {`"bookId":6`, "downloadImported"}}, false, true},
		{"incomplete book", "readarr", []event{{book, "bookImportIncomplete"}}, false, true},
		{"incomplete then imported", "readarr", []event{{book, "bookImportIncomplete"}, {book, "bookFileImported"}}, true, false},
		{"missing book", "readarr", []event{{book, "grabbed"}, {`"bookId":6`, "bookFileImported"}}, false, true},
		{"ignored", "readarr", []event{{book, "downloadImported"}, {book, "downloadIgnored"}}, false, true},
		{"episodes", "whisparr", []event{{`"episodeId":2`, "grabbed"}, {`"episodeId":3`, "downloadFolderImported"}}, false, true},
		{"movies", "whisparr", []event{{`"movieId":2`, "downloadFailed"}, {`"movieId":3`, "downloadFolderImported"}}, false, true},
		{"movie", "whisparr", []event{{`"movieId":3`, "downloadFolderImported"}}, true, false},
		{"wrong event", "readarr", []event{{book, "trackFileImported"}}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := "v1"
			if tc.kind == "whisparr" {
				api = "v3"
			}
			i := serve(t, tc.kind, map[string]http.HandlerFunc{
				"GET /base/api/" + api + "/history": func(w http.ResponseWriter, r *http.Request) {
					q := r.URL.Query()
					if q.Get("downloadId") != "ABCD" {
						t.Errorf("query: %v", q)
					}
					var page int
					fmt.Sscan(q.Get("page"), &page)
					id := len(tc.events) - page + 1
					e := tc.events[id-1]
					fmt.Fprintf(w, `{"page":%d,"pageSize":1,"totalRecords":%d,"records":[{"id":%d,%s,"eventType":%q,"date":"2026-01-01T10:00:00Z","downloadId":"ABCD"}]}`, page, len(tc.events), id, e.ids, e.kind)
				},
			})
			got, err := i.Imported(t.Context(), "abcd", time.Date(2026, 1, 1, 9, 59, 0, 0, time.UTC))
			if got != tc.want || (err != nil) != tc.partial || tc.partial && !errors.Is(err, ErrPartial) {
				t.Errorf("imported %v, %v", got, err)
			}
		})
	}
}

func TestImportMedia(t *testing.T) {
	for _, tc := range []struct {
		kind, reply string
		want        Media
	}{
		{"whisparr", `{"series":{"title":"Studio","images":[{"coverType":"poster","remoteUrl":"https://img.example/studio.jpg"}]},"episodes":[{"seasonNumber":1,"episodeNumber":5,"title":"Scene"}]}`, Media{Title: "Studio", Episode: "S01E05, Scene", Poster: "https://img.example/studio.jpg"}},
		{"whisparr", `{"movie":{"title":"Film","year":2024,"images":[{"coverType":"poster","remoteUrl":"https://img.example/movie.jpg"}]}}`, Media{Title: "Film (2024)", Poster: "https://img.example/movie.jpg"}},
		{"readarr", `{"author":{"authorName":"Auteur"},"books":[{"title":"Tome 1"},{"title":"Tome 2"}]}`, Media{Title: "Auteur — Tome 1, Tome 2"}},
		{"lidarr", `{"artist":{"artistName":"Groupe"},"albums":[{"title":"Disque","images":[{"coverType":"cover","remoteUrl":"https://img.example/cover.jpg"}]}],"parsedAlbumInfo":{"quality":{"quality":{"name":"FLAC"}}}}`, Media{Title: "Groupe — Disque", Quality: "FLAC", Poster: "https://img.example/cover.jpg"}},
		{"readarr", `{"author":{"authorName":"Auteur"},"books":[{"title":"Roman","images":[{"coverType":"cover","url":"https://img.example/book.jpg"}]}],"parsedBookInfo":{"quality":{"quality":{"name":"EPUB"}}}}`, Media{Title: "Auteur — Roman", Quality: "EPUB", Poster: "https://img.example/book.jpg"}},
		{"readarr", `{"parsedBookInfo":{"authorName":"Auteur","bookTitle":"Roman"}}`, Media{Title: "Auteur — Roman"}},
		{"lidarr", `{"albums":[{"title":"Disque","images":[{"coverType":"cover","remoteUrl":"https://img.example/cover?apikey=private"}]}]}`, Media{Title: "Disque"}},
		{"readarr", `{"books":[{"title":"Roman","images":[{"coverType":"cover","url":"/MediaCover/1/cover.jpg"}]}]}`, Media{Title: "Roman"}},
	} {
		api := "v1"
		if tc.kind == Whisparr {
			api = "v3"
		}
		i := serve(t, tc.kind, map[string]http.HandlerFunc{"GET /base/api/" + api + "/parse": body(tc.reply)})
		if got, err := i.Media(t.Context(), "Titre"); err != nil || got != tc.want {
			t.Errorf("%s: %+v, %v", tc.reply, got, err)
		}
	}
}

func TestQueueImportFailed(t *testing.T) {
	i := serve(t, Readarr, map[string]http.HandlerFunc{
		"GET /base/api/v1/queue": body(`{"totalRecords":1,"records":[{"id":7,"bookId":5,"downloadId":"ABCD","trackedDownloadState":"importFailed","statusMessages":[{"title":"Novel.epub","messages":["Unknown author"]}]}]}`),
	})
	q, err := i.Queue(t.Context())
	if err != nil || q["abcd"].State != "importBlocked" || strings.Join(q["abcd"].Reasons(), ",") != "Novel.epub : Unknown author" {
		t.Errorf("queue: %v, %v", q, err)
	}
}

func TestImportErrorHidesKey(t *testing.T) {
	i := serve(t, Lidarr, map[string]http.HandlerFunc{
		"GET /base/api/v1/history": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(400)
			fmt.Fprintf(w, `{"message":"Invalid request: /api/v1/history?apikey=%s"}`, r.Header.Get("X-Api-Key"))
		},
	})
	if _, err := i.Imported(t.Context(), "abcd", time.Now()); err == nil || strings.Contains(err.Error(), key) {
		t.Error("unsafe application error")
	}
}
