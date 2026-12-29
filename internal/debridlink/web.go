package debridlink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

func (c *Client) Web() debrid.Client {
	copy := *c
	copy.web = true
	return &copy
}

func (c *Client) Hosts(ctx context.Context) (debrid.Hosts, error) {
	var hosts []struct {
		Domains []string `json:"domains"`
		Status  int      `json:"status"`
	}
	if err := c.do(ctx, "GET", "hosts", "/downloader/hosts", nil, "", &hosts); err != nil {
		return nil, err
	}
	out := debrid.Hosts{}
	for _, host := range hosts {
		status := debrid.Online
		if host.Status < 1 {
			status = debrid.Offline
		}
		for _, domain := range host.Domains {
			out[strings.ToLower(domain)] = status
		}
	}
	return out, nil
}

// The API's free-form descriptions may contain the original URL.
func webError(code string) *debrid.Error {
	switch code {
	case "badFilePassword":
		return failure(code, "mot de passe du fichier incorrect")
	case "badFileUrl", "fileNotFound", "badArguments":
		return failure("fileNotFound", "lien invalide ou fichier introuvable")
	case "hostNotValid", "notFreeHost":
		return failure("hostNotValid", "cet hébergeur n’est pas pris en charge par ton compte")
	case "maintenanceHost", "fileNotAvailable", "notDebrid":
		return failure("hostDown", "hébergeur temporairement indisponible")
	case "maxLinkHost", "maxDataHost":
		return failure("hostQuota", "quota de l’hébergeur atteint")
	case "maxLink":
		return failure("maxData", "limite quotidienne de liens atteinte")
	}
	if msg := debrid.French[code]; msg != "" {
		return failure(code, msg)
	}
	return failure("internalError", "requête de téléchargement refusée")
}

type download struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Original   string `json:"url"`
	URL        string `json:"downloadUrl"`
	Size       int64  `json:"size"`
	Processing bool   `json:"isProcessing"`
	Expired    bool   `json:"expired"`
}

func (d download) torrent() (debrid.Torrent, error) {
	if !validID(d.ID) || d.Size < 0 {
		return debrid.Torrent{}, errors.New("réponse Debrid-Link incomplète")
	}
	t := debrid.Torrent{ID: d.ID, Hash: debrid.WebHash(d.Original), TotalSize: d.Size, Status: debrid.StatusDownloading}
	if d.Expired {
		t.RetryAt, t.ErrorString = time.Now(), "Renouvellement du lien de téléchargement"
		return t, nil
	}
	if d.Processing {
		return t, nil
	}
	u, err := url.Parse(d.URL)
	if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" || d.URL == d.Original || d.Name == "" {
		return debrid.Torrent{}, errors.New("lien de téléchargement Debrid-Link invalide")
	}
	t.Status, t.Percent = debrid.StatusFinished, 100
	t.Nodes = []debrid.Node{{Type: "file", ID: d.ID, Name: d.Name, Size: d.Size, Percent: 100, URL: d.URL}}
	return t, nil
}

func (c *Client) addWeb(ctx context.Context, r debrid.Request) (debrid.Torrent, error) {
	body, _ := json.Marshal(map[string]string{"url": r.Link, "password": r.Password})
	var raw json.RawMessage
	if err := c.do(ctx, "POST", "add", "/downloader/add", bytes.NewReader(body), "application/json", &raw); err != nil {
		return debrid.Torrent{}, err
	}
	if raw[0] == '[' {
		return debrid.Torrent{}, failure("folder", debrid.FolderError)
	}
	var d download
	if json.Unmarshal(raw, &d) != nil {
		return debrid.Torrent{}, errors.New("réponse Debrid-Link illisible")
	}
	if d.Original == "" {
		d.Original = r.Link
	}
	return d.torrent()
}

func (c *Client) downloads(ctx context.Context, ids []string, visit func(download) error) error {
	return c.pages(ctx, "list", ids, func(_ int, raw json.RawMessage) (int, error) {
		var rows []download
		if json.Unmarshal(raw, &rows) != nil {
			return 0, errors.New("liste de liens invalide")
		}
		for _, d := range rows {
			if err := visit(d); err != nil {
				return 0, err
			}
		}
		return len(rows), nil
	})
}
