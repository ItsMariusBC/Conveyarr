package arr

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

// StreamFile pairs the original video with the shortcut actually published.
type StreamFile struct {
	Path, Strm string
	Size       int64
}

// The download can be long gone from the queue. History gives both the
// application-side mount point and the exact targets, even after a rename.
func (i Instance) StreamCopies(ctx context.Context, hash string, created time.Time, folder, dst string, src []StreamFile, confirm bool) ([]ImportFile, error) {
	failed := fmt.Errorf("vérifie l’import de chaque vidéo dans %s", i.Name)
	if confirm {
		failed = fmt.Errorf("%s n’a pas encore confirmé toutes les vidéos", i.Name)
	}
	if !i.CanStream() || len(src) == 0 {
		return nil, failed
	}
	type event struct {
		ID, MovieID, SeriesID, EpisodeID int
		DownloadID, EventType            string
		Date                             time.Time
		Movie                            struct{ MovieFileID int }
		Episode                          struct{ EpisodeFileID int }
		Data                             struct {
			DroppedPath string
			FileID      json.Number
		}
	}
	byPath := map[string][]event{}
	q := url.Values{"downloadId": {strings.ToUpper(hash)}}
	if i.Kind != Sonarr {
		q.Set("includeMovie", "true")
	}
	if i.Kind != Radarr {
		q.Set("includeEpisode", "true")
	}
	if err := readPages(ctx, i, "/history", q, func(e event) int {
		if !strings.EqualFold(e.DownloadID, hash) {
			return 0
		}
		if e.EventType == "downloadFolderImported" && !e.Date.Before(created.Add(-clockSkew)) {
			p := strings.ReplaceAll(e.Data.DroppedPath, `\`, "/")
			_, rel, ok := strings.Cut(p, "/"+folder+"/")
			if ok {
				byPath[rel] = append(byPath[rel], e)
			}
		}
		return e.ID
	}); err != nil {
		return nil, failed
	}
	var files []ImportFile
	seen := map[int]bool{}
	for _, f := range src {
		published := cmp.Or(f.Strm, f.Path)
		events := byPath[published]
		if len(events) == 0 {
			return nil, failed
		}
		first := events[0]
		id, endpoint := first.Movie.MovieFileID, "moviefile"
		target := Target{MovieID: first.MovieID}
		if first.EpisodeID > 0 && i.Kind != Radarr {
			id, endpoint = first.Episode.EpisodeFileID, "episodefile"
			target = Target{SeriesID: first.SeriesID}
			for _, e := range events {
				if e.SeriesID <= 0 || e.SeriesID != target.SeriesID || e.EpisodeID <= 0 || e.Episode.EpisodeFileID != id || seen[e.EpisodeID] || e.Data.FileID != first.Data.FileID || e.Data.DroppedPath != first.Data.DroppedPath {
					return nil, failed
				}
				seen[e.EpisodeID] = true
				target.EpisodeIDs = append(target.EpisodeIDs, e.EpisodeID)
			}
			slices.Sort(target.EpisodeIDs)
		} else if i.Kind == Sonarr || target.MovieID <= 0 || len(src) != 1 || len(events) != 1 {
			return nil, failed
		}
		old, err := strconv.Atoi(first.Data.FileID.String())
		if err != nil || old <= 0 || id <= 0 || confirm == (id == old) {
			return nil, failed
		}
		var current struct {
			ID                               int
			Size                             int64
			Path, RelativePath, ReleaseGroup string
			Quality, Languages               json.RawMessage
		}
		if i.do(ctx, "GET", "/"+endpoint+"/"+strconv.Itoa(id), nil, nil, &current) != nil || current.ID != id {
			return nil, failed
		}
		ext := path.Ext(cmp.Or(current.RelativePath, current.Path))
		if confirm {
			if !strings.EqualFold(ext, path.Ext(f.Path)) || current.Size != f.Size {
				return nil, failed
			}
			continue
		}
		if !strings.EqualFold(ext, path.Ext(published)) || f.Strm == "" && current.Size != f.Size || len(current.Quality) == 0 || string(current.Quality) == "null" {
			return nil, failed
		}
		original := strings.ReplaceAll(first.Data.DroppedPath, `\`, "/")
		prefix := strings.TrimSuffix(original, "/"+folder+"/"+published)
		file := ImportFile{Target: target, Path: prefix + "/" + dst + "/" + f.Path, FolderName: dst, ReleaseGroup: current.ReleaseGroup, Quality: current.Quality, Languages: current.Languages}
		if strings.Contains(first.Data.DroppedPath, `\`) {
			file.Path = strings.ReplaceAll(file.Path, "/", `\`)
		}
		files = append(files, file)
	}
	return files, nil
}
