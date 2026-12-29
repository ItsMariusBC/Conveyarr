package arr

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
)

// LibraryState covers all media associated with one download.
type LibraryState int

const (
	Unknown LibraryState = iota
	Missing
	Replaced
	Present
)

// LibraryFiles checks today's files, even for an old import or a season pack.
func (i Instance) LibraryFiles(ctx context.Context, hash string) (LibraryState, error) {
	if !i.Imports() || hash == "" {
		return Unknown, nil
	}
	q := url.Values{"downloadId": {strings.ToUpper(hash)}}
	switch i.Kind {
	case Lidarr:
		return i.libraryCollection(ctx, q, hash, "/trackfile", "albumId")
	case Readarr:
		return i.libraryCollection(ctx, q, hash, "/bookfile", "bookId")
	case Whisparr:
		// v2 returns episodes, v3 movies. Each ignores the other flag.
		q.Set("includeEpisode", "true")
		q.Set("includeMovie", "true")
	case Sonarr:
		q.Set("includeEpisode", "true")
	case Radarr:
		q.Set("includeMovie", "true")
	}
	type media struct {
		HasFile                    *bool
		MovieFileID, EpisodeFileID *int
	}
	type event struct {
		ID                    int
		DownloadID, EventType string
		Movie, Episode        *media
		Data                  struct{ FileID json.Number }
	}
	// The same current file can appear on both a grab and an import.
	// Only the import records the original file ID, one event per episode.
	current := map[int]bool{} // current file ID -> import found
	imported := map[int]bool{}
	incomplete := false
	state := Unknown
	err := readPages(ctx, i, "/history", q, func(e event) int {
		var file *bool
		var id *int
		if e.Movie != nil && e.Episode == nil && i.Kind != Sonarr {
			file, id = e.Movie.HasFile, e.Movie.MovieFileID
		} else if e.Episode != nil && e.Movie == nil && i.Kind != Radarr {
			file, id = e.Episode.HasFile, e.Episode.EpisodeFileID
		}
		// Radarr can omit hasFile in history but includes the current movieFileId.
		if !strings.EqualFold(e.DownloadID, hash) || file == nil && id == nil {
			return 0
		}
		if state == Unknown {
			state = Missing
		}
		isImport := i.Kind != Whisparr && e.EventType == "downloadFolderImported"
		if isImport {
			old, err := strconv.Atoi(e.Data.FileID.String())
			if err != nil || old <= 0 {
				incomplete = true
			} else {
				imported[old] = true
			}
		}
		if id != nil && *id > 0 {
			current[*id] = current[*id] || isImport
		} else if file != nil && *file || id != nil && *id < 0 {
			state = Present
		}
		return e.ID
	})
	if err != nil {
		return Unknown, err
	}
	if len(current) == 0 || state == Present {
		return state, nil
	}
	// A file can still serve another episode of the same pack.
	for id, linked := range current {
		if incomplete || !linked || imported[id] {
			return Present, nil
		}
	}
	return Replaced, nil
}

// A grab can refer to an entire album or book. Check all its files together.
func (i Instance) libraryCollection(ctx context.Context, q url.Values, hash, path, param string) (LibraryState, error) {
	type event struct {
		ID, AlbumID, BookID int
		DownloadID          string
	}
	ids := url.Values{}
	seen := map[int]bool{}
	err := readPages(ctx, i, "/history", q, func(e event) int {
		id := e.AlbumID
		if i.Kind == Readarr {
			id = e.BookID
		}
		if !strings.EqualFold(e.DownloadID, hash) || id <= 0 {
			return 0
		}
		if !seen[id] {
			ids.Add(param, strconv.Itoa(id))
			seen[id] = true
		}
		return e.ID
	})
	if err != nil || len(seen) == 0 {
		return Unknown, err
	}
	var files []struct{ ID int }
	if err := i.do(ctx, "GET", path, ids, nil, &files); err != nil {
		return Unknown, err
	}
	if files == nil {
		return Unknown, errors.New("liste de fichiers incomplète")
	}
	if len(files) > 0 {
		return Present, nil
	}
	return Missing, nil
}
