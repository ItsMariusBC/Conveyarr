package torbox

import (
	"context"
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
		Domains   []string `json:"domains"`
		Status    bool     `json:"status"`
		Limit     int64    `json:"daily_link_limit"`
		Used      int64    `json:"daily_link_used"`
		Bandwidth int64    `json:"daily_bandwidth_limit"`
		Bytes     int64    `json:"daily_bandwidth_used"`
	}
	if err := c.do(ctx, "GET", "hosts", "webdl/hosters", nil, "", &hosts); err != nil {
		return nil, err
	}
	out := debrid.Hosts{}
	for _, host := range hosts {
		status := debrid.Online
		if !host.Status {
			status = debrid.Offline
		} else if host.Limit > 0 && host.Used >= host.Limit || host.Bandwidth > 0 && host.Bytes >= host.Bandwidth {
			status = debrid.Quota
		}
		for _, domain := range host.Domains {
			out[strings.ToLower(domain)] = status
		}
	}
	return out, nil
}

// Never display a remote error or detail: either may repeat the submitted link.
func webError(code string) *debrid.Error {
	switch code {
	case "UNSUPPORTED_SITE", "URL_NOT_ALLOWED":
		return failure("hostNotValid", "cet hébergeur n’est pas pris en charge")
	case "INVALID_OPTION", "BOZO_TORRENT", "BAD_REQUEST", "FILE_NOT_FOUND":
		return failure("fileNotFound", "lien invalide ou fichier introuvable")
	case "DOWNLOAD_LIMIT_REACHED":
		return failure("hostQuota", "quota de l’hébergeur atteint")
	case "TEMPORARILY_DISABLED", "HOSTER_OFFLINE":
		return failure("hostDown", "hébergeur temporairement indisponible")
	case "DOWNLOAD_TOO_LARGE", "TOO_MUCH_DATA":
		return failure("torrentTooBig", "fichier trop volumineux")
	case "DOWNLOAD_NOT_CACHED":
		return failure("badId", "le fichier n’est plus disponible sur TorBox")
	case "DIFF_ISSUE", "DUPLICATE_ITEM":
		return failure(code, "ce lien est peut-être déjà sur TorBox")
	}
	if mapped := codes[code]; mapped != "" {
		msg := french[code]
		if msg == "" {
			msg = debrid.French[mapped]
		}
		return failure(mapped, msg)
	}
	return failure("internalError", "requête de téléchargement refusée")
}

// A web download can also fail after creation, while TorBox checks the file.
func (c *Client) transfer(r row) debrid.Torrent {
	t := r.torrent()
	if c.web && t.Failed {
		err := webError(r.WebError)
		t.ErrorString = err.Message
		switch err.Code {
		case "hostQuota", "hostDown":
			t.Failed, t.RetryAt = false, time.Now().Add(15*time.Minute)
		case "internalError":
			t.ErrorString = "fichier introuvable ou lien expiré"
		}
	}
	return t
}
