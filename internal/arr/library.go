package arr

import (
	"context"
	"net/url"
	"strings"
)

// LibraryState covers every movie or episode associated with one download.
type LibraryState int

const (
	Unknown LibraryState = iota
	Missing
	Present
)

// LibraryFiles checks today's files, even for an old import or a season pack.
func (i Instance) LibraryFiles(ctx context.Context, hash string) (LibraryState, error) {
	type media struct{ HasFile *bool }
	type event struct {
		ID             int
		DownloadID     string
		Movie, Episode media
	}
	q := url.Values{"downloadId": {strings.ToUpper(hash)}}
	if i.Kind == Sonarr {
		q.Set("includeEpisode", "true")
	} else {
		q.Set("includeMovie", "true")
	}
	state := Unknown
	err := readPages(ctx, i, "/history", q, func(e event) int {
		file := e.Movie.HasFile
		if i.Kind == Sonarr {
			file = e.Episode.HasFile
		}
		if !strings.EqualFold(e.DownloadID, hash) || file == nil {
			return 0
		}
		if *file {
			state = Present
		} else if state == Unknown {
			state = Missing
		}
		return e.ID
	})
	if err != nil {
		return Unknown, err
	}
	return state, nil
}
