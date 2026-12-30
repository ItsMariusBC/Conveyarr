package engine

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

func TestCategoryFiles(t *testing.T) {
	e := fileEngine(t)
	for _, tc := range []struct {
		kind, names, ignore, keep, failure string
	}{
		{"lidarr", "01.FLAC,02 Sample.mp3,cover.jpg,readme.txt", "", "01.FLAC,02 Sample.mp3,cover.jpg", ""},
		{"lidarr", "01.FLAC,02.mp3", "flac,mp3", "", FailExcluded},
		{"lidarr", "book.epub", "epub", "", FailNoFiles},
		{"readarr", "roman.epub,roman.pdf,roman.m4b,chapitre.mp3", "", "roman.epub,roman.pdf,roman.m4b,chapitre.mp3", ""},
		{"readarr", "roman.TXT,index.html,chapitre.htm,setup.exe", "", "roman.TXT,index.html,chapitre.htm", ""},
		{"readarr", "roman.epub", "epub", "", FailExcluded},
		{"readarr", "roman.m4b", "m4b", "", FailExcluded},
		{"readarr", "roman.txt", "txt", "", FailExcluded},
		{"whisparr", "clip.mkv,clip-sample.mkv,readme.txt", "", "clip.mkv", ""},
		{"whisparr", "clip.mkv", "mkv", "", FailExcluded},
		{"radarr", "note.txt,index.html", "", "", FailNoFiles},
		{"sonarr", "note.txt,index.html", "", "", FailNoFiles},
		{"lidarr", "install.exe", "", "", FailNoFiles},
		{"readarr", "install.exe", "", "", FailNoFiles},
	} {
		t.Run(tc.kind+"/"+tc.names, func(t *testing.T) {
			set := defaults()
			set.Arrs = []arr.Instance{{ID: "a", Kind: tc.kind, Category: "perso"}}
			if tc.ignore != "" {
				set.IgnoreExt = strings.Split(tc.ignore, ",")
			}
			it := &Item{Phase: Remote, Category: "perso"}
			var tor debrid.Torrent
			for _, name := range strings.Split(tc.names, ",") {
				tor.Nodes = append(tor.Nodes, debrid.Node{ID: name, Name: name, Size: 1})
				tor.TotalSize++
			}
			e.applyTorrent(it, tor, set)
			var keep []string
			for _, f := range it.Files {
				if !f.Skip {
					keep = append(keep, f.Path)
				}
			}
			if strings.Join(keep, ",") != tc.keep || it.ErrorKind != tc.failure {
				t.Errorf("kept %v, failure %q (%s)", keep, it.ErrorKind, it.Error)
			}
			if (tc.kind == "lidarr" || tc.kind == "readarr") && strings.Contains(it.Error, "vidéo") {
				t.Errorf("wrong media: %s", it.Error)
			}
		})
	}
}

// Subtitles and pictures are no use without the media that the filters exclude.
func TestFiltersLeaveOnlyExtras(t *testing.T) {
	e := fileEngine(t)
	for _, tc := range []struct {
		kind, names string // those in capitals are large enough
		wanted      []string
		failure     string
	}{
		{"radarr", "film.mkv,film.fr.srt,film.nfo,poster.jpg", nil, FailExcluded},
		{"", "film.mkv,film.fr.srt", nil, FailExcluded},
		{"radarr", "FILM.mkv,bonus.mkv,film.srt", nil, ""},
		{"radarr", "sample.mkv,film.rar", nil, ""}, // the film may be inside
		{"", "clip.mp4,01.mp3,cover.jpg", nil, ""},
		{"radarr", "film.srt", nil, ""},
		{"radarr", "film.mkv,film.srt", []string{"film.srt"}, ""}, // chosen by the user
		{"lidarr", "01.flac,album.cue,cover.jpg", nil, FailExcluded},
		{"readarr", "roman.flac,roman.txt", nil, ""},
	} {
		t.Run(tc.kind+"/"+tc.names, func(t *testing.T) {
			set := defaults()
			set.Arrs = []arr.Instance{{ID: "a", Kind: tc.kind, Category: "perso"}}
			set.IgnoreExt, set.MinVideoMB = []string{"flac"}, 500
			it := &Item{Phase: Remote, Category: "perso", Wanted: tc.wanted}
			var tor debrid.Torrent
			for _, name := range strings.Split(tc.names, ",") {
				size := int64(300 << 20)
				if strings.ToUpper(name[:2]) == name[:2] {
					size = 600 << 20
				}
				tor.Nodes = append(tor.Nodes, debrid.Node{ID: name, Name: name, Size: size})
				tor.TotalSize += size
			}
			e.applyTorrent(it, tor, set)
			if it.ErrorKind != tc.failure {
				t.Errorf("failure %q (%s)", it.ErrorKind, it.Error)
			}
		})
	}
}

func TestMediaFolder(t *testing.T) {
	e := fileEngine(t)
	e.Config.s.Arrs = []arr.Instance{{ID: "a", Kind: "lidarr", Category: "music"}, {ID: "b", Kind: "readarr", Category: "books"}}
	for _, tc := range []struct{ category, name, want string }{
		{"music", "Song.FLAC", "Song"},
		{"books", "Novel.m4b", "Novel"},
		{"books", "Volume.epub", "Volume"},
		{"", "Notes.txt", "Notes.txt"},
		{"music", "Notes.txt", "Notes.txt"},
	} {
		it := &Item{Category: tc.category, Name: tc.name}
		if got := e.view(it).ContentPath; !strings.HasSuffix(got, "/"+tc.want) {
			t.Errorf("%s, got %q", tc.name, got)
		}
	}
}

func TestIncompleteAlbumKeepsSharing(t *testing.T) {
	e, it := arrEngine(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/command":
			fmt.Fprint(w, "{}")
		case "/api/v1/queue":
			fmt.Fprint(w, `{"totalRecords":0,"records":[]}`)
		case "/api/v1/history":
			fmt.Fprintf(w, `{"totalRecords":2,"records":[
				{"id":2,"albumId":2,"trackId":10,"downloadId":%q,"eventType":"trackFileImported","date":"1970-01-01T00:04:00Z"},
				{"id":1,"albumId":2,"trackId":0,"downloadId":%q,"eventType":"grabbed","date":"1970-01-01T00:01:40Z"}
			]}`, it40, it40)
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	})
	e.Config.s.Arrs[0].Kind = arr.Lidarr
	it.Phase, it.DoneAt = Done, time.Unix(200, 0)
	e.arrTick()
	if it.Imported || len(e.removals) != 0 || !strings.Contains(it.arrError, "incomplet") {
		t.Errorf("imported %v, removals %v, error %s", it.Imported, e.removals, it.arrError)
	}
}

func TestCategoryFilters(t *testing.T) {
	e := fileEngine(t)
	set := defaults()
	set.Arrs = []arr.Instance{{Kind: arr.Lidarr, Category: "music"}, {Kind: arr.Readarr, Category: "books"}, {Kind: arr.Whisparr, Category: "clips"}}
	set.MinVideoMB = 100
	set.AllowExt = []string{"txt", "flac", "mkv"}
	for _, tc := range []struct {
		category, name string
		keep           bool
	}{
		{"music", "Song.FLAC", true}, {"music", "Song.mp3", false},
		{"books", "Novel.txt", true}, {"books", "Novel.epub", false},
		{"clips", "Clip.mkv", false},
	} {
		it := &Item{Category: tc.category, Phase: Remote}
		e.applyTorrent(it, debrid.Torrent{TotalSize: 10, Nodes: []debrid.Node{{Name: tc.name, Size: 10}}}, set)
		if it.Files[0].Skip == tc.keep || !tc.keep && it.ErrorKind != FailExcluded {
			t.Errorf("%s: skip=%t, failure %q", tc.name, it.Files[0].Skip, it.ErrorKind)
		}
	}
}
