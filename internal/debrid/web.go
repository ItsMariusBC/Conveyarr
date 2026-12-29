package debrid

import (
	"context"
	"crypto/sha1"
	"fmt"
	"time"
)

// WebProvider keeps hoster downloads in a separate account inventory.
type WebProvider interface {
	Web() Client
	Hosts(context.Context) (Hosts, error)
}

// Hosts maps the service's domains, including aliases, to their availability.
type Hosts map[string]string

const (
	Online      = "online"
	Offline     = "offline"
	Quota       = "quota"
	FolderError = "ce lien ouvre un dossier, colle un lien par fichier"
)

// WebHash identifies an interrupted submission without publishing its URL.
func WebHash(link string) string {
	return fmt.Sprintf("%x", sha1.Sum([]byte("web\x00"+link)))
}

// Reserve persists a rolling window with the account's other API limits.
func (b *Blocks) Reserve(endpoint string, count int, window time.Duration) time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	var first time.Time
	for i := range count {
		slot := fmt.Sprintf("%s:%d", endpoint, i)
		until := b.until[slot]
		if !until.After(now) {
			b.until[slot] = now.Add(window)
			if b.save != nil {
				b.save(b.until)
			}
			return time.Time{}
		}
		if first.IsZero() || until.Before(first) {
			first = until
		}
	}
	return first
}
