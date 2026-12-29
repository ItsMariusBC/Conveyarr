package realdebrid

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

type row struct {
	ID       string   `json:"id"`
	Hash     string   `json:"hash"`
	Filename string   `json:"filename"`
	Original string   `json:"original_filename"`
	Size     int64    `json:"bytes"`
	Total    int64    `json:"original_bytes"`
	Status   string   `json:"status"`
	Added    string   `json:"added"`
	Progress float64  `json:"progress"`
	Speed    int64    `json:"speed"`
	Seeds    int      `json:"seeders"`
	Links    []string `json:"links"`
	Files    []struct {
		ID       int    `json:"id"`
		Path     string `json:"path"`
		Size     int64  `json:"bytes"`
		Selected int    `json:"selected"`
	} `json:"files"`
}

func (r row) torrent() debrid.Torrent {
	t := debrid.Torrent{
		ID: r.ID, Hash: strings.ToLower(r.Hash), Name: cmp.Or(r.Original, r.Filename), TotalSize: cmp.Or(r.Size, r.Total),
		Percent: min(99.9, r.Progress), Speed: r.Speed, Seeds: r.Seeds, Peers: r.Seeds,
	}
	if at, err := time.Parse(time.RFC3339, r.Added); err == nil {
		t.Created = at.Unix()
	}
	switch r.Status {
	case "waiting_files_selection":
		t.Status, t.Waiting, t.TotalSize = debrid.StatusPaused, true, cmp.Or(r.Total, r.Size)
	case "queued":
		t.Status = debrid.StatusQueued
	case "downloading":
		t.Status = debrid.StatusDownloading
	case "downloaded":
		t.Status, t.Percent = debrid.StatusFinished, 100
	case "error", "magnet_error", "virus", "dead":
		t.Status, t.Failed = debrid.StatusDownloading, true
		t.ErrorString = map[string]string{"error": "le téléchargement a échoué", "magnet_error": "le magnet est illisible", "virus": "un virus a été détecté", "dead": "le torrent n'a plus de source"}[r.Status]
	default: // Includes conversion, compression and upload to the host.
		t.Status = debrid.StatusVerifying
	}
	if r.Files == nil {
		return t
	}
	for _, f := range r.Files {
		if !t.Waiting && f.Selected != 1 {
			continue
		}
		i := len(t.Nodes)
		t.Nodes = append(t.Nodes, debrid.Node{Type: "file", ID: strconv.Itoa(f.ID), Name: strings.TrimPrefix(f.Path, "/"), Size: f.Size, Index: &i, Percent: t.Percent})
	}
	if t.Status == debrid.StatusFinished {
		// An archive cannot be assigned to any individual file.
		if len(t.Nodes) > len(r.Links) {
			t.IsZip, t.ErrorString = true, archive
			return t
		}
		if len(t.Nodes) == len(r.Links) {
			for i, link := range r.Links {
				t.Nodes[i].URL = link
			}
		}
	}
	return t
}

func (c *Client) Torrents(ctx context.Context) ([]debrid.Torrent, error) {
	const size = 5000
	var out []debrid.Torrent
	for {
		var rows []row
		h, err := c.do(ctx, "GET", fmt.Sprintf("torrents?offset=%d&limit=%d", len(out), size), nil, &rows)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r.ID == "" {
				return nil, errors.New("torrent Real-Debrid sans identifiant")
			}
			out = append(out, r.torrent())
		}
		total, err := strconv.Atoi(h.Get("X-Total-Count"))
		if len(rows) == 0 || err == nil && len(out) >= total || err != nil && len(rows) < size {
			return out, nil
		}
	}
}

func (c *Client) Seedbox(ctx context.Context) (map[string]string, error) {
	ts, err := c.Torrents(ctx)
	out := map[string]string{}
	for _, t := range ts {
		out[t.ID] = t.Hash
	}
	return out, err
}

func (c *Client) Activity(ctx context.Context, ids []string) (map[string]debrid.Activity, error) {
	ts, err := c.Torrents(ctx)
	if err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	out := map[string]debrid.Activity{}
	for _, t := range ts {
		if wanted[t.ID] {
			out[t.ID] = debrid.Activity{Status: t.Status, Percent: t.Percent, Speed: t.Speed, Peers: t.Peers, Size: t.TotalSize}
		}
	}
	if len(out) != len(wanted) {
		err = failure("badId", "")
	}
	return out, err
}

func (c *Client) info(ctx context.Context, id string) (debrid.Torrent, error) {
	var r row
	if _, err := c.do(ctx, "GET", "torrents/info/"+url.PathEscape(id), nil, &r); err != nil {
		return debrid.Torrent{}, err
	}
	if r.ID != id || r.Status == "" {
		return debrid.Torrent{}, errors.New("réponse Real-Debrid sans le torrent demandé")
	}
	return r.torrent(), nil
}

func (c *Client) List(ctx context.Context, ids []string) (map[string]debrid.Torrent, error) {
	out := map[string]debrid.Torrent{}
	var missing error
	for _, id := range ids {
		t, err := c.info(ctx, id)
		switch debrid.Code(err) {
		case "badId":
			missing = err
			continue
		case "infringingFile":
			t = debrid.Torrent{ID: id, Failed: true, ErrorString: french[35]}
		default:
			if err != nil {
				return out, err
			}
		}
		out[id] = t
	}
	return out, missing
}

func (c *Client) selectFiles(ctx context.Context, id, files string) error {
	form := url.Values{"files": {files}}
	_, err := c.do(ctx, "POST", "torrents/selectFiles/"+url.PathEscape(id), strings.NewReader(form.Encode()), nil)
	return err
}

func media(filename string) bool {
	switch strings.ToLower(path.Ext(filename)) {
	case ".mkv", ".mp4", ".avi", ".m4v", ".ts", ".m2ts", ".wmv", ".mov", ".mpg", ".mpeg", ".webm", ".iso", ".vob", ".flv",
		".srt", ".ass", ".ssa", ".sub", ".idx", ".sup", ".vtt", ".smi":
		return true
	}
	return false
}

const archive = "les fichiers sont regroupés dans une archive RAR. Choisis un seul fichier ou une autre version"

// A second selection can avoid compression. Only narrow the original selection.
func (c *Client) unpack(ctx context.Context, t debrid.Torrent) (debrid.Torrent, error) {
	var ids []string
	for _, f := range t.Nodes {
		if media(f.Name) {
			ids = append(ids, f.ID)
		}
	}
	if len(ids) == 0 {
		return debrid.Torrent{}, failure("notAddTorrent", archive)
	}
	if err := c.selectFiles(ctx, t.ID, strings.Join(ids, ",")); err != nil {
		if debrid.Code(err) == "alreadyDone" {
			return debrid.Torrent{}, failure("notAddTorrent", archive)
		}
		return debrid.Torrent{}, err
	}
	again, err := c.info(ctx, t.ID)
	if again.IsZip {
		return debrid.Torrent{}, failure("notAddTorrent", archive)
	}
	again.Reselected = true
	return again, err
}

func (c *Client) Choose(ctx context.Context, id string, unwanted []string) error {
	t, err := c.info(ctx, id)
	if err != nil {
		return err
	}
	if t.IsZip {
		_, err = c.unpack(ctx, t)
		return err
	}
	if !t.Waiting {
		return failure("alreadyDone", "les fichiers ont déjà été choisis")
	}
	var ids []string
	for _, f := range t.Nodes {
		if !slices.Contains(unwanted, f.ID) {
			ids = append(ids, f.ID)
		}
	}
	if len(ids) == 0 {
		return errors.New("choisis au moins un fichier")
	}
	return c.selectFiles(ctx, id, strings.Join(ids, ","))
}

func cacheMiss() error {
	return failure("notAddTorrent", "le torrent n'est pas dans le cache")
}

func (c *Client) Add(ctx context.Context, r debrid.Request) (debrid.Torrent, error) {
	var added struct {
		ID string `json:"id"`
	}
	var err error
	if len(r.File) > 0 {
		_, err = c.do(ctx, "PUT", "torrents/addTorrent", bytes.NewReader(r.File), &added)
	} else {
		form := url.Values{"magnet": {r.Magnet}}
		_, err = c.do(ctx, "POST", "torrents/addMagnet", strings.NewReader(form.Encode()), &added)
	}
	if debrid.Code(err) == "alreadyActive" {
		ts, listErr := c.Seedbox(ctx)
		if listErr != nil {
			return debrid.Torrent{}, listErr
		}
		for id, hash := range ts {
			if hash != "" && strings.EqualFold(hash, r.Hash) {
				t, readErr := c.info(ctx, id)
				if readErr == nil && r.CachedOnly && t.Status != debrid.StatusFinished {
					return debrid.Torrent{}, cacheMiss()
				}
				t.Existing = true
				return t, readErr
			}
		}
	}
	if err != nil {
		return debrid.Torrent{}, err
	}
	if added.ID == "" {
		return debrid.Torrent{}, errors.New("ajout Real-Debrid sans identifiant")
	}
	t, err := c.info(ctx, added.ID)
	// Cache availability can only be observed after selection. Conveyarr
	// still waits for the user's choice locally on a cache hit.
	if err == nil && t.Waiting && (!r.Wait || r.CachedOnly) {
		if err = c.selectFiles(ctx, t.ID, "all"); err == nil {
			t, err = c.info(ctx, t.ID)
		}
	}
	if err == nil && t.IsZip {
		t, err = c.unpack(ctx, t)
	}
	if err == nil {
		switch {
		case t.Failed:
			err = failure("notAddTorrent", t.ErrorString)
		case r.CachedOnly && t.Status != debrid.StatusFinished:
			err = cacheMiss()
		case r.NoQueue && t.Status == debrid.StatusQueued:
			err = failure("maxTransfer", "")
		default:
			return t, nil
		}
	}
	// The caller can try another account only after we have undone this addition.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if _, removeErr := c.Remove(cleanup, added.ID); removeErr != nil && debrid.Code(removeErr) != "badId" {
		if debrid.Code(err) == "infringingFile" {
			return debrid.Torrent{}, fmt.Errorf("%w. Vérifie le retrait sur Real-Debrid", err)
		}
		return debrid.Torrent{}, fmt.Errorf("retrait à vérifier sur Real-Debrid après l'ajout (%v) : %v", err, removeErr)
	}
	return debrid.Torrent{}, err
}
