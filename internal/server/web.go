package server

import (
	"errors"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

// Only explicit torrent and NZB addresses in the dialog are fetched locally.
// Applications still send opaque indexer URLs that resolve to torrents.
func (s *Server) readLink(r *http.Request, req *engine.AddRequest, link string) error {
	u, err := url.Parse(link)
	if !req.Automatic && err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		switch strings.ToLower(path.Ext(u.Path)) {
		case ".torrent":
		case ".nzb":
			if !s.Engine.Config.Get().UsenetEnabled() {
				return errors.New("active Usenet avec TorBox dans les réglages")
			}
			if r.FormValue("mode") == "share" {
				return errors.New("un NZB ne peut pas être partagé")
			}
			req.File, req.NZB, err = fetchNZB(r.Context(), link, path.Base(u.Path))
			return err
		default:
			if r.FormValue("mode") == "share" {
				return errors.New("un lien d’hébergeur ne peut pas être partagé")
			}
			req.Link, req.Password = link, r.FormValue("password")
			return nil
		}
	}
	req.Magnet, req.File, err = fetchTorrent(r.Context(), link)
	return err
}
