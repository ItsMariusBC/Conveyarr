package engine

import (
	"context"
	"errors"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

const Web = "web"

type hostCache struct {
	domains debrid.Hosts
	next    time.Time
	loading chan struct{}
}

// WebHosts shares one request per account between the dialog and submissions.
// A missing list never authorizes sending a link.
func (e *Engine) WebHosts(ctx context.Context) map[string]debrid.Hosts {
	e.mu.Lock()
	var waiting []chan struct{}
	for _, b := range e.boxesFor(Web) {
		if time.Now().Before(b.hosts.next) {
			continue
		}
		if loading := b.hosts.loading; loading != nil {
			waiting = append(waiting, loading)
			continue
		}
		dl, ok := b.dl.(debrid.WebProvider)
		if !ok {
			continue
		}
		b.hosts.loading = make(chan struct{})
		waiting = append(waiting, b.hosts.loading)
		e.wg.Go(func() {
			ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
			defer cancel()
			hosts, err := dl.Hosts(ctx)
			e.mu.Lock()
			defer e.mu.Unlock()
			close(b.hosts.loading)
			b.hosts.loading = nil
			b.hosts.domains = hosts
			b.hosts.next = time.Now().Add(15 * time.Minute)
			if err != nil {
				b.hosts.next = time.Now().Add(time.Minute)
			}
		})
	}
	e.mu.Unlock()
	for _, loading := range waiting {
		select {
		case <-loading:
		case <-ctx.Done():
			return nil
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	result := map[string]debrid.Hosts{}
	for _, b := range e.boxesFor(Web) {
		result[b.dl.ID()] = b.hosts.domains
	}
	return result
}

// Opaque tracker URLs are safe to treat as torrents only after checking every service.
func (e *Engine) UnknownWebHost(ctx context.Context, link string) bool {
	domain := webDomain(link)
	if domain == "" {
		return false
	}
	for _, hosts := range e.WebHosts(ctx) {
		if hosts == nil || hostStatus(hosts, domain) != "" {
			return false
		}
	}
	return true
}

func hostStatus(hosts debrid.Hosts, domain string) string {
	for domain != "" {
		if status := hosts[domain]; status != "" {
			return status
		}
		_, domain, _ = strings.Cut(domain, ".")
	}
	return ""
}

func webDomain(link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || strings.ContainsAny(link, " \t\r\n\\") {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

func (e *Engine) webMeta(r AddRequest) (torrent.Meta, error) {
	domain := webDomain(r.Link)
	if domain == "" {
		return torrent.Meta{}, errors.New("il faut un lien HTTP ou HTTPS valide")
	}
	msg := "aucun débrideur connecté ne prend en charge cet hébergeur"
	for id, hosts := range e.WebHosts(e.ctx) {
		if r.Provider != "" && r.Provider != id {
			continue
		}
		if hosts == nil {
			msg = "liste des hébergeurs indisponible, réessaie plus tard"
		}
		switch hostStatus(hosts, domain) {
		case debrid.Online, debrid.Quota:
			return torrent.Meta{Hash: debrid.WebHash(r.Link), Name: "Lien d’hébergeur"}, nil
		case debrid.Offline:
			msg = "hébergeur temporairement indisponible"
		}
	}
	return torrent.Meta{}, errors.New(msg)
}

// Only the service's file name may become a transfer name. Some hosts echo
// the whole URL while the real file is unavailable.
func (it *Item) webFile(t debrid.Torrent) bool {
	if it.RemoteHash == "" {
		it.RemoteHash = t.Hash
	}
	if !t.RetryAt.IsZero() {
		it.Phase, it.nextTry, it.notice = Pending, t.RetryAt, t.ErrorString
		return false
	}
	if len(t.Nodes) > 1 || t.IsZip {
		it.setFailed(FailRejected, debrid.FolderError)
		return false
	}
	if len(t.Nodes) == 1 {
		name := t.Nodes[0].Name
		if strings.Contains(name, "://") {
			it.setFailed(FailRejected, "nom du fichier invalide")
			return false
		}
		name = CleanName(path.Base(name))
		it.Name, t.Nodes[0].Name = name, name
	}
	return true
}
