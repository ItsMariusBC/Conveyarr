package engine

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

// Cached returns the services that reported a hit for each hash. A missing
// answer or a partial response must never prevent an addition.
func (e *Engine) Cached(ctx context.Context, hashes []string) map[string][]string {
	clients := e.DebridClients()
	hits := make([]map[string]bool, len(clients))
	var wg sync.WaitGroup
	for i, dl := range clients {
		if checker, ok := dl.(debrid.CacheChecker); ok && len(hashes) != 0 {
			wg.Go(func() { hits[i], _ = checker.Cached(ctx, hashes) })
		}
	}
	wg.Wait()
	out := map[string][]string{}
	for i, result := range hits {
		for hash, hit := range result {
			if hit {
				out[hash] = append(out[hash], clients[i].ID())
			}
		}
	}
	return out
}

func (e *Engine) cacheHint(ctx context.Context, hash string) []string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return e.Cached(ctx, []string{hash})[hash]
}

func (s Settings) cachedOnly(category string) bool {
	if app, ok := s.InstanceFor(category); ok && app.CachedOnly != nil {
		return *app.CachedOnly
	}
	return s.CachedOnly
}

func (it *Item) accepts(b *seedbox) bool {
	return it.Source == b.source && (it.Want == "" || it.Want == b.dl.ID()) &&
		(it.Source != Web || (!it.Submitting || it.Account == b.account) && hostStatus(b.hosts.domains, webDomain(it.Link)) == debrid.Online) &&
		(!it.Plan.needsSharing() || b.canShare()) &&
		(!it.Private || it.Account == "" || it.Account == b.account) &&
		!slices.Contains(it.Tried, b.dl.ID())
}

// A service at its quota can still take the transfer once the quota expires.
func (e *Engine) hasTarget(it *Item, except *seedbox) bool {
	return slices.ContainsFunc(e.choose(it, e.Config.Get(), nil), func(b *seedbox) bool { return b != except }) ||
		!e.nextFree(it, except).Until.IsZero()
}

func (e *Engine) remoteRejected(it *Item, msg string) {
	if !e.tryAnother(it, msg) {
		it.setFailed(FailRejected, msg)
		kick(e.kickArr)
	}
}

// tryAnother is called before recording a failure. The caller saves the new
// state under the same lock, so the next attempt also survives a restart.
func (e *Engine) tryAnother(it *Item, reason string) bool {
	current := e.seedbox(it.Account)
	if current == nil || it.FromAccount || it.Private || it.Want != "" || !e.hasTarget(it, current) {
		return false
	}
	it.Tried = append(it.Tried, current.dl.ID())
	e.leave(it, e.Config.Get())
	it.resetAccount()
	slog.Info("torrent proposé à un autre service", "nom", it.Name, "raison", reason)
	kick(e.kickSubmit)
	return true
}

// SendTo pins an unfinished transfer to a service chosen by the user.
func (e *Engine) SendTo(hash, provider string, confirmed bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	it := e.items[strings.ToLower(hash)]
	if it == nil {
		return ErrNotFound
	}
	if it.FromAccount {
		return debrid.ErrUnsupported // No source file or magnet to send.
	}
	if it.Phase == Done || it.Removing != nil || it.busy || e.deleting[it.Hash] {
		return errors.New("ce transfert ne peut pas changer de débrideur pour l’instant")
	}
	if len(e.boxesFor(it.Source)) < 2 || provider == "" || !e.hasTarget(&Item{Source: it.Source, Link: it.Link, Want: provider, Plan: it.Plan}, e.seedbox(it.Account)) {
		return errors.New("choisis un autre débrideur en cours d’utilisation")
	}
	if it.Private && !confirmed {
		return errors.New("confirme le changement de débrideur pour ce torrent privé")
	}
	e.leave(it, e.Config.Get())
	it.resetAccount()
	retry(it)
	it.Account, it.Want = "", provider
	if err := e.save(it); err != nil {
		return err
	}
	kick(e.kickSubmit)
	return nil
}
