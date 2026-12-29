package engine

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

// Some services omit the creation date. Others change the ID or the date
// when a queued torrent starts.
type baseline struct {
	Since time.Time
	Old   map[string]bool
}

func (e *Engine) saveBaseline(b *seedbox, since time.Time, rows []debrid.Torrent) error {
	old := map[string]bool{}
	for _, t := range rows {
		if hash, err := torrent.NormalizeHash(t.Hash); err == nil {
			old[hash] = true
		}
		old["id:"+t.ID] = true
	}
	return e.db.PutMeta("fetch:"+b.account, baseline{Since: since, Old: old})
}

// PrepareFetch takes a fresh inventory before the setting takes effect.
func (e *Engine) PrepareFetch(ctx context.Context) (time.Time, error) {
	e.mu.Lock()
	boxes := e.boxesFor("")
	e.mu.Unlock()
	since := time.Now().UTC()
	for _, b := range boxes {
		rows, err := e.listing(ctx, b, 0)
		if err != nil {
			return time.Time{}, errors.New("liste du compte indisponible, active la récupération plus tard")
		}
		if err = e.saveBaseline(b, since, rows); err != nil {
			return time.Time{}, err
		}
	}
	return since, nil
}

// A service such as Premiumize can omit the hash even after completion.
// Scope the local key to this account. It is never submitted as a magnet.
func accountKey(account, id string) string {
	if id == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(account+"\x00"+id)))
}

// Remember removals even after history rolls over or the account changes.
func (e *Engine) ignoreFetch(hashes ...string) error {
	for _, h := range hashes {
		if h != "" {
			if err := e.db.PutMeta("skipFetch:"+strings.ToLower(h), true); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *Engine) fetchNew(b *seedbox) {
	if b.source != "" || e.Config.Get().FetchSince.IsZero() {
		return
	}
	if _, err := e.listing(e.ctx, b, time.Minute); err != nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	set := e.Config.Get()
	if set.FetchSince.IsZero() || b.mutating || !slices.Contains(e.boxes, b) || b.seen.err != nil || b.seen.at.IsZero() || b.seen.at == b.seen.fetched {
		return
	}
	b.seen.fetched = b.seen.at
	var start baseline
	_, err := e.db.GetMeta("fetch:"+b.account, &start)
	if err == nil && !start.Since.Equal(set.FetchSince) {
		// An account connected after activation also starts with an inventory.
		err = e.saveBaseline(b, set.FetchSince, b.seen.torrents)
	} else if err == nil {
		for _, t := range b.seen.torrents {
			if t.ID == "" || start.Old["id:"+t.ID] || t.Created > 0 && t.Created < set.FetchSince.Unix() {
				continue
			}
			if t.Hash == "" && remoteComplete(t.Status, t.Percent) {
				t.Hash = accountKey(b.account, t.ID)
			}
			hash, invalid := torrent.NormalizeHash(t.Hash)
			if invalid != nil || start.Old[hash] {
				continue
			}
			if err = e.fetchTorrent(b, t, hash, set.FetchCategory); err != nil {
				break
			}
		}
	}
	if err != nil {
		slog.Warn("récupération des torrents à reprendre", "service", b.dl.Name(), "err", err)
	}
}

// A service may list the transfer before it knows the info hash.
func (e *Engine) usesTorrent(b *seedbox, hash, id string) bool {
	if e.streaming(b.account, id, hash) || e.deleting[hash] || e.items[hash] != nil {
		return true
	}
	for _, it := range e.items {
		if hash != "" && it.HashV2 == hash || id != "" && it.Account == b.account && it.RemoteID == id {
			return true
		}
	}
	return false
}

// Attach directly to the existing torrent. Adding its magnet again can create
// a second download on the service or change the files selected there.
func (e *Engine) fetchTorrent(b *seedbox, t debrid.Torrent, hash, category string) error {
	if t.Failed || t.Waiting || t.SrvMaint || t.ErrorCode != 0 || t.ErrorString != "" || e.usesTorrent(b, hash, t.ID) {
		return nil
	}
	if _, r := e.owner(b, t); r != nil {
		return nil
	}
	// A later list can supply a hash that was missing at removal.
	for _, key := range []string{hash, accountKey(b.account, t.ID)} {
		var skip bool
		if _, err := e.db.GetMeta("skipFetch:"+key, &skip); err != nil || skip {
			return err
		}
	}
	now := time.Now()
	it := &Item{
		Hash: hash, Name: cmp.Or(t.Name, hash), Category: category, Manual: true, Private: t.Private,
		Account: b.account, RemoteID: t.ID, FromAccount: true, Want: b.dl.ID(),
		AddedAt: now, Priority: now.UnixMilli(), Phase: Remote, Incomplete: true, TotalSize: t.TotalSize,
	}
	if err := e.register(it, nil); err != nil {
		return err
	}
	b.list.soon()
	slog.Info("torrent récupéré depuis "+b.dl.Name(), "nom", it.Name)
	e.tellStep(AlertAdded, it)
	return nil
}
