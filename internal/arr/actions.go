package arr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// SupportsActions restricts writes to applications whose API we know.
func (i Instance) SupportsActions() bool { return i.Kind == Radarr || i.Kind == Sonarr }

type Redownload struct {
	Automatic   bool `json:"autoRedownloadFailed"`
	Interactive bool `json:"autoRedownloadFailedFromInteractiveSearch"`
}

const configPath = "/config/downloadclient"

func (i Instance) downloadConfig(ctx context.Context) (map[string]json.RawMessage, int, error) {
	var data map[string]json.RawMessage
	var id int
	if !i.SupportsActions() || i.do(ctx, "GET", configPath, nil, nil, &data) != nil ||
		json.Unmarshal(data["id"], &id) != nil || id <= 0 {
		return nil, 0, fmt.Errorf("impossible de lire les réglages de %s", i.Name)
	}
	for _, k := range []string{"autoRedownloadFailed", "autoRedownloadFailedFromInteractiveSearch"} {
		if string(data[k]) != "true" && string(data[k]) != "false" {
			return nil, 0, fmt.Errorf("réglages de recherche inconnus dans %s", i.Name)
		}
	}
	return data, id, nil
}

func (i Instance) Redownload(ctx context.Context) (Redownload, error) {
	data, _, err := i.downloadConfig(ctx)
	return Redownload{string(data["autoRedownloadFailed"]) == "true", string(data["autoRedownloadFailedFromInteractiveSearch"]) == "true"}, err
}

func (i Instance) EnableRedownload(ctx context.Context) error {
	// PUT replaces the whole resource, including fields added by newer versions.
	data, id, err := i.downloadConfig(ctx)
	if err != nil {
		return err
	}
	data["autoRedownloadFailed"] = json.RawMessage("true")
	data["autoRedownloadFailedFromInteractiveSearch"] = json.RawMessage("true")
	var saved Redownload
	if i.do(ctx, "PUT", configPath+"/"+strconv.Itoa(id), nil, data, &saved) != nil || !saved.Automatic || !saved.Interactive {
		return fmt.Errorf("%s n’a pas confirmé l’activation de la recherche", i.Name)
	}
	return nil
}

// Target is the complete set of files to replace, identified by the application.
type Target struct {
	MovieID    int   `json:"movieId,omitempty"`
	SeriesID   int   `json:"seriesId,omitempty"`
	EpisodeIDs []int `json:"episodeIds,omitempty"`
}

type ImportFile struct {
	Target
	Path         string          `json:"path"`
	FolderName   string          `json:"folderName,omitempty"`
	DownloadID   string          `json:"downloadId"`
	ReleaseGroup string          `json:"releaseGroup,omitempty"`
	IndexerFlags int             `json:"indexerFlags"`
	ReleaseType  string          `json:"releaseType,omitempty"`
	Quality      json.RawMessage `json:"quality,omitempty"`
	Languages    json.RawMessage `json:"languages,omitempty"`
}

type reference struct{ ID int }

// ImportFiles never guesses a match, even for one file in a season pack.
func (i Instance) ImportFiles(ctx context.Context, hash string, want Target) ([]ImportFile, error) {
	var items []struct {
		ImportFile
		Movie, Series reference
		Episodes      []reference
	}
	id := strings.ToUpper(hash)
	if !i.SupportsActions() || i.do(ctx, "GET", "/manualimport", url.Values{"downloadId": {id}}, nil, &items) != nil {
		return nil, fmt.Errorf("impossible de lire les fichiers proposés par %s", i.Name)
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("%s ne trouve aucun fichier à importer", i.Name)
	}
	var files []ImportFile
	var episodes []int
	for _, item := range items {
		f := item.ImportFile
		if f.Path == "" || f.DownloadID != "" && !strings.EqualFold(f.DownloadID, id) {
			return nil, errors.New("fichier sans chemin ou lié à un autre téléchargement")
		}
		f.DownloadID = id
		f.Target = Target{}
		if i.Kind == Radarr {
			f.MovieID = item.Movie.ID
			if f.MovieID <= 0 || want.MovieID != 0 && want.MovieID != f.MovieID {
				return nil, errors.New("impossible d’associer chaque fichier au bon film. Vérifie l’import dans Radarr")
			}
		} else {
			f.SeriesID = item.Series.ID
			if f.SeriesID <= 0 || len(item.Episodes) == 0 || want.SeriesID != 0 && want.SeriesID != f.SeriesID {
				return nil, errors.New("impossible d’associer chaque fichier à la bonne série et aux bons épisodes. Vérifie l’import dans Sonarr")
			}
			for _, ep := range item.Episodes {
				if ep.ID <= 0 || slices.Contains(episodes, ep.ID) {
					return nil, errors.New("épisode inconnu ou présent deux fois. Vérifie l’import dans Sonarr")
				}
				f.EpisodeIDs = append(f.EpisodeIDs, ep.ID)
				episodes = append(episodes, ep.ID)
			}
		}
		files = append(files, f)
	}
	slices.Sort(episodes)
	if len(want.EpisodeIDs) != 0 && !slices.Equal(episodes, want.EpisodeIDs) || want.MovieID != 0 && len(files) != 1 {
		return nil, errors.New("les fichiers ne correspondent pas au transfert à remplacer")
	}
	return files, nil
}

func (i Instance) ManualImport(ctx context.Context, files []ImportFile) error {
	body := map[string]any{"name": "ManualImport", "importMode": "auto", "files": files}
	var command struct{ ID int }
	if i.do(ctx, "POST", "/command", nil, body, &command) != nil || command.ID <= 0 {
		return fmt.Errorf("%s n’a pas confirmé la demande d’import", i.Name)
	}
	return nil
}
