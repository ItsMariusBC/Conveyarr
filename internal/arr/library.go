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
	type media struct {
		HasFile                    *bool
		MovieFileID, EpisodeFileID *int
	}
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
		file, id := e.Movie.HasFile, e.Movie.MovieFileID
		if i.Kind == Sonarr {
			file, id = e.Episode.HasFile, e.Episode.EpisodeFileID
		}
		// Radarr can omit hasFile in history but includes the current movieFileId.
		if !strings.EqualFold(e.DownloadID, hash) || file == nil && id == nil {
			return 0
		}
		if file != nil && *file || id != nil && *id != 0 {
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
