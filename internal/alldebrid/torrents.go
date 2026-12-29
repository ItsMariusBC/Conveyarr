package alldebrid

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

type magnet struct {
	ID         int64  `json:"id"`
	Hash       string `json:"hash"`
	Name       string `json:"filename"`
	Size       int64  `json:"size"`
	Status     int    `json:"statusCode"`
	Downloaded int64  `json:"downloaded"`
	Speed      int64  `json:"downloadSpeed"`
	Seeds      int    `json:"seeders"`
	Created    int64  `json:"uploadDate"`
}

// Only the documented error states are final. A new status may still progress.
var failures = map[int]string{
	5: "l'envoi du fichier a échoué", 6: "la décompression a échoué",
	7: "le téléchargement n'a pas démarré en 20 minutes", 8: "fichier trop volumineux",
	9: "erreur interne", 10: "le téléchargement a dépassé 72 heures",
	11: "fichier supprimé par l'hébergeur", 12: "le traitement a échoué", 13: "le traitement a échoué",
	14: "le tracker est injoignable", 15: "aucun pair ne propose le fichier",
}

func (m magnet) torrent() debrid.Torrent {
	t := debrid.Torrent{ID: strconv.FormatInt(m.ID, 10), Hash: strings.ToLower(m.Hash), Name: m.Name, TotalSize: m.Size, Created: m.Created, Speed: m.Speed, Peers: m.Seeds, Seeds: m.Seeds}
	if m.Size > 0 {
		t.Percent = min(99.9, 100*float64(m.Downloaded)/float64(m.Size))
	}
	switch m.Status {
	case 0:
		t.Status = debrid.StatusQueued
	case 1:
		t.Status = debrid.StatusDownloading
	case 4:
		t.Status, t.Percent = debrid.StatusFinished, 100
	default:
		t.Status = debrid.StatusVerifying
		t.ErrorString, t.Failed = failures[m.Status]
	}
	return t
}

func (c *Client) Torrents(ctx context.Context) ([]debrid.Torrent, error) {
	var data struct {
		Magnets []magnet `json:"magnets"`
	}
	if err := c.post(ctx, "/v4.1/magnet/status", nil, &data); err != nil {
		return nil, err
	}
	if data.Magnets == nil {
		return nil, problem{}.err()
	}
	out := make([]debrid.Torrent, len(data.Magnets))
	for i, m := range data.Magnets {
		if m.ID <= 0 {
			return nil, problem{}.err()
		}
		out[i] = m.torrent()
	}
	return out, nil
}

func (c *Client) Seedbox(ctx context.Context) (map[string]string, error) {
	ts, err := c.Torrents(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(ts))
	for _, t := range ts {
		out[t.ID] = t.Hash
	}
	return out, nil
}

func (c *Client) find(ctx context.Context, ids []string) (map[string]debrid.Torrent, error) {
	ts, err := c.Torrents(ctx)
	if err != nil {
		return nil, err
	}
	all := make(map[string]debrid.Torrent, len(ts))
	for _, t := range ts {
		all[t.ID] = t
	}
	found := make(map[string]debrid.Torrent, len(ids))
	for _, id := range ids {
		if t, ok := all[id]; ok {
			found[id] = t
		} else {
			err = problem{"MAGNET_INVALID_ID"}.err()
		}
	}
	return found, err
}

func (c *Client) Activity(ctx context.Context, ids []string) (map[string]debrid.Activity, error) {
	ts, err := c.find(ctx, ids)
	out := make(map[string]debrid.Activity, len(ts))
	for id, t := range ts {
		out[id] = debrid.Activity{Status: t.Status, Percent: t.Percent, Speed: t.Speed, Peers: t.Peers, Size: t.TotalSize}
	}
	return out, err
}

type file struct {
	Name     string `json:"n"`
	Size     int64  `json:"s"`
	Link     string `json:"l"`
	Children []file `json:"e"`
}

// File IDs are public. Keep the service's links separate.
func nodes(files []file, prefix string) []debrid.Node {
	var out []debrid.Node
	for i, f := range files {
		id := prefix + "/" + strconv.Itoa(i)
		n := debrid.Node{ID: id, Name: f.Name, Type: "file", Size: f.Size, URL: f.Link, Percent: 100}
		if f.Children != nil {
			n.Type, n.Files = "folder", nodes(f.Children, id)
		}
		out = append(out, n)
	}
	return out
}

func (c *Client) files(ctx context.Context, ids []string, ts map[string]debrid.Torrent) error {
	var data struct {
		Magnets []struct {
			ID    json.Number `json:"id"` // the API also returns quoted numbers
			Files []file      `json:"files"`
			Error problem     `json:"error"`
		} `json:"magnets"`
	}
	if err := c.post(ctx, "/v4/magnet/files", url.Values{"id[]": ids}, &data); err != nil {
		return err
	}
	if len(data.Magnets) != len(ids) {
		return problem{}.err()
	}
	var missing error
	for _, m := range data.Magnets {
		id := m.ID.String()
		t, ok := ts[id]
		if !ok {
			continue
		}
		if m.Error.Code != "" {
			err := m.Error.err()
			if err.Code != "badId" {
				return err
			}
			missing = err
			delete(ts, id)
			continue
		}
		t.Nodes = nodes(m.Files, id)
		ts[id] = t
	}
	return missing
}

func (c *Client) List(ctx context.Context, ids []string) (map[string]debrid.Torrent, error) {
	ts, err := c.find(ctx, ids)
	var ready []string
	for _, id := range ids {
		if ts[id].Status == debrid.StatusFinished {
			ready = append(ready, id)
		}
	}
	if len(ready) > 0 {
		if filesErr := c.files(ctx, ready, ts); filesErr != nil {
			err = filesErr
		}
	}
	return ts, err
}

type upload struct {
	ID    int64   `json:"id"`
	Name  string  `json:"name"`
	Hash  string  `json:"hash"`
	Ready bool    `json:"ready"`
	Size  int64   `json:"size"`
	Error problem `json:"error"`
}

func (c *Client) Add(ctx context.Context, r debrid.Request) (debrid.Torrent, error) {
	if r.CachedOnly && r.Present == nil {
		// Upload can return an existing ID. Never undo someone else's addition.
		present, err := c.Seedbox(ctx)
		if err != nil {
			return debrid.Torrent{}, err
		}
		r.Present = present
	}
	var data struct {
		Magnets []upload `json:"magnets"`
		Files   []upload `json:"files"`
	}
	if len(r.File) > 0 {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		part, err := w.CreateFormFile("files[]", r.Name+".torrent")
		if err != nil {
			return debrid.Torrent{}, err
		}
		part.Write(r.File)
		w.Close()
		if err = c.do(ctx, "/v4/magnet/upload/file", &buf, w.FormDataContentType(), &data); err != nil {
			return debrid.Torrent{}, err
		}
		data.Magnets = data.Files
	} else if err := c.post(ctx, "/v4/magnet/upload", url.Values{"magnets[]": {r.Magnet}}, &data); err != nil {
		return debrid.Torrent{}, err
	}
	if len(data.Magnets) != 1 {
		return debrid.Torrent{}, problem{}.err()
	}
	m := data.Magnets[0]
	if m.Error.Code != "" || m.ID <= 0 {
		return debrid.Torrent{}, m.Error.err()
	}
	t := debrid.Torrent{ID: strconv.FormatInt(m.ID, 10), Hash: cmp.Or(m.Hash, r.Hash), Name: m.Name, TotalSize: m.Size, Status: debrid.StatusQueued, Cached: m.Ready}
	if m.Ready {
		t.Status, t.Percent = debrid.StatusFinished, 100
		ts := map[string]debrid.Torrent{t.ID: t}
		// A temporary failure to list files must not repeat a successful upload.
		if c.files(ctx, []string{t.ID}, ts) == nil {
			t = ts[t.ID]
		}
	} else if r.CachedOnly {
		miss := &debrid.Error{Service: name, Code: "notAddTorrent", Message: "le torrent n'est pas dans le cache"}
		if _, old := r.Present[t.ID]; !old && (r.Hash == "" || strings.EqualFold(t.Hash, r.Hash)) {
			remove, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			if _, err := c.Remove(remove, t.ID); err != nil && debrid.Code(err) != "badId" {
				miss.Message += ", retrait à réessayer"
				return t, miss
			}
		}
		return debrid.Torrent{}, miss
	}
	return t, nil
}

func (c *Client) Remove(ctx context.Context, ids ...string) ([]string, error) {
	var confirmed []string
	var missing error
	for _, id := range ids {
		err := c.post(ctx, "/v4/magnet/delete", url.Values{"id": {id}}, nil)
		if debrid.Code(err) == "badId" {
			missing = err
			continue
		}
		if err != nil {
			return confirmed, err
		}
		confirmed = append(confirmed, id)
	}
	return confirmed, missing
}
