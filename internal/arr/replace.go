package arr

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

type historyEvent struct {
	ID, MovieID, SeriesID, EpisodeID   int
	DownloadID, EventType, SourceTitle string
	Date                               time.Time
	Data                               struct{ DownloadClientName, GUID, ReleaseSource string }
}

type Original struct {
	Target
	GrabID            int
	Hash, GUID, Title string
	Blocked           bool
}

func (i Instance) events(ctx context.Context, hash string, added time.Time) ([]historyEvent, error) {
	var events []historyEvent
	err := readPages(ctx, i, "/history", url.Values{"downloadId": {strings.ToUpper(hash)}}, func(e historyEvent) int {
		if !strings.EqualFold(e.DownloadID, hash) {
			return 0
		}
		if !e.Date.Before(added.Add(-clockSkew)) {
			events = append(events, e)
		}
		return e.ID
	})
	if err != nil {
		return nil, fmt.Errorf("impossible de lire l’historique de %s", i.Name)
	}
	slices.SortFunc(events, func(a, b historyEvent) int { return b.ID - a.ID })
	return events, nil
}

// CanRedownload checks the origin only when interactive grabs are treated differently.
func (i Instance) CanRedownload(ctx context.Context, hash string, added time.Time) bool {
	c, err := i.Redownload(ctx)
	if err != nil || !c.Automatic {
		return false
	}
	if c.Interactive {
		return true
	}
	events, _ := i.events(ctx, hash, added)
	for _, e := range events {
		if e.EventType == "grabbed" {
			return e.Data.ReleaseSource != "" && !strings.EqualFold(e.Data.ReleaseSource, "InteractiveSearch")
		}
	}
	return false
}

// Original uses the grab for blocklisting and the imports for the exact media IDs.
func (i Instance) Original(ctx context.Context, hash string, added time.Time, client string) (Original, error) {
	events, err := i.events(ctx, hash, added)
	if err != nil {
		return Original{}, err
	}
	old := Original{Hash: hash}
	unmatched := fmt.Errorf("impossible de retrouver cet import de Conveyarr dans %s", i.Name)
	var grabbed, imported []int
	for _, e := range events {
		switch e.EventType {
		case "grabbed":
			if client == "" || e.Data.DownloadClientName != client {
				return Original{}, unmatched
			}
			if old.GrabID == 0 {
				old.GrabID, old.GUID, old.Title = e.ID, e.Data.GUID, e.SourceTitle
			} else if old.GUID != e.Data.GUID || old.Title != e.SourceTitle {
				return Original{}, unmatched
			}
			grabbed = append(grabbed, e.EpisodeID)
		case "downloadFolderImported":
			imported = append(imported, e.EpisodeID)
		case "downloadFailed":
			old.Blocked = true
			continue
		default:
			continue
		}
		if i.Kind == Radarr && e.MovieID <= 0 || i.Kind == Sonarr && (e.SeriesID <= 0 || e.EpisodeID <= 0) ||
			old.MovieID != 0 && e.MovieID != old.MovieID || old.SeriesID != 0 && e.SeriesID != old.SeriesID {
			return Original{}, unmatched
		}
		old.MovieID, old.SeriesID = e.MovieID, e.SeriesID
	}
	slices.Sort(grabbed)
	slices.Sort(imported)
	if old.GrabID == 0 || !slices.Equal(grabbed, imported) {
		return Original{}, unmatched
	}
	if i.Kind == Sonarr {
		old.EpisodeIDs = imported
	}
	return old, nil
}

func (i Instance) MarkFailed(ctx context.Context, grabID int) error {
	if i.do(ctx, "POST", "/history/failed/"+strconv.Itoa(grabID), nil, nil, nil) != nil {
		return fmt.Errorf("%s n’a pas confirmé le refus de l’ancienne version", i.Name)
	}
	return nil
}

// Marking a grab as failed may already have started an automatic search.
func (i Instance) Searching(ctx context.Context, target Target) (bool, error) {
	var commands []struct {
		Name, Status string
		Body         struct {
			MovieIDs, EpisodeIDs []int
			SeriesID             int
		}
	}
	if i.do(ctx, "GET", "/command", nil, nil, &commands) != nil {
		return false, fmt.Errorf("impossible de vérifier les recherches de %s", i.Name)
	}
	for _, c := range commands {
		if c.Status != "queued" && c.Status != "started" {
			continue
		}
		switch c.Name {
		case "MoviesSearch":
			if slices.Contains(c.Body.MovieIDs, target.MovieID) {
				return true, nil
			}
		case "EpisodeSearch":
			if slices.ContainsFunc(c.Body.EpisodeIDs, func(id int) bool { return slices.Contains(target.EpisodeIDs, id) }) {
				return true, nil
			}
		case "SeasonSearch":
			if c.Body.SeriesID == target.SeriesID {
				return true, nil
			}
		}
	}
	return false, nil
}

type Choice struct {
	GUID      string
	IndexerID int
}

// GUIDs can contain private tracker URLs. Store only a fingerprint.
func (c Choice) Fingerprint() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(c.GUID)))
}

// v3 returns rejection messages without the corresponding reason codes.
func diskRejection(s string) bool {
	reason, _, _ := strings.Cut(s, ":")
	switch reason {
	case "Existing file meets cutoff",
		"Existing file on disk is of equal or higher preference",
		"Existing file on disk is of equal or higher revision",
		"Existing file on disk meets quality cutoff",
		"Existing file on disk meets Custom Format cutoff",
		"Existing file on disk has a equal or higher Custom Format score",
		"Existing file on disk has Custom Format score within Custom Format score increment",
		"Existing file and the Quality profile does not allow upgrades":
		return true
	}
	return strings.HasPrefix(s, "Existing file on disk and Quality Profile '") && strings.HasSuffix(s, "' does not allow upgrades")
}

func (i Instance) Alternative(ctx context.Context, old Original, protocol string) (Choice, error) {
	q := url.Values{}
	if old.MovieID > 0 {
		q.Set("movieId", strconv.Itoa(old.MovieID))
	} else {
		q.Set("episodeId", strconv.Itoa(old.EpisodeIDs[0]))
	}
	var offers []struct {
		Choice
		Protocol, InfoHash, Title                      string
		ReleaseWeight, MappedMovieID, MappedSeriesID   int
		MappedEpisodeInfo                              []reference
		DownloadAllowed, Approved, TemporarilyRejected bool
		Rejections                                     []string
	}
	if i.do(ctx, "GET", "/release", q, nil, &offers) != nil || offers == nil {
		return Choice{}, fmt.Errorf("impossible de lire les versions proposées par %s", i.Name)
	}
	var best Choice
	var weight int
	for _, r := range offers {
		if !protocolMatches(r.Protocol, protocol) || !r.DownloadAllowed || r.TemporarilyRejected || r.IndexerID <= 0 || r.GUID == "" ||
			r.GUID == old.GUID || strings.EqualFold(r.InfoHash, old.Hash) || strings.EqualFold(r.Title, old.Title) ||
			r.MappedMovieID != old.MovieID || r.MappedSeriesID != old.SeriesID ||
			!r.Approved && len(r.Rejections) == 0 || slices.ContainsFunc(r.Rejections, func(s string) bool { return !diskRejection(s) }) {
			continue
		}
		var episodes []int
		for _, ep := range r.MappedEpisodeInfo {
			episodes = append(episodes, ep.ID)
		}
		slices.Sort(episodes)
		if slices.Equal(episodes, old.EpisodeIDs) && (best.GUID == "" || r.ReleaseWeight < weight) {
			best, weight = r.Choice, r.ReleaseWeight
		}
	}
	return best, nil
}

func (i Instance) Grab(ctx context.Context, c Choice, clientID int) error {
	data := map[string]any{"guid": c.GUID, "indexerId": c.IndexerID, "downloadClientId": clientID}
	var got Choice
	if i.do(ctx, "POST", "/release", nil, data, &got) != nil || got != c {
		return fmt.Errorf("%s n’a pas confirmé le téléchargement de la nouvelle version", i.Name)
	}
	return nil
}

// POST /release echoes its input. Only the grab in history has the download ID.
func (i Instance) Grabbed(ctx context.Context, target Target, previous, client string, since time.Time, fingerprint string) (string, error) {
	q := url.Values{"date": {since.Add(-clockSkew).UTC().Format(time.RFC3339)}, "eventType": {"grabbed"}}
	var events []historyEvent
	if i.do(ctx, "GET", "/history/since", q, nil, &events) != nil {
		return "", fmt.Errorf("impossible de lire les téléchargements de %s", i.Name)
	}
	var hash string
	for _, e := range events {
		if e.EventType != "grabbed" || e.Date.Before(since.Add(-clockSkew)) || strings.EqualFold(e.DownloadID, previous) ||
			e.MovieID != target.MovieID || e.SeriesID != target.SeriesID || e.SeriesID != 0 && !slices.Contains(target.EpisodeIDs, e.EpisodeID) ||
			fingerprint != "" && (Choice{GUID: e.Data.GUID}).Fingerprint() != fingerprint {
			continue
		}
		if e.Data.DownloadClientName != client || e.DownloadID == "" || hash != "" && !strings.EqualFold(hash, e.DownloadID) {
			return "", errors.New("plusieurs téléchargements possibles ou client différent. Vérifie la file de l’application")
		}
		hash = strings.ToLower(e.DownloadID)
	}
	if hash == "" || target.SeriesID == 0 {
		return hash, nil
	}
	// A season pack can contain additional episodes beyond the one searched.
	var ids []int
	for _, e := range events {
		if e.EventType == "grabbed" && strings.EqualFold(e.DownloadID, hash) && !e.Date.Before(since.Add(-clockSkew)) {
			ids = append(ids, e.EpisodeID)
		}
	}
	slices.Sort(ids)
	if !slices.Equal(ids, target.EpisodeIDs) {
		return "", errors.New("la nouvelle version ne couvre pas les mêmes épisodes")
	}
	return hash, nil
}
