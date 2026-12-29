package torbox

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

// Usenet uses a separate inventory. A torrent and an NZB can have the same ID.
func (c *Client) Usenet() debrid.Client {
	copy := *c
	copy.usenet = true
	return &copy
}

type creation struct {
	Hash     string `json:"hash"`
	ID       int64  `json:"torrent_id"`
	UsenetID int64  `json:"usenetdownload_id"`
	Queued   int64  `json:"queued_id"`
	Details  *row   `json:"details"`
}

// The schema describes an object, but some responses wrap it in a list.
func (a *creation) UnmarshalJSON(raw []byte) error {
	type result creation
	if raw[0] != '[' {
		return json.Unmarshal(raw, (*result)(a))
	}
	var list []result
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	if len(list) != 1 {
		return errors.New("ajout TorBox sans identifiant unique")
	}
	*a = creation(list[0])
	return nil
}

// TorBox can identify an NZB by an article ID even when two indexers
// supply different metadata. Never recover a duplicate by its title.
func (c *Client) existingNZB(ctx context.Context, r debrid.Request, rows []row) (row, error) {
	var hashes []string
	if len(r.File) == 0 {
		hashes = []string{fmt.Sprintf("%x", md5.Sum([]byte(r.Link)))}
	} else {
		hashes = []string{fmt.Sprintf("%x", md5.Sum(r.File))}
		d := xml.NewDecoder(bytes.NewReader(r.File))
		for {
			token, err := d.Token()
			if err != nil {
				break
			}
			if start, ok := token.(xml.StartElement); ok && start.Name.Local == "segment" {
				var id string
				if d.DecodeElement(&id, &start) == nil && strings.TrimSpace(id) != "" {
					hashes = append(hashes, fmt.Sprintf("%x", md5.Sum([]byte(strings.TrimSpace(id)))))
					break
				}
			}
		}
	}
	matches := func(h string) bool { return slices.Contains(hashes, strings.ToLower(h)) }
	for _, old := range rows {
		if matches(old.Hash) || slices.ContainsFunc(old.AltHashes, matches) {
			return old, nil
		}
	}
	cached, err := c.CheckCached(ctx, hashes)
	if err != nil {
		return row{}, err
	}
	for _, old := range rows {
		for _, h := range hashes {
			if old.Hash != "" && strings.EqualFold(old.Hash, cached[h]) {
				return old, nil
			}
		}
	}
	return row{}, failure("notAddTorrent", "ce NZB est déjà sur TorBox, mais son empreinte n’a pas pu être confirmée")
}

// CheckCached maps the requested hashes to TorBox's own hashes.
func (c *Client) CheckCached(ctx context.Context, hashes []string) (map[string]string, error) {
	body, _ := json.Marshal(map[string][]string{"hashes": hashes})
	var cached map[string]struct {
		Hash string `json:"hash"`
	}
	err := c.do(ctx, "POST", "cache", c.collection()+"/checkcached?format=object", bytes.NewReader(body), "application/json", &cached)
	if err != nil && debrid.Code(err) != "badId" {
		return nil, err
	}
	out := map[string]string{}
	for key, item := range cached {
		out[key] = item.Hash
	}
	return out, nil
}
