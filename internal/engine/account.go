package engine

import (
	"context"
	"log/slog"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

// DebridClient returns a snapshot. Even a paginated request uses just one key.
func (e *Engine) DebridClient() debrid.Client {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.Debrid
}

// service names the seedbox service in use.
func (e *Engine) service() string {
	if e.Debrid == nil {
		return "la seedbox"
	}
	return e.Debrid.Name()
}

// SetDebrid installs a client whose key is valid. Persist the account boundary
// with the key so a restart midway through the switch also detaches old
// transfers.
func (e *Engine) SetDebrid(ctx context.Context, next debrid.Client, key, identity string) error {
	old := e.Config.Get()
	provider := next.ID()
	saved, switched := old.Debrid(provider), provider != old.Provider
	previous := saved.Account
	e.mu.Lock()
	known := len(e.items)+len(e.removals)+len(e.rejected) > 0
	dl := e.Debrid
	e.mu.Unlock()
	if previous == "" && saved.Key != "" && saved.Key != key && known {
		if a, err := next.ForAccount(saved.Key).Account(ctx); err == nil {
			previous = a.Identity()
		}
	}
	another := previous != "" && previous != identity || previous == "" && saved.Key != key
	e.mu.Lock()
	err := e.Config.Update(func(s *Settings) error {
		if switched {
			if s.OtherDebrids == nil {
				s.OtherDebrids = map[string]DebridAccess{}
			}
			s.OtherDebrids[s.Provider] = s.Debrid(s.Provider)
			delete(s.OtherDebrids, provider)
			s.Provider, s.DebridScope = provider, saved.Scope
		}
		s.DebridKey, s.DebridAccount = key, identity
		if another {
			s.DebridScope = RandomToken(16)
		}
		return nil
	})
	if err != nil {
		e.mu.Unlock()
		return err
	}
	if !another && !switched {
		e.Debrid = dl.WithKey(key)
		e.mu.Unlock()
		e.RetryAll()
		return nil
	}
	e.Debrid = next
	e.account = next.Endpoint() + "/" + e.Config.Get().DebridScope
	e.mutating = false // a change still in progress belongs to the previous account
	e.nextRemoval, e.nextLink, e.debridErr = time.Time{}, time.Time{}, ""
	clear(e.rejected)
	e.quota = rejection{}
	if err := e.restoreLimits(); err != nil {
		slog.Error("lecture des délais de la seedbox impossible", "err", err)
	}
	for _, it := range e.items {
		if it.Removing == nil {
			it.resetAccount()
			e.save(it)
		}
	}
	e.mu.Unlock()
	slog.Warn("compte " + next.Name() + " utilisé, les torrents de l’ancien compte sont conservés")
	e.RetryAll()
	return nil
}

func (it *Item) resetAccount() {
	it.Account, it.RemoteID, it.Owned, it.Submitting = "", "", false, false
	if it.Phase == Done || it.Removing != nil || it.Phase == Local && it.busy {
		return
	}
	if it.Phase != Failed {
		it.Phase = Pending
	}
	it.busy, it.Cached, it.maint = false, false, false
	it.RemotePercent, it.remoteSpeed, it.peers, it.remoteStatus = 0, 0, 0, 0
	it.Idle, it.observedAt = 0, time.Time{}
	it.RemoteDoneAt, it.advancedAt, it.noURLSince = time.Time{}, time.Time{}, time.Time{}
	it.missing, it.Resubmits, it.attempts, it.notice = 0, 0, 0, ""
	for _, f := range it.Files {
		it.stopFile(f)
		f.url, f.ID, f.Percent = "", "", 0
		f.next, f.retries = time.Time{}, 0
	}
}

func (e *Engine) restoreLimits() error {
	account, db := e.account, e.db
	if _, err := db.GetMeta("rejected:"+account, &e.rejected); err != nil {
		return err
	}
	if _, err := db.GetMeta("quota:"+account, &e.quota); err != nil {
		return err
	}
	if time.Now().Before(e.quota.Until) {
		e.debridErr = e.quota.Message
	}
	blocks := map[string]time.Time{}
	if _, err := db.GetMeta("blocks:"+account, &blocks); err != nil {
		return err
	}
	e.Debrid.TrackBlocks(blocks, func(m map[string]time.Time) {
		if err := db.PutMeta("blocks:"+account, m); err != nil {
			slog.Error("sauvegarde des délais de la seedbox impossible", "err", err)
		}
	})
	return nil
}
