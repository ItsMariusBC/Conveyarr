package premiumize

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

type transfer struct {
	ID, Name, Status string
	Src              string
	Progress         float64
	Created          json.Number `json:"created_at"`
	File             string      `json:"file_id"`
	Folder           string      `json:"folder_id"`
	hash             string
}

func (r transfer) torrent() debrid.Torrent {
	created, _ := r.Created.Int64()
	t := debrid.Torrent{ID: r.ID, Name: r.Name, Hash: r.hash, Created: created, Status: debrid.StatusDownloading, Percent: min(99.9, 100*r.Progress)}
	switch r.Status {
	case "queued":
		t.Status = debrid.StatusQueued
	case "error":
		t.Failed, t.ErrorString = true, "le transfert a échoué"
	case "finished":
		t.Status, t.Percent = debrid.StatusFinished, 100
	case "seeding":
		t.Status, t.Percent = debrid.StatusSeeding, 100
	}
	return t
}

func (c *Client) transfers(ctx context.Context) ([]transfer, error) {
	var list struct{ Transfers []transfer }
	if err := c.do(ctx, "transfer/list", nil, "", &list); err != nil {
		return nil, err
	}
	if list.Transfers == nil {
		return nil, errors.New("liste Premiumize incomplète")
	}
	for i, r := range list.Transfers {
		if r.ID == "" {
			return nil, errors.New("transfert Premiumize sans identifiant")
		}
		h, _ := c.hashes.Load(r.ID)
		list.Transfers[i].hash, _ = h.(string)
	}
	return list.Transfers, nil
}

func (c *Client) Seedbox(ctx context.Context) (map[string]string, error) {
	rows, err := c.transfers(ctx)
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.ID] = r.hash
	}
	return out, err
}

func (c *Client) Torrents(ctx context.Context) ([]debrid.Torrent, error) {
	rows, err := c.transfers(ctx)
	out := make([]debrid.Torrent, len(rows))
	for i, r := range rows {
		out[i] = r.torrent()
	}
	return out, err
}

func (c *Client) find(ctx context.Context, ids []string) (map[string]transfer, error) {
	rows, err := c.transfers(ctx)
	if err != nil {
		return nil, err
	}
	all := make(map[string]transfer, len(rows))
	for _, r := range rows {
		all[r.ID] = r
	}
	found := make(map[string]transfer, len(ids))
	for _, id := range ids {
		if r, ok := all[id]; ok {
			found[id] = r
		} else {
			err = failure("badId")
		}
	}
	return found, err
}

func (c *Client) Activity(ctx context.Context, ids []string) (map[string]debrid.Activity, error) {
	found, err := c.find(ctx, ids)
	out := make(map[string]debrid.Activity, len(found))
	for id, r := range found {
		t := r.torrent()
		out[id] = debrid.Activity{Status: t.Status, Percent: t.Percent}
	}
	return out, err
}

func (c *Client) List(ctx context.Context, ids []string) (map[string]debrid.Torrent, error) {
	found, err := c.find(ctx, ids)
	out := make(map[string]debrid.Torrent, len(found))
	for id, r := range found {
		t := r.torrent()
		if t.Percent == 100 {
			if fileErr := c.files(ctx, r, &t); fileErr != nil {
				// A missing file does not mean the transfer has disappeared.
				if debrid.Code(fileErr) != "badId" {
					err = fileErr
					continue
				}
			}
		}
		out[id] = t
	}
	return out, err
}

type item struct {
	ID, Name, Type, Link string
	Size                 int64
}

func (c *Client) details(ctx context.Context, id string) (item, error) {
	var f item
	err := c.do(ctx, "item/details?id="+url.QueryEscape(id), nil, "", &f)
	return f, err
}

// A single file may have a parent folder containing unrelated cloud files.
func (c *Client) files(ctx context.Context, r transfer, t *debrid.Torrent) error {
	if r.File != "" {
		f, err := c.details(ctx, r.File)
		if err != nil {
			return err
		}
		if f.ID != r.File || f.Name == "" {
			return failure("internalError")
		}
		t.Nodes = []debrid.Node{{Type: "file", ID: f.ID, Name: f.Name, Size: f.Size, URL: f.ID, Percent: 100}}
		t.TotalSize = f.Size
	} else if r.Folder != "" {
		nodes, err := c.folder(ctx, r.Folder, map[string]bool{})
		if err != nil {
			return err
		}
		t.Nodes = nodes
		for _, n := range nodes {
			t.TotalSize += n.Size
		}
	}
	return nil
}

func (c *Client) folder(ctx context.Context, id string, seen map[string]bool) ([]debrid.Node, error) {
	if seen[id] {
		return nil, errors.New("dossier Premiumize en boucle")
	}
	seen[id] = true
	var data struct{ Content []item }
	if err := c.do(ctx, "folder/list?id="+url.QueryEscape(id), nil, "", &data); err != nil {
		return nil, err
	}
	if data.Content == nil {
		return nil, failure("internalError")
	}
	nodes := make([]debrid.Node, len(data.Content))
	for i, f := range data.Content {
		if f.ID == "" || f.Name == "" {
			return nil, failure("internalError")
		}
		n := debrid.Node{ID: f.ID, Type: f.Type, Name: f.Name, Percent: 100}
		switch f.Type {
		case "file":
			n.Size, n.URL = f.Size, f.ID
		case "folder":
			children, err := c.folder(ctx, f.ID, seen)
			if err != nil {
				return nil, err
			}
			n.Files = children
			for _, child := range children {
				n.Size += child.Size
			}
		default:
			return nil, failure("internalError")
		}
		nodes[i] = n
	}
	return nodes, nil
}

// Link obtains a fresh CDN URL at the last moment.
func (c *Client) Link(ctx context.Context, id string) (string, error) {
	f, err := c.details(ctx, id)
	if err != nil {
		return "", err
	}
	return c.link(f.Link)
}

func (c *Client) Zip(ctx context.Context, id string) (string, error) {
	found, err := c.find(ctx, []string{id})
	if err != nil {
		return "", err
	}
	r := found[id]
	form := url.Values{}
	if r.File != "" {
		form.Set("files[]", r.File)
	} else if r.Folder != "" {
		form.Set("folders[]", r.Folder)
	} else {
		return "", errors.New("aucun fichier disponible sur Premiumize")
	}
	var zip struct{ Location string }
	if err := c.post(ctx, "zip/generate", form, &zip); err != nil {
		return "", err
	}
	return c.link(zip.Location)
}

func (c *Client) link(link string) (string, error) {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || strings.Contains(link, c.key) {
		return "", errors.New("lien Premiumize invalide")
	}
	return link, nil
}
