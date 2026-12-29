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
	hosts    hostCache
	source   string // services can reuse IDs across inventories
	dl       debrid.Client
	account  string // on every item and removal that belongs to it
	rejected map[string]rejection
	quota    rejection
	err      string // for the interface
	refused  bool   // the service does not accept the key or the account

	activity, list poll
	nextRemoval    time.Time // after a failed deletion
	nextLink       time.Time // after the service failed to give a link
	seen           inventoried

	waitingSince time.Time // a transfer needs a place
	nextRoom     time.Time // after a place that did not help
	roomFor      []string  // the transfers that waited for it
	nextExpiry   time.Time
	nextQuota    time.Time
	nextPlan     time.Time

	mutating bool // only one change at a time, readers never wait on HTTP
	polling  bool
}

func (b *seedbox) canShare() bool { return slices.Contains(b.dl.Actions(), debrid.ActionShare) }

func (b *seedbox) full() bool { return time.Now().Before(b.quota.Until) }

// note remembers the last API error for the interface.
func (b *seedbox) note(err error) {
	code := debrid.Code(err)
	if b.refused = code == "badToken" || code == "access_denied" || code == "unverifiedEmail"; b.refused {
		b.err = err.Error()
		return
	}
	switch {
	case err == nil:
		b.err = ""
		if b.full() {
			b.err = b.quota.Message
		}
	case code == "" || code == "floodDetected" || code == "internalError" ||
		code == "maxTorrent" || code == "maxData" || code == "maxTransfer":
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

func (e *Engine) boxesFor(source string) []*seedbox {
	var boxes []*seedbox
	for _, b := range e.boxes {
		if b.source == source {
			boxes = append(boxes, b)
		}
	}
	return boxes
}

// DebridClients returns those in use, the main one first. Even a paginated
// request uses just one key.
func (e *Engine) DebridClients() []debrid.Client {
	e.mu.Lock()
	defer e.mu.Unlock()
	boxes := e.boxesFor("")
	out := make([]debrid.Client, len(boxes))
	for i, b := range boxes {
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
		open := func(dl debrid.Client, source, account string) {
			b := e.seedbox(account)
			if b == nil {
				b = &seedbox{dl: dl.ForAccount(access.Key), source: source, account: account, rejected: map[string]rejection{}}
				errs = errors.Join(errs, e.restoreLimits(b))
			} else {
				b.dl = b.dl.WithKey(access.Key)
			}
			boxes = append(boxes, b)
		}
		account := dl.Endpoint() + "/" + access.Scope
		open(dl, "", account)
		if web, ok := dl.(debrid.WebProvider); ok {
			open(web.Web(), Web, account+"/web")
		}
		// Keep following accepted NZBs even after the user disables new ones.
		if u, ok := dl.(interface{ Usenet() debrid.Client }); ok {
			open(u.Usenet(), Usenet, account+"/usenet")
		}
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
	known := len(e.items)+len(e.removals)+len(e.streams) > 0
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
	e.restoreHashes()
	e.moveFrom(before)
	e.mu.Unlock()
	e.RetryAll()
	return nil
}

// Premiumize lists transfers by ID only. Restore known hashes from this
// account's own records before polling or checking a removal.
func (e *Engine) restoreHashes() {
	for _, b := range e.boxes {
		c, ok := b.dl.(interface{ RememberHash(id, hash string) })
		if !ok {
			continue
		}
		// Local keys for transfers without a hash cannot identify a torrent.
		remember := func(account, id, hash string) {
			if account == b.account && id != "" && hash != "" && hash != accountKey(account, id) {
				c.RememberHash(id, hash)
			}
		}
		for _, it := range e.items {
			remember(it.Account, it.RemoteID, it.Hash)
		}
		for _, s := range e.streams {
			remember(s.Account, s.RemoteID, s.Hash)
		}
		for _, r := range e.removals {
			remember(r.Account, r.ID, r.Hash)
		}
	}
}

// moveFrom frees the transfers of the accounts no longer in use.
func (e *Engine) moveFrom(before []*seedbox) {
	var names []string
	for _, b := range e.boxes {
		if b.source == "" {
			names = append(names, b.dl.Name())
		}
		if len(e.boxesFor(b.source)) > 1 && !slices.Contains(before, b) {
			for _, o := range e.boxes { // it may accept what the others refused
				if o.source != b.source {
					continue
				}
				clear(o.rejected)
				e.saveRejected(o)
			}
		}
	}
	for _, it := range e.items {
		if it.sending != nil && !slices.Contains(e.boxes, it.sending) {
			it.sending, it.busy = nil, false // its answer will be ignored
		}
		if it.Removing == nil && it.sending == nil && it.Account != "" && e.seedbox(it.Account) == nil {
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
	// A private tracker may still see the previous account after a switch.
	if !it.Private {
		it.Account = ""
	}
	it.RemoteID, it.RemoteHash, it.Owned, it.Submitting = "", "", false, false
	if it.Phase == Done || it.Removing != nil || it.Phase == Local && it.busy {
		return
	}
	if it.Phase != Failed {
		it.Phase = Pending
	}
	it.busy, it.Cached, it.maint = false, false, false
	it.Waiting, it.Reselected, it.nextTry = false, false, time.Time{}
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

// choose keeps existing transfers on their account. For new ones the app's
// preference comes first, then the cache and finally the current load.
func (e *Engine) choose(it *Item, set Settings, cached []string) []*seedbox {
	order := map[*seedbox]int{}
	for _, b := range e.boxes {
		if it.Submitting && it.Account == b.account {
			order[b] = -2 // check the interrupted request before any other service
			continue
		}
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
	app, _ := set.InstanceFor(it.Category)
	out := slices.DeleteFunc(slices.Clone(e.boxes), func(b *seedbox) bool {
		return !it.accepts(b) || order[b] != -2 && b.full() && (it.Source == Web || !set.cachedOnly(it.Category))
	})
	rank := func(b *seedbox) int {
		switch {
		case order[b] < 0:
			return 0
		case b.dl.ID() == app.Provider:
			return 1
		case slices.Contains(cached, b.dl.ID()):
			return 2
		}
		return 3
	}
	slices.SortStableFunc(out, func(a, b *seedbox) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(order[a], order[b]))
	})
	if it.Private && len(out) > 1 {
		return out[:1]
	}
	return out
}

// nextFree returns the quota that ends first, but for that of an account.
func (e *Engine) nextFree(it *Item, but *seedbox) rejection {
	var first rejection
	for _, b := range e.boxes {
		if b != but && it.accepts(b) && b.full() && (first.Until.IsZero() || b.quota.Until.Before(first.Until)) {
			first = b.quota
		}
	}
	return first
}

// limited remembers that an account takes no other torrent for a while.
func (e *Engine) limited(b *seedbox, err error) time.Duration {
	wait := 30 * time.Minute
	place := debrid.Code(err) == "maxTransfer"
	if place {
		wait = 2 * time.Minute
	}
	until := time.Now().Add(wait)
	var de *debrid.Error
	if errors.As(err, &de) && de.RetryAt.After(time.Now()) {
		until = de.RetryAt
	}
	if until.After(b.quota.Until) {
		b.quota = rejection{Message: err.Error(), Until: until, Place: place}
		e.saveQuota(b)
	}
	if !place {
		e.tellOnce("limit:"+b.account, 20*time.Hour, AlertFull, b.dl.Name()+" n’accepte plus de torrent pour l’instant, "+err.Error())
	}
	return time.Until(until)
}

func (e *Engine) saveQuota(b *seedbox) {
	if err := e.db.PutMeta("quota:"+b.account, b.quota); err != nil {
		slog.Error("sauvegarde du quota impossible", "err", err)
	}
}

// anotherMayAccept tells a problem of the account from one of the torrent. None
// of these errors leaves a torrent behind.
func anotherMayAccept(err error) bool {
	switch debrid.Code(err) {
	case "maxTorrent", "maxData", "maxTransfer", "notAddTorrent", "torrentTooBig",
		"badToken", "access_denied", "unverifiedEmail", "floodDetected", "hostNotValid", "hostDown", "hostQuota":
		return true
	}
	return false
}

// DebridStatus is the state of an account in use.
type DebridStatus struct {
	ID        string `json:"id"`
	Error     string `json:"error,omitempty"`
	Full      bool   `json:"full"` // takes no other torrent for now
	NoSharing bool   `json:"noSharing,omitempty"`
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
