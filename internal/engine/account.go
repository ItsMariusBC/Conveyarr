package engine

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

// seedbox is an account in use, with what the engine knows of it.
type seedbox struct {
	dl       debrid.Client
	account  string // on every item and removal that belongs to it
	rejected map[string]rejection
	quota    rejection
	err      string // for the interface

	activity, list poll
	nextRemoval    time.Time // after a failed deletion
	nextLink       time.Time // after the service failed to give a link

	mutating bool // only one change at a time, readers never wait on HTTP
	polling  bool
}

func (b *seedbox) full() bool { return time.Now().Before(b.quota.Until) }

// note remembers the last API error for the interface.
func (b *seedbox) note(err error) {
	switch code := debrid.Code(err); {
	case err == nil:
		b.err = ""
		if b.full() {
			b.err = b.quota.Message
		}
	case code == "" || code == "badToken" || code == "access_denied" || code == "floodDetected" ||
		code == "unverifiedEmail" || code == "internalError" || code == "maxTorrent" || code == "maxData" || code == "maxTransfer":
		b.err = err.Error()
	}
}

// seedbox returns the account in use that has this name, or nil.
func (e *Engine) seedbox(account string) *seedbox {
	for _, b := range e.boxes {
		if b.account == account {
			return b
		}
	}
	return nil
}

// service names the seedbox service of an item.
func (e *Engine) service(it *Item) string {
	if b := e.seedbox(it.Account); b != nil {
		return b.dl.Name()
	}
	return "la seedbox"
}

// Service returns the client of a service, without key, or nil.
func (e *Engine) Service(id string) debrid.Client {
	for _, dl := range e.services {
		if dl.ID() == id {
			return dl
		}
	}
	return nil
}

// Services returns every service the user can choose, without key.
func (e *Engine) Services() []debrid.Client { return e.services }

// DebridClients returns those in use, the main one first. Even a paginated
// request uses just one key.
func (e *Engine) DebridClients() []debrid.Client {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]debrid.Client, len(e.boxes))
	for i, b := range e.boxes {
		out[i] = b.dl
	}
	return out
}

// openAccounts follows the settings. What is known of an account already in
// use stays.
func (e *Engine) openAccounts() error {
	var errs error
	var boxes []*seedbox
	set := e.Config.Get()
	for _, id := range set.Providers() {
		dl := e.Service(id)
		if dl == nil {
			continue
		}
		access := set.Debrid(id)
		b := e.seedbox(dl.Endpoint() + "/" + access.Scope)
		if b == nil {
			b = &seedbox{dl: dl.ForAccount(access.Key), account: dl.Endpoint() + "/" + access.Scope, rejected: map[string]rejection{}}
			errs = errors.Join(errs, e.restoreLimits(b))
		} else {
			b.dl = b.dl.WithKey(access.Key)
		}
		boxes = append(boxes, b)
	}
	e.boxes = boxes
	return errs
}

// SetDebrid uses a service whose key is valid, alone or together with the
// others that have a key. Persist the account boundary with the key so a
// restart midway through the switch also detaches old transfers.
func (e *Engine) SetDebrid(ctx context.Context, provider, key, identity string, together bool) error {
	old := e.Config.Get()
	saved := old.Debrid(provider)
	previous := saved.Account
	e.mu.Lock()
	known := len(e.items)+len(e.removals) > 0
	for _, b := range e.boxes {
		known = known || len(b.rejected) > 0
	}
	e.mu.Unlock()
	if previous == "" && saved.Key != "" && saved.Key != key && known {
		if a, err := e.Service(provider).ForAccount(saved.Key).Account(ctx); err == nil {
			previous = a.Identity()
		}
	}
	access := DebridAccess{Key: key, Scope: saved.Scope, Account: identity}
	if access.Scope == "" || previous != "" && previous != identity || previous == "" && saved.Key != key {
		access.Scope = RandomToken(16)
	}
	main := provider
	if together && old.DebridKey != "" {
		main = old.Provider
	}
	e.mu.Lock()
	err := e.Config.Update(func(s *Settings) error {
		s.setDebrid(main, provider, access)
		s.Together = together
		return nil
	})
	if err != nil {
		e.mu.Unlock()
		return err
	}
	before := e.boxes
	if err := e.openAccounts(); err != nil {
		slog.Error("lecture des délais de la seedbox impossible", "err", err)
	}
	e.moveFrom(before)
	e.mu.Unlock()
	e.RetryAll()
	return nil
}

// moveFrom frees the transfers of the accounts no longer in use.
func (e *Engine) moveFrom(before []*seedbox) {
	var names []string
	for _, b := range e.boxes {
		names = append(names, b.dl.Name())
		if len(e.boxes) > 1 && !slices.Contains(before, b) {
			for _, o := range e.boxes { // it may accept what the others refused
				clear(o.rejected)
				e.saveRejected(o)
			}
		}
	}
	for _, it := range e.items {
		if it.sending != nil && !slices.Contains(e.boxes, it.sending) {
			it.sending, it.busy = nil, false // its answer will be ignored
		}
		if it.Removing == nil && it.sending == nil && e.seedbox(it.Account) == nil {
			it.resetAccount()
			e.save(it)
		}
	}
	if slices.ContainsFunc(before, func(b *seedbox) bool { return !slices.Contains(e.boxes, b) }) {
		slog.Warn("compte " + strings.Join(names, " et ") + " utilisé, les torrents de l’ancien compte sont conservés")
	} else if len(e.boxes) > len(before) {
		slog.Info("comptes " + strings.Join(names, " et ") + " utilisés en même temps")
	}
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

func (e *Engine) restoreLimits(b *seedbox) error {
	account, db := b.account, e.db
	if _, err := db.GetMeta("rejected:"+account, &b.rejected); err != nil {
		return err
	}
	if _, err := db.GetMeta("quota:"+account, &b.quota); err != nil {
		return err
	}
	b.note(nil)
	blocks := map[string]time.Time{}
	if _, err := db.GetMeta("blocks:"+account, &blocks); err != nil {
		return err
	}
	b.dl.TrackBlocks(blocks, func(m map[string]time.Time) {
		if err := db.PutMeta("blocks:"+account, m); err != nil {
			slog.Error("sauvegarde des délais de la seedbox impossible", "err", err)
		}
	})
	return nil
}

func (e *Engine) saveRejected(b *seedbox) error {
	err := e.db.PutMeta("rejected:"+b.account, b.rejected)
	if err != nil {
		slog.Error("sauvegarde du refus impossible", "err", err)
	}
	return err
}

// choose returns the accounts that can take a torrent now, the best first: the
// one that already has it, then the one with the fewest downloads.
func (e *Engine) choose(it *Item, set Settings, tried []*seedbox) []*seedbox {
	if b := e.seedbox(it.Account); b != nil && it.Submitting {
		return []*seedbox{b} // the previous request may have succeeded
	}
	order := map[*seedbox]int{}
	for _, b := range e.boxes {
		if it.RemoteID != "" && it.Account == b.account || slices.ContainsFunc(e.removals, func(r removal) bool { return r.Account == b.account && r.Hash == it.Hash }) {
			order[b] = -1
			continue
		}
		for _, other := range e.items {
			if other.Phase == Remote && other.Account == b.account {
				order[b]++
			}
		}
	}
	out := slices.DeleteFunc(slices.Clone(e.boxes), func(b *seedbox) bool {
		return slices.Contains(tried, b) || b.full() && !set.CachedOnly
	})
	slices.SortStableFunc(out, func(a, b *seedbox) int { return cmp.Compare(order[a], order[b]) })
	return out
}

// nextFree returns the quota that ends first, but for that of an account.
func (e *Engine) nextFree(but *seedbox) rejection {
	var first rejection
	for _, b := range e.boxes {
		if b != but && b.full() && (first.Until.IsZero() || b.quota.Until.Before(first.Until)) {
			first = b.quota
		}
	}
	return first
}

// limited remembers that an account takes no other torrent for a while.
func (e *Engine) limited(b *seedbox, err error) time.Duration {
	wait := 30 * time.Minute
	if debrid.Code(err) == "maxTransfer" {
		wait = 2 * time.Minute
	}
	if until := time.Now().Add(wait); until.After(b.quota.Until) {
		b.quota = rejection{err.Error(), until}
		if err := e.db.PutMeta("quota:"+b.account, b.quota); err != nil {
			slog.Error("sauvegarde du quota impossible", "err", err)
		}
	}
	return wait
}

// anotherMayAccept tells a problem of the account from one of the torrent. None
// of these errors leaves a torrent behind.
func anotherMayAccept(err error) bool {
	switch debrid.Code(err) {
	case "maxTorrent", "maxData", "maxTransfer", "notAddTorrent", "torrentTooBig",
		"badToken", "access_denied", "unverifiedEmail", "floodDetected":
		return true
	}
	return false
}

// DebridStatus is the state of an account in use.
type DebridStatus struct {
	ID    string `json:"id"`
	Error string `json:"error,omitempty"`
	Full  bool   `json:"full"` // takes no other torrent for now
}

// Seed is a torrent that stays on its seedbox after the download.
type Seed struct {
	Hash     string `json:"hash"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Provider string `json:"provider"`
	Until    int64  `json:"until,omitempty"` // none while the transfer is in the queue
	State    string `json:"state,omitempty"` // sharing or stopped, if the service answers

	id string
}

// seeds lists the finished torrents left on each account.
func (e *Engine) seeds() map[*seedbox][]Seed {
	set := e.Config.Get()
	out := map[*seedbox][]Seed{}
	for _, it := range e.items {
		if b := e.seedbox(it.Account); b != nil && it.Owned && it.Phase == Done {
			total, _ := it.size()
			out[b] = append(out[b], Seed{Hash: it.Hash, Name: it.Name, Size: total, Provider: b.dl.ID(), id: it.RemoteID})
		}
	}
	for _, r := range e.removals {
		b := e.seedbox(r.Account)
		if until := r.until(set); b != nil && set.RemoveRemote && !r.DoneAt.IsZero() && time.Now().Before(until) {
			out[b] = append(out[b], Seed{Hash: r.Hash, Name: cmp.Or(r.Name, r.Hash), Size: r.Size, Provider: b.dl.ID(), Until: until.Unix(), id: r.ID})
		}
	}
	return out
}

// SeedCount counts them without asking the services.
func (e *Engine) SeedCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, list := range e.seeds() {
		n += len(list)
	}
	return n
}

// Seeds asks each service whether it really shares them.
func (e *Engine) Seeds(ctx context.Context) []Seed {
	e.mu.Lock()
	seeds := e.seeds()
	clients := map[*seedbox]debrid.Client{}
	for b := range seeds {
		clients[b] = b.dl
	}
	e.mu.Unlock()
	done := make(chan []Seed)
	for b, list := range seeds {
		go func() {
			ids := make([]string, len(list))
			for i, s := range list {
				ids[i] = s.id
			}
			acts, _ := clients[b].Activity(ctx, ids)
			for i, s := range list {
				if a, ok := acts[s.id]; ok && a.Status == debrid.StatusSeeding {
					list[i].State = "sharing"
				} else if ok {
					list[i].State = "stopped"
				}
			}
			done <- list
		}()
	}
	out := []Seed{}
	for range seeds {
		out = append(out, <-done...)
	}
	slices.SortFunc(out, func(a, b Seed) int {
		return cmp.Or(cmp.Compare(a.Until, b.Until), cmp.Compare(a.Name, b.Name))
	})
	return out
}

// Providers returns the services in use, the main one first.
func (s Settings) Providers() []string {
	out := []string{s.Provider}
	if s.Together {
		for _, id := range slices.Sorted(maps.Keys(s.OtherDebrids)) {
			if s.OtherDebrids[id].Key != "" {
				out = append(out, id)
			}
		}
	}
	return out
}

// setDebrid saves the access to a service, and which one is the main one.
func (s *Settings) setDebrid(main, provider string, access DebridAccess) {
	all := map[string]DebridAccess{s.Provider: s.Debrid(s.Provider)}
	maps.Copy(all, s.OtherDebrids)
	all[provider] = access
	use := all[main]
	delete(all, main)
	s.Provider, s.DebridKey, s.DebridScope, s.DebridAccount, s.OtherDebrids = main, use.Key, use.Scope, use.Account, all
}
