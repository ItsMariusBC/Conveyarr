package engine

import (
	"context"
	"log/slog"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
)

// DebridClient returns a snapshot. Even a paginated request uses just one key.
func (e *Engine) DebridClient() *debridlink.Client {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.Debrid
}

// SetDebridKey installs a validated key. Persist the account boundary with
// the key so a restart midway through the switch also detaches old transfers.
func (e *Engine) SetDebridKey(ctx context.Context, key, identity string) error {
	old := e.Config.Get()
	previous := old.DebridAccount
	e.mu.Lock()
	known := len(e.items)+len(e.removals)+len(e.rejected) > 0
	dl := e.Debrid
	e.mu.Unlock()
	if previous == "" && old.DebridKey != "" && old.DebridKey != key && known {
		if a, err := dl.Account(ctx); err == nil {
			previous = a.Identity()
		}
	}
	changed := previous != "" && previous != identity || previous == "" && old.DebridKey != key
	e.mu.Lock()
	err := e.Config.Update(func(s *Settings) error {
		s.DebridKey, s.DebridAccount = key, identity
		if changed {
			s.DebridScope = RandomToken(16)
		}
		return nil
	})
	if err != nil {
		e.mu.Unlock()
		return err
	}
	if !changed {
		e.Debrid = dl.WithKey(key)
		e.mu.Unlock()
		e.RetryAll()
		return nil
	}
	e.Debrid = debridlink.New(dl.Base, func() string { return key })
	e.Debrid.HTTP = dl.HTTP
	e.account = dl.Base + "/" + e.Config.Get().DebridScope
	e.mutating = true
	e.nextRemoval, e.debridErr = time.Time{}, ""
	clear(e.rejected)
	e.quota = rejection{}
	if err := e.restoreLimits(); err != nil {
		slog.Error("lecture des délais Debrid-Link impossible", "err", err)
	}
	var stop []*Item
	for _, it := range e.items {
		if it.Removing != nil {
			continue
		}
		if len(it.Files) > 0 && it.Phase != Done {
			stop = append(stop, it)
		}
		it.resetAccount()
		e.save(it)
	}
	e.mu.Unlock()
	// An aria2 start already in progress holds diskMu until it has a GID.
	for _, it := range stop {
		it.diskMu.Lock()
		e.mu.Lock()
		var gids []string
		for _, f := range it.Files {
			if f.gid != "" {
				gids = append(gids, f.gid)
				f.gid = ""
			}
		}
		e.mu.Unlock()
		for _, gid := range gids {
			e.Aria.Remove(e.ctx, gid)
		}
		it.diskMu.Unlock()
	}
	e.mu.Lock()
	e.mutating = false
	e.mu.Unlock()
	slog.Warn("compte Debrid-Link changé, les torrents de l’ancien compte sont conservés")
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
		f.url, f.ID, f.Percent, f.speed, f.conns = "", "", 0, 0, 0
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
			slog.Error("sauvegarde des délais Debrid-Link impossible", "err", err)
		}
	})
	return nil
}
